package agent

import (
	"context"
	"fmt"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"

	reagentv1 "github.com/railgrid/reagent/api/gen/reagent/v1"
)

// Labels on every pod the agent starts.
const (
	labelManagedBy = "app.kubernetes.io/managed-by"
	labelAgent     = "reagent.railgrid.ai/agent"
	labelRun       = "reagent.railgrid.ai/run"
	// LabelComponent marks run pods, for NetworkPolicies to select.
	LabelComponent = "app.kubernetes.io/component"
	managedByValue = "reagent-agent"
	componentValue = "reagent-run"

	// runnerUID is the unprivileged user the runner image runs as.
	runnerUID = 1000
)

var createOptions = metav1.CreateOptions{}

func (a *agent) podLabels(runID string) map[string]string {
	return map[string]string{
		labelManagedBy: managedByValue,
		LabelComponent: componentValue,
		labelAgent:     a.opts.Name,
		labelRun:       runID,
	}
}

func ptr[T any](v T) *T { return &v }

// buildPod describes the pod for one run.
//
// The pod is given as little as possible: no service account token, no
// Kubernetes service links, a read-only root filesystem, no capabilities and
// no way to gain privileges. It can write to three scratch volumes that
// disappear with it. What it may reach on the network is the cluster's
// NetworkPolicy to decide; the chart ships one.
func (a *agent) buildPod(job *reagentv1.JobAssignment, token string) *corev1.Pod {
	o := a.opts.Pod
	timeout := time.Duration(job.GetTimeoutSeconds()) * time.Second
	if timeout <= 0 {
		timeout = 15 * time.Minute
	}

	requests, limits := corev1.ResourceList{}, corev1.ResourceList{}
	set := func(list corev1.ResourceList, name corev1.ResourceName, q string) {
		if q != "" {
			list[name] = resource.MustParse(q) // validated at startup
		}
	}
	set(requests, corev1.ResourceCPU, o.CPURequest)
	set(requests, corev1.ResourceMemory, o.MemoryRequest)
	set(limits, corev1.ResourceCPU, o.CPULimit)
	set(limits, corev1.ResourceMemory, o.MemoryLimit)

	scratch := func(name string) corev1.Volume {
		return corev1.Volume{Name: name, VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{}}}
	}
	container := corev1.Container{
		Name:  "runner",
		Image: o.Image,
		Args:  []string{"runner", "pod"},
		Env: []corev1.EnvVar{
			{Name: EnvAgentURL, Value: a.opts.AdvertiseURL},
			{Name: EnvJobToken, Value: token},
			{Name: EnvAgentCA, Value: string(a.caPEM)},
			{Name: "HOME", Value: "/home/runner"},
			{Name: "REAGENT_WORK_DIR", Value: "/work"},
		},
		Resources: corev1.ResourceRequirements{Requests: requests, Limits: limits},
		SecurityContext: &corev1.SecurityContext{
			AllowPrivilegeEscalation: ptr(false),
			ReadOnlyRootFilesystem:   ptr(true),
			Capabilities:             &corev1.Capabilities{Drop: []corev1.Capability{"ALL"}},
		},
		VolumeMounts: []corev1.VolumeMount{
			{Name: "work", MountPath: "/work"},
			{Name: "home", MountPath: "/home/runner"},
			{Name: "tmp", MountPath: "/tmp"},
		},
	}
	if o.EnvFromSecret != "" {
		container.EnvFrom = []corev1.EnvFromSource{{
			SecretRef: &corev1.SecretEnvSource{LocalObjectReference: corev1.LocalObjectReference{Name: o.EnvFromSecret}},
		}}
	}

	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			GenerateName: "reagent-run-",
			Namespace:    a.opts.Namespace,
			Labels:       a.podLabels(job.GetRunId()),
		},
		Spec: corev1.PodSpec{
			RestartPolicy: corev1.RestartPolicyNever,
			// The kubelet kills the pod even if the agent is gone.
			ActiveDeadlineSeconds:        ptr(int64((timeout + podDeadlineSlack + a.opts.StartTimeout).Seconds())),
			AutomountServiceAccountToken: ptr(false),
			EnableServiceLinks:           ptr(false),
			NodeSelector:                 o.NodeSelector,
			SecurityContext: &corev1.PodSecurityContext{
				RunAsNonRoot:   ptr(true),
				RunAsUser:      ptr(int64(runnerUID)),
				RunAsGroup:     ptr(int64(runnerUID)),
				FSGroup:        ptr(int64(runnerUID)),
				SeccompProfile: &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeRuntimeDefault},
			},
			Containers: []corev1.Container{container},
			Volumes:    []corev1.Volume{scratch("work"), scratch("home"), scratch("tmp")},
		},
	}
	if o.RuntimeClass != "" {
		pod.Spec.RuntimeClassName = &o.RuntimeClass
	}
	for _, name := range o.ImagePullSecrets {
		pod.Spec.ImagePullSecrets = append(pod.Spec.ImagePullSecrets, corev1.LocalObjectReference{Name: name})
	}
	return pod
}

// deletePod removes a pod at once. It uses its own context: this runs after
// the run's context has ended.
func (a *agent) deletePod(name string) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	err := a.opts.Kube.CoreV1().Pods(a.opts.Namespace).Delete(ctx, name, metav1.DeleteOptions{GracePeriodSeconds: ptr(int64(0))})
	if err != nil && !apierrors.IsNotFound(err) {
		a.log.Warn("could not delete pod", "pod", name, "error", err)
	}
}

// deleteLeftoverPods removes run pods of an earlier instance of this agent.
func (a *agent) deleteLeftoverPods(ctx context.Context) error {
	pods := a.opts.Kube.CoreV1().Pods(a.opts.Namespace)
	selector := fmt.Sprintf("%s=%s,%s=%s", labelManagedBy, managedByValue, labelAgent, a.opts.Name)
	list, err := pods.List(ctx, metav1.ListOptions{LabelSelector: selector})
	if err != nil {
		return err
	}
	for _, pod := range list.Items {
		if err := pods.Delete(ctx, pod.Name, metav1.DeleteOptions{GracePeriodSeconds: ptr(int64(0))}); err != nil && !apierrors.IsNotFound(err) {
			return err
		}
		a.log.Info("deleted a pod left by a previous instance", "pod", pod.Name)
	}
	return nil
}

// podGone reports whether the pod has ended or no longer exists, and why.
func (a *agent) podGone(ctx context.Context, name string) (bool, string) {
	pod, err := a.opts.Kube.CoreV1().Pods(a.opts.Namespace).Get(ctx, name, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return true, "the pod was deleted"
	}
	if err != nil {
		// Unknown is not gone: do not fail a run over one bad API call.
		return false, ""
	}
	if pod.Status.Phase == corev1.PodSucceeded || pod.Status.Phase == corev1.PodFailed {
		return true, describePod(pod)
	}
	return false, ""
}

// podProblem says, as well as the API lets it, why a pod is not doing its job.
func (a *agent) podProblem(ctx context.Context, name string) string {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	pod, err := a.opts.Kube.CoreV1().Pods(a.opts.Namespace).Get(ctx, name, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return "the pod was deleted"
	}
	if err != nil {
		return "its state could not be read"
	}
	return describePod(pod)
}

func describePod(pod *corev1.Pod) string {
	for _, cs := range pod.Status.ContainerStatuses {
		switch {
		case cs.State.Waiting != nil && cs.State.Waiting.Reason != "":
			return strings.TrimSpace(cs.State.Waiting.Reason + ": " + cs.State.Waiting.Message)
		case cs.State.Terminated != nil:
			t := cs.State.Terminated
			if t.Reason == "OOMKilled" {
				return "the container ran out of memory; raise the pod memory limit"
			}
			return fmt.Sprintf("the container exited with code %d (%s)", t.ExitCode, t.Reason)
		}
	}
	if pod.Status.Reason != "" {
		return strings.TrimSpace(pod.Status.Reason + ": " + pod.Status.Message)
	}
	for _, c := range pod.Status.Conditions {
		if c.Type == corev1.PodScheduled && c.Status == corev1.ConditionFalse {
			return "not scheduled: " + c.Message
		}
	}
	return "phase " + string(pod.Status.Phase)
}

// secretState keeps the agent's credential in a Secret, so it survives the
// agent's pod being replaced.
type secretState struct {
	kube      kubernetes.Interface
	namespace string
	name      string
}

const secretStateKey = "runner.json"

func (s *secretState) String() string { return "Secret " + s.namespace + "/" + s.name }

func (s *secretState) Load(ctx context.Context) ([]byte, error) {
	secret, err := s.kube.CoreV1().Secrets(s.namespace).Get(ctx, s.name, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", s, err)
	}
	data := secret.Data[secretStateKey]
	if len(data) == 0 {
		return nil, nil
	}
	return data, nil
}

func (s *secretState) Save(ctx context.Context, data []byte) error {
	secrets := s.kube.CoreV1().Secrets(s.namespace)
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: s.name, Namespace: s.namespace, Labels: map[string]string{labelManagedBy: managedByValue}},
		Data:       map[string][]byte{secretStateKey: data},
	}
	_, err := secrets.Create(ctx, secret, metav1.CreateOptions{})
	if apierrors.IsAlreadyExists(err) {
		_, err = secrets.Update(ctx, secret, metav1.UpdateOptions{})
	}
	if err != nil {
		return fmt.Errorf("write %s: %w", s, err)
	}
	return nil
}
