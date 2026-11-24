package agent

import (
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"log/slog"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"

	reagentv1 "github.com/railgrid/reagent/api/gen/reagent/v1"
)

const testNS = "reagent"

// harness is an agent with a fake cluster and a real listener for its pods.
type harness struct {
	t     *testing.T
	a     *agent
	kube  *fake.Clientset
	pods  chan *corev1.Pod // every pod the agent creates
	names int
	mu    sync.Mutex
}

func newHarness(t *testing.T, startTimeout time.Duration) *harness {
	t.Helper()
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	advertise := "https://" + lis.Addr().String()
	cert, caPEM, err := selfSignedCert(advertise)
	if err != nil {
		t.Fatal(err)
	}
	h := &harness{t: t, kube: fake.NewSimpleClientset(), pods: make(chan *corev1.Pod, 8)}
	// The fake API server does not apply generateName.
	h.kube.PrependReactor("create", "pods", func(action k8stesting.Action) (bool, runtime.Object, error) {
		pod := action.(k8stesting.CreateAction).GetObject().(*corev1.Pod)
		if pod.Name == "" {
			h.mu.Lock()
			h.names++
			pod.Name = fmt.Sprintf("%s%d", pod.GenerateName, h.names)
			h.mu.Unlock()
		}
		h.pods <- pod.DeepCopy()
		return false, nil, nil
	})
	h.a = &agent{
		opts: Options{
			Name: "test-agent", Namespace: testNS, AdvertiseURL: advertise, StartTimeout: startTimeout,
			Harnesses: []string{"claude-code"}, Kube: h.kube,
			Pod: PodOptions{Image: "runner:test", EnvFromSecret: "model-key", CPULimit: "2", MemoryLimit: "4Gi", RuntimeClass: "gvisor"},
		},
		caPEM:   caPEM,
		pending: map[string]*pendingRun{},
		log:     slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	srv := grpc.NewServer(grpc.Creds(credentials.NewTLS(&tls.Config{Certificates: []tls.Certificate{cert}})))
	reagentv1.RegisterAgentPodServiceServer(srv, &podService{a: h.a})
	go srv.Serve(lis) //nolint:errcheck
	t.Cleanup(srv.Stop)
	return h
}

// execute runs the agent's Execute as the control plane would.
func (h *harness) execute(ctx context.Context, job *reagentv1.JobAssignment) (*fakeStream, <-chan error) {
	stream := &fakeStream{ctx: ctx}
	done := make(chan error, 1)
	go func() { done <- (&runnerService{a: h.a}).Execute(job, stream) }()
	return stream, done
}

func (h *harness) nextPod() *corev1.Pod {
	h.t.Helper()
	select {
	case p := <-h.pods:
		return p
	case <-time.After(5 * time.Second):
		h.t.Fatal("the agent did not create a pod")
		return nil
	}
}

func (h *harness) podExists(name string) bool {
	_, err := h.kube.CoreV1().Pods(testNS).Get(context.Background(), name, metav1.GetOptions{})
	return err == nil
}

func env(pod *corev1.Pod, name string) string {
	for _, e := range pod.Spec.Containers[0].Env {
		if e.Name == name {
			return e.Value
		}
	}
	return ""
}

// actAsPod does what the runner in the pod would, using the pod's own
// environment, with the review replaced by review.
func actAsPod(t *testing.T, pod *corev1.Pod, review func(job *reagentv1.JobAssignment, send func(*reagentv1.RunMessage) error) error) error {
	t.Helper()
	prev := runJob
	runJob = func(_ context.Context, _ string, job *reagentv1.JobAssignment, sink interface {
		Send(*reagentv1.RunMessage) error
	}) error {
		return review(job, sink.Send)
	}
	defer func() { runJob = prev }()
	return runPod(context.Background(), env(pod, EnvAgentURL), env(pod, EnvJobToken), env(pod, EnvAgentCA), t.TempDir(),
		slog.New(slog.NewTextHandler(io.Discard, nil)))
}

type fakeStream struct {
	grpc.ServerStream
	ctx  context.Context
	mu   sync.Mutex
	msgs []*reagentv1.RunMessage
}

func (f *fakeStream) Context() context.Context { return f.ctx }
func (f *fakeStream) Send(m *reagentv1.RunMessage) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.msgs = append(f.msgs, m)
	return nil
}

func (f *fakeStream) result() *reagentv1.RunResult {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.msgs) == 0 {
		return nil
	}
	return f.msgs[len(f.msgs)-1].GetResult()
}

func wait(t *testing.T, done <-chan error) error {
	t.Helper()
	select {
	case err := <-done:
		return err
	case <-time.After(10 * time.Second):
		t.Fatal("Execute did not return")
		return nil
	}
}

func event(text string) *reagentv1.RunMessage {
	return &reagentv1.RunMessage{Msg: &reagentv1.RunMessage_Event{Event: &reagentv1.RunEvent{Kind: "log", Text: text}}}
}

func result(run, summary string) *reagentv1.RunMessage {
	return &reagentv1.RunMessage{Msg: &reagentv1.RunMessage_Result{Result: &reagentv1.RunResult{RunId: run, Summary: summary}}}
}

func TestRunInPod(t *testing.T) {
	h := newHarness(t, time.Minute)
	job := &reagentv1.JobAssignment{RunId: "run-1", Prompt: "review", GitToken: "git-secret", TimeoutSeconds: 600}
	stream, done := h.execute(context.Background(), job)
	pod := h.nextPod()

	// The pod is locked down.
	spec, c := pod.Spec, pod.Spec.Containers[0]
	if spec.AutomountServiceAccountToken == nil || *spec.AutomountServiceAccountToken {
		t.Error("the pod gets a service account token")
	}
	if spec.RestartPolicy != corev1.RestartPolicyNever {
		t.Errorf("restart policy %s: a failed review must not be rerun by the kubelet", spec.RestartPolicy)
	}
	if spec.SecurityContext.RunAsNonRoot == nil || !*spec.SecurityContext.RunAsNonRoot {
		t.Error("the pod may run as root")
	}
	sc := c.SecurityContext
	if sc.AllowPrivilegeEscalation == nil || *sc.AllowPrivilegeEscalation || sc.ReadOnlyRootFilesystem == nil || !*sc.ReadOnlyRootFilesystem ||
		len(sc.Capabilities.Drop) != 1 || sc.Capabilities.Drop[0] != "ALL" {
		t.Errorf("container security context is too loose: %+v", sc)
	}
	if spec.RuntimeClassName == nil || *spec.RuntimeClassName != "gvisor" {
		t.Error("the configured runtime class was not applied")
	}
	if spec.ActiveDeadlineSeconds == nil || *spec.ActiveDeadlineSeconds < 600 {
		t.Error("the pod has no deadline covering the run")
	}
	if len(c.EnvFrom) != 1 || c.EnvFrom[0].SecretRef.Name != "model-key" {
		t.Error("the model key Secret is not passed to the run")
	}
	if pod.Labels[labelRun] != "run-1" || pod.Labels[LabelComponent] != componentValue {
		t.Errorf("labels = %v", pod.Labels)
	}
	// The job, with its credentials, is not in the pod spec: only the token to collect it.
	if strings.Contains(fmt.Sprintf("%+v", pod.Spec), "git-secret") {
		t.Error("the job's git token is readable from the pod spec")
	}

	var got *reagentv1.JobAssignment
	err := actAsPod(t, pod, func(j *reagentv1.JobAssignment, send func(*reagentv1.RunMessage) error) error {
		got = j
		for _, m := range []*reagentv1.RunMessage{event("cloning"), event("reviewing"), result(j.GetRunId(), "all good")} {
			if err := send(m); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("pod: %v", err)
	}
	if got.GetGitToken() != "git-secret" || got.GetPrompt() != "review" {
		t.Errorf("the pod received a different job: %v", got)
	}
	if err := wait(t, done); err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if res := stream.result(); res == nil || res.GetSummary() != "all good" || res.GetError() != "" {
		t.Fatalf("result = %v", res)
	}
	// One numbering for the control plane, across the agent's and the pod's messages.
	for i, m := range stream.msgs {
		if m.GetSeq() != int64(i+1) {
			t.Fatalf("message %d has seq %d", i, m.GetSeq())
		}
	}
	if h.podExists(pod.Name) {
		t.Error("the pod was not deleted after the run")
	}

	// The job cannot be collected a second time with the same token.
	err = actAsPod(t, pod, func(*reagentv1.JobAssignment, func(*reagentv1.RunMessage) error) error {
		t.Error("a spent token collected a job")
		return nil
	})
	if err == nil {
		t.Error("a second fetch with the same token succeeded")
	}
}

func TestPodThatNeverStarts(t *testing.T) {
	h := newHarness(t, 300*time.Millisecond)
	stream, done := h.execute(context.Background(), &reagentv1.JobAssignment{RunId: "run-2"})
	pod := h.nextPod()

	// The kubelet cannot pull the image.
	stored, _ := h.kube.CoreV1().Pods(testNS).Get(context.Background(), pod.Name, metav1.GetOptions{})
	stored.Status.ContainerStatuses = []corev1.ContainerStatus{{State: corev1.ContainerState{
		Waiting: &corev1.ContainerStateWaiting{Reason: "ImagePullBackOff", Message: "pull access denied"},
	}}}
	if _, err := h.kube.CoreV1().Pods(testNS).UpdateStatus(context.Background(), stored, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}

	if err := wait(t, done); err != nil {
		t.Fatalf("a pod that cannot start is a failed review, not an RPC error: %v", err)
	}
	res := stream.result()
	if res == nil || !strings.Contains(res.GetError(), "ImagePullBackOff") {
		t.Fatalf("result = %v", res)
	}
	if h.podExists(pod.Name) {
		t.Error("the stuck pod was left behind")
	}
}

func TestCancelDeletesThePod(t *testing.T) {
	h := newHarness(t, time.Minute)
	ctx, cancel := context.WithCancel(context.Background())
	_, done := h.execute(ctx, &reagentv1.JobAssignment{RunId: "run-3"})
	pod := h.nextPod()
	cancel()
	if err := wait(t, done); err == nil {
		t.Fatal("a cancelled run must end with an RPC error")
	}
	if h.podExists(pod.Name) {
		t.Error("cancelling the run did not delete the pod, so the harness keeps running")
	}
}

func TestPodThatDiesMidRun(t *testing.T) {
	h := newHarness(t, time.Minute)
	stream, done := h.execute(context.Background(), &reagentv1.JobAssignment{RunId: "run-4"})
	pod := h.nextPod()
	// Collects the job, reports progress, then goes away without a result.
	_ = actAsPod(t, pod, func(_ *reagentv1.JobAssignment, send func(*reagentv1.RunMessage) error) error {
		return send(event("cloning"))
	})
	if err := wait(t, done); err != nil {
		t.Fatalf("Execute: %v", err)
	}
	res := stream.result()
	if res == nil || !strings.Contains(res.GetError(), "ended without a result") {
		t.Fatalf("result = %v", res)
	}
}

func TestPodWithWrongTokenIsRejected(t *testing.T) {
	h := newHarness(t, time.Minute)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	_, _ = h.execute(ctx, &reagentv1.JobAssignment{RunId: "run-5", GitToken: "git-secret"})
	pod := h.nextPod()
	err := runPod(context.Background(), env(pod, EnvAgentURL), "not-the-token", env(pod, EnvAgentCA), t.TempDir(),
		slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err == nil || !strings.Contains(err.Error(), "unknown or expired job token") {
		t.Fatalf("a wrong token collected a job: %v", err)
	}
	// A pod that does not hold the agent's certificate refuses to talk to it.
	_, otherCA, _ := selfSignedCert(env(pod, EnvAgentURL))
	short, shortCancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer shortCancel()
	if err := runPod(short, env(pod, EnvAgentURL), env(pod, EnvJobToken), string(otherCA), t.TempDir(),
		slog.New(slog.NewTextHandler(io.Discard, nil))); err == nil {
		t.Fatal("the pod trusted a server presenting a different certificate")
	}
}

func TestLeftoverPodsAreRemovedAtStart(t *testing.T) {
	h := newHarness(t, time.Minute)
	mk := func(name, agent string) {
		_, err := h.kube.CoreV1().Pods(testNS).Create(context.Background(), &corev1.Pod{ObjectMeta: metav1.ObjectMeta{
			Name: name, Namespace: testNS, Labels: map[string]string{labelManagedBy: managedByValue, labelAgent: agent},
		}}, metav1.CreateOptions{})
		if err != nil {
			t.Fatal(err)
		}
		<-h.pods
	}
	mk("mine", "test-agent")
	mk("someone-elses", "other-agent")
	if err := h.a.deleteLeftoverPods(context.Background()); err != nil {
		t.Fatal(err)
	}
	if h.podExists("mine") {
		t.Error("a leftover pod of this agent survived")
	}
	if !h.podExists("someone-elses") {
		t.Error("another agent's pod was deleted")
	}
}

func TestSecretState(t *testing.T) {
	kube := fake.NewSimpleClientset()
	s := &secretState{kube: kube, namespace: testNS, name: "cred"}
	ctx := context.Background()
	if data, err := s.Load(ctx); err != nil || data != nil {
		t.Fatalf("empty load = %q, %v", data, err)
	}
	if err := s.Save(ctx, []byte("one")); err != nil {
		t.Fatal(err)
	}
	if err := s.Save(ctx, []byte("two")); err != nil {
		t.Fatalf("saving again must overwrite: %v", err)
	}
	if data, err := s.Load(ctx); err != nil || string(data) != "two" {
		t.Fatalf("load = %q, %v", data, err)
	}
}
