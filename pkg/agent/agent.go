// Package agent is the cluster agent: a runner that reviews each pull request
// in its own pod instead of in its own process.
//
// To the control plane the agent is an ordinary runner. It registers the same
// way, holds the same reverse-dialed tunnel and answers the same Execute call.
// What differs is behind that call: the agent starts a pod, hands it the job
// over a connection inside the cluster, relays what the pod reports, and
// deletes the pod when the run ends. Nothing about a run leaves the cluster
// except through the agent's tunnel.
package agent

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base32"
	"encoding/pem"
	"errors"
	"fmt"
	"log/slog"
	"math/big"
	"net"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/client-go/kubernetes"

	reagentv1 "github.com/railgrid/reagent/api/gen/reagent/v1"
	"github.com/railgrid/reagent/pkg/runner"
	"github.com/railgrid/reagent/pkg/version"
)

// Environment variables the agent sets on the pods it starts.
const (
	EnvAgentURL = "REAGENT_AGENT_URL"
	EnvJobToken = "REAGENT_JOB_TOKEN"
	EnvAgentCA  = "REAGENT_AGENT_CA"
)

const (
	// How long a pod may take to be scheduled, pull its image and ask for
	// its job.
	defaultStartTimeout = 5 * time.Minute
	podPollInterval     = 3 * time.Second
	// Slack on top of the job's own timeout before the pod is killed.
	podDeadlineSlack = 2 * time.Minute
)

// Options configure a cluster agent.
type Options struct {
	// Server and Token are as for a runner: needed on first start only.
	Server string
	Token  string
	// Name identifies this agent on its pods and to the control plane.
	Name string
	// Namespace is where pods are started and where the credential Secret
	// lives.
	Namespace string
	// StateSecret is the name of the Secret that keeps the agent's credential.
	StateSecret string
	// Listen is the address pods connect to, such as ":8443".
	Listen string
	// AdvertiseURL is how pods reach Listen, such as
	// https://reagent-agent.reagent.svc:8443.
	AdvertiseURL string
	// Pod describes the pods to start.
	Pod PodOptions
	// Harnesses are the harnesses present in the runner image.
	Harnesses []string
	// StartTimeout bounds scheduling, image pull and start. Zero means five minutes.
	StartTimeout time.Duration

	Kube kubernetes.Interface
	Log  *slog.Logger
}

// PodOptions describe the pod started for each run.
type PodOptions struct {
	// Image must contain the reagent binary and the harness.
	Image string
	// ImagePullSecrets are names of pull secrets in the namespace.
	ImagePullSecrets []string
	// EnvFromSecret, if set, is a Secret whose keys become environment
	// variables of the run, such as ANTHROPIC_API_KEY. This keeps a model
	// key in the cluster instead of sending one from the control plane.
	EnvFromSecret string
	CPURequest    string
	MemoryRequest string
	CPULimit      string
	MemoryLimit   string
	// RuntimeClass, if set, runs the pods under a sandboxed runtime such as gvisor.
	RuntimeClass string
	// NodeSelector restricts where pods run.
	NodeSelector map[string]string
}

func (o *Options) validate() error {
	switch {
	case o.Kube == nil:
		return errors.New("no Kubernetes client")
	case o.Namespace == "":
		return errors.New("a namespace is required")
	case o.Name == "":
		return errors.New("an agent name is required")
	case o.Pod.Image == "":
		return errors.New("a runner image is required (--runner-image)")
	}
	u, err := url.Parse(o.AdvertiseURL)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" {
		return fmt.Errorf("advertise URL %q must be an https URL pods can reach", o.AdvertiseURL)
	}
	for name, q := range map[string]string{"cpu request": o.Pod.CPURequest, "memory request": o.Pod.MemoryRequest, "cpu limit": o.Pod.CPULimit, "memory limit": o.Pod.MemoryLimit} {
		if q != "" {
			if _, err := resource.ParseQuantity(q); err != nil {
				return fmt.Errorf("%s %q is not a valid quantity", name, q)
			}
		}
	}
	if o.StartTimeout <= 0 {
		o.StartTimeout = defaultStartTimeout
	}
	if len(o.Harnesses) == 0 {
		o.Harnesses = []string{runner.HarnessClaudeCode}
	}
	return nil
}

// Start runs the agent until ctx is cancelled.
func Start(ctx context.Context, o Options) error {
	if err := o.validate(); err != nil {
		return err
	}
	cert, caPEM, err := selfSignedCert(o.AdvertiseURL)
	if err != nil {
		return fmt.Errorf("create serving certificate: %w", err)
	}
	a := &agent{opts: o, caPEM: caPEM, pending: map[string]*pendingRun{}, log: o.Log}

	// Pods left behind by a previous instance have nobody to report to.
	if err := a.deleteLeftoverPods(ctx); err != nil {
		o.Log.Warn("could not clean up pods of a previous instance", "error", err)
	}

	lis, err := net.Listen("tcp", o.Listen)
	if err != nil {
		return fmt.Errorf("listen for pods on %s: %w", o.Listen, err)
	}
	podSrv := grpc.NewServer(grpc.Creds(credentials.NewTLS(&tls.Config{
		Certificates: []tls.Certificate{cert},
		MinVersion:   tls.VersionTLS13,
	})))
	reagentv1.RegisterAgentPodServiceServer(podSrv, &podService{a: a})
	go podSrv.Serve(lis) //nolint:errcheck
	defer podSrv.Stop()
	o.Log.Info("agent listening for its pods", "listen", o.Listen, "advertise", o.AdvertiseURL, "namespace", o.Namespace)

	return runner.Start(ctx, runner.Options{
		Server:  o.Server,
		Token:   o.Token,
		Log:     o.Log,
		State:   &secretState{kube: o.Kube, namespace: o.Namespace, name: o.StateSecret},
		Service: &runnerService{a: a},
	})
}

type agent struct {
	opts  Options
	caPEM []byte
	log   *slog.Logger

	mu      sync.Mutex
	pending map[string]*pendingRun // by job token
	active  atomic.Int32
}

// pendingRun connects an Execute call from the control plane to the pod that
// does the work.
type pendingRun struct {
	job *reagentv1.JobAssignment
	// fetched is closed when the pod has collected the job.
	fetched   chan struct{}
	fetchOnce sync.Once
	taken     bool
	// messages carries what the pod reports. It is closed when the pod's
	// Report stream ends.
	messages  chan *reagentv1.RunMessage
	reporting bool
}

func newToken() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(b))
}

func (a *agent) register(job *reagentv1.JobAssignment) (string, *pendingRun) {
	token := newToken()
	p := &pendingRun{job: job, fetched: make(chan struct{}), messages: make(chan *reagentv1.RunMessage, 64)}
	a.mu.Lock()
	a.pending[token] = p
	a.mu.Unlock()
	return token, p
}

func (a *agent) forget(token string) {
	a.mu.Lock()
	delete(a.pending, token)
	a.mu.Unlock()
}

// lookup authenticates a pod by the bearer token it presents.
func (a *agent) lookup(ctx context.Context) (*pendingRun, error) {
	md, _ := metadata.FromIncomingContext(ctx)
	for _, v := range md.Get("authorization") {
		if token, ok := strings.CutPrefix(v, "Bearer "); ok {
			a.mu.Lock()
			p := a.pending[token]
			a.mu.Unlock()
			if p != nil {
				return p, nil
			}
		}
	}
	return nil, status.Error(codes.Unauthenticated, "unknown or expired job token")
}

// ---- what the control plane talks to ----

type runnerService struct {
	reagentv1.UnimplementedRunnerServiceServer
	a *agent
}

func (r *runnerService) Info(context.Context, *reagentv1.InfoRequest) (*reagentv1.RunnerInfo, error) {
	return &reagentv1.RunnerInfo{
		Hostname:   "cluster agent " + r.a.opts.Name + " (" + r.a.opts.Namespace + ")",
		Version:    version.Version,
		Harnesses:  r.a.opts.Harnesses,
		Os:         "kubernetes",
		ActiveRuns: r.a.active.Load(),
	}, nil
}

// Execute runs one review in a pod of its own. As with a device runner, a
// failed review is reported in the result and only "the control plane went
// away" is an RPC error.
func (r *runnerService) Execute(job *reagentv1.JobAssignment, stream grpc.ServerStreamingServer[reagentv1.RunMessage]) error {
	a := r.a
	if job.GetRunId() == "" {
		return status.Error(codes.InvalidArgument, "run_id is required")
	}
	ctx := stream.Context()
	a.active.Add(1)
	defer a.active.Add(-1)

	token, pending := a.register(job)
	defer a.forget(token)

	var seq int64
	event := func(kind, text string) {
		seq++
		_ = stream.Send(&reagentv1.RunMessage{Seq: seq, Msg: &reagentv1.RunMessage_Event{Event: &reagentv1.RunEvent{Kind: kind, Text: text}}})
	}
	fail := func(msg string) error {
		event("error", msg)
		seq++
		return stream.Send(&reagentv1.RunMessage{Seq: seq, Msg: &reagentv1.RunMessage_Result{
			Result: &reagentv1.RunResult{RunId: job.GetRunId(), Error: msg},
		}})
	}

	pod, err := a.opts.Kube.CoreV1().Pods(a.opts.Namespace).Create(ctx, a.buildPod(job, token), createOptions)
	if err != nil {
		a.log.Error("could not create pod", "run", job.GetRunId(), "error", err)
		return fail("the cluster agent could not start a pod: " + shortError(err))
	}
	log := a.log.With("run", job.GetRunId(), "pod", pod.Name)
	log.Info("pod created")
	event("phase", "Started pod "+pod.Name)
	// Whatever happens, the pod does not outlive the run. Deleting it is also
	// how a cancelled run's harness is stopped.
	defer a.deletePod(pod.Name)

	ticker := time.NewTicker(podPollInterval)
	defer ticker.Stop()
	startDeadline := time.After(a.opts.StartTimeout)
	fetched := pending.fetched

	for {
		select {
		case <-ctx.Done():
			log.Info("run cancelled by the control plane")
			return status.FromContextError(ctx.Err()).Err()

		case <-fetched:
			fetched, startDeadline = nil, nil
			log.Info("pod collected its job")

		case <-startDeadline:
			reason := a.podProblem(ctx, pod.Name)
			log.Warn("pod did not start in time", "reason", reason)
			return fail(fmt.Sprintf("the pod did not start within %s: %s", a.opts.StartTimeout, reason))

		case msg, ok := <-pending.messages:
			if !ok {
				// The pod stopped reporting without a result.
				reason := a.podProblem(ctx, pod.Name)
				log.Warn("pod ended without a result", "reason", reason)
				return fail("the pod ended without a result: " + reason)
			}
			seq++
			msg.Seq = seq
			if err := stream.Send(msg); err != nil {
				return err
			}
			if msg.GetResult() != nil {
				log.Info("run finished in pod")
				return nil
			}

		case <-ticker.C:
			// Catches a pod that dies in a way it cannot report itself: an
			// image that cannot be pulled, an eviction, an out-of-memory kill.
			if gone, reason := a.podGone(ctx, pod.Name); gone {
				// Give a result already in flight a moment to arrive.
				select {
				case msg, ok := <-pending.messages:
					if ok {
						seq++
						msg.Seq = seq
						if err := stream.Send(msg); err != nil {
							return err
						}
						if msg.GetResult() != nil {
							return nil
						}
						continue
					}
				case <-time.After(2 * time.Second):
				}
				log.Warn("pod is gone", "reason", reason)
				return fail("the pod ended without a result: " + reason)
			}
		}
	}
}

// ---- what the pods talk to ----

type podService struct {
	reagentv1.UnimplementedAgentPodServiceServer
	a *agent
}

func (p *podService) Fetch(ctx context.Context, _ *reagentv1.FetchJobRequest) (*reagentv1.JobAssignment, error) {
	pending, err := p.a.lookup(ctx)
	if err != nil {
		return nil, err
	}
	p.a.mu.Lock()
	taken := pending.taken
	pending.taken = true
	p.a.mu.Unlock()
	if taken {
		// The job carries credentials; it is handed out exactly once.
		return nil, status.Error(codes.PermissionDenied, "this job was already collected")
	}
	pending.fetchOnce.Do(func() { close(pending.fetched) })
	return pending.job, nil
}

func (p *podService) Report(stream grpc.ClientStreamingServer[reagentv1.RunMessage, reagentv1.ReportResponse]) error {
	pending, err := p.a.lookup(stream.Context())
	if err != nil {
		return err
	}
	p.a.mu.Lock()
	already := pending.reporting
	pending.reporting = true
	p.a.mu.Unlock()
	if already {
		return status.Error(codes.PermissionDenied, "this job is already being reported")
	}
	defer close(pending.messages)
	for {
		msg, err := stream.Recv()
		if err != nil {
			// EOF is the pod finishing; anything else is the pod dying.
			// Either way the Execute loop sees the channel close.
			return stream.SendAndClose(&reagentv1.ReportResponse{})
		}
		select {
		case pending.messages <- msg:
		case <-stream.Context().Done():
			return stream.Context().Err()
		}
	}
}

// ---- serving certificate ----

// selfSignedCert makes a certificate for the name pods use to reach the
// agent. Pods are given the certificate itself to trust, so no cluster CA is
// involved and a pod can be sure it is handing its token to this agent.
func selfSignedCert(advertiseURL string) (tls.Certificate, []byte, error) {
	u, err := url.Parse(advertiseURL)
	if err != nil {
		return tls.Certificate{}, nil, err
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, nil, err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 127))
	if err != nil {
		return tls.Certificate{}, nil, err
	}
	tmpl := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: "reagent-agent"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(365 * 24 * time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	if ip := net.ParseIP(u.Hostname()); ip != nil {
		tmpl.IPAddresses = []net.IP{ip}
	} else {
		tmpl.DNSNames = []string{u.Hostname()}
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return tls.Certificate{}, nil, err
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, certPEM, nil
}

func shortError(err error) string {
	msg := err.Error()
	if len(msg) > 300 {
		msg = msg[:300] + "…"
	}
	return msg
}
