package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	farosv1 "github.com/faros-dev/faros/api/gen/faros/v1"
	"github.com/faros-dev/faros/pkg/store"
)

const (
	sessionCookie    = "faros_session"
	oauthStateCookie = "faros_oauth_state"
	sessionTTL       = 30 * 24 * time.Hour
	csrfHeader       = "X-Faros-CSRF"

	// providerGitHub is the identity provider ID of GitHub sign-in. Sign-in
	// routes are /auth/{provider}/login and /auth/{provider}/callback.
	providerGitHub = "github"
)

// publicMethods need no signed-in user.
var publicMethods = map[string]bool{
	farosv1.AuthService_GetAuthConfig_FullMethodName:          true,
	farosv1.AuthService_CreateCLILogin_FullMethodName:         true,
	farosv1.AuthService_PollCLILogin_FullMethodName:           true,
	farosv1.RunnerRegistrationService_Register_FullMethodName: true,
}

type identity struct {
	user *store.User
	// session is the browser session secret, empty for API-token callers.
	session string
}

type identityKey struct{}

func identityFrom(ctx context.Context) *identity {
	id, _ := ctx.Value(identityKey{}).(*identity)
	return id
}

// currentUser returns the authenticated caller. The interceptor guarantees one
// exists for every non-public method.
func currentUser(ctx context.Context) *store.User { return identityFrom(ctx).user }

// authenticate resolves the caller from an API token or a session cookie.
func (s *Server) authenticate(ctx context.Context) (*identity, error) {
	md, _ := metadata.FromIncomingContext(ctx)

	for _, v := range md.Get("authorization") {
		token, ok := strings.CutPrefix(v, "Bearer ")
		if !ok {
			continue
		}
		user, err := s.store.UserByAPIToken(ctx, token)
		if errors.Is(err, store.ErrNotFound) {
			return nil, status.Error(codes.Unauthenticated, "invalid API token")
		}
		if err != nil {
			return nil, err
		}
		return &identity{user: user}, nil
	}

	// The REST gateway forwards the browser's Cookie header under this key.
	for _, header := range md.Get("grpcgateway-cookie") {
		cookies, err := http.ParseCookie(header)
		if err != nil {
			continue
		}
		for _, c := range cookies {
			if c.Name != sessionCookie {
				continue
			}
			user, err := s.store.UserBySession(ctx, c.Value)
			if errors.Is(err, store.ErrNotFound) {
				break
			}
			if err != nil {
				return nil, err
			}
			return &identity{user: user, session: c.Value}, nil
		}
	}
	return nil, status.Error(codes.Unauthenticated, "sign in required")
}

// systemMethods act across organizations by design and run unrestricted.
// Everything else is confined to the organization the request names, or to
// none.
var systemMethods = map[string]bool{
	// A runner presents a token and does not yet know its organization.
	farosv1.RunnerRegistrationService_Register_FullMethodName: true,
}

// scopedOrg is the organization a request was confined to, with the name the
// request used for it.
type scopedOrg struct {
	requested string
	org       *store.Org
}

type scopedOrgKey struct{}

// authorize authenticates a call and confines its database access. req is
// nil for streams, which name no organization.
//
// The confinement is decided here, from the request alone, so that it holds
// whatever the handler goes on to do: a handler that reads with the wrong
// organization's ID, or with none, gets nothing back from the database.
func (s *Server) authorize(ctx context.Context, method string, req any) (context.Context, error) {
	ctx = store.WithoutOrg(ctx)
	if systemMethods[method] {
		ctx = store.AsSystem(ctx)
	}
	if publicMethods[method] {
		return ctx, nil
	}
	id, err := s.authenticate(ctx)
	if err != nil {
		return nil, err
	}
	// An admin user the server was started with is an instance administrator
	// too, so the operator can always set up the GitHub App shared by the
	// instance, whoever signed in first after the database was created.
	if !id.user.InstanceAdmin {
		admin, err := s.isPlatformAdmin(ctx, id.user)
		if err != nil {
			return nil, err
		}
		id.user.InstanceAdmin = admin
	}
	ctx = context.WithValue(ctx, identityKey{}, id)

	// The admin pages read across organizations, for the few the server was
	// started with as admin users and nobody else.
	if strings.HasPrefix(method, adminMethodPrefix) {
		return s.adminAccess(ctx)
	}

	named, ok := req.(interface{ GetOrg() string })
	if !ok || named.GetOrg() == "" {
		return ctx, nil
	}
	// Membership is the one thing looked up before there is a scope; orgs and
	// memberships are not tenant tables for that reason.
	org, err := s.store.OrgForUser(ctx, named.GetOrg(), id.user.ID)
	if errors.Is(err, store.ErrNotFound) {
		return nil, status.Errorf(codes.NotFound, "organization %q not found", named.GetOrg())
	}
	if err != nil {
		return nil, err
	}
	ctx = context.WithValue(ctx, scopedOrgKey{}, &scopedOrg{requested: named.GetOrg(), org: org})
	return store.WithOrg(ctx, org.ID), nil
}

// sanitize turns store errors into gRPC statuses and hides everything else
// behind a generic internal error, which is logged in full.
func (s *Server) sanitize(method string, err error) error {
	if err == nil {
		return nil
	}
	if _, ok := status.FromError(err); ok {
		return err
	}
	switch {
	case errors.Is(err, store.ErrNotFound):
		return status.Error(codes.NotFound, "not found")
	case errors.Is(err, store.ErrConflict):
		return status.Error(codes.AlreadyExists, "already exists")
	case errors.Is(err, store.ErrLastOwner):
		return status.Error(codes.FailedPrecondition, err.Error())
	case errors.Is(err, context.Canceled):
		return status.Error(codes.Canceled, "canceled")
	}
	s.log.Error("request failed", "method", method, "error", err)
	return status.Error(codes.Internal, "internal error")
}

func (s *Server) unaryInterceptor(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
	ctx, err := s.authorize(ctx, info.FullMethod, req)
	if err != nil {
		return nil, s.sanitize(info.FullMethod, err)
	}
	resp, err := handler(ctx, req)
	return resp, s.sanitize(info.FullMethod, err)
}

type authedStream struct {
	grpc.ServerStream
	ctx context.Context
}

func (a *authedStream) Context() context.Context { return a.ctx }

func (s *Server) streamInterceptor(srv any, ss grpc.ServerStream, info *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
	ctx, err := s.authorize(ss.Context(), info.FullMethod, nil)
	if err != nil {
		return s.sanitize(info.FullMethod, err)
	}
	return s.sanitize(info.FullMethod, handler(srv, &authedStream{ServerStream: ss, ctx: ctx}))
}

// csrf protects cookie-authenticated REST calls. Browsers cannot add a custom
// header to a cross-site request without a CORS preflight, which this server
// never approves, so requiring one on state-changing requests is sufficient.
// Token-authenticated callers are not at risk and are exempt.
func (s *Server) csrf(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet, http.MethodHead, http.MethodOptions:
		default:
			_, cookieErr := r.Cookie(sessionCookie)
			if cookieErr == nil && r.Header.Get("Authorization") == "" && r.Header.Get(csrfHeader) == "" {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusForbidden)
				fmt.Fprintf(w, `{"code":7,"message":"missing %s header"}`, csrfHeader)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) secureCookies() bool { return strings.HasPrefix(s.cfg.ExternalURL, "https://") }

func (s *Server) sessionCookie(value string, maxAge int) *http.Cookie {
	return &http.Cookie{
		Name:     sessionCookie,
		Value:    value,
		Path:     "/",
		MaxAge:   maxAge,
		HttpOnly: true,
		Secure:   s.secureCookies(),
		SameSite: http.SameSiteLaxMode,
	}
}

// startSession signs the user in on this browser and sends them on.
func (s *Server) startSession(w http.ResponseWriter, r *http.Request, p store.SignInParams, redirect string) {
	user, err := s.store.SignIn(r.Context(), p)
	if err != nil {
		s.log.Error("sign-in failed", "login", p.Login, "error", err)
		http.Error(w, "sign-in failed", http.StatusInternalServerError)
		return
	}
	token, err := s.store.CreateSession(r.Context(), user.ID, r.UserAgent(), sessionTTL)
	if err != nil {
		s.log.Error("create session failed", "error", err)
		http.Error(w, "sign-in failed", http.StatusInternalServerError)
		return
	}
	http.SetCookie(w, s.sessionCookie(token, int(sessionTTL.Seconds())))
	http.Redirect(w, r, safeRedirect(redirect), http.StatusFound)
}

// safeRedirect only allows paths on this site.
func safeRedirect(target string) string {
	if !strings.HasPrefix(target, "/") || strings.HasPrefix(target, "//") || strings.Contains(target, "\\") {
		return "/"
	}
	return target
}

var devLoginRE = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9-]{0,38}$`)

func (s *Server) handleDevLogin(w http.ResponseWriter, r *http.Request) {
	if !s.cfg.Dev {
		http.NotFound(w, r)
		return
	}
	login := r.URL.Query().Get("login")
	if !devLoginRE.MatchString(login) {
		http.Error(w, "login must be 1-39 letters, digits or dashes", http.StatusBadRequest)
		return
	}
	s.startSession(w, r, store.SignInParams{Provider: store.ProviderDev, Subject: login, Login: login, Name: login}, r.URL.Query().Get("redirect"))
}

// githubOAuth is the OAuth client used for GitHub sign-in.
type githubOAuth struct {
	clientID, clientSecret, baseURL, apiURL string
}

// githubSignIn returns the OAuth client for GitHub sign-in, or nil when there
// is none. Explicit server configuration wins; otherwise the instance's
// shared GitHub App doubles as the sign-in app, so creating that app is all
// the setup GitHub sign-in needs.
func (s *Server) githubSignIn(ctx context.Context) *githubOAuth {
	if s.cfg.GitHubClientID != "" {
		return &githubOAuth{s.cfg.GitHubClientID, s.cfg.GitHubClientSecret, s.cfg.GitHubURL, s.cfg.GitHubAPIURL}
	}
	if s.box == nil {
		return nil
	}
	conn, err := s.store.InstanceConnection(ctx, store.KindGitHub)
	if err != nil {
		if !errors.Is(err, store.ErrNotFound) {
			s.log.Error("could not look up the instance GitHub App", "error", err)
		}
		return nil
	}
	secret, err := s.box.Open(conn.EncClientSecret, secretLabel(conn.ID, "client_secret"))
	if err != nil {
		s.log.Error("could not read the instance GitHub App's client secret", "error", err)
		return nil
	}
	return &githubOAuth{conn.ClientID, string(secret), conn.BaseURL, conn.APIURL}
}

func (s *Server) handleGitHubLogin(w http.ResponseWriter, r *http.Request) {
	oauth := s.githubSignIn(r.Context())
	if oauth == nil {
		http.NotFound(w, r)
		return
	}
	state := store.NewToken("")
	http.SetCookie(w, &http.Cookie{
		Name:     oauthStateCookie,
		Value:    state + "|" + url.QueryEscape(safeRedirect(r.URL.Query().Get("redirect"))),
		Path:     "/auth/github",
		MaxAge:   600,
		HttpOnly: true,
		Secure:   s.secureCookies(),
		SameSite: http.SameSiteLaxMode,
	})
	q := url.Values{
		"client_id":    {oauth.clientID},
		"redirect_uri": {s.cfg.ExternalURL + "/auth/github/callback"},
		"state":        {state},
	}
	http.Redirect(w, r, oauth.baseURL+"/login/oauth/authorize?"+q.Encode(), http.StatusFound)
}

func (s *Server) handleGitHubCallback(w http.ResponseWriter, r *http.Request) {
	oauth := s.githubSignIn(r.Context())
	if oauth == nil {
		http.NotFound(w, r)
		return
	}
	cookie, err := r.Cookie(oauthStateCookie)
	if err != nil {
		http.Error(w, "sign-in expired, start again", http.StatusBadRequest)
		return
	}
	state, escapedRedirect, _ := strings.Cut(cookie.Value, "|")
	if state == "" || r.URL.Query().Get("state") != state {
		http.Error(w, "sign-in state mismatch, start again", http.StatusBadRequest)
		return
	}
	http.SetCookie(w, &http.Cookie{Name: oauthStateCookie, Path: "/auth/github", MaxAge: -1})
	redirect, _ := url.QueryUnescape(escapedRedirect)

	profile, err := s.githubProfile(r.Context(), oauth, r.URL.Query().Get("code"))
	if err != nil {
		s.log.Error("GitHub sign-in failed", "error", err)
		http.Error(w, "GitHub sign-in failed", http.StatusBadGateway)
		return
	}
	s.startSession(w, r, store.SignInParams{
		Provider:  providerGitHub,
		Subject:   strconv.FormatInt(profile.ID, 10),
		Login:     profile.Login,
		Name:      profile.Name,
		Email:     profile.Email,
		AvatarURL: profile.AvatarURL,
	}, redirect)
}

type githubProfile struct {
	ID        int64  `json:"id"`
	Login     string `json:"login"`
	Name      string `json:"name"`
	Email     string `json:"email"`
	AvatarURL string `json:"avatar_url"`
}

// githubProfile exchanges an OAuth code for the user's GitHub identity.
func (s *Server) githubProfile(ctx context.Context, oauth *githubOAuth, code string) (*githubProfile, error) {
	if code == "" {
		return nil, errors.New("no code in callback")
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	form := url.Values{
		"client_id":     {oauth.clientID},
		"client_secret": {oauth.clientSecret},
		"code":          {code},
		"redirect_uri":  {s.cfg.ExternalURL + "/auth/github/callback"},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, oauth.baseURL+"/login/oauth/access_token", strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	var token struct {
		AccessToken string `json:"access_token"`
		Error       string `json:"error_description"`
	}
	if err := doJSON(req, &token); err != nil {
		return nil, fmt.Errorf("exchange code: %w", err)
	}
	if token.AccessToken == "" {
		return nil, fmt.Errorf("exchange code: %s", token.Error)
	}

	req, err = http.NewRequestWithContext(ctx, http.MethodGet, oauth.apiURL+"/user", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token.AccessToken)
	req.Header.Set("Accept", "application/vnd.github+json")
	var profile githubProfile
	if err := doJSON(req, &profile); err != nil {
		return nil, fmt.Errorf("fetch user: %w", err)
	}
	if profile.ID == 0 || profile.Login == "" {
		return nil, errors.New("fetch user: empty profile")
	}
	return &profile, nil
}

func doJSON(req *http.Request, out any) error {
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("unexpected status %s", resp.Status)
	}
	return json.NewDecoder(resp.Body).Decode(out)
}
