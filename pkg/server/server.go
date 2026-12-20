// Package server is the faros control plane: gRPC API, REST gateway, web UI,
// sign-in endpoints and the runner tunnel endpoint, all on one port.
package server

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
	// Digests have time zones; a container may have no zoneinfo of its own.
	_ "time/tzdata"

	"github.com/grpc-ecosystem/grpc-gateway/v2/runtime"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/test/bufconn"
	"google.golang.org/protobuf/encoding/protojson"

	farosv1 "github.com/faros-dev/faros/api/gen/faros/v1"
	"github.com/faros-dev/faros/api/openapi"
	"github.com/faros-dev/faros/pkg/secrets"
	"github.com/faros-dev/faros/pkg/store"
	"github.com/faros-dev/faros/pkg/tunnel"
	"github.com/faros-dev/faros/ui"
)

// Config is everything the server needs to start.
type Config struct {
	// Listen is the address for the single HTTP and gRPC port.
	Listen string
	// DatabaseURL is a Postgres connection string.
	DatabaseURL string
	// ExternalURL is how browsers and runners reach this server.
	ExternalURL string
	// Dev enables the insecure development login.
	Dev bool

	// GitHub sign-in. Empty client ID disables it.
	GitHubClientID     string
	GitHubClientSecret string
	// GitHubURL and GitHubAPIURL default to github.com; set both for GitHub Enterprise Server.
	GitHubURL    string
	GitHubAPIURL string

	// OpenID Connect sign-in. Empty issuer disables it.
	OIDCIssuerURL    string
	OIDCClientID     string
	OIDCClientSecret string
	// OIDCName is shown on the sign-in button.
	OIDCName string

	// EncryptionKey is a base64-encoded 32-byte key that seals stored
	// credentials, such as GitHub App private keys. Required to connect a code
	// provider, except with Dev, which falls back to a fixed public key.
	EncryptionKey string
	// WebhookURL is where GitHub is told to send webhooks. Defaults to
	// <ExternalURL>/webhooks/github; set it when webhooks arrive through a
	// relay or a different public address.
	WebhookURL string
	// DownloadsDir holds the faros binaries the server hands out for
	// installing runners: faros_<os>_<arch>.tar.gz and checksums.txt. Empty
	// means the server has none and /install.sh says so.
	DownloadsDir string
	// WebhookAllowPrivate lets digests be sent to http URLs and to private or
	// local addresses, for a self-hoster whose chat relay is on the LAN.
	WebhookAllowPrivate bool
	// AdminUsers are the people who may see the whole instance on the admin
	// pages: every user, organization and repository, and how much is run.
	// Empty means nobody, and the pages do not exist. Each is a login, the
	// name a user has on this instance, or a name qualified by the sign-in
	// provider that knows the user by it, "github:alice"; see admin.go.
	AdminUsers []string
}

func (c *Config) validate() error {
	if c.DatabaseURL == "" {
		return errors.New("a database URL is required (--database-url or FAROS_DATABASE_URL)")
	}
	u, err := url.Parse(c.ExternalURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fmt.Errorf("external URL %q must be an http(s) URL", c.ExternalURL)
	}
	c.ExternalURL = strings.TrimRight(c.ExternalURL, "/")
	if c.GitHubURL == "" {
		c.GitHubURL = "https://github.com"
	}
	if c.GitHubAPIURL == "" {
		c.GitHubAPIURL = "https://api.github.com"
	}
	c.GitHubURL = strings.TrimRight(c.GitHubURL, "/")
	c.GitHubAPIURL = strings.TrimRight(c.GitHubAPIURL, "/")
	if (c.GitHubClientID == "") != (c.GitHubClientSecret == "") {
		return errors.New("GitHub client ID and client secret must be set together")
	}
	if c.OIDCIssuerURL != "" && (c.OIDCClientID == "" || c.OIDCClientSecret == "") {
		return errors.New("OIDC sign-in needs a client ID and a client secret")
	}
	c.AdminUsers = normalizeAdminUsers(c.AdminUsers)
	if c.OIDCName == "" {
		c.OIDCName = "SSO"
	}
	if c.WebhookURL == "" {
		c.WebhookURL = c.ExternalURL + githubWebhookPath
	}
	if w, err := url.Parse(c.WebhookURL); err != nil || (w.Scheme != "http" && w.Scheme != "https") || w.Host == "" {
		return fmt.Errorf("webhook URL %q must be an http(s) URL", c.WebhookURL)
	}
	return nil
}

// Server holds the control plane's shared state.
type Server struct {
	cfg     Config
	store   *store.Store
	tunnels *tunnelRegistry
	log     *slog.Logger
	// oidc is nil when OpenID Connect sign-in is not configured.
	oidc *oidcClient
	// box seals stored credentials. Nil when no encryption key is set, which
	// disables connecting code providers.
	box *secrets.Box
	// webhooksActive is whether a code provider can reach WebhookURL.
	webhooksActive bool
	// runs can stop the runs this server is streaming.
	runs *runTracker
	// dispatchWake nudges the dispatcher when a run is queued or a slot frees.
	dispatchWake chan struct{}
	// ownedWake nudges the watcher of the reviewer's own pull requests when
	// one of them has something new to look at.
	ownedWake chan struct{}
	// webhookState is the client digests are delivered with.
	webhookState
	// base is the context the server runs under; work that outlives a
	// request hangs off it, so shutting down ends it. Nil in tests.
	base context.Context
}

// baseContext is the context for work detached from a request.
func (s *Server) baseContext() context.Context {
	if s.base == nil {
		return context.Background()
	}
	return s.base
}

// Run starts the server and blocks until ctx is cancelled or it fails.
func Run(ctx context.Context, cfg Config, log *slog.Logger) error {
	if err := cfg.validate(); err != nil {
		return err
	}
	// The server's own work (dispatcher, startup, shutdown) is not on behalf
	// of one organization. API requests get a narrower scope of their own in
	// the gRPC interceptor.
	ctx = store.AsSystem(ctx)
	st, err := store.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer st.Close()
	if err := st.Migrate(ctx); err != nil {
		return fmt.Errorf("migrate database: %w", err)
	}

	s := &Server{
		cfg: cfg, store: st, tunnels: newTunnelRegistry(), log: log, base: ctx,
		runs: newRunTracker(), dispatchWake: make(chan struct{}, 1), ownedWake: make(chan struct{}, 1),
	}

	switch {
	case cfg.EncryptionKey != "":
		if s.box, err = secrets.New(cfg.EncryptionKey); err != nil {
			return err
		}
	case cfg.Dev:
		s.box = secrets.NewInsecureDev()
		log.Warn("no encryption key set: stored credentials are sealed with a fixed development key and are not protected")
	default:
		log.Warn("no encryption key set: connecting a code provider is disabled until --encryption-key is given")
	}
	s.webhooksActive = publiclyReachable(cfg.WebhookURL)
	if !s.webhooksActive {
		log.Warn("the webhook URL is not reachable from the internet: GitHub Apps created now will have webhooks switched off",
			"webhook_url", cfg.WebhookURL)
	}

	if cfg.Dev {
		log.Warn("development login is enabled: anyone who can reach this server can sign in as any user")
	}
	if len(cfg.AdminUsers) > 0 {
		log.Info("admin pages are open to the admin users", "logins", strings.Join(cfg.AdminUsers, ","))
		if cfg.Dev {
			log.Warn("development login is enabled together with admin users: anyone who can reach this server can sign in as one of them and see every organization")
		}
	}
	if cfg.OIDCIssuerURL != "" {
		s.oidc = &oidcClient{
			issuer:       cfg.OIDCIssuerURL,
			clientID:     cfg.OIDCClientID,
			clientSecret: cfg.OIDCClientSecret,
			redirectURL:  cfg.ExternalURL + oidcCallback,
		}
	}
	if !cfg.Dev && cfg.GitHubClientID == "" && s.oidc == nil {
		log.Warn("no sign-in method is configured: set up GitHub or OIDC sign-in")
	}

	// gRPC server, reachable three ways: as plain gRPC on the public port,
	// through a WebSocket on the same port (what the CLI and runners use), and
	// over an in-memory listener for the REST gateway. All run the same
	// interceptors.
	grpcSrv := grpc.NewServer(
		grpc.ChainUnaryInterceptor(s.unaryInterceptor),
		grpc.ChainStreamInterceptor(s.streamInterceptor),
	)
	farosv1.RegisterAuthServiceServer(grpcSrv, &authService{s: s})
	farosv1.RegisterOrgServiceServer(grpcSrv, &orgService{s: s})
	farosv1.RegisterHarnessProviderServiceServer(grpcSrv, &providerService{s: s})
	farosv1.RegisterCodeProviderServiceServer(grpcSrv, &codeProviderService{s: s})
	farosv1.RegisterRunServiceServer(grpcSrv, &runService{s: s})
	farosv1.RegisterConfigServiceServer(grpcSrv, &configService{s: s})
	farosv1.RegisterDigestServiceServer(grpcSrv, &digestService{s: s})
	farosv1.RegisterTrackerServiceServer(grpcSrv, &trackerService{s: s})
	farosv1.RegisterAdminServiceServer(grpcSrv, &adminService{s: s})
	farosv1.RegisterRunnerRegistrationServiceServer(grpcSrv, &registrationService{s: s})

	inproc := bufconn.Listen(1 << 20)
	go grpcSrv.Serve(inproc) //nolint:errcheck
	// The CLI and runners reach the API through a WebSocket, which passes
	// proxies that refuse plain gRPC.
	apiConns := tunnel.NewAPIListener()
	go grpcSrv.Serve(apiConns) //nolint:errcheck
	defer grpcSrv.Stop()

	gwConn, err := grpc.NewClient("passthrough:///inproc",
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return inproc.DialContext(ctx) }),
		grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		return err
	}
	defer gwConn.Close()

	gw := runtime.NewServeMux(
		runtime.WithMarshalerOption(runtime.MIMEWildcard, &runtime.JSONPb{
			MarshalOptions:   protojson.MarshalOptions{EmitUnpopulated: true},
			UnmarshalOptions: protojson.UnmarshalOptions{DiscardUnknown: true},
		}),
		runtime.WithOutgoingHeaderMatcher(func(key string) (string, bool) {
			if strings.EqualFold(key, "set-cookie") {
				return "Set-Cookie", true
			}
			return runtime.DefaultHeaderMatcher(key)
		}),
	)
	for _, register := range []func(context.Context, *runtime.ServeMux, *grpc.ClientConn) error{
		farosv1.RegisterAuthServiceHandler,
		farosv1.RegisterOrgServiceHandler,
		farosv1.RegisterHarnessProviderServiceHandler,
		farosv1.RegisterCodeProviderServiceHandler,
		farosv1.RegisterRunServiceHandler,
		farosv1.RegisterConfigServiceHandler,
		farosv1.RegisterDigestServiceHandler,
		farosv1.RegisterTrackerServiceHandler,
		farosv1.RegisterAdminServiceHandler,
	} {
		if err := register(ctx, gw, gwConn); err != nil {
			return err
		}
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprintln(w, "ok") })
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		if err := st.Ping(r.Context()); err != nil {
			http.Error(w, "database unavailable", http.StatusServiceUnavailable)
			return
		}
		fmt.Fprintln(w, "ok")
	})
	mux.HandleFunc("GET /api/v1/swagger.json", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write(openapi.Spec) //nolint:errcheck
	})
	mux.HandleFunc("GET /swagger", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, swaggerUIPage)
	})
	mux.Handle("/api/", s.csrf(gw))
	mux.HandleFunc("GET /auth/github/login", s.handleGitHubLogin)
	mux.HandleFunc("GET /auth/github/callback", s.handleGitHubCallback)
	mux.HandleFunc("GET /auth/oidc/login", s.handleOIDCLogin)
	mux.HandleFunc("GET "+oidcCallback, s.handleOIDCCallback)
	mux.HandleFunc("GET /auth/dev/login", s.handleDevLogin)
	mux.HandleFunc("GET "+githubManifestCallback, s.handleGitHubManifestCallback)
	mux.HandleFunc("GET "+githubInstallCallback, s.handleGitHubInstalled)
	mux.HandleFunc("POST "+githubWebhookPath, s.handleGitHubWebhook)
	mux.HandleFunc("GET "+tunnel.Path, s.handleTunnel)
	mux.Handle("GET "+tunnel.APIPath, apiConns)
	mux.HandleFunc("GET "+installScriptPath, s.handleInstallScript)
	mux.HandleFunc("GET "+downloadPath, s.handleDownload)
	mux.Handle("/", uiHandler(ui.DistFS()))

	root := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.ProtoMajor == 2 && strings.HasPrefix(r.Header.Get("Content-Type"), "application/grpc") {
			grpcSrv.ServeHTTP(w, r)
			return
		}
		// Plain HTTP handlers are sign-in, provider callbacks, webhooks and
		// the runner tunnel: each identifies its caller by a secret of its
		// own and none belongs to an organization up front. The REST API
		// under /api/ goes on to gRPC, where the scope is set per request.
		mux.ServeHTTP(w, r.WithContext(store.AsSystem(r.Context())))
	})

	// HTTP/1.1 and cleartext HTTP/2 on one port, so gRPC works behind a
	// TLS-terminating ingress and directly in development.
	protocols := new(http.Protocols)
	protocols.SetHTTP1(true)
	protocols.SetUnencryptedHTTP2(true)
	httpSrv := &http.Server{
		Addr:              cfg.Listen,
		Handler:           root,
		Protocols:         protocols,
		ReadHeaderTimeout: 10 * time.Second,
	}

	go s.runDispatcher(ctx)
	go s.runRepositoryPoller(ctx)
	go s.runOwnedWatcher(ctx)
	go s.runDigestScheduler(ctx)
	go s.runItemSync(ctx)

	errCh := make(chan error, 1)
	go func() { errCh <- httpSrv.ListenAndServe() }()
	log.Info("faros server started", "listen", cfg.Listen, "external_url", cfg.ExternalURL)

	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
	}
	log.Info("shutting down")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	s.tunnels.closeAll()
	return httpSrv.Shutdown(shutdownCtx)
}

// uiHandler serves the embedded single-page app: real files as they are, and
// index.html for every other path so client-side routes survive a reload.
func uiHandler(dist fs.FS) http.Handler {
	files := http.FileServerFS(dist)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := strings.TrimPrefix(r.URL.Path, "/")
		if path != "" {
			if info, err := fs.Stat(dist, path); err == nil && !info.IsDir() {
				if strings.HasPrefix(path, "assets/") {
					w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
				}
				files.ServeHTTP(w, r)
				return
			}
		}
		index, err := fs.ReadFile(dist, "index.html")
		if err != nil {
			http.Error(w, "the web UI was not built into this binary; run `make ui` and rebuild", http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		w.Write(index) //nolint:errcheck
	})
}

const swaggerUIPage = `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<title>faros API</title>
<link rel="stylesheet" href="https://unpkg.com/swagger-ui-dist@5.17.14/swagger-ui.css">
</head>
<body>
<div id="swagger"></div>
<script src="https://unpkg.com/swagger-ui-dist@5.17.14/swagger-ui-bundle.js"></script>
<script>SwaggerUIBundle({url: "/api/v1/swagger.json", dom_id: "#swagger"});</script>
</body>
</html>
`
