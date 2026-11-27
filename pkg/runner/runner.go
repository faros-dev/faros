// Package runner is the process that runs on a tenant's machine or pod. It
// registers once, then keeps a reverse-dialed tunnel to the control plane and
// serves RunnerService over it.
package runner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/status"

	reagentv1 "github.com/railgrid/reagent/api/gen/reagent/v1"
	"github.com/railgrid/reagent/pkg/client"
	"github.com/railgrid/reagent/pkg/tunnel"
	"github.com/railgrid/reagent/pkg/version"
)

// Options configure a runner.
type Options struct {
	// Server is the control plane URL. Required on first start.
	Server string
	// Token is the single-use registration token. Required on first start.
	Token string
	// StateDir holds the runner's credential between starts, and the
	// checkouts of runs in progress.
	StateDir string
	Log      *slog.Logger
	// State overrides where the credential is kept. Nil means a file in
	// StateDir.
	State StateStore
	// Service overrides what answers the control plane. Nil means this
	// process reviews locally; the cluster agent supplies one that starts a
	// pod per run.
	Service reagentv1.RunnerServiceServer
}

// StateStore keeps a registered runner's credential between starts.
type StateStore interface {
	// Load returns nil data when nothing has been stored yet.
	Load(ctx context.Context) ([]byte, error)
	Save(ctx context.Context, data []byte) error
	// String says where the state is, for messages to the operator.
	String() string
}

// fileState stores the credential in a file readable only by its owner.
type fileState struct{ dir string }

func (f fileState) String() string { return f.dir }

func (f fileState) Load(context.Context) ([]byte, error) {
	data, err := os.ReadFile(statePath(f.dir))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	return data, err
}

func (f fileState) Save(_ context.Context, data []byte) error {
	if err := os.MkdirAll(f.dir, 0o700); err != nil {
		return err
	}
	// Write then rename, so a crash cannot leave a half-written credential.
	tmp := statePath(f.dir) + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, statePath(f.dir))
}

// state is what a registered runner remembers.
type state struct {
	Server     string `json:"server"`
	RunnerID   string `json:"runner_id"`
	Name       string `json:"name"`
	Org        string `json:"org"`
	Credential string `json:"credential"`
}

// DefaultStateDir is where a runner keeps its credential when --state-dir is
// not given.
func DefaultStateDir() string {
	if dir := os.Getenv("XDG_STATE_HOME"); dir != "" {
		return filepath.Join(dir, "reagent", "runner")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return filepath.Join(".reagent", "runner")
	}
	return filepath.Join(home, ".local", "state", "reagent", "runner")
}

func statePath(dir string) string { return filepath.Join(dir, "runner.json") }

func loadState(ctx context.Context, store StateStore) (*state, error) {
	data, err := store.Load(ctx)
	if err != nil || data == nil {
		return nil, err
	}
	var st state
	if err := json.Unmarshal(data, &st); err != nil {
		return nil, fmt.Errorf("the runner state in %s is corrupt: %w", store, err)
	}
	return &st, nil
}

func saveState(ctx context.Context, store StateStore, st *state) error {
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	return store.Save(ctx, data)
}

func hostname() string {
	h, err := os.Hostname()
	if err != nil {
		return "unknown"
	}
	return h
}

// register spends the registration token and persists the credential.
func register(ctx context.Context, o Options) (*state, error) {
	if o.Server == "" || o.Token == "" {
		return nil, errors.New("this runner is not registered yet: pass --server and --token from \"Create runner\"")
	}
	conn, err := client.Dial(o.Server, "")
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	resp, err := reagentv1.NewRunnerRegistrationServiceClient(conn).Register(ctx, &reagentv1.RegisterRequest{
		RegistrationToken: o.Token,
		Hostname:          hostname(),
		Version:           version.Version,
	})
	if err != nil {
		// Deliberately not wrapped: the caller should see the server's
		// message, not a gRPC status to interpret.
		return nil, fmt.Errorf("register with %s: %s", o.Server, status.Convert(err).Message())
	}
	st := &state{
		Server:     strings.TrimRight(o.Server, "/"),
		RunnerID:   resp.GetRunnerId(),
		Name:       resp.GetRunnerName(),
		Org:        resp.GetOrg(),
		Credential: resp.GetCredential(),
	}
	if err := saveState(ctx, o.State, st); err != nil {
		// The token is spent and the credential would be lost: say so plainly.
		return nil, fmt.Errorf("registered as %q but could not save the credential to %s: %w; delete the runner in the UI and create it again",
			st.Name, o.State, err)
	}
	o.Log.Info("registered", "runner", st.Name, "org", st.Org, "state", o.State.String())
	return st, nil
}

// ensureRegistered fills in o's defaults and returns the stored registration,
// registering first when there is none.
func ensureRegistered(ctx context.Context, o *Options) (*state, error) {
	if o.StateDir == "" {
		o.StateDir = DefaultStateDir()
	}
	if o.State == nil {
		o.State = fileState{dir: o.StateDir}
	}
	st, err := loadState(ctx, o.State)
	if err != nil {
		return nil, err
	}
	if st == nil {
		return register(ctx, *o)
	}
	if o.Server != "" && strings.TrimRight(o.Server, "/") != st.Server {
		return nil, fmt.Errorf("%s holds a runner registered with %s, not %s; use separate state for another runner",
			o.State, st.Server, o.Server)
	}
	if o.Token != "" {
		o.Log.Info("already registered, ignoring --token", "runner", st.Name)
	}
	return st, nil
}

// Start registers if needed, then serves until ctx is cancelled.
func Start(ctx context.Context, o Options) error {
	st, err := ensureRegistered(ctx, &o)
	if err != nil {
		return err
	}

	log := o.Log.With("runner", st.Name, "org", st.Org)
	// One service for the life of the process, so run accounting survives
	// reconnects.
	svc := o.Service
	if svc == nil {
		svc = &service{workDir: filepath.Join(o.StateDir, "work"), log: log}
	}
	backoff := time.Second
	for {
		srv := grpc.NewServer()
		reagentv1.RegisterRunnerServiceServer(srv, svc)
		connected := false
		err := tunnel.Serve(ctx, st.Server, st.Credential, srv, func() {
			connected = true
			log.Info("connected", "server", st.Server)
		})
		if ctx.Err() != nil {
			log.Info("stopped")
			return nil
		}
		if errors.Is(err, tunnel.ErrUnauthorized) {
			return fmt.Errorf("the server no longer accepts this runner's credential (was it deleted?); remove the state in %s and register again", o.State)
		}
		if connected {
			backoff = time.Second
		}
		// Jitter keeps a fleet of runners from reconnecting in step.
		wait := backoff/2 + rand.N(backoff/2+1)
		log.Warn("disconnected, retrying", "error", err, "in", wait.Round(time.Millisecond))
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(wait):
		}
		if backoff *= 2; backoff > 30*time.Second {
			backoff = 30 * time.Second
		}
	}
}

// harnessBinaries maps a harness name to the executable that provides it.
var harnessBinaries = map[string]string{
	"claude-code": "claude",
	"codex":       "codex",
	"opencode":    "opencode",
}

// DetectHarnesses lists the harnesses installed on this machine.
func DetectHarnesses() []string {
	var found []string
	for name, bin := range harnessBinaries {
		if _, err := exec.LookPath(bin); err == nil {
			found = append(found, name)
		}
	}
	sort.Strings(found)
	return found
}

// service implements RunnerService. Attach and Cancel are not implemented
// yet and answer Unimplemented; a run is cancelled by the control plane
// ending its Execute call.
type service struct {
	reagentv1.UnimplementedRunnerServiceServer
	// workDir holds one subdirectory per run in progress.
	workDir string
	active  atomic.Int32
	// log, when set, gets a line as each review starts and ends.
	log *slog.Logger
	// allowLocalClone lets tests clone from a path on disk.
	allowLocalClone bool
	// pod is set when this process is one review in a container of its own.
	pod bool
}

func (s *service) Info(context.Context, *reagentv1.InfoRequest) (*reagentv1.RunnerInfo, error) {
	return &reagentv1.RunnerInfo{
		Hostname:   hostname(),
		Version:    version.Version,
		Harnesses:  DetectHarnesses(),
		Os:         runtime.GOOS,
		Arch:       runtime.GOARCH,
		ActiveRuns: s.active.Load(),
	}, nil
}
