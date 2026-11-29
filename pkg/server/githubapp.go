package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	reagentv1 "github.com/railgrid/reagent/api/gen/reagent/v1"
	gh "github.com/railgrid/reagent/pkg/codeprovider/github"
	"github.com/railgrid/reagent/pkg/store"
)

// This file covers a GitHub App that reagent did not create: connecting one
// from its credentials, replacing those credentials, and checking that an app
// (however it was connected) is allowed to do what reviews need.

// newConnectionAccess checks that the caller may create a connection of the
// given scope, and that an instance-wide one does not exist yet.
func (s *Server) newConnectionAccess(ctx context.Context, orgSlug string, scope reagentv1.ConnectionScope) (org *store.Org, instanceWide bool, err error) {
	switch scope {
	case reagentv1.ConnectionScope_CONNECTION_SCOPE_INSTANCE:
		if org, err = s.orgAccess(ctx, orgSlug, store.RoleMember); err != nil {
			return nil, false, err
		}
		if !currentUser(ctx).InstanceAdmin {
			return nil, false, status.Error(codes.PermissionDenied, "only an instance administrator can set up the shared GitHub App")
		}
		if _, err := s.store.InstanceConnection(ctx, store.KindGitHub); err == nil {
			return nil, false, status.Error(codes.AlreadyExists, "this instance already has a shared GitHub App")
		} else if !errors.Is(err, store.ErrNotFound) {
			return nil, false, err
		}
		return org, true, nil
	case reagentv1.ConnectionScope_CONNECTION_SCOPE_ORG:
		org, err = s.orgAccess(ctx, orgSlug, store.RoleOwner)
		return org, false, err
	default:
		return nil, false, status.Error(codes.InvalidArgument, "scope must be CONNECTION_SCOPE_INSTANCE or CONNECTION_SCOPE_ORG")
	}
}

// githubBaseURL validates the web URL of a GitHub instance. Empty means
// github.com. The server sends requests to this host with app credentials, so
// outside development it must not be an address on a private network.
func (s *Server) githubBaseURL(raw string) (string, error) {
	baseURL := strings.TrimRight(strings.TrimSpace(raw), "/")
	if baseURL == "" {
		return gh.DefaultBaseURL, nil
	}
	if u, err := url.Parse(baseURL); err != nil || u.Scheme != "https" || u.Host == "" || u.Path != "" || u.User != nil {
		return "", status.Error(codes.InvalidArgument, "base_url must look like https://github.example.com")
	}
	if !s.cfg.Dev && !publiclyReachable(baseURL) {
		return "", status.Error(codes.InvalidArgument, "base_url must be a public address")
	}
	return baseURL, nil
}

// Either the numeric app ID or the client ID identifies an app to GitHub.
var githubAppIDRE = regexp.MustCompile(`^[A-Za-z0-9.]{1,64}$`)

// readApp authenticates as the app and reads it, turning failures into
// something the person pasting credentials can act on.
func readApp(ctx context.Context, app *gh.App) (*gh.AppInfo, error) {
	if err := app.CheckPrivateKey(); err != nil {
		return nil, status.Errorf(codes.InvalidArgument, "private_key: %v. Paste the whole .pem file GitHub downloaded, including the BEGIN and END lines", err)
	}
	info, err := app.GetApp(ctx)
	var apiErr *gh.APIError
	switch {
	case err == nil:
		return info, nil
	case errors.As(err, &apiErr) && (apiErr.Status == http.StatusUnauthorized || apiErr.Status == http.StatusNotFound):
		return nil, status.Errorf(codes.FailedPrecondition, "GitHub did not accept this app ID and private key (%s). Check that the key was generated for this app and has not been deleted", apiErr.Message)
	case errors.As(err, &apiErr):
		return nil, status.Errorf(codes.FailedPrecondition, "GitHub refused the request: %s", apiErr.Message)
	default:
		return nil, status.Errorf(codes.Unavailable, "could not reach GitHub at %s: %v", app.APIURL, err)
	}
}

// checkClient verifies OAuth credentials against the app they claim to be for.
func checkClient(ctx context.Context, app *gh.App, info *gh.AppInfo) error {
	if app.ClientID == "" || app.ClientSecret == "" {
		return status.Error(codes.InvalidArgument, "client_id and client_secret are required: they are how reagent confirms that whoever installs the app owns the installation")
	}
	if info.ClientID != "" && info.ClientID != app.ClientID {
		return status.Errorf(codes.InvalidArgument, "client_id is not this app's; its client ID is %s", info.ClientID)
	}
	if app.ClientSecretRejected(ctx) {
		return status.Error(codes.FailedPrecondition, "GitHub did not accept the client secret. Generate a new one on the app's settings page")
	}
	return nil
}

func (c *codeProviderService) ConnectGitHubApp(ctx context.Context, req *reagentv1.ConnectGitHubAppRequest) (*reagentv1.Connection, error) {
	s := c.s
	if s.box == nil {
		return nil, status.Error(codes.FailedPrecondition, "set an encryption key on the server before connecting a code provider (--encryption-key)")
	}
	org, instanceWide, err := s.newConnectionAccess(ctx, req.GetOrg(), req.GetScope())
	if err != nil {
		return nil, err
	}
	baseURL, err := s.githubBaseURL(req.GetBaseUrl())
	if err != nil {
		return nil, err
	}
	appID := strings.TrimSpace(req.GetAppId())
	if !githubAppIDRE.MatchString(appID) {
		return nil, status.Error(codes.InvalidArgument, "app_id must be the app's ID or client ID, from its settings page")
	}
	app := &gh.App{
		BaseURL:      baseURL,
		APIURL:       gh.APIURLFor(baseURL),
		AppID:        appID,
		ClientID:     strings.TrimSpace(req.GetClientId()),
		ClientSecret: strings.TrimSpace(req.GetClientSecret()),
		PrivateKey:   []byte(strings.TrimSpace(req.GetPrivateKey()) + "\n"),
	}
	info, err := readApp(ctx, app)
	if err != nil {
		return nil, err
	}
	if err := checkClient(ctx, app, info); err != nil {
		return nil, err
	}
	webhookSecret := strings.TrimSpace(req.GetWebhookSecret())

	user := currentUser(ctx)
	id, err := s.store.NewID(ctx)
	if err != nil {
		return nil, err
	}
	conn := &store.Connection{
		ID:              id,
		Kind:            store.KindGitHub,
		Name:            info.Name,
		BaseURL:         baseURL,
		APIURL:          app.APIURL,
		ExternalID:      strconv.FormatInt(info.ID, 10),
		Slug:            info.Slug,
		OwnerLogin:      info.Owner.Login,
		HTMLURL:         info.HTMLURL,
		ClientID:        app.ClientID,
		EncClientSecret: s.box.Seal([]byte(app.ClientSecret), secretLabel(id, "client_secret")),
		EncPrivateKey:   s.box.Seal(app.PrivateKey, secretLabel(id, "private_key")),
		// Without the secret no delivery can be verified, so none is accepted.
		WebhooksActive: s.webhooksActive && webhookSecret != "",
		CreatedBy:      &user.ID,
	}
	if webhookSecret != "" {
		conn.EncWebhookSecret = s.box.Seal([]byte(webhookSecret), secretLabel(id, "webhook_secret"))
	}
	if !instanceWide {
		conn.OrgID = &org.ID
	}
	stored, err := s.store.InsertConnection(sharedScope(ctx, conn), conn)
	if errors.Is(err, store.ErrConflict) {
		return nil, status.Errorf(codes.AlreadyExists, "the GitHub App %s is already connected to this server", info.Name)
	}
	if err != nil {
		return nil, err
	}
	s.log.Info("GitHub App connected from credentials", "app", info.Slug, "org", org.Slug, "instance_wide", instanceWide)
	return c.connectionPB(stored, org, user), nil
}

func (c *codeProviderService) UpdateGitHubApp(ctx context.Context, req *reagentv1.UpdateGitHubAppRequest) (*reagentv1.Connection, error) {
	s := c.s
	org, err := s.orgAccess(ctx, req.GetOrg(), store.RoleMember)
	if err != nil {
		return nil, err
	}
	conn, err := s.store.ConnectionForOrg(ctx, org.ID, req.GetId())
	if err != nil {
		return nil, err
	}
	user := currentUser(ctx)
	if !canManageConnection(conn, org, user) {
		if conn.OrgID == nil {
			return nil, status.Error(codes.PermissionDenied, "only an instance administrator can change the shared GitHub App")
		}
		return nil, status.Error(codes.PermissionDenied, "only an owner can change this organization's GitHub App")
	}
	if conn.Kind != store.KindGitHub {
		return nil, status.Error(codes.FailedPrecondition, "this connection is not a GitHub App")
	}
	app, err := s.githubApp(conn)
	if err != nil {
		return nil, err
	}
	if key := strings.TrimSpace(req.GetPrivateKey()); key != "" {
		app.PrivateKey = []byte(key + "\n")
		conn.EncPrivateKey = s.box.Seal(app.PrivateKey, secretLabel(conn.ID, "private_key"))
	}
	clientChanged := false
	if v := strings.TrimSpace(req.GetClientId()); v != "" && v != app.ClientID {
		app.ClientID, conn.ClientID, clientChanged = v, v, true
	}
	if v := strings.TrimSpace(req.GetClientSecret()); v != "" {
		app.ClientSecret, clientChanged = v, true
		conn.EncClientSecret = s.box.Seal([]byte(v), secretLabel(conn.ID, "client_secret"))
	}
	if v := strings.TrimSpace(req.GetWebhookSecret()); v != "" {
		conn.EncWebhookSecret = s.box.Seal([]byte(v), secretLabel(conn.ID, "webhook_secret"))
	}

	info, err := readApp(ctx, app)
	if err != nil {
		return nil, err
	}
	if strconv.FormatInt(info.ID, 10) != conn.ExternalID {
		return nil, status.Errorf(codes.InvalidArgument, "this private key belongs to a different app (%s). To switch apps, remove this one and connect the other", info.Name)
	}
	if clientChanged {
		if err := checkClient(ctx, app, info); err != nil {
			return nil, err
		}
	}
	// The app may have been renamed or moved to another owner on GitHub.
	conn.Name, conn.Slug, conn.OwnerLogin, conn.HTMLURL = info.Name, info.Slug, info.Owner.Login, info.HTMLURL
	conn.WebhooksActive = s.webhooksActive && len(conn.EncWebhookSecret) > 0
	stored, err := s.store.UpdateConnection(sharedScope(ctx, conn), conn)
	if err != nil {
		return nil, err
	}
	return c.connectionPB(stored, org, user), nil
}

// sharedScope returns the context to write a connection with. The connection
// shared by the instance belongs to no organization, so a request confined to
// one cannot touch it; the caller must already have checked that the user is
// an instance administrator.
func sharedScope(ctx context.Context, conn *store.Connection) context.Context {
	if conn.OrgID == nil {
		return store.AsSystem(ctx)
	}
	return ctx
}

// permissionChecks compares granted permissions with what reviews need.
func permissionChecks(granted map[string]string) (checks []*reagentv1.PermissionCheck, missing []string) {
	for _, r := range gh.RequiredPermissions() {
		ok := gh.Satisfies(granted[r.Name], r.Level)
		checks = append(checks, &reagentv1.PermissionCheck{
			Name: r.Name, Required: r.Level, Granted: granted[r.Name], Ok: ok, Purpose: r.Purpose,
		})
		if !ok {
			missing = append(missing, r.Name+": "+r.Level)
		}
	}
	return checks, missing
}

// permissionProblem says what to change on GitHub for a permission the app
// lacks, in the words of GitHub's settings page. What is between ** is what
// the reader has to find or pick there, and the UI sets it in bold.
func permissionProblem(p *reagentv1.PermissionCheck) string {
	return fmt.Sprintf("Under **Repository permissions**, change **%s** from **%s** to **%s**. Needed for %s.",
		gh.PermissionLabel(p.Name), gh.LevelLabel(p.Granted), gh.LevelLabel(p.Required), p.Purpose)
}

// githubRequirements is what an existing app has to be set to before its
// credentials are pasted here.
func (s *Server) githubRequirements() *reagentv1.GitHubAppRequirements {
	req := &reagentv1.GitHubAppRequirements{
		CallbackUrl:       s.cfg.ExternalURL + githubInstallCallback,
		SignInCallbackUrl: s.cfg.ExternalURL + "/auth/" + providerGitHub + "/callback",
	}
	if s.webhooksActive {
		req.WebhookUrl = s.cfg.WebhookURL
	}
	req.Permissions, _ = permissionChecks(nil)
	for _, e := range gh.RequiredEvents() {
		req.Events = append(req.Events, &reagentv1.EventCheck{Name: e.Name, Purpose: e.Purpose})
	}
	return req
}

func (c *codeProviderService) CheckConnection(ctx context.Context, req *reagentv1.CheckConnectionRequest) (*reagentv1.ConnectionCheck, error) {
	s := c.s
	org, err := s.orgAccess(ctx, req.GetOrg(), store.RoleMember)
	if err != nil {
		return nil, err
	}
	conn, err := s.store.ConnectionForOrg(ctx, org.ID, req.GetId())
	if err != nil {
		return nil, err
	}
	if conn.Kind != store.KindGitHub {
		return nil, status.Error(codes.FailedPrecondition, "this connection is not a GitHub App")
	}
	app, err := s.githubApp(conn)
	if err != nil {
		return nil, err
	}
	info, err := readApp(ctx, app)
	if err != nil {
		return nil, err
	}

	check := &reagentv1.ConnectionCheck{SettingsUrl: info.SettingsURL(conn.BaseURL)}
	problem := func(format string, args ...any) {
		check.Problems = append(check.Problems, fmt.Sprintf(format, args...))
	}

	var missing []string
	check.Permissions, missing = permissionChecks(info.Permissions)
	for _, p := range check.Permissions {
		if !p.Ok {
			check.Problems = append(check.Problems, permissionProblem(p))
		}
	}

	for _, e := range gh.RequiredEvents() {
		check.Events = append(check.Events, &reagentv1.EventCheck{Name: e.Name, Subscribed: info.Subscribed(e.Name), Purpose: e.Purpose})
	}
	hookURL, hookErr := app.WebhookURL(ctx)
	check.WebhookUrl = hookURL
	check.WebhookUrlOk = hookErr == nil && sameURL(hookURL, s.cfg.WebhookURL)
	// When this server has no public webhook URL nothing GitHub-side can make
	// webhooks work; the connection already says so, and the rest would be noise.
	if s.webhooksActive {
		switch {
		case hookErr != nil:
			problem("The app's webhook settings could not be read from GitHub.")
		case hookURL == "":
			problem("The app has no webhook, so pull requests do not trigger reviews. Set its webhook URL to %s.", s.cfg.WebhookURL)
		case !check.WebhookUrlOk:
			problem("The app's webhook points at %s, not at this server. Set it to %s.", hookURL, s.cfg.WebhookURL)
		}
		if len(conn.EncWebhookSecret) == 0 {
			problem("No webhook secret is stored here, so deliveries from GitHub are rejected. Add the app's webhook secret under Edit credentials.")
		}
		for _, e := range check.Events {
			if !e.Subscribed {
				problem("Under **Subscribe to events**, tick **%s**. Needed for %s.", gh.EventLabel(e.Name), e.Purpose)
			}
		}
	}

	insts, err := s.store.ListInstallations(ctx, org.ID)
	if err != nil {
		return nil, err
	}
	for _, inst := range insts {
		if inst.ConnectionID != conn.ID {
			continue
		}
		ic := &reagentv1.InstallationCheck{InstallationId: inst.ID, AccountName: inst.AccountName, HtmlUrl: inst.HTMLURL}
		check.Installations = append(check.Installations, ic)
		remote, err := app.GetInstallation(ctx, inst.ExternalID)
		var apiErr *gh.APIError
		switch {
		case errors.As(err, &apiErr) && apiErr.Status == http.StatusNotFound:
			ic.Error = "the app is no longer installed on this account"
			problem("The app is no longer installed on %s at GitHub. Disconnect it here.", inst.AccountName)
			continue
		case err != nil:
			ic.Error = "the installation could not be read from GitHub"
			problem("The installation on %s could not be read from GitHub.", inst.AccountName)
			continue
		}
		var lacking []string
		ic.Permissions, lacking = permissionChecks(remote.Permissions)
		ic.Ok = len(lacking) == 0
		switch {
		case ic.Ok:
		case len(missing) > 0:
			// Only what the app itself has can be accepted, so this comes
			// second: say so, or the step is a surprise after the first.
			problem("After you save those, an owner of **%s** has to accept the new permissions on GitHub: use **Review permissions for %s** below. Until then nothing changes for that account.",
				inst.AccountName, inst.AccountName)
		default:
			var want []string
			for _, p := range ic.Permissions {
				if !p.Ok {
					want = append(want, fmt.Sprintf("**%s: %s**", gh.PermissionLabel(p.Name), gh.LevelLabel(p.Required)))
				}
			}
			problem("The app asks for %s, but **%s** has not accepted that yet. An owner of that account has to accept it on GitHub: use **Review permissions for %s** below.",
				strings.Join(want, ", "), inst.AccountName, inst.AccountName)
		}
	}
	check.Ok = len(check.Problems) == 0
	return check, nil
}

// sameURL compares two URLs the way a person would: ignoring a trailing slash.
func sameURL(a, b string) bool {
	return a != "" && strings.TrimRight(a, "/") == strings.TrimRight(b, "/")
}
