package cli

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	farosv1 "github.com/faros-dev/faros/api/gen/faros/v1"
	"github.com/faros-dev/faros/pkg/client"
	"github.com/faros-dev/faros/pkg/tunnel"
)

// fakeState is a control plane with just enough behind the API for setup:
// tokens, organizations, runners, one GitHub App and its repositories. Every
// call that changes something is recorded in calls.
type fakeState struct {
	mu            sync.Mutex
	tokens        map[string]string // token -> login
	orgs          []string
	runners       []*farosv1.Runner
	runnerTokens  map[string]*farosv1.Runner
	connections   []*farosv1.Connection
	repos         []*farosv1.Repository
	installations []*farosv1.Installation
	// onInstall runs when StartInstallation is called: what GitHub would do.
	onInstall func(s *fakeState)
	calls     []string
}

func (s *fakeState) record(call string) {
	s.calls = append(s.calls, call)
}

func (s *fakeState) user(ctx context.Context) (string, error) {
	md, _ := metadata.FromIncomingContext(ctx)
	for _, v := range md.Get("authorization") {
		if login, ok := s.tokens[strings.TrimPrefix(v, "Bearer ")]; ok {
			return login, nil
		}
	}
	return "", status.Error(codes.Unauthenticated, "no valid token")
}

type fakeAuth struct {
	farosv1.UnimplementedAuthServiceServer
	s *fakeState
}

func (f *fakeAuth) GetCurrentUser(ctx context.Context, _ *farosv1.GetCurrentUserRequest) (*farosv1.User, error) {
	f.s.mu.Lock()
	defer f.s.mu.Unlock()
	login, err := f.s.user(ctx)
	if err != nil {
		return nil, err
	}
	return &farosv1.User{Login: login}, nil
}

func (f *fakeAuth) CreateCLILogin(context.Context, *farosv1.CreateCLILoginRequest) (*farosv1.CreateCLILoginResponse, error) {
	f.s.mu.Lock()
	defer f.s.mu.Unlock()
	f.s.record("CreateCLILogin")
	return &farosv1.CreateCLILoginResponse{UserCode: "AAAA-BBBB", VerificationUrl: "http://fake/cli/login", PollToken: "poll"}, nil
}

// PollCLILogin approves at once, as if the user had confirmed the code.
func (f *fakeAuth) PollCLILogin(context.Context, *farosv1.PollCLILoginRequest) (*farosv1.PollCLILoginResponse, error) {
	f.s.mu.Lock()
	defer f.s.mu.Unlock()
	f.s.tokens["fresh"] = "alice"
	return &farosv1.PollCLILoginResponse{Status: farosv1.PollCLILoginResponse_STATUS_APPROVED, ApiToken: "fresh", User: &farosv1.User{Login: "alice"}}, nil
}

type fakeOrgs struct {
	farosv1.UnimplementedOrgServiceServer
	s *fakeState
}

func (f *fakeOrgs) ListOrgs(ctx context.Context, _ *farosv1.ListOrgsRequest) (*farosv1.ListOrgsResponse, error) {
	f.s.mu.Lock()
	defer f.s.mu.Unlock()
	if _, err := f.s.user(ctx); err != nil {
		return nil, err
	}
	resp := &farosv1.ListOrgsResponse{}
	for _, o := range f.s.orgs {
		resp.Orgs = append(resp.Orgs, &farosv1.Org{Slug: o, Role: farosv1.Role_ROLE_OWNER})
	}
	return resp, nil
}

func (f *fakeOrgs) GetOrg(ctx context.Context, req *farosv1.GetOrgRequest) (*farosv1.Org, error) {
	f.s.mu.Lock()
	defer f.s.mu.Unlock()
	if _, err := f.s.user(ctx); err != nil {
		return nil, err
	}
	for _, o := range f.s.orgs {
		if o == req.GetOrg() {
			return &farosv1.Org{Slug: o}, nil
		}
	}
	return nil, status.Error(codes.NotFound, "no such organization")
}

func (f *fakeOrgs) CreateOrg(ctx context.Context, req *farosv1.CreateOrgRequest) (*farosv1.Org, error) {
	f.s.mu.Lock()
	defer f.s.mu.Unlock()
	if _, err := f.s.user(ctx); err != nil {
		return nil, err
	}
	f.s.record("CreateOrg " + req.GetSlug())
	f.s.orgs = append(f.s.orgs, req.GetSlug())
	return &farosv1.Org{Slug: req.GetSlug()}, nil
}

type fakeRunners struct {
	farosv1.UnimplementedHarnessProviderServiceServer
	farosv1.UnimplementedRunnerRegistrationServiceServer
	s *fakeState
}

func (f *fakeRunners) ListRunners(ctx context.Context, _ *farosv1.ListRunnersRequest) (*farosv1.ListRunnersResponse, error) {
	f.s.mu.Lock()
	defer f.s.mu.Unlock()
	if _, err := f.s.user(ctx); err != nil {
		return nil, err
	}
	return &farosv1.ListRunnersResponse{Runners: f.s.runners}, nil
}

func (f *fakeRunners) CreateRunner(ctx context.Context, req *farosv1.CreateRunnerRequest) (*farosv1.CreateRunnerResponse, error) {
	f.s.mu.Lock()
	defer f.s.mu.Unlock()
	if _, err := f.s.user(ctx); err != nil {
		return nil, err
	}
	f.s.record("CreateRunner " + req.GetName())
	r := &farosv1.Runner{Id: "r-" + req.GetName(), Name: req.GetName(), Status: farosv1.Runner_STATUS_PENDING}
	f.s.runners = append(f.s.runners, r)
	token := "rgr_" + req.GetName()
	f.s.runnerTokens[token] = r
	return &farosv1.CreateRunnerResponse{Runner: r, RegistrationToken: token}, nil
}

func (f *fakeRunners) RegenerateRunnerToken(ctx context.Context, req *farosv1.RegenerateRunnerTokenRequest) (*farosv1.CreateRunnerResponse, error) {
	f.s.mu.Lock()
	defer f.s.mu.Unlock()
	if _, err := f.s.user(ctx); err != nil {
		return nil, err
	}
	for _, r := range f.s.runners {
		if r.GetId() == req.GetId() {
			f.s.record("RegenerateRunnerToken " + r.GetName())
			token := "rgr_again_" + r.GetName()
			f.s.runnerTokens[token] = r
			return &farosv1.CreateRunnerResponse{Runner: r, RegistrationToken: token}, nil
		}
	}
	return nil, status.Error(codes.NotFound, "no such runner")
}

func (f *fakeRunners) Register(_ context.Context, req *farosv1.RegisterRequest) (*farosv1.RegisterResponse, error) {
	f.s.mu.Lock()
	defer f.s.mu.Unlock()
	r, ok := f.s.runnerTokens[req.GetRegistrationToken()]
	if !ok {
		return nil, status.Error(codes.PermissionDenied, "unknown registration token")
	}
	delete(f.s.runnerTokens, req.GetRegistrationToken())
	f.s.record("Register " + r.GetName())
	r.Status = farosv1.Runner_STATUS_OFFLINE
	return &farosv1.RegisterResponse{RunnerId: r.GetId(), Credential: "cred", RunnerName: r.GetName(), Org: f.s.orgs[0]}, nil
}

type fakeCode struct {
	farosv1.UnimplementedCodeProviderServiceServer
	s *fakeState
}

func (f *fakeCode) ListConnections(ctx context.Context, _ *farosv1.ListConnectionsRequest) (*farosv1.ListConnectionsResponse, error) {
	f.s.mu.Lock()
	defer f.s.mu.Unlock()
	if _, err := f.s.user(ctx); err != nil {
		return nil, err
	}
	return &farosv1.ListConnectionsResponse{Connections: f.s.connections}, nil
}

func (f *fakeCode) ListRepositories(ctx context.Context, _ *farosv1.ListRepositoriesRequest) (*farosv1.ListRepositoriesResponse, error) {
	f.s.mu.Lock()
	defer f.s.mu.Unlock()
	if _, err := f.s.user(ctx); err != nil {
		return nil, err
	}
	return &farosv1.ListRepositoriesResponse{Repositories: f.s.repos}, nil
}

func (f *fakeCode) ListInstallations(ctx context.Context, _ *farosv1.ListInstallationsRequest) (*farosv1.ListInstallationsResponse, error) {
	f.s.mu.Lock()
	defer f.s.mu.Unlock()
	if _, err := f.s.user(ctx); err != nil {
		return nil, err
	}
	return &farosv1.ListInstallationsResponse{Installations: f.s.installations}, nil
}

func (f *fakeCode) StartInstallation(ctx context.Context, req *farosv1.StartInstallationRequest) (*farosv1.StartInstallationResponse, error) {
	f.s.mu.Lock()
	defer f.s.mu.Unlock()
	if _, err := f.s.user(ctx); err != nil {
		return nil, err
	}
	f.s.record("StartInstallation " + req.GetConnectionId())
	if f.s.onInstall != nil {
		f.s.onInstall(f.s)
	}
	return &farosv1.StartInstallationResponse{Url: "https://github.com/apps/fake/installations/new?state=x"}, nil
}

func (f *fakeCode) UpdateRepository(ctx context.Context, req *farosv1.UpdateRepositoryRequest) (*farosv1.Repository, error) {
	f.s.mu.Lock()
	defer f.s.mu.Unlock()
	if _, err := f.s.user(ctx); err != nil {
		return nil, err
	}
	for _, r := range f.s.repos {
		if r.GetId() == req.GetId() {
			f.s.record("UpdateRepository " + r.GetFullName())
			if req.Enabled != nil {
				r.Enabled = req.GetEnabled()
			}
			return r, nil
		}
	}
	return nil, status.Error(codes.NotFound, "no such repository")
}

// startFakeServer serves the fakes over the same WebSocket API the real
// server has, so the CLI dials it as it would any server.
func startFakeServer(t *testing.T) (*fakeState, string) {
	t.Helper()
	s := &fakeState{
		tokens:       map[string]string{"good": "alice"},
		orgs:         []string{"alice"},
		runnerTokens: map[string]*farosv1.Runner{},
	}
	gs := grpc.NewServer()
	farosv1.RegisterAuthServiceServer(gs, &fakeAuth{s: s})
	farosv1.RegisterOrgServiceServer(gs, &fakeOrgs{s: s})
	runners := &fakeRunners{s: s}
	farosv1.RegisterHarnessProviderServiceServer(gs, runners)
	farosv1.RegisterRunnerRegistrationServiceServer(gs, runners)
	farosv1.RegisterCodeProviderServiceServer(gs, &fakeCode{s: s})
	api := tunnel.NewAPIListener()
	go gs.Serve(api) //nolint:errcheck
	mux := http.NewServeMux()
	mux.Handle("GET "+tunnel.APIPath, api)
	hs := httptest.NewServer(mux)
	t.Cleanup(func() {
		gs.Stop()
		hs.Close()
	})
	return s, hs.URL
}

// isolate keeps the test away from the user's config, runner state and
// installed service, and from the browser.
func isolate(t *testing.T) (configPath string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("XDG_STATE_HOME", "")
	t.Setenv("FAROS_CONFIG", filepath.Join(home, "config.yaml"))
	t.Setenv("FAROS_RUNNER_STATE_DIR", filepath.Join(home, "runner-state"))
	t.Setenv("FAROS_TOKEN", "")
	t.Setenv("FAROS_SERVER", "")
	t.Setenv("FAROS_ORG", "")
	return filepath.Join(home, "config.yaml")
}

func TestSetupLoginUsesTheTokenItChecked(t *testing.T) {
	isolate(t)
	fake, server := startFakeServer(t)
	fake.tokens["from-env"] = "alice"
	t.Setenv("FAROS_TOKEN", "from-env")

	// The context for this server is stored under a name of the user's own,
	// with a token the server no longer knows.
	cfg := &Config{Contexts: map[string]*Context{"work": {Server: server, Token: "stale", Org: "alice"}}}
	if err := cfg.save(); err != nil {
		t.Fatal(err)
	}
	a := &app{}
	c, token, user, err := a.setupLogin(context.Background(), cfg, server, true)
	if err != nil {
		t.Fatal(err)
	}
	if token != "from-env" || user.GetLogin() != "alice" {
		t.Errorf("token %q, user %q; want the environment's token", token, user.GetLogin())
	}
	if c.Token != "stale" {
		t.Errorf("the environment's token was written to the context: %q", c.Token)
	}
	if cfg.CurrentContext != "work" || cfg.current() == nil {
		t.Errorf("current context = %q, want the one that names the server", cfg.CurrentContext)
	}
	for _, call := range fake.calls {
		if strings.HasPrefix(call, "CreateCLILogin") {
			t.Error("a browser login was started although the token works")
		}
	}
}

func TestSetupLoginSignsInAgainWhenTheStoredTokenIsStale(t *testing.T) {
	isolate(t)
	fake, server := startFakeServer(t)
	cfg := &Config{Contexts: map[string]*Context{"work": {Server: server, Token: "stale"}}}
	a := &app{}
	c, token, user, err := a.setupLogin(context.Background(), cfg, server, true)
	if err != nil {
		t.Fatal(err)
	}
	if token != "fresh" || c.Token != "fresh" || user.GetLogin() != "alice" {
		t.Errorf("token %q, stored %q, user %q; want a fresh login", token, c.Token, user.GetLogin())
	}
	if cfg.CurrentContext != "work" || len(cfg.Contexts) != 1 {
		t.Errorf("contexts after login: current %q, %d contexts; want the existing one reused", cfg.CurrentContext, len(cfg.Contexts))
	}
	if c.Org != "alice" {
		t.Errorf("org after login = %q, want the personal one", c.Org)
	}
	if len(fake.calls) != 1 || fake.calls[0] != "CreateCLILogin" {
		t.Errorf("calls = %v", fake.calls)
	}
}

func TestSetupOrgCreatesTheOneNamed(t *testing.T) {
	isolate(t)
	fake, server := startFakeServer(t)
	cfg := &Config{Contexts: map[string]*Context{contextName(server): {Server: server, Token: "good", Org: "alice"}}}
	c := cfg.Contexts[contextName(server)]
	cfg.CurrentContext = contextName(server)
	conn, err := client.Dial(server, "good")
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()

	// Without --org the context's organization stays.
	a := &app{}
	if org, err := a.setupOrg(context.Background(), conn, cfg, c); err != nil || org != "alice" {
		t.Fatalf("org = %q, %v; want alice", org, err)
	}
	// --org names one that does not exist: it is created and remembered.
	a.orgFlag = "acme"
	org, err := a.setupOrg(context.Background(), conn, cfg, c)
	if err != nil || org != "acme" {
		t.Fatalf("org = %q, %v; want acme", org, err)
	}
	if c.Org != "acme" {
		t.Errorf("context org = %q", c.Org)
	}
	if len(fake.calls) != 1 || fake.calls[0] != "CreateOrg acme" {
		t.Errorf("calls = %v", fake.calls)
	}
	// A second run finds it and creates nothing.
	if _, err := a.setupOrg(context.Background(), conn, cfg, c); err != nil || len(fake.calls) != 1 {
		t.Errorf("second run: %v, calls %v", err, fake.calls)
	}
}

func TestSetupRunnerOnThisMachine(t *testing.T) {
	isolate(t)
	fake, server := startFakeServer(t)
	conn, err := client.Dial(server, "good")
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	a := &app{}
	p := &setupSteps{}
	o := setupOptions{runnerName: "box", foreground: true, stateDir: os.Getenv("FAROS_RUNNER_STATE_DIR")}

	// Nothing registered: the runner is created and this machine registers
	// as it, to be started once setup is through.
	name, startLater, err := a.setupRunner(context.Background(), conn, p, server, "alice", o)
	if err != nil || !startLater || name != "box" {
		t.Fatalf("first run: runner %q, start later %v, %v", name, startLater, err)
	}
	if got := strings.Join(fake.calls, ","); got != "CreateRunner box,Register box" {
		t.Errorf("calls = %s", got)
	}
	if _, err := os.Stat(filepath.Join(os.Getenv("FAROS_RUNNER_STATE_DIR"), "runner.json")); err != nil {
		t.Errorf("no registration was stored: %v", err)
	}

	// Registered already: nothing is created or registered again.
	fake.calls = nil
	name, startLater, err = a.setupRunner(context.Background(), conn, p, server, "alice", o)
	if err != nil || !startLater || name != "box" || len(fake.calls) != 0 {
		t.Errorf("second run: start later %v, %v, calls %v", startLater, err, fake.calls)
	}

	// A registration with another server is refused, not replaced.
	if _, _, err := a.setupRunner(context.Background(), conn, p, "https://elsewhere.example", "alice", o); err == nil || !strings.Contains(err.Error(), "registered with") {
		t.Errorf("another server: err = %v", err)
	}
}

func TestSetupRunnerReusesAPendingRunner(t *testing.T) {
	isolate(t)
	fake, server := startFakeServer(t)
	// Created in the UI, token lost, never started.
	fake.runners = []*farosv1.Runner{{Id: "r-box", Name: "box", Status: farosv1.Runner_STATUS_PENDING}}
	conn, err := client.Dial(server, "good")
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	a := &app{}
	if _, _, err := a.setupRunner(context.Background(), conn, &setupSteps{}, server, "alice", setupOptions{runnerName: "box", foreground: true, stateDir: os.Getenv("FAROS_RUNNER_STATE_DIR")}); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(fake.calls, ","); got != "RegenerateRunnerToken box,Register box" {
		t.Errorf("calls = %s", got)
	}
}

func TestSetupRunnerLeavesAnOnlineRunnerAlone(t *testing.T) {
	isolate(t)
	fake, server := startFakeServer(t)
	fake.runners = []*farosv1.Runner{{Id: "r-ci", Name: "ci", Status: farosv1.Runner_STATUS_ONLINE}}
	conn, err := client.Dial(server, "good")
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	a := &app{}
	name, startLater, err := a.setupRunner(context.Background(), conn, &setupSteps{}, server, "alice", setupOptions{foreground: true, stateDir: os.Getenv("FAROS_RUNNER_STATE_DIR")})
	if err != nil || startLater || name != "" || len(fake.calls) != 0 {
		t.Errorf("runner %q, start later %v, %v, calls %v; want nothing done", name, startLater, err, fake.calls)
	}
}

// sharedApp is an instance-wide GitHub App as the server lists it, which when
// installed hands the organization one repository.
func sharedApp(s *fakeState) {
	s.connections = []*farosv1.Connection{{
		Id: "c1", Name: "faros-core", Scope: farosv1.ConnectionScope_CONNECTION_SCOPE_INSTANCE, WebhooksActive: true,
		Provider: &farosv1.Connection_Github{Github: &farosv1.GitHubApp{Slug: "faros-core"}},
	}}
	s.onInstall = func(s *fakeState) {
		s.installations = []*farosv1.Installation{{Id: "i1", AccountName: "acme", RepositoryCount: 1}}
		s.repos = []*farosv1.Repository{{Id: "repo1", InstallationId: "i1", FullName: "acme/api"}}
	}
}

func TestRunSetupDoesOnlyWhatIsMissing(t *testing.T) {
	isolate(t)
	fake, server := startFakeServer(t)
	sharedApp(fake)
	cfg := &Config{Contexts: map[string]*Context{contextName(server): {Server: server, Token: "good", Org: "alice"}}, CurrentContext: contextName(server)}
	if err := cfg.save(); err != nil {
		t.Fatal(err)
	}
	old := installPollInterval
	installPollInterval = 10 * time.Millisecond
	t.Cleanup(func() { installPollInterval = old })

	a := &app{}
	o := setupOptions{noRunner: true, noBrowser: true, allRepos: true, timeout: time.Second}
	if err := a.runSetup(context.Background(), o); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(fake.calls, ","); got != "StartInstallation c1,UpdateRepository acme/api" {
		t.Errorf("first run: calls = %s", got)
	}
	if !fake.repos[0].GetEnabled() {
		t.Error("reviews were not turned on")
	}

	// Everything is there: the second run changes nothing.
	fake.calls = nil
	if err := a.runSetup(context.Background(), o); err != nil {
		t.Fatal(err)
	}
	if len(fake.calls) != 0 {
		t.Errorf("second run: calls = %v", fake.calls)
	}

	// The choices were stored with the context, so a run with no flags at
	// all repeats them: no runner on this machine, every repository.
	saved, err := loadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if st := saved.current().Setup; st == nil || st.Runner != noRunner || !st.AllRepos {
		t.Fatalf("stored setup = %+v", st)
	}
	fake.calls = nil
	fake.repos = append(fake.repos, &farosv1.Repository{Id: "repo2", InstallationId: "i1", FullName: "acme/web"})
	if err := a.runSetup(context.Background(), setupOptions{noBrowser: true, timeout: time.Second}); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(fake.calls, ","); got != "UpdateRepository acme/web" {
		t.Errorf("run without flags: calls = %s; want the new repository turned on and no runner made", got)
	}
}

func TestRunSetupRefusesAnEnvironmentTokenWithoutAServer(t *testing.T) {
	isolate(t)
	t.Setenv("FAROS_TOKEN", "from-env")
	err := (&app{}).runSetup(context.Background(), setupOptions{noRunner: true})
	if err == nil || !strings.Contains(err.Error(), "FAROS_TOKEN is set but no server is") {
		t.Errorf("err = %v", err)
	}
}

func TestWaitForRepositoriesSeesAnyChange(t *testing.T) {
	isolate(t)
	fake, server := startFakeServer(t)
	fake.installations = []*farosv1.Installation{{Id: "i1", RepositoryCount: 1}}
	fake.repos = []*farosv1.Repository{{Id: "repo1", InstallationId: "i1", FullName: "acme/api"}}
	conn, err := client.Dial(server, "good")
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	cp := farosv1.NewCodeProviderServiceClient(conn)
	old := installPollInterval
	installPollInterval = 10 * time.Millisecond
	t.Cleanup(func() { installPollInterval = old })

	before, err := installationSnapshot(context.Background(), cp, "alice")
	if err != nil {
		t.Fatal(err)
	}
	// The user swaps one repository for another: as many as before.
	fake.mu.Lock()
	fake.repos = []*farosv1.Repository{{Id: "repo2", InstallationId: "i1", FullName: "acme/web"}}
	fake.mu.Unlock()
	repos, err := waitForRepositories(context.Background(), cp, "alice", before, time.Second)
	if err != nil || len(repos) != 1 || repos[0].GetFullName() != "acme/web" {
		t.Errorf("repos = %v, %v; want acme/web", repos, err)
	}

	// Nothing changes: the wait gives up and says so.
	before, _ = installationSnapshot(context.Background(), cp, "alice")
	if _, err := waitForRepositories(context.Background(), cp, "alice", before, 50*time.Millisecond); err == nil || !strings.Contains(err.Error(), "nothing arrived") {
		t.Errorf("err = %v", err)
	}
}
