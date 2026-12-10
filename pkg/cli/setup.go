package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	farosv1 "github.com/faros-dev/faros/api/gen/faros/v1"
	"github.com/faros-dev/faros/pkg/client"
	"github.com/faros-dev/faros/pkg/runner"
)

// ---- setup ----

// setupOptions are the flags of `faros setup`.
type setupOptions struct {
	runnerName string
	noRunner   bool
	foreground bool
	stateDir   string
	repos      []string
	allRepos   bool
	noBrowser  bool
	modelKey   string
	timeout    time.Duration
	// given reports whether a flag was set on the command line, or by the
	// environment variable that stands in for it. What was not given comes
	// from the choices an earlier run stored; see applyStoredSetup.
	given func(flag string) bool
	// reposStored is set when repos and allRepos came from the store and
	// not from this run's flags.
	reposStored bool
}

// setupEnv are the environment variables that stand in for flags.
var setupEnv = map[string]string{"state-dir": "FAROS_RUNNER_STATE_DIR", "model-key": "FAROS_MODEL_KEY"}

func (a *app) setupCmd() *cobra.Command {
	o := setupOptions{}
	cmd := &cobra.Command{
		Use:   "setup",
		Short: "Get from nothing to a first review in one command",
		Long: `Get from nothing to a first review in one command.

This is the "Get started" page as a command. It signs you in, makes this
machine a runner, installs the GitHub App on the account that owns your
repositories and turns reviews on, and it only does what is not done yet, so
it is safe to run again at any time.

The choices made with flags (--runner, --no-runner, --foreground, --state-dir,
--repo, --all-repos) are remembered in the CLI's config file for the server,
so a later run without flags repeats them: it signs in with the stored token,
checks that the runner is registered and seen by the server, starts it (in
this terminal with --foreground remembered, otherwise as the installed
service) and keeps reviews on for the same repositories. A flag given again
replaces what was stored.

The server is the hosted one unless --server, FAROS_SERVER or a context from
an earlier login says otherwise. The organization is your personal one unless
--org names another; one that does not exist yet is created.`,
		Example: `  faros setup
  faros setup --org acme --repo acme/api --repo acme/web
  faros setup --server http://localhost:8080 --foreground
  faros setup        # later: the same choices, and the runner is brought up`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			o.given = func(flag string) bool {
				return cmd.Flags().Changed(flag) || os.Getenv(setupEnv[flag]) != ""
			}
			return a.runSetup(cmd.Context(), o)
		},
	}
	f := cmd.Flags()
	f.StringVar(&o.runnerName, "runner", "", "name for this machine's runner (default: the hostname)")
	f.BoolVar(&o.noRunner, "no-runner", false, "do not make this machine a runner; reviews run on a runner you set up elsewhere")
	f.BoolVar(&o.foreground, "foreground", false, "run the runner in this terminal when everything else is set up, instead of installing it as a service")
	f.StringVar(&o.stateDir, "state-dir", os.Getenv("FAROS_RUNNER_STATE_DIR"),
		"where the runner keeps its registration (env FAROS_RUNNER_STATE_DIR; default "+runner.DefaultStateDir()+")")
	f.StringSliceVar(&o.repos, "repo", nil, "repository to review, as OWNER/NAME (repeatable)")
	f.BoolVar(&o.allRepos, "all-repos", false, "review every repository the app was given")
	f.BoolVar(&o.noBrowser, "no-browser", false, "print the pages to open instead of opening a browser")
	f.StringVar(&o.modelKey, "model-key", os.Getenv("FAROS_MODEL_KEY"), "Anthropic API key or 'claude setup-token' token to review with, stored as the organization's default model credential; without one, runners use the harness login on their machine (env FAROS_MODEL_KEY)")
	f.DurationVar(&o.timeout, "timeout", 15*time.Minute, "how long to wait for the installation to finish on GitHub")
	return cmd
}

// setupSteps prints the checklist as it goes.
type setupSteps struct{ n int }

func (p *setupSteps) step(title string) {
	p.n++
	fmt.Printf("\n%d. %s\n", p.n, title)
}

func (p *setupSteps) done(format string, args ...any) { fmt.Printf("   ✓ "+format+"\n", args...) }
func (p *setupSteps) note(format string, args ...any) { fmt.Printf("   · "+format+"\n", args...) }
func (p *setupSteps) warn(format string, args ...any) { fmt.Printf("   ! "+format+"\n", args...) }

var setupRunnerNameRE = regexp.MustCompile(`[^a-zA-Z0-9._-]+`)

// runnerNameFor turns a hostname into a runner name the server accepts:
// lower case, without the ".local" macOS adds, and with anything other than
// letters, digits, dots, dashes and underscores replaced by a dash.
func runnerNameFor(host string) string {
	name := setupRunnerNameRE.ReplaceAllString(strings.ToLower(strings.TrimSuffix(host, ".local")), "-")
	name = strings.Trim(name, "-._")
	if name == "" {
		return "runner"
	}
	if len(name) > 63 {
		name = name[:63]
	}
	return name
}

func (a *app) runSetup(ctx context.Context, o setupOptions) error {
	cfg, err := loadConfig()
	if err != nil {
		return err
	}
	server, defaulted := a.serverOrDefault(cfg)
	if defaulted && os.Getenv("FAROS_TOKEN") != "" {
		// A token is only ever sent to the server that issued it, and
		// nothing says this one was issued by the hosted instance.
		return errors.New("FAROS_TOKEN is set but no server is: pass --server or set FAROS_SERVER to the server that issued the token")
	}
	fmt.Printf("Setting up faros with %s\n", server)
	p := &setupSteps{}

	// 1. Sign in and pick the organization.
	p.step("Sign in")
	c, token, user, err := a.setupLogin(ctx, cfg, server, o.noBrowser)
	if err != nil {
		return err
	}
	conn, err := client.Dial(server, token)
	if err != nil {
		return err
	}
	defer conn.Close()
	org, err := a.setupOrg(ctx, conn, cfg, c)
	if err != nil {
		return err
	}
	p.done("Signed in to %s as %s, organization %s", server, user.GetLogin(), org)

	// What this run does not say, the last one on this machine decides.
	remembered := applyStoredSetup(&o, c.Setup)
	if c.Setup != nil {
		p.note("Using the choices stored in %s; flags replace them", configPath())
	}
	remember := func() error {
		c.Setup = remembered
		return cfg.save()
	}

	// 2. What this machine has.
	var startLater bool
	if !o.noRunner {
		p.step("Check this machine")
		if _, err := exec.LookPath("git"); err != nil {
			return errors.New("git was not found on PATH; a runner needs it to check out pull requests. Install git and run this again, or pass --no-runner")
		}
		harnesses := runner.DetectHarnesses()
		if len(harnesses) == 0 {
			return errors.New("no coding harness (claude, codex, opencode) was found on PATH; reviews run with one. Install it and log in to it, then run this again, or pass --no-runner to set everything else up now")
		}
		p.done("git and %s found", strings.Join(harnesses, ", "))

		// 3. A runner.
		p.step("Runner")
		var name string
		name, startLater, err = a.setupRunner(ctx, conn, p, server, org, o)
		if err != nil {
			return err
		}
		if name != "" {
			remembered.Runner = name
		}
	}
	if err := remember(); err != nil {
		return err
	}

	// 4. GitHub.
	p.step("GitHub")
	cp := farosv1.NewCodeProviderServiceClient(conn)
	conns, err := cp.ListConnections(ctx, &farosv1.ListConnectionsRequest{Org: org})
	if err != nil {
		return err
	}
	repos, err := cp.ListRepositories(ctx, &farosv1.ListRepositoriesRequest{Org: org})
	if err != nil {
		return err
	}
	list := repos.GetRepositories()
	if len(list) == 0 {
		app, err := pickGitHubApp(conns, "")
		if err != nil {
			if hasGitHubAccount(conns) {
				p.note("Only a GitHub account is connected, which lists no repositories of its own: add them under Repositories in the web UI, %s", orgURL(server, org, "repositories"))
			} else {
				return err
			}
		} else {
			insts, err := cp.ListInstallations(ctx, &farosv1.ListInstallationsRequest{Org: org})
			if err != nil {
				return err
			}
			for _, inst := range insts.GetInstallations() {
				if !inst.GetManual() {
					p.note("%s is installed on %s but was given no repositories; GitHub opens so you can select some", connectionName(app), inst.GetAccountName())
				}
			}
			before, err := installationSnapshot(ctx, cp, org)
			if err != nil {
				return err
			}
			if err := startGitHubInstall(ctx, cp, org, app, o.noBrowser); err != nil {
				return err
			}
			if list, err = waitForRepositories(ctx, cp, org, before, o.timeout); err != nil {
				return err
			}
			if len(list) == 0 {
				p.warn("The app is installed but was given no repositories. On GitHub, open the installation and select some, then run this again")
			}
		}
	}
	if len(list) > 0 {
		names := make([]string, 0, len(conns.GetConnections()))
		for _, c := range conns.GetConnections() {
			names = append(names, connectionName(c))
		}
		p.done("%s connected; %d %s reachable", strings.Join(names, ", "), len(list), plural(len(list), "repository", "repositories"))
	}
	for _, c := range conns.GetConnections() {
		if c.GetGithub() != nil && !c.GetWebhooksActive() {
			p.warn("GitHub cannot reach %s with webhooks, so pull requests do not start reviews on their own; ask for one with a /review comment or from the Runs page", server)
		}
	}

	// 5. Which repositories.
	if len(list) > 0 {
		p.step("Repositories")
		picked, err := a.setupRepositories(ctx, cp, p, org, list, o)
		if err != nil {
			return err
		}
		if picked != nil {
			remembered.Repos, remembered.AllRepos = picked, false
		}
		if err := remember(); err != nil {
			return err
		}
	}

	// 6. Model credential, when given.
	if o.modelKey != "" {
		p.step("Model")
		if err := setupModelCredential(ctx, conn, p, org, o.modelKey); err != nil {
			return err
		}
	}

	// 7. Where to go from here.
	fmt.Println()
	enabled := enabledRepositories(list)
	switch {
	case len(enabled) > 0:
		fmt.Printf("All set. Open or push to a pull request in %s, or comment /review on one, and the review appears there.\n", enabled[0].GetFullName())
	case len(list) > 0:
		fmt.Println("Almost there: turn reviews on with faros repo enable OWNER/NAME.")
	}
	fmt.Printf("Runs: %s\n", orgURL(server, org, "runs"))
	if startLater {
		fmt.Println("\nStarting the runner here; Ctrl-C stops it. Run `faros setup` again to bring it back up, or `faros runner install` to keep it running without a terminal.")
		return runner.Start(ctx, runner.Options{Server: server, StateDir: o.stateDir, Log: newLogger()})
	}
	return nil
}

// setupLogin finds a token that server accepts and returns it with the
// context for the server, made current: FAROS_TOKEN first, then the stored
// one, and failing both a sign-in through the browser. A token from the
// environment is used but never written to the config file.
func (a *app) setupLogin(ctx context.Context, cfg *Config, server string, noBrowser bool) (*Context, string, *farosv1.User, error) {
	whoIs := func(token string) (*farosv1.User, error) {
		conn, err := client.Dial(server, token)
		if err != nil {
			return nil, err
		}
		defer conn.Close()
		return farosv1.NewAuthServiceClient(conn).GetCurrentUser(ctx, &farosv1.GetCurrentUserRequest{})
	}
	key, c := contextFor(cfg, server)
	if env := os.Getenv("FAROS_TOKEN"); env != "" {
		user, err := whoIs(env)
		switch {
		case err == nil:
			if c == nil {
				key, c = contextName(server), &Context{Server: server}
				cfg.Contexts[key] = c
			}
			cfg.CurrentContext = key
			if err := cfg.save(); err != nil {
				return nil, "", nil, err
			}
			return c, env, user, nil
		case status.Code(err) != codes.Unauthenticated:
			return nil, "", nil, err
		}
		fmt.Println("FAROS_TOKEN is not accepted by this server; trying the stored login.")
	}
	if c != nil && c.Token != "" {
		user, err := whoIs(c.Token)
		switch {
		case err == nil:
			cfg.CurrentContext = key
			if err := cfg.save(); err != nil {
				return nil, "", nil, err
			}
			return c, c.Token, user, nil
		case status.Code(err) != codes.Unauthenticated:
			return nil, "", nil, err
		}
		fmt.Println("The stored token is no longer valid; signing in again.")
	}
	c, user, err := a.login(ctx, cfg, server, noBrowser)
	if err != nil {
		return nil, "", nil, err
	}
	return c, c.Token, user, nil
}

// setupOrg resolves the organization: --org or FAROS_ORG, else the context's,
// else the personal one. One named with --org that does not exist is created.
func (a *app) setupOrg(ctx context.Context, conn *grpc.ClientConn, cfg *Config, c *Context) (string, error) {
	orgs := farosv1.NewOrgServiceClient(conn)
	slug := firstNonEmpty(a.orgFlag, os.Getenv("FAROS_ORG"))
	if slug == "" {
		slug = c.Org
	}
	if slug == "" {
		list, err := orgs.ListOrgs(ctx, &farosv1.ListOrgsRequest{})
		if err != nil {
			return "", err
		}
		if len(list.GetOrgs()) == 0 {
			return "", errors.New("you are in no organization; pass --org SLUG to create one")
		}
		slug = list.GetOrgs()[0].GetSlug()
	}
	if _, err := orgs.GetOrg(ctx, &farosv1.GetOrgRequest{Org: slug}); err != nil {
		if status.Code(err) != codes.NotFound && status.Code(err) != codes.PermissionDenied {
			return "", err
		}
		if a.orgFlag == "" {
			return "", fmt.Errorf("organization %s: %s", slug, status.Convert(err).Message())
		}
		created, err := orgs.CreateOrg(ctx, &farosv1.CreateOrgRequest{Slug: slug})
		if err != nil {
			return "", fmt.Errorf("create organization %s: %w", slug, err)
		}
		fmt.Printf("   Created organization %s.\n", created.GetSlug())
	}
	if c.Org != slug {
		c.Org = slug
		if err := cfg.save(); err != nil {
			return "", err
		}
	}
	return slug, nil
}

// setupRunner makes sure a runner is online for org, preferring this machine.
// It returns the name of this machine's runner, empty when the machine is not
// one, and whether the runner is to be started in the foreground at the end.
func (a *app) setupRunner(ctx context.Context, conn *grpc.ClientConn, p *setupSteps, server, org string, o setupOptions) (name string, startLater bool, err error) {
	providers := farosv1.NewHarnessProviderServiceClient(conn)
	list, err := providers.ListRunners(ctx, &farosv1.ListRunnersRequest{Org: org})
	if err != nil {
		return "", false, err
	}
	online := onlineRunners(list.GetRunners())

	stateDir := o.stateDir
	st, err := runner.ReadStatus(ctx, stateDir, 0)
	if err != nil {
		return "", false, err
	}
	// The service manager's state counts only for a service faros installed
	// for this user and this state directory. faros installs one service per
	// user, so one that runs another state directory belongs to another
	// runner: it says nothing about this one and must not be replaced behind
	// the user's back.
	installed, err := runner.ReadInstalledService()
	if err != nil {
		return "", false, err
	}
	if installed == nil || !sameDir(installed.StateDir, st.StateDir) {
		st.Service = nil
		if installed != nil && !o.foreground {
			return "", false, fmt.Errorf("this machine already runs a runner service for %s; set up this one with --foreground, or move the service with `faros runner install --state-dir %s`", installed.StateDir, st.StateDir)
		}
	}
	// A runner the server lists as online is one it hears from right now;
	// a service that runs but is not heard from holds a registration the
	// server no longer accepts, or cannot reach it.
	seen := func(name string) bool {
		for _, n := range online {
			if strings.EqualFold(n, name) {
				return true
			}
		}
		return false
	}
	switch {
	case st.Registered && st.Server != server:
		return "", false, fmt.Errorf("%s holds a runner registered with %s, not %s; pass --state-dir to keep a second runner apart", st.StateDir, st.Server, server)
	case st.Registered:
		if st.Org != org {
			p.note("This machine is runner %s of organization %s, not %s; a runner serves one organization", st.Name, st.Org, org)
			if len(online) == 0 {
				p.warn("%s has no runner online; create one on another machine with `faros runner create NAME`, or pass --state-dir to make this machine a second runner", org)
			} else {
				p.done("%s online in %s", strings.Join(online, ", "), org)
			}
			return "", false, nil
		}
		svc := st.Service
		switch {
		case svc != nil && svc.Running && seen(st.Name):
			p.done("This machine is runner %s; its service is running and the server sees it", st.Name)
		case svc != nil && svc.Running:
			p.warn("This machine is runner %s and its service is running, but the server does not list it as online. See `faros runner status` and the Runners page; if the runner was deleted there, run `faros runner uninstall` and this again", st.Name)
		case o.foreground:
			p.done("This machine is runner %s; it starts here once setup is through", st.Name)
			return st.Name, true, nil
		default:
			p.note("This machine is runner %s but it is not running; installing the service", st.Name)
			if err := installRunnerHere(ctx, server, "", stateDir); err != nil {
				return "", false, err
			}
			reportRunnerOnline(ctx, providers, p, org, st.Name)
		}
		return st.Name, false, nil
	}

	if len(online) > 0 && o.runnerName == "" {
		p.done("%s online; this machine was not added. To add it: faros setup --runner NAME", strings.Join(online, ", "))
		return "", false, nil
	}
	name = o.runnerName
	if name == "" {
		host, _ := os.Hostname()
		name = runnerNameFor(host)
	}
	token, err := setupRunnerToken(ctx, providers, list.GetRunners(), org, name)
	if err != nil {
		return "", false, err
	}
	if o.foreground {
		// Register now, so a wrong token is this command's error and the
		// start at the end needs nothing.
		if _, _, err := runner.Register(ctx, &runner.Options{Server: server, Token: token, StateDir: stateDir, Log: newLogger()}); err != nil {
			return "", false, err
		}
		p.done("Runner %s registered; it starts here once setup is through", name)
		return name, true, nil
	}
	if err := installRunnerHere(ctx, server, token, stateDir); err != nil {
		return "", false, err
	}
	reportRunnerOnline(ctx, providers, p, org, name)
	return name, false, nil
}

// runnerOnlineWait is how long setup gives a service it just started to
// connect before saying the server has not seen it.
const runnerOnlineWait = 20 * time.Second

// reportRunnerOnline waits for the server to list runner name as online and
// says whether it did. The service was just started, so the first attempts
// usually miss.
func reportRunnerOnline(ctx context.Context, providers farosv1.HarnessProviderServiceClient, p *setupSteps, org, name string) {
	if waitForRunnerOnline(ctx, providers, org, name, runnerOnlineWait) {
		p.done("Runner %s is online", name)
		return
	}
	p.warn("Runner %s was started but the server has not listed it as online after %s. See `faros runner status`", name, runnerOnlineWait)
}

// waitForRunnerOnline polls the organization's runners until name is online
// or timeout passes.
func waitForRunnerOnline(ctx context.Context, providers farosv1.HarnessProviderServiceClient, org, name string, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for {
		list, err := providers.ListRunners(ctx, &farosv1.ListRunnersRequest{Org: org})
		if err == nil {
			for _, n := range onlineRunners(list.GetRunners()) {
				if strings.EqualFold(n, name) {
					return true
				}
			}
		}
		if time.Now().After(deadline) || ctx.Err() != nil {
			return false
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(2 * time.Second):
		}
	}
}

// onlineRunners are the names of the runners the server hears from now.
func onlineRunners(runners []*farosv1.Runner) []string {
	var online []string
	for _, r := range runners {
		if r.GetStatus() == farosv1.Runner_STATUS_ONLINE {
			online = append(online, r.GetName())
		}
	}
	return online
}

// applyStoredSetup fills in what this run's flags did not say from the
// choices stored by the last run, and returns the choices this run stores:
// the flags as they stand after that, with the runner's name and the picked
// repositories filled in by the steps as they go.
func applyStoredSetup(o *setupOptions, stored *Setup) *Setup {
	given := o.given
	if given == nil {
		given = func(string) bool { return false }
	}
	if stored != nil {
		if !given("runner") && !given("no-runner") {
			switch stored.Runner {
			case noRunner:
				o.noRunner = true
			case "":
			default:
				o.runnerName = stored.Runner
			}
		}
		if !given("foreground") {
			o.foreground = stored.Mode == setupForeground
		}
		if !given("state-dir") {
			o.stateDir = stored.StateDir
		}
		if !given("repo") && !given("all-repos") {
			o.repos, o.allRepos, o.reposStored = stored.Repos, stored.AllRepos, len(stored.Repos) > 0 || stored.AllRepos
		}
	}
	s := &Setup{StateDir: o.stateDir, Repos: o.repos, AllRepos: o.allRepos}
	switch {
	case o.noRunner:
		s.Runner = noRunner
	case o.foreground:
		s.Runner, s.Mode = o.runnerName, setupForeground
	default:
		s.Runner, s.Mode = o.runnerName, setupService
	}
	return s
}

// setupRunnerToken creates runner name in org and returns its registration
// token. A runner of that name that was created earlier but never started
// gets a new token instead of an error.
func setupRunnerToken(ctx context.Context, providers farosv1.HarnessProviderServiceClient, existing []*farosv1.Runner, org, name string) (string, error) {
	for _, r := range existing {
		if !strings.EqualFold(r.GetName(), name) {
			continue
		}
		if r.GetStatus() != farosv1.Runner_STATUS_PENDING {
			return "", fmt.Errorf("a runner named %s already exists in %s and has run before; pass --runner with another name", name, org)
		}
		resp, err := providers.RegenerateRunnerToken(ctx, &farosv1.RegenerateRunnerTokenRequest{Org: org, Id: r.GetId()})
		if err != nil {
			return "", err
		}
		fmt.Printf("   Runner %s existed but was never started; registering this machine as it.\n", name)
		return resp.GetRegistrationToken(), nil
	}
	resp, err := providers.CreateRunner(ctx, &farosv1.CreateRunnerRequest{Org: org, Name: name, MaxParallel: 1})
	if err != nil {
		return "", err
	}
	fmt.Printf("   Created runner %s in %s.\n", name, org)
	return resp.GetRegistrationToken(), nil
}

// setupRepositories turns reviews on: for the repositories named, for all of
// them, for the only one, or for the ones picked at the prompt. It returns
// the names of what this run picked, by prompt or because there was one, for
// the next run to repeat; nil when the choice came from flags or the store.
func (a *app) setupRepositories(ctx context.Context, cp farosv1.CodeProviderServiceClient, p *setupSteps, org string, list []*farosv1.Repository, o setupOptions) (picked []string, err error) {
	var chosen []*farosv1.Repository
	switch {
	case o.reposStored:
		// The names an earlier run stored. One that is gone from the
		// account since is skipped, not an error: the stored list is a
		// wish, not a fact.
		for _, name := range o.repos {
			one, err := chooseRepositories(list, []string{name}, false)
			if err != nil {
				p.note("%s is no longer reachable here; it stays in the stored choices until --repo replaces them", name)
				continue
			}
			chosen = append(chosen, one...)
		}
		if o.allRepos {
			chosen = list
		}
	case len(o.repos) > 0 || o.allRepos:
		if chosen, err = chooseRepositories(list, o.repos, o.allRepos); err != nil {
			return nil, err
		}
	case len(enabledRepositories(list)) > 0:
		// Already decided on an earlier run or in the UI.
	case len(list) == 1:
		chosen = list
		picked = []string{list[0].GetFullName()}
	case isTerminal(os.Stdin):
		if chosen, err = promptRepositories(list); err != nil {
			return nil, err
		}
		for _, r := range chosen {
			picked = append(picked, r.GetFullName())
		}
	default:
		p.note("Several repositories are reachable and none is reviewed yet. Turn reviews on with faros repo enable OWNER/NAME, or --all-repos here.")
		printRepositories(list)
		return nil, nil
	}
	changed, err := setRepositoriesEnabled(ctx, cp, org, chosen, true)
	if err != nil {
		return nil, err
	}
	for _, r := range changed {
		r.Enabled = true
		for i := range list {
			if list[i].GetId() == r.GetId() {
				list[i] = r
			}
		}
	}
	enabled := enabledRepositories(list)
	names := make([]string, 0, len(enabled))
	for _, r := range enabled {
		names = append(names, r.GetFullName())
	}
	if len(enabled) > 0 {
		p.done("Reviews on for %s", strings.Join(names, ", "))
	}
	return picked, nil
}

// promptRepositories asks which of several repositories to review.
func promptRepositories(list []*farosv1.Repository) ([]*farosv1.Repository, error) {
	fmt.Println("   Which repositories should be reviewed?")
	for i, r := range list {
		fmt.Printf("   %3d. %s\n", i+1, r.GetFullName())
	}
	fmt.Print("   Numbers separated by spaces, or 'all' [all]: ")
	line, err := bufio.NewReader(os.Stdin).ReadString('\n')
	if err != nil && line == "" {
		return nil, fmt.Errorf("read the answer: %w", err)
	}
	line = strings.TrimSpace(line)
	if line == "" || strings.EqualFold(line, "all") {
		return list, nil
	}
	var chosen []*farosv1.Repository
	for _, field := range strings.Fields(strings.ReplaceAll(line, ",", " ")) {
		n, err := strconv.Atoi(field)
		if err != nil || n < 1 || n > len(list) {
			return nil, fmt.Errorf("%q is not a number between 1 and %d", field, len(list))
		}
		chosen = append(chosen, list[n-1])
	}
	return chosen, nil
}

// setupModelCredential stores key as the organization's default model
// credential, unless it has one already.
func setupModelCredential(ctx context.Context, conn *grpc.ClientConn, p *setupSteps, org, key string) error {
	providers := farosv1.NewHarnessProviderServiceClient(conn)
	list, err := providers.ListModelCredentials(ctx, &farosv1.ListModelCredentialsRequest{Org: org})
	if err != nil {
		return err
	}
	for _, c := range list.GetCredentials() {
		if c.GetIsDefault() {
			p.done("%s has a default model credential (%s); the key given was not stored", org, c.GetName())
			return nil
		}
	}
	scheme := farosv1.ModelCredential_AUTH_SCHEME_API_KEY
	name := "anthropic-api-key"
	if strings.HasPrefix(key, "sk-ant-oat") {
		// What `claude setup-token` prints.
		scheme = farosv1.ModelCredential_AUTH_SCHEME_OAUTH_TOKEN
		name = "claude-subscription"
	}
	cred, err := providers.CreateModelCredential(ctx, &farosv1.CreateModelCredentialRequest{
		Org: org, Name: name, Kind: farosv1.ModelCredential_KIND_ANTHROPIC, AuthScheme: scheme, Secret: key, IsDefault: true,
	})
	if err != nil {
		return err
	}
	p.done("Reviews in %s run on model credential %s", org, cred.GetName())
	return nil
}

func enabledRepositories(list []*farosv1.Repository) []*farosv1.Repository {
	var enabled []*farosv1.Repository
	for _, r := range list {
		if r.GetEnabled() {
			enabled = append(enabled, r)
		}
	}
	return enabled
}

func hasGitHubAccount(conns *farosv1.ListConnectionsResponse) bool {
	for _, c := range conns.GetConnections() {
		if c.GetGithubUser() != nil {
			return true
		}
	}
	return false
}

func orgURL(server, org, page string) string {
	return server + "/orgs/" + org + "/" + page
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// sameDir reports whether two paths name the same directory.
func sameDir(a, b string) bool {
	absA, errA := filepath.Abs(a)
	absB, errB := filepath.Abs(b)
	return errA == nil && errB == nil && absA == absB
}

func isTerminal(f *os.File) bool {
	info, err := f.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}
