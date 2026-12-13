// Package cli implements the faros command: server, runner and client
// commands in one binary.
package cli

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"os/exec"
	"runtime"
	"sort"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"

	farosv1 "github.com/faros-dev/faros/api/gen/faros/v1"
	"github.com/faros-dev/faros/pkg/agent"
	"github.com/faros-dev/faros/pkg/client"
	"github.com/faros-dev/faros/pkg/runner"
	"github.com/faros-dev/faros/pkg/server"
	"github.com/faros-dev/faros/pkg/version"
)

// defaultServer is the hosted faros instance. `faros setup` and `faros login`
// go there when no server is given on the command line, in the environment or
// in a stored context; every other command needs one of those, so a token is
// only ever sent to the server it was issued by. Release builds may override
// it with -ldflags "-X .../pkg/cli.defaultServer=...".
var defaultServer = "https://app.faros.sh"

type app struct {
	serverFlag string
	orgFlag    string
	output     string
}

// Execute runs the CLI and returns the process exit code.
func Execute(ctx context.Context) int {
	ensureHome()
	a := &app{}
	root := &cobra.Command{
		Use:           "faros",
		Short:         "Code review bot that runs your own coding harness",
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	root.PersistentFlags().StringVar(&a.serverFlag, "server", "", "server URL (overrides the current context; env FAROS_SERVER)")
	root.PersistentFlags().StringVar(&a.orgFlag, "org", "", "organization slug (overrides the current context; env FAROS_ORG)")
	root.PersistentFlags().StringVarP(&a.output, "output", "o", "table", "output format: table or json")

	root.AddCommand(
		a.setupCmd(),
		a.serverCmd(),
		a.runnerCmd(),
		a.agentCmd(),
		a.loginCmd(),
		a.logoutCmd(),
		a.whoamiCmd(),
		a.orgCmd(),
		a.githubCmd(),
		a.repoCmd(),
		a.digestCmd(),
		a.contextCmd(),
		&cobra.Command{
			Use:   "version",
			Short: "Print the version",
			Args:  cobra.NoArgs,
			Run:   func(*cobra.Command, []string) { fmt.Println(version.Version) },
		},
	)

	if err := root.ExecuteContext(ctx); err != nil {
		fmt.Fprintln(os.Stderr, "error:", describe(err))
		return 1
	}
	return 0
}

// describe renders an error for a person, unwrapping gRPC statuses.
func describe(err error) string {
	if st, ok := status.FromError(err); ok && st.Code() != codes.Unknown {
		switch st.Code() {
		case codes.Unauthenticated:
			return st.Message() + " (run `faros login`)"
		case codes.Unavailable:
			return "cannot reach the server: " + st.Message()
		}
		return st.Message()
	}
	return err.Error()
}

func envOr(name, fallback string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return fallback
}

// newLogger logs to stderr at the level FAROS_LOG_LEVEL names (debug, info,
// warn or error; info when unset). At debug a runner logs every tool call
// the reviewer makes; at info only the calls outside the checkout and the
// refused ones.
func newLogger() *slog.Logger {
	var level slog.Level
	if err := level.UnmarshalText([]byte(envOr("FAROS_LOG_LEVEL", "info"))); err != nil {
		level = slog.LevelInfo
	}
	return slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level}))
}

// ---- server ----

func (a *app) serverCmd() *cobra.Command {
	cfg := server.Config{}
	cmd := &cobra.Command{
		Use:   "server",
		Short: "Run the control plane: API, web UI and runner tunnels",
		Long: `Run the control plane: API, web UI and runner tunnels on one port.

Every flag can also be set through the environment variable named in its
description.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return server.Run(cmd.Context(), cfg, newLogger())
		},
	}
	f := cmd.Flags()
	f.StringVar(&cfg.Listen, "listen", envOr("FAROS_LISTEN", ":8080"), "listen address (env FAROS_LISTEN)")
	f.StringVar(&cfg.DatabaseURL, "database-url", os.Getenv("FAROS_DATABASE_URL"), "Postgres connection string (env FAROS_DATABASE_URL)")
	f.StringVar(&cfg.ExternalURL, "external-url", envOr("FAROS_EXTERNAL_URL", "http://localhost:8080"), "URL browsers and runners use to reach this server (env FAROS_EXTERNAL_URL)")
	f.BoolVar(&cfg.Dev, "dev", os.Getenv("FAROS_DEV") == "true", "enable the insecure development login; never use in production (env FAROS_DEV=true)")
	f.StringVar(&cfg.GitHubClientID, "github-client-id", os.Getenv("FAROS_GITHUB_CLIENT_ID"), "GitHub App client ID for sign-in (env FAROS_GITHUB_CLIENT_ID)")
	f.StringVar(&cfg.GitHubClientSecret, "github-client-secret", os.Getenv("FAROS_GITHUB_CLIENT_SECRET"), "GitHub App client secret (env FAROS_GITHUB_CLIENT_SECRET)")
	f.StringVar(&cfg.GitHubURL, "github-url", os.Getenv("FAROS_GITHUB_URL"), "GitHub web URL, for GitHub Enterprise Server (env FAROS_GITHUB_URL)")
	f.StringVar(&cfg.GitHubAPIURL, "github-api-url", os.Getenv("FAROS_GITHUB_API_URL"), "GitHub API URL, for GitHub Enterprise Server (env FAROS_GITHUB_API_URL)")
	f.StringVar(&cfg.EncryptionKey, "encryption-key", os.Getenv("FAROS_ENCRYPTION_KEY"), "base64 32-byte key that seals stored credentials; generate with `openssl rand -base64 32` (env FAROS_ENCRYPTION_KEY)")
	f.StringVar(&cfg.WebhookURL, "webhook-url", os.Getenv("FAROS_WEBHOOK_URL"), "public URL GitHub sends webhooks to; defaults to <external-url>/webhooks/github (env FAROS_WEBHOOK_URL)")
	f.StringVar(&cfg.DownloadsDir, "downloads-dir", os.Getenv("FAROS_DOWNLOADS_DIR"), "directory of faros binaries (faros_<os>_<arch>.tar.gz and checksums.txt) served at /download/ for /install.sh; the published image sets it (env FAROS_DOWNLOADS_DIR)")
	f.StringVar(&cfg.OIDCIssuerURL, "oidc-issuer-url", os.Getenv("FAROS_OIDC_ISSUER_URL"), "OpenID Connect issuer URL for sign-in, such as Dex or Keycloak (env FAROS_OIDC_ISSUER_URL)")
	f.StringVar(&cfg.OIDCClientID, "oidc-client-id", os.Getenv("FAROS_OIDC_CLIENT_ID"), "OIDC client ID (env FAROS_OIDC_CLIENT_ID)")
	f.StringVar(&cfg.OIDCClientSecret, "oidc-client-secret", os.Getenv("FAROS_OIDC_CLIENT_SECRET"), "OIDC client secret (env FAROS_OIDC_CLIENT_SECRET)")
	f.StringVar(&cfg.OIDCName, "oidc-name", envOr("FAROS_OIDC_NAME", "SSO"), "name on the OIDC sign-in button (env FAROS_OIDC_NAME)")
	f.StringSliceVar(&cfg.AdminUsers, "admin-users", splitEnv("FAROS_ADMIN_USERS"), "users who may see the instance-wide admin pages (all users, organizations, repositories and run counts) and set up the GitHub App shared by the instance; a login, or a name qualified by the sign-in provider that knows the user by it, as github:alice, which is the form to use when several providers are enabled; repeatable or comma separated, empty for nobody (env FAROS_ADMIN_USERS, comma separated)")
	f.BoolVar(&cfg.WebhookAllowPrivate, "webhook-allow-private", os.Getenv("FAROS_WEBHOOK_ALLOW_PRIVATE") == "true", "let digests be sent to http URLs and private or local addresses, such as a chat relay on the LAN (env FAROS_WEBHOOK_ALLOW_PRIVATE=true)")
	return cmd
}

// ---- client session ----

type session struct {
	cfg    *Config
	server string
	token  string
	org    string
	conn   *grpc.ClientConn
}

// connect resolves the server, token and org from flags, environment and the
// current context, in that order.
func (a *app) connect(needToken bool) (*session, error) {
	cfg, err := loadConfig()
	if err != nil {
		return nil, err
	}
	s := &session{cfg: cfg}
	cur := cfg.current()

	s.server = a.resolveServer(cfg)
	if s.server == "" {
		return nil, errors.New("no server configured: run `faros login --server URL`")
	}
	s.token = os.Getenv("FAROS_TOKEN")
	if s.token == "" {
		// A stored token is only ever sent to the server it was issued by.
		for _, c := range cfg.Contexts {
			if c.Server == s.server {
				s.token = c.Token
			}
		}
	}
	if needToken && s.token == "" {
		return nil, fmt.Errorf("not logged in to %s: run `faros login --server %s`", s.server, s.server)
	}
	s.org = firstNonEmpty(a.orgFlag, os.Getenv("FAROS_ORG"))
	if s.org == "" && cur != nil && cur.Server == s.server {
		s.org = cur.Org
	}
	s.conn, err = client.Dial(s.server, s.token)
	if err != nil {
		return nil, err
	}
	return s, nil
}

// resolveServer is the server a command talks to: the flag, the environment,
// or the current context. Empty when none of them is set.
func (a *app) resolveServer(cfg *Config) string {
	server := firstNonEmpty(a.serverFlag, os.Getenv("FAROS_SERVER"))
	if server == "" && cfg.current() != nil {
		server = cfg.current().Server
	}
	return strings.TrimRight(server, "/")
}

// serverOrDefault is resolveServer with the hosted instance as the fallback,
// and says when the fallback was used.
func (a *app) serverOrDefault(cfg *Config) (server string, defaulted bool) {
	if server = a.resolveServer(cfg); server != "" {
		return server, false
	}
	return strings.TrimRight(defaultServer, "/"), true
}

func (s *session) requireOrg() (string, error) {
	if s.org == "" {
		return "", errors.New("no organization selected: pass --org or run `faros org use SLUG`")
	}
	return s.org, nil
}

// installRunnerHere registers this machine as a runner, spending token unless
// the state directory already holds a registration, and installs the service
// that keeps it running. It is what `runner install` does.
func installRunnerHere(ctx context.Context, server, token, stateDir string) error {
	spec, err := serviceSpec(stateDir)
	if err != nil {
		return err
	}
	// Register here and not in the service, so a wrong token or an
	// unreachable server is an error on this terminal.
	o := runner.Options{Server: server, Token: token, StateDir: spec.StateDir, Log: newLogger()}
	name, org, err := runner.Register(ctx, &o)
	if err != nil {
		return err
	}
	res, err := runner.InstallService(ctx, spec)
	if err != nil {
		return fmt.Errorf("runner %s is registered, but the service was not installed: %w", name, err)
	}
	fmt.Printf("Runner %s (organization %s) is installed as a %s service and running.\n\n", name, org, res.Manager)
	fmt.Printf("  Service:  %s\n  Binary:   %s\n  Log:      %s\n  Check:    faros runner status\n  Remove:   faros runner uninstall\n\n", res.File, spec.Executable, res.LogCommand)
	for _, note := range res.Notes {
		fmt.Println(note)
	}
	if len(runner.DetectHarnesses()) == 0 {
		fmt.Println("Warning: no coding harness (claude, codex, opencode) was found on PATH, so reviews will fail until one is installed. Install it, then run this command again.")
	}
	return nil
}

// serviceSpec describes the service to install: this binary, with the state
// directory given, or failing that the one of the service already installed,
// so that replacing a service does not quietly move it to another runner.
func serviceSpec(stateDir string) (runner.ServiceSpec, error) {
	if stateDir == "" {
		old, err := runner.ReadInstalledService()
		if err != nil {
			return runner.ServiceSpec{}, err
		}
		if old != nil {
			stateDir = old.StateDir
		}
	}
	return runner.CurrentServiceSpec(stateDir)
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

// print writes msg as JSON, or calls table to render it for a terminal.
func (a *app) print(msg proto.Message, table func(w *tabwriter.Writer)) error {
	switch a.output {
	case "json":
		data, err := protojson.MarshalOptions{Multiline: true, EmitUnpopulated: true}.Marshal(msg)
		if err != nil {
			return err
		}
		fmt.Println(string(data))
	case "table":
		w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
		table(w)
		return w.Flush()
	default:
		return fmt.Errorf("unknown output format %q: use table or json", a.output)
	}
	return nil
}

func trimEnum(s, prefix string) string { return strings.ToLower(strings.TrimPrefix(s, prefix)) }

// ---- login, logout, whoami ----

func contextName(serverURL string) string {
	u, err := url.Parse(serverURL)
	if err != nil || u.Host == "" {
		return serverURL
	}
	return u.Host
}

// contextFor finds the stored context for server and the key it is under:
// the one named after the server's host when that is it, else the first by
// name that names the server. Nil when there is none.
func contextFor(cfg *Config, server string) (string, *Context) {
	if c := cfg.Contexts[contextName(server)]; c != nil && c.Server == server {
		return contextName(server), c
	}
	keys := make([]string, 0, len(cfg.Contexts))
	for k := range cfg.Contexts {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if cfg.Contexts[k].Server == server {
			return k, cfg.Contexts[k]
		}
	}
	return "", nil
}

func openBrowser(target string) {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", target)
	case "linux":
		cmd = exec.Command("xdg-open", target)
	default:
		return
	}
	_ = cmd.Start()
}

func (a *app) loginCmd() *cobra.Command {
	var noBrowser bool
	cmd := &cobra.Command{
		Use:   "login",
		Short: "Log in through the browser and store an API token",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := loadConfig()
			if err != nil {
				return err
			}
			server, _ := a.serverOrDefault(cfg)
			c, user, err := a.login(cmd.Context(), cfg, server, noBrowser)
			if err != nil {
				return err
			}
			fmt.Printf("Logged in to %s as %s", c.Server, user.GetLogin())
			if c.Org != "" {
				fmt.Printf(" (organization %s)", c.Org)
			}
			fmt.Println(".")
			return nil
		},
	}
	cmd.Flags().BoolVar(&noBrowser, "no-browser", false, "do not try to open a browser")
	return cmd
}

// login signs in to server through the browser, stores the API token in cfg
// as the current context and returns that context with the user. The
// context's organization defaults to the personal one, which the server
// lists first.
func (a *app) login(ctx context.Context, cfg *Config, server string, noBrowser bool) (*Context, *farosv1.User, error) {
	// The login itself must not send a stale token.
	conn, err := client.Dial(server, "")
	if err != nil {
		return nil, nil, err
	}
	defer conn.Close()
	auth := farosv1.NewAuthServiceClient(conn)

	host, _ := os.Hostname()
	login, err := auth.CreateCLILogin(ctx, &farosv1.CreateCLILoginRequest{MachineName: host})
	if err != nil {
		return nil, nil, err
	}
	fmt.Printf("Open this page and confirm the code:\n\n    %s\n\n    code: %s\n\n", login.GetVerificationUrl(), login.GetUserCode())
	if !noBrowser {
		openBrowser(login.GetVerificationUrl())
	}
	fmt.Println("Waiting for approval...")

	var result *farosv1.PollCLILoginResponse
	for result == nil {
		select {
		case <-ctx.Done():
			return nil, nil, ctx.Err()
		case <-time.After(2 * time.Second):
		}
		resp, err := auth.PollCLILogin(ctx, &farosv1.PollCLILoginRequest{PollToken: login.GetPollToken()})
		if err != nil {
			return nil, nil, err
		}
		switch resp.GetStatus() {
		case farosv1.PollCLILoginResponse_STATUS_APPROVED:
			result = resp
		case farosv1.PollCLILoginResponse_STATUS_EXPIRED:
			return nil, nil, errors.New("the login request expired before it was approved; run `faros login` again")
		}
	}

	key, c := contextFor(cfg, server)
	if c == nil {
		key, c = contextName(server), &Context{}
		cfg.Contexts[key] = c
	}
	c.Server, c.Token = server, result.GetApiToken()
	cfg.CurrentContext = key

	if c.Org == "" {
		authed, err := client.Dial(server, c.Token)
		if err == nil {
			defer authed.Close()
			if orgs, err := farosv1.NewOrgServiceClient(authed).ListOrgs(ctx, &farosv1.ListOrgsRequest{}); err == nil && len(orgs.GetOrgs()) > 0 {
				c.Org = orgs.GetOrgs()[0].GetSlug()
			}
		}
	}
	if err := cfg.save(); err != nil {
		return nil, nil, fmt.Errorf("logged in, but could not save %s: %w", configPath(), err)
	}
	return c, result.GetUser(), nil
}

func (a *app) logoutCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "logout",
		Short: "Forget the stored API token for the current server",
		Args:  cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			cfg, err := loadConfig()
			if err != nil {
				return err
			}
			c := cfg.current()
			if c == nil || c.Token == "" {
				fmt.Println("Not logged in.")
				return nil
			}
			c.Token = ""
			if err := cfg.save(); err != nil {
				return err
			}
			fmt.Printf("Removed the local token for %s. It stays valid until you revoke it under Account in the web UI.\n", c.Server)
			return nil
		},
	}
}

func (a *app) whoamiCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "whoami",
		Short: "Show the logged-in user",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			s, err := a.connect(true)
			if err != nil {
				return err
			}
			defer s.conn.Close()
			user, err := farosv1.NewAuthServiceClient(s.conn).GetCurrentUser(cmd.Context(), &farosv1.GetCurrentUserRequest{})
			if err != nil {
				return err
			}
			return a.print(user, func(w *tabwriter.Writer) {
				fmt.Fprintf(w, "User:\t%s\n", user.GetLogin())
				fmt.Fprintf(w, "Server:\t%s\n", s.server)
				fmt.Fprintf(w, "Organization:\t%s\n", firstNonEmpty(s.org, "(none selected)"))
			})
		},
	}
}

// ---- context ----

func (a *app) contextCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "context", Short: "Switch between servers"}
	cmd.AddCommand(
		&cobra.Command{
			Use:   "list",
			Short: "List the servers this machine has logged in to",
			Args:  cobra.NoArgs,
			RunE: func(*cobra.Command, []string) error {
				cfg, err := loadConfig()
				if err != nil {
					return err
				}
				names := make([]string, 0, len(cfg.Contexts))
				for name := range cfg.Contexts {
					names = append(names, name)
				}
				sort.Strings(names)
				w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
				fmt.Fprintln(w, "CURRENT\tNAME\tSERVER\tORG\tLOGGED IN")
				for _, name := range names {
					c := cfg.Contexts[name]
					marker := ""
					if name == cfg.CurrentContext {
						marker = "*"
					}
					fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%t\n", marker, name, c.Server, c.Org, c.Token != "")
				}
				return w.Flush()
			},
		},
		&cobra.Command{
			Use:   "use NAME",
			Short: "Make a context current",
			Args:  cobra.ExactArgs(1),
			RunE: func(_ *cobra.Command, args []string) error {
				cfg, err := loadConfig()
				if err != nil {
					return err
				}
				if cfg.Contexts[args[0]] == nil {
					return fmt.Errorf("no context %q: see `faros context list`", args[0])
				}
				cfg.CurrentContext = args[0]
				return cfg.save()
			},
		},
	)
	return cmd
}

// ---- org ----

func (a *app) orgCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "org", Short: "Manage organizations"}

	var name string
	create := &cobra.Command{
		Use:   "create SLUG",
		Short: "Create an organization",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			s, err := a.connect(true)
			if err != nil {
				return err
			}
			defer s.conn.Close()
			org, err := farosv1.NewOrgServiceClient(s.conn).CreateOrg(cmd.Context(), &farosv1.CreateOrgRequest{Slug: args[0], Name: name})
			if err != nil {
				return err
			}
			return a.print(org, func(w *tabwriter.Writer) {
				fmt.Fprintf(w, "Created organization %s. Switch to it with `faros org use %s`.\n", org.GetSlug(), org.GetSlug())
			})
		},
	}
	create.Flags().StringVar(&name, "name", "", "display name (defaults to the slug)")

	cmd.AddCommand(
		&cobra.Command{
			Use:   "list",
			Short: "List your organizations",
			Args:  cobra.NoArgs,
			RunE: func(cmd *cobra.Command, _ []string) error {
				s, err := a.connect(true)
				if err != nil {
					return err
				}
				defer s.conn.Close()
				resp, err := farosv1.NewOrgServiceClient(s.conn).ListOrgs(cmd.Context(), &farosv1.ListOrgsRequest{})
				if err != nil {
					return err
				}
				return a.print(resp, func(w *tabwriter.Writer) {
					fmt.Fprintln(w, "CURRENT\tSLUG\tNAME\tROLE")
					for _, o := range resp.GetOrgs() {
						marker := ""
						if o.GetSlug() == s.org {
							marker = "*"
						}
						fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", marker, o.GetSlug(), o.GetName(), trimEnum(o.GetRole().String(), "ROLE_"))
					}
				})
			},
		},
		&cobra.Command{
			Use:   "use SLUG",
			Short: "Set the organization later commands act on",
			Args:  cobra.ExactArgs(1),
			RunE: func(cmd *cobra.Command, args []string) error {
				s, err := a.connect(true)
				if err != nil {
					return err
				}
				defer s.conn.Close()
				if _, err := farosv1.NewOrgServiceClient(s.conn).GetOrg(cmd.Context(), &farosv1.GetOrgRequest{Org: args[0]}); err != nil {
					return err
				}
				c := s.cfg.current()
				if c == nil || c.Server != s.server {
					return errors.New("`org use` changes the current context; log in first, or pass --org on each command")
				}
				c.Org = args[0]
				return s.cfg.save()
			},
		},
		create,
	)
	return cmd
}

// ---- agent ----

func (a *app) agentCmd() *cobra.Command {
	o := agent.Options{}
	var kubeconfig, nodeSelector string
	cmd := &cobra.Command{
		Use:   "agent",
		Short: "Run a cluster agent: a runner that reviews each pull request in its own pod",
		Long: `Run a cluster agent: a runner that reviews each pull request in its own pod.

The agent runs inside a Kubernetes cluster and is created and registered like
any runner: "Create runner" gives the --token for its first start, and the
credential it gets back is kept in a Secret. For every review it starts a pod
from --runner-image, hands it the job, relays the result and deletes the pod.

Every flag can also be set through the environment variable named in its
description. Install it with the chart in deploy/agent-chart.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := kubeConfig(kubeconfig)
			if err != nil {
				return err
			}
			if o.Kube, err = kubernetes.NewForConfig(cfg); err != nil {
				return err
			}
			o.Server = firstNonEmpty(a.serverFlag, os.Getenv("FAROS_SERVER"))
			o.Log = newLogger()
			if nodeSelector != "" {
				o.Pod.NodeSelector = map[string]string{}
				for _, kv := range strings.Split(nodeSelector, ",") {
					k, v, ok := strings.Cut(strings.TrimSpace(kv), "=")
					if !ok || k == "" {
						return fmt.Errorf("--pod-node-selector entry %q is not key=value", kv)
					}
					o.Pod.NodeSelector[k] = v
				}
			}
			return agent.Start(cmd.Context(), o)
		},
	}
	f := cmd.Flags()
	f.StringVar(&o.Token, "token", os.Getenv("FAROS_RUNNER_TOKEN"), "single-use registration token (env FAROS_RUNNER_TOKEN)")
	f.StringVar(&o.Name, "name", envOr("FAROS_AGENT_NAME", "faros-agent"), "name that marks this agent's pods (env FAROS_AGENT_NAME)")
	f.StringVar(&o.Namespace, "namespace", os.Getenv("FAROS_AGENT_NAMESPACE"), "namespace for run pods and the credential Secret (env FAROS_AGENT_NAMESPACE)")
	f.StringVar(&o.StateSecret, "state-secret", envOr("FAROS_AGENT_STATE_SECRET", "faros-agent-credential"), "Secret that keeps the agent's credential (env FAROS_AGENT_STATE_SECRET)")
	f.StringVar(&o.Listen, "listen", envOr("FAROS_AGENT_LISTEN", ":8443"), "address run pods connect to (env FAROS_AGENT_LISTEN)")
	f.StringVar(&o.AdvertiseURL, "advertise-url", os.Getenv("FAROS_AGENT_ADVERTISE_URL"), "https URL run pods use to reach the agent, normally its Service (env FAROS_AGENT_ADVERTISE_URL)")
	f.StringVar(&o.Pod.Image, "runner-image", os.Getenv("FAROS_RUNNER_IMAGE"), "image for run pods; must contain faros and the harness (env FAROS_RUNNER_IMAGE)")
	f.StringSliceVar(&o.Pod.ImagePullSecrets, "pod-image-pull-secret", splitEnv("FAROS_POD_IMAGE_PULL_SECRETS"), "pull secret for the runner image, repeatable (env FAROS_POD_IMAGE_PULL_SECRETS, comma separated)")
	f.StringVar(&o.Pod.EnvFromSecret, "pod-env-from-secret", os.Getenv("FAROS_POD_ENV_FROM_SECRET"), "Secret whose keys become environment variables of each run, such as ANTHROPIC_API_KEY (env FAROS_POD_ENV_FROM_SECRET)")
	f.StringVar(&o.Pod.CPURequest, "pod-cpu-request", envOr("FAROS_POD_CPU_REQUEST", "500m"), "CPU request of a run pod (env FAROS_POD_CPU_REQUEST)")
	f.StringVar(&o.Pod.MemoryRequest, "pod-memory-request", envOr("FAROS_POD_MEMORY_REQUEST", "1Gi"), "memory request of a run pod (env FAROS_POD_MEMORY_REQUEST)")
	f.StringVar(&o.Pod.CPULimit, "pod-cpu-limit", envOr("FAROS_POD_CPU_LIMIT", "2"), "CPU limit of a run pod (env FAROS_POD_CPU_LIMIT)")
	f.StringVar(&o.Pod.MemoryLimit, "pod-memory-limit", envOr("FAROS_POD_MEMORY_LIMIT", "4Gi"), "memory limit of a run pod (env FAROS_POD_MEMORY_LIMIT)")
	f.StringVar(&o.Pod.RuntimeClass, "pod-runtime-class", os.Getenv("FAROS_POD_RUNTIME_CLASS"), "RuntimeClass for run pods, such as gvisor (env FAROS_POD_RUNTIME_CLASS)")
	f.StringVar(&nodeSelector, "pod-node-selector", os.Getenv("FAROS_POD_NODE_SELECTOR"), "node selector for run pods, as key=value,key=value (env FAROS_POD_NODE_SELECTOR)")
	f.DurationVar(&o.StartTimeout, "pod-start-timeout", 5*time.Minute, "how long a run pod may take to be scheduled, pull its image and start")
	f.StringVar(&kubeconfig, "kubeconfig", os.Getenv("KUBECONFIG"), "kubeconfig to use outside a cluster; inside one the pod's service account is used (env KUBECONFIG)")
	return cmd
}

func splitEnv(name string) []string {
	var out []string
	for _, v := range strings.Split(os.Getenv(name), ",") {
		if v = strings.TrimSpace(v); v != "" {
			out = append(out, v)
		}
	}
	return out
}

// kubeConfig uses the given kubeconfig file, or the pod's service account
// when there is none.
func kubeConfig(path string) (*rest.Config, error) {
	if path != "" {
		return clientcmd.BuildConfigFromFlags("", path)
	}
	cfg, err := rest.InClusterConfig()
	if err != nil {
		return nil, fmt.Errorf("not running in a cluster and no --kubeconfig given: %w", err)
	}
	return cfg, nil
}

// ---- runner ----

func printRunnerStatus(st *runner.Status) {
	if st.Registered {
		reach := "reachable"
		if st.ServerProblem != "" {
			reach = "not reachable"
		}
		fmt.Printf("Runner:   %s (organization %s)\n", st.Name, st.Org)
		fmt.Printf("Server:   %s (%s)\n", st.Server, reach)
	} else {
		fmt.Println("Runner:   not registered")
	}
	fmt.Printf("State:    %s\n", st.StateDir)
	if svc := st.Service; svc != nil {
		state := "not installed"
		switch {
		case svc.Running:
			state = fmt.Sprintf("running (pid %d)", svc.PID)
		case svc.Loaded:
			state = "not running"
			if svc.State != "" {
				state += ", " + svc.State
			}
			if svc.LastExit != "" {
				state += ", last ended with " + svc.LastExit
			}
		case svc.Installed && svc.ManagerProblem != "":
			state = "installed; " + svc.Manager + " could not be asked whether it runs"
		case svc.Installed:
			state = "installed but not loaded"
		}
		fmt.Printf("Service:  %s, %s\n", svc.Manager, state)
		if svc.Installed {
			fmt.Printf("          %s\n", svc.File)
			fmt.Printf("Log:      %s\n", svc.LogCommand)
			fmt.Printf("Restart:  %s\n", svc.RestartCommand)
		}
		if len(svc.Log) > 0 {
			fmt.Printf("\nLast %d lines of the log:\n", len(svc.Log))
			for _, line := range svc.Log {
				fmt.Println("  " + line)
			}
		} else if svc.Installed && svc.LogProblem != "" {
			fmt.Printf("\nNo log to show: %s\n", svc.LogProblem)
		}
	}
	if advice := st.Advice(); len(advice) > 0 {
		fmt.Println()
		for _, a := range advice {
			fmt.Println("=> " + a)
		}
	}
}

func (a *app) runnerCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "runner", Short: "Manage runners, or run one on this machine"}

	var token, stateDir string
	start := &cobra.Command{
		Use:   "start",
		Short: "Run a runner on this machine",
		Long: `Run a runner on this machine.

The first start needs --server and the --token shown by "Create runner". The
runner exchanges the token for a credential and stores it in the state
directory; later starts need no flags.

The log says when a review starts and ends, and what the reviewer did outside
the checkout or was refused. With FAROS_LOG_LEVEL=debug it lists every tool
call the reviewer makes.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runner.Start(cmd.Context(), runner.Options{
				Server:   firstNonEmpty(a.serverFlag, os.Getenv("FAROS_SERVER")),
				Token:    token,
				StateDir: stateDir,
				Log:      newLogger(),
			})
		},
	}
	start.Flags().StringVar(&token, "token", os.Getenv("FAROS_RUNNER_TOKEN"), "single-use registration token (env FAROS_RUNNER_TOKEN)")
	start.Flags().StringVar(&stateDir, "state-dir", os.Getenv("FAROS_RUNNER_STATE_DIR"),
		"where the runner keeps its credential (env FAROS_RUNNER_STATE_DIR; default "+runner.DefaultStateDir()+")")

	var installToken, installStateDir string
	install := &cobra.Command{
		Use:   "install",
		Short: "Register a runner on this machine and keep it running as a service",
		Long: `Register a runner on this machine and keep it running as a service.

Takes the same --server and --token as "runner start", registers the runner,
then installs a service of the current user that runs it: a launchd agent on
macOS, a systemd user unit on Linux. No root is needed. The service runs this
binary from where it is now, with the PATH of this shell, so the coding
harness it finds is the one you have here.

Run it again to replace the service, for example after moving the binary or
installing a newer one. A service that is already installed keeps its state
directory unless --state-dir says otherwise.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return installRunnerHere(cmd.Context(), firstNonEmpty(a.serverFlag, os.Getenv("FAROS_SERVER")), installToken, installStateDir)
		},
	}
	install.Flags().StringVar(&installToken, "token", os.Getenv("FAROS_RUNNER_TOKEN"), "single-use registration token; not needed when this machine is already registered (env FAROS_RUNNER_TOKEN)")
	install.Flags().StringVar(&installStateDir, "state-dir", os.Getenv("FAROS_RUNNER_STATE_DIR"),
		"where the runner keeps its credential (env FAROS_RUNNER_STATE_DIR; default "+runner.DefaultStateDir()+")")

	restart := &cobra.Command{
		Use:   "restart",
		Short: "Restart the runner service on this binary, keeping its settings",
		Long: `Restart the runner service on this binary, keeping its settings.

This is the second half of an upgrade: after a newer faros is installed, it
points the service installed by "runner install" at the binary it is run
from and restarts it, with the same state directory. A review in
progress on this machine is cut off and has to be started again.

Where no service is installed it changes nothing and says how to restart a
runner that was started by hand.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx := cmd.Context()
			svc, err := runner.ReadInstalledService()
			if err != nil {
				return err
			}
			if svc == nil {
				exe, _ := os.Executable()
				fmt.Printf(`No runner service is installed for this user, so there is nothing to restart here.

A runner started by hand keeps running the binary it was started from: stop it
(Ctrl-C, or however its supervisor stops it) and start it again with

  %s runner start

plus the flags it had. To have it run as a service instead:

  %s runner install
`, exe, exe)
				return nil
			}
			spec, err := serviceSpec("")
			if err != nil {
				return err
			}
			res, err := runner.InstallService(ctx, spec)
			if err != nil {
				return err
			}
			fmt.Printf("The runner service (%s) now runs faros %s and was restarted.\n\n", res.Manager, version.Version)
			if svc.Executable != spec.Executable {
				fmt.Printf("  Binary:   %s (was %s)\n", spec.Executable, svc.Executable)
			} else {
				fmt.Printf("  Binary:   %s\n", spec.Executable)
			}
			fmt.Printf("  State:    %s\n  Check:    faros runner status\n", spec.StateDir)
			return nil
		},
	}

	uninstall := &cobra.Command{
		Use:   "uninstall",
		Short: "Stop and remove the service installed by `runner install`",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			removed, err := runner.UninstallService(cmd.Context())
			if err != nil {
				return err
			}
			if !removed {
				fmt.Println("No runner service is installed for this user.")
				return nil
			}
			fmt.Println("Stopped and removed the runner service. The runner is still registered: `faros runner start` runs it again, and deleting it in the UI revokes it.")
			return nil
		},
	}

	var statusStateDir string
	var statusLines int
	statusCmd := &cobra.Command{
		Use:   "status",
		Short: "Show whether the runner on this machine is registered and running, and the end of its log",
		Long: `Show whether the runner on this machine is registered and running.

Prints the registration, whether the server can be reached, the state of the
service installed by "runner install", the end of the runner's log and, when
something looks wrong, what to do about it. It changes nothing.

Whether the server sees the runner as online is on the Runners page.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			st, err := runner.ReadStatus(cmd.Context(), statusStateDir, statusLines)
			if err != nil {
				return err
			}
			printRunnerStatus(st)
			return nil
		},
	}
	statusCmd.Flags().StringVar(&statusStateDir, "state-dir", os.Getenv("FAROS_RUNNER_STATE_DIR"),
		"where the runner keeps its credential (env FAROS_RUNNER_STATE_DIR; default "+runner.DefaultStateDir()+")")
	statusCmd.Flags().IntVar(&statusLines, "lines", 15, "how many lines of the log to show")

	var labels []string
	var maxParallel int32
	var createInstall, createStart bool
	var createStateDir string
	create := &cobra.Command{
		Use:   "create NAME",
		Short: "Create a runner and print its registration token, or install it on this machine",
		Long: `Create a runner and print its registration token.

With --install the runner is this machine: the token is spent right here to
register it and a service of the current user is installed that keeps it
running, as "runner install" does. With --start it is registered the same
way and then run in this terminal. Neither shows the token.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if createInstall && createStart {
				return errors.New("pass --install or --start, not both")
			}
			s, err := a.connect(true)
			if err != nil {
				return err
			}
			defer s.conn.Close()
			org, err := s.requireOrg()
			if err != nil {
				return err
			}
			resp, err := farosv1.NewHarnessProviderServiceClient(s.conn).CreateRunner(cmd.Context(), &farosv1.CreateRunnerRequest{
				Org: org, Name: args[0], Labels: labels, MaxParallel: maxParallel,
			})
			if err != nil {
				return err
			}
			switch {
			case createInstall:
				fmt.Printf("Created runner %s in %s.\n", resp.GetRunner().GetName(), org)
				return installRunnerHere(cmd.Context(), s.server, resp.GetRegistrationToken(), createStateDir)
			case createStart:
				fmt.Printf("Created runner %s in %s. Starting it here; Ctrl-C stops it.\n", resp.GetRunner().GetName(), org)
				return runner.Start(cmd.Context(), runner.Options{Server: s.server, Token: resp.GetRegistrationToken(), StateDir: createStateDir, Log: newLogger()})
			}
			return a.print(resp, func(w *tabwriter.Writer) {
				fmt.Fprintf(w, "Created runner %s in %s. Start it on the machine that will run reviews:\n\n    %s\n\n",
					resp.GetRunner().GetName(), org, resp.GetStartCommand())
				fmt.Fprintln(w, "The token is shown once, works once and expires in one hour.")
			})
		},
	}
	create.Flags().StringSliceVar(&labels, "label", nil, "label for matching rules to this runner (repeatable)")
	create.Flags().Int32Var(&maxParallel, "max-parallel", 1, "how many reviews the runner takes at once")
	create.Flags().BoolVar(&createInstall, "install", false, "register the runner on this machine and install it as a service")
	create.Flags().BoolVar(&createStart, "start", false, "register the runner on this machine and run it in this terminal")
	create.Flags().StringVar(&createStateDir, "state-dir", os.Getenv("FAROS_RUNNER_STATE_DIR"),
		"with --install or --start: where the runner keeps its credential (env FAROS_RUNNER_STATE_DIR; default "+runner.DefaultStateDir()+")")

	var newName string
	var newLabels []string
	var newMaxParallel int32
	update := &cobra.Command{
		Use:   "update NAME_OR_ID",
		Short: "Change a runner's name, labels or parallelism",
		Long: "Change a runner's name, labels or parallelism. Only the flags given are changed.\n" +
			"The change applies to the next review that is dispatched; reviews in progress are not touched.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			flags := cmd.Flags()
			if !flags.Changed("name") && !flags.Changed("label") && !flags.Changed("max-parallel") {
				return errors.New("nothing to change: pass --name, --label or --max-parallel")
			}
			s, err := a.connect(true)
			if err != nil {
				return err
			}
			defer s.conn.Close()
			org, err := s.requireOrg()
			if err != nil {
				return err
			}
			providers := farosv1.NewHarnessProviderServiceClient(s.conn)
			list, err := providers.ListRunners(cmd.Context(), &farosv1.ListRunnersRequest{Org: org})
			if err != nil {
				return err
			}
			for _, r := range list.GetRunners() {
				if r.GetName() != args[0] && r.GetId() != args[0] {
					continue
				}
				// The API replaces every field, so start from what is there.
				req := &farosv1.UpdateRunnerRequest{Org: org, Id: r.GetId(), Name: r.GetName(), Labels: r.GetLabels(), MaxParallel: r.GetMaxParallel(), DeepDive: r.GetDeepDive(), ModelCredentialId: r.GetModelCredentialId()}
				if flags.Changed("name") {
					req.Name = newName
				}
				if flags.Changed("label") {
					req.Labels = newLabels
				}
				if flags.Changed("max-parallel") {
					req.MaxParallel = newMaxParallel
				}
				updated, err := providers.UpdateRunner(cmd.Context(), req)
				if err != nil {
					return err
				}
				return a.print(updated, func(w *tabwriter.Writer) {
					fmt.Fprintf(w, "Updated runner %s: max parallel %d, labels %s.\n", updated.GetName(), updated.GetMaxParallel(),
						orDash(strings.Join(updated.GetLabels(), ",")))
				})
			}
			return fmt.Errorf("no runner %q in %s", args[0], org)
		},
	}
	update.Flags().StringVar(&newName, "name", "", "new name")
	update.Flags().StringSliceVar(&newLabels, "label", nil, "replace the labels (repeatable; --label \"\" removes all)")
	update.Flags().Int32Var(&newMaxParallel, "max-parallel", 1, "how many reviews the runner takes at once")

	// Run by the cluster agent inside the pods it starts; not for people.
	pod := &cobra.Command{
		Use:    "pod",
		Short:  "Review one job handed over by a cluster agent, then exit",
		Hidden: true,
		Args:   cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return agent.RunPod(cmd.Context(), newLogger())
		},
	}

	cmd.AddCommand(
		start,
		install,
		uninstall, restart,
		statusCmd,
		pod,
		create,
		update,
		&cobra.Command{
			Use:   "list",
			Short: "List runners",
			Args:  cobra.NoArgs,
			RunE: func(cmd *cobra.Command, _ []string) error {
				s, err := a.connect(true)
				if err != nil {
					return err
				}
				defer s.conn.Close()
				org, err := s.requireOrg()
				if err != nil {
					return err
				}
				resp, err := farosv1.NewHarnessProviderServiceClient(s.conn).ListRunners(cmd.Context(), &farosv1.ListRunnersRequest{Org: org})
				if err != nil {
					return err
				}
				return a.print(resp, func(w *tabwriter.Writer) {
					fmt.Fprintln(w, "NAME\tSTATUS\tHOSTNAME\tHARNESSES\tPARALLEL\tLABELS\tID")
					for _, r := range resp.GetRunners() {
						fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%d\t%s\t%s\n", r.GetName(), trimEnum(r.GetStatus().String(), "STATUS_"),
							r.GetHostname(), strings.Join(r.GetHarnesses(), ","), r.GetMaxParallel(), strings.Join(r.GetLabels(), ","), r.GetId())
					}
				})
			},
		},
		&cobra.Command{
			Use:   "delete NAME_OR_ID",
			Short: "Revoke and delete a runner",
			Args:  cobra.ExactArgs(1),
			RunE: func(cmd *cobra.Command, args []string) error {
				s, err := a.connect(true)
				if err != nil {
					return err
				}
				defer s.conn.Close()
				org, err := s.requireOrg()
				if err != nil {
					return err
				}
				providers := farosv1.NewHarnessProviderServiceClient(s.conn)
				list, err := providers.ListRunners(cmd.Context(), &farosv1.ListRunnersRequest{Org: org})
				if err != nil {
					return err
				}
				for _, r := range list.GetRunners() {
					if r.GetName() != args[0] && r.GetId() != args[0] {
						continue
					}
					if _, err := providers.DeleteRunner(cmd.Context(), &farosv1.DeleteRunnerRequest{Org: org, Id: r.GetId()}); err != nil {
						return err
					}
					fmt.Printf("Deleted runner %s.\n", r.GetName())
					return nil
				}
				return fmt.Errorf("no runner %q in %s", args[0], org)
			},
		},
	)
	return cmd
}

func orDash(v string) string {
	if v == "" {
		return "-"
	}
	return v
}

// ---- digests ----

func (a *app) digestCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "digest", Short: "Manage digests: scheduled messages about what needs you on GitHub"}
	// digests runs fn with the client and the organization's digests.
	digests := func(cmd *cobra.Command, fn func(ctx context.Context, org string, c farosv1.DigestServiceClient, list []*farosv1.Digest) error) error {
		s, err := a.connect(true)
		if err != nil {
			return err
		}
		defer s.conn.Close()
		org, err := s.requireOrg()
		if err != nil {
			return err
		}
		c := farosv1.NewDigestServiceClient(s.conn)
		resp, err := c.ListDigests(cmd.Context(), &farosv1.ListDigestsRequest{Org: org})
		if err != nil {
			return err
		}
		return fn(cmd.Context(), org, c, resp.GetDigests())
	}
	// find is the digest with a name or ID.
	find := func(list []*farosv1.Digest, nameOrID, org string) (*farosv1.Digest, error) {
		for _, d := range list {
			if d.GetSpec().GetName() == nameOrID || d.GetId() == nameOrID {
				return d, nil
			}
		}
		return nil, fmt.Errorf("no digest %q in %s", nameOrID, org)
	}
	cmd.AddCommand(
		&cobra.Command{
			Use:   "list",
			Short: "List digests",
			Args:  cobra.NoArgs,
			RunE: func(cmd *cobra.Command, _ []string) error {
				return digests(cmd, func(_ context.Context, _ string, _ farosv1.DigestServiceClient, list []*farosv1.Digest) error {
					return a.print(&farosv1.ListDigestsResponse{Digests: list}, func(w *tabwriter.Writer) {
						fmt.Fprintln(w, "NAME\tLOGIN\tREPOSITORIES\tENABLED\tNEXT\tLAST LOOK\tOUTCOME\tLAST SENT\tID")
						for _, d := range list {
							spec := d.GetSpec()
							next, looked, last := "-", "never", "never"
							if d.GetNextDueAt() != nil {
								next = d.GetNextDueAt().AsTime().Local().Format(time.RFC3339)
							}
							if d.GetLookedAt() != nil {
								looked = d.GetLookedAt().AsTime().Local().Format(time.RFC3339)
							}
							if d.GetLastSentAt() != nil {
								last = d.GetLastSentAt().AsTime().Local().Format(time.RFC3339)
							}
							fmt.Fprintf(w, "%s\t%s\t%d\t%t\t%s\t%s\t%s\t%s\t%s\n", spec.GetName(), spec.GetLogin(), len(spec.GetRepositories()),
								spec.GetEnabled(), next, looked, orDash(d.GetLastOutcome()), last, d.GetId())
						}
					})
				})
			},
		},
		&cobra.Command{
			Use:   "run NAME_OR_ID",
			Short: "Look now and send the digest when there is something to say",
			Args:  cobra.ExactArgs(1),
			RunE: func(cmd *cobra.Command, args []string) error {
				return digests(cmd, func(ctx context.Context, org string, c farosv1.DigestServiceClient, list []*farosv1.Digest) error {
					d, err := find(list, args[0], org)
					if err != nil {
						return err
					}
					resp, err := c.RunDigest(ctx, &farosv1.RunDigestRequest{Org: org, Id: d.GetId()})
					if err != nil {
						return err
					}
					return a.print(resp, func(w *tabwriter.Writer) {
						fmt.Fprintf(w, "Digest %s: %s.\n", d.GetSpec().GetName(), resp.GetMessage())
						fmt.Fprintln(w, "`faros digest list` shows what came of it.")
					})
				})
			},
		},
		&cobra.Command{
			Use:   "delete NAME_OR_ID",
			Short: "Delete a digest with its runs and what it remembers",
			Args:  cobra.ExactArgs(1),
			RunE: func(cmd *cobra.Command, args []string) error {
				return digests(cmd, func(ctx context.Context, org string, c farosv1.DigestServiceClient, list []*farosv1.Digest) error {
					d, err := find(list, args[0], org)
					if err != nil {
						return err
					}
					if _, err := c.DeleteDigest(ctx, &farosv1.DeleteDigestRequest{Org: org, Id: d.GetId()}); err != nil {
						return err
					}
					fmt.Printf("Deleted digest %s.\n", d.GetSpec().GetName())
					return nil
				})
			},
		},
	)
	return cmd
}
