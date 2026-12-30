package server

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	farosv1 "github.com/faros-dev/faros/api/gen/faros/v1"
	gh "github.com/faros-dev/faros/pkg/codeprovider/github"
	"github.com/faros-dev/faros/pkg/store"
)

const (
	// GitHub gives the manifest flow one hour; an install is usually seconds
	// but may wait on the user choosing repositories.
	manifestSetupTTL = time.Hour
	installSetupTTL  = time.Hour

	githubManifestCallback = "/connect/github/manifest"
	githubInstallCallback  = "/connect/github/installed"
	githubWebhookPath      = "/webhooks/github"

	// GitHub caps webhook payloads at 25 MB.
	maxWebhookBody = 26 << 20
	deliveryLimit  = 50
)

// publiclyReachable reports whether a URL could be reached by a provider on
// the internet. It only rules out the obvious local cases.
func publiclyReachable(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" {
		return false
	}
	host := strings.ToLower(u.Hostname())
	if host == "localhost" || strings.HasSuffix(host, ".localhost") || strings.HasSuffix(host, ".local") {
		return false
	}
	if ip := net.ParseIP(host); ip != nil && (ip.IsLoopback() || ip.IsPrivate() || ip.IsUnspecified() || ip.IsLinkLocalUnicast()) {
		return false
	}
	return true
}

// ---- secrets ----

func secretLabel(connectionID, field string) string {
	return "connection/" + connectionID + "/" + field
}

// githubApp builds a client for a connection, opening its stored secrets.
func (s *Server) githubApp(conn *store.Connection) (*gh.App, error) {
	if s.box == nil {
		return nil, status.Error(codes.FailedPrecondition, "the server has no encryption key, so stored credentials cannot be read")
	}
	key, err := s.box.Open(conn.EncPrivateKey, secretLabel(conn.ID, "private_key"))
	if err != nil {
		return nil, fmt.Errorf("connection %s private key: %w", conn.ID, err)
	}
	clientSecret, err := s.box.Open(conn.EncClientSecret, secretLabel(conn.ID, "client_secret"))
	if err != nil {
		return nil, fmt.Errorf("connection %s client secret: %w", conn.ID, err)
	}
	return &gh.App{
		BaseURL:      conn.BaseURL,
		APIURL:       conn.APIURL,
		AppID:        conn.ExternalID,
		ClientID:     conn.ClientID,
		ClientSecret: string(clientSecret),
		PrivateKey:   key,
	}, nil
}

// syncInstallation reads an installation and its repositories from GitHub and
// stores them as belonging to the org. It is the only place installations are
// bound, so the caller must already have established that the org may hold
// this installation.
func (s *Server) syncInstallation(ctx context.Context, conn *store.Connection, orgID, externalID string) (*store.Installation, error) {
	app, err := s.githubApp(conn)
	if err != nil {
		return nil, err
	}
	remote, err := app.GetInstallation(ctx, externalID)
	if err != nil {
		return nil, err
	}
	all := remote.RepositorySelection == "all"
	inst, err := s.store.BindInstallation(ctx, conn.ID, orgID, store.InstallationDetails{
		ExternalID:       strconv.FormatInt(remote.ID, 10),
		AccountName:      remote.Account.Login,
		AccountType:      remote.Account.Type,
		AccountAvatarURL: remote.Account.AvatarURL,
		HTMLURL:          remote.HTMLURL,
		AllRepositories:  all,
		Suspended:        remote.SuspendedAt != nil,
	})
	if err != nil {
		return nil, err
	}
	if inst.Suspended {
		// A suspended installation cannot list repositories; keep what is known.
		return inst, nil
	}
	repos, err := app.ListRepositories(ctx, externalID)
	if err != nil {
		return nil, err
	}
	details := make([]store.RepositoryDetails, 0, len(repos))
	for _, r := range repos {
		details = append(details, store.RepositoryDetails{
			ExternalID:    strconv.FormatInt(r.ID, 10),
			FullName:      r.FullName,
			DefaultBranch: r.DefaultBranch,
			Private:       r.Private,
			HTMLURL:       r.HTMLURL,
		})
	}
	// Repositories the user picked one by one are reviewed straight away.
	// Granting access to everything is not taken as asking for every
	// repository to be reviewed.
	if err := s.store.SyncRepositories(ctx, inst, details, !all); err != nil {
		return nil, err
	}
	return s.store.GetInstallation(ctx, orgID, inst.ID)
}

// githubError turns a GitHub API failure into something a user can act on.
func githubError(err error) error {
	var apiErr *gh.APIError
	if errors.As(err, &apiErr) {
		return status.Errorf(codes.FailedPrecondition, "GitHub refused the request: %s", apiErr.Message)
	}
	return err
}

// ---- CodeProviderService ----

type codeProviderService struct {
	farosv1.UnimplementedCodeProviderServiceServer
	s *Server
}

func kindPB(kind string) farosv1.CodeProviderKind {
	if kind == store.KindGitHub || kind == store.KindGitHubUser {
		return farosv1.CodeProviderKind_CODE_PROVIDER_KIND_GITHUB
	}
	return farosv1.CodeProviderKind_CODE_PROVIDER_KIND_UNSPECIFIED
}

// canManageConnection: instance admins manage the instance connection, org
// owners manage their org's own.
func canManageConnection(conn *store.Connection, org *store.Org, user *store.User) bool {
	if conn.OrgID == nil {
		return user.InstanceAdmin
	}
	return *conn.OrgID == org.ID && org.Role.AtLeast(store.RoleOwner)
}

func (c *codeProviderService) connectionPB(conn *store.Connection, org *store.Org, user *store.User) *farosv1.Connection {
	scope := farosv1.ConnectionScope_CONNECTION_SCOPE_ORG
	if conn.OrgID == nil {
		scope = farosv1.ConnectionScope_CONNECTION_SCOPE_INSTANCE
	}
	pb := &farosv1.Connection{
		Id:             conn.ID,
		Kind:           kindPB(conn.Kind),
		Scope:          scope,
		Name:           conn.Name,
		BaseUrl:        conn.BaseURL,
		WebhooksActive: conn.WebhooksActive,
		WebhookUrl:     c.s.cfg.WebhookURL,
		CreatedAt:      ts(conn.CreatedAt),
		CanManage:      canManageConnection(conn, org, user),
	}
	switch conn.Kind {
	case store.KindGitHub:
		pb.Provider = &farosv1.Connection_Github{Github: &farosv1.GitHubApp{
			AppId:      conn.ExternalID,
			Slug:       conn.Slug,
			HtmlUrl:    conn.HTMLURL,
			OwnerLogin: conn.OwnerLogin,
		}}
	case store.KindGitHubUser:
		// Nothing is sent to a user connection; it polls.
		pb.WebhookUrl = ""
		user := &farosv1.GitHubUser{
			Login:                        conn.Slug,
			HtmlUrl:                      conn.HTMLURL,
			TriggerLogins:                conn.TriggerLogins,
			TriggerLabels:                conn.TriggerLabels,
			PollIntervalSeconds:          conn.PollIntervalSeconds,
			EffectivePollIntervalSeconds: conn.EffectivePollSeconds(),
			RateLimitedAt:                tsPtr(conn.PollLimitedAt),
			MinPollIntervalSeconds:       minPollIntervalSeconds,
			MaxPollIntervalSeconds:       maxPollIntervalSeconds,
		}
		if conn.PollPausedUntil != nil && conn.PollPausedUntil.After(time.Now()) {
			user.PollingPausedUntil = tsPtr(conn.PollPausedUntil)
		}
		pb.Provider = &farosv1.Connection_GithubUser{GithubUser: user}
	}
	return pb
}

func installationPB(i *store.Installation) *farosv1.Installation {
	return &farosv1.Installation{
		Id:               i.ID,
		ConnectionId:     i.ConnectionID,
		Kind:             kindPB(i.Kind),
		ExternalId:       i.ExternalID,
		AccountName:      i.AccountName,
		AccountType:      i.AccountType,
		AccountAvatarUrl: i.AccountAvatarURL,
		HtmlUrl:          i.HTMLURL,
		AllRepositories:  i.AllRepositories,
		Suspended:        i.Suspended,
		RepositoryCount:  i.RepositoryCount,
		CreatedAt:        ts(i.CreatedAt),
		Manual:           i.Kind == store.KindGitHubUser,
	}
}

func repositoryPB(r *store.Repository) *farosv1.Repository {
	return &farosv1.Repository{
		Id:             r.ID,
		InstallationId: r.InstallationID,
		Kind:           kindPB(r.Kind),
		ExternalId:     r.ExternalID,
		FullName:       r.FullName,
		DefaultBranch:  r.DefaultBranch,
		Private:        r.Private,
		HtmlUrl:        r.HTMLURL,
		Enabled:        r.Enabled,
		AutoReview:     r.AutoReview,
		FollowUpIssues: r.FollowUpIssues,
		Manual:         r.Manual(),
		PolledAt:       tsPtr(r.PolledAt),
		PollError:      r.PollError,
		ItemsTracked:   r.ItemsTracked,
		ItemsSyncedAt:  tsPtr(r.ItemsSyncedAt),
		ItemsSyncError: r.ItemsSyncError,
	}
}

func (c *codeProviderService) ListConnections(ctx context.Context, req *farosv1.ListConnectionsRequest) (*farosv1.ListConnectionsResponse, error) {
	org, err := c.s.orgAccess(ctx, req.GetOrg(), store.RoleMember)
	if err != nil {
		return nil, err
	}
	conns, err := c.s.store.ListConnections(ctx, org.ID)
	if err != nil {
		return nil, err
	}
	user := currentUser(ctx)
	resp := &farosv1.ListConnectionsResponse{
		CanCreateInstanceConnection: user.InstanceAdmin,
		CanCreateOrgConnection:      org.Role.AtLeast(store.RoleOwner),
		GithubRequirements:          c.s.githubRequirements(),
	}
	for _, conn := range conns {
		resp.Connections = append(resp.Connections, c.connectionPB(conn, org, user))
		if conn.OrgID == nil && conn.Kind == store.KindGitHub {
			// Only one instance-wide GitHub App can exist.
			resp.CanCreateInstanceConnection = false
		}
	}
	return resp, nil
}

var (
	githubOwnerRE = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9-]{0,38}$`)
	// GitHub limits app names to 34 characters.
	githubAppNameRE = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9 ._-]{0,33}$`)
)

func (c *codeProviderService) StartGitHubAppManifest(ctx context.Context, req *farosv1.StartGitHubAppManifestRequest) (*farosv1.StartGitHubAppManifestResponse, error) {
	s := c.s
	if s.box == nil {
		return nil, status.Error(codes.FailedPrecondition, "set an encryption key on the server before connecting a code provider (--encryption-key)")
	}
	user := currentUser(ctx)
	org, instanceWide, err := s.newConnectionAccess(ctx, req.GetOrg(), req.GetScope())
	if err != nil {
		return nil, err
	}
	baseURL, err := s.githubBaseURL(req.GetBaseUrl())
	if err != nil {
		return nil, err
	}
	owner := strings.TrimSpace(req.GetGithubOwner())
	if owner != "" && !githubOwnerRE.MatchString(owner) {
		return nil, status.Error(codes.InvalidArgument, "github_owner is not a valid GitHub organization name")
	}
	name := strings.TrimSpace(req.GetAppName())
	if name == "" {
		name = "faros-" + org.Slug
		if len(name) > 34 {
			name = name[:34]
		}
	}
	if !githubAppNameRE.MatchString(name) {
		return nil, status.Error(codes.InvalidArgument, "app_name must be 1-34 letters, digits, spaces, dots, dashes or underscores")
	}

	state, err := s.store.CreateSetup(ctx, store.Setup{
		Purpose:      store.SetupManifest,
		OrgID:        org.ID,
		UserID:       user.ID,
		InstanceWide: instanceWide,
		BaseURL:      baseURL,
		APIURL:       gh.APIURLFor(baseURL),
	}, manifestSetupTTL)
	if err != nil {
		return nil, err
	}
	manifest, err := gh.Manifest{
		Name:           name,
		HomepageURL:    s.cfg.ExternalURL,
		WebhookURL:     s.cfg.WebhookURL,
		WebhooksActive: s.webhooksActive,
		RedirectURL:    s.cfg.ExternalURL + githubManifestCallback,
		// The first entry is where GitHub returns the user after an install.
		// The second lets the instance app double as the sign-in app.
		CallbackURLs: []string{
			s.cfg.ExternalURL + githubInstallCallback,
			s.cfg.ExternalURL + "/auth/" + providerGitHub + "/callback",
		},
		// Always public. GitHub lets a private app be installed only on the
		// account that owns it, so an app created under a personal account
		// could never review an organization's repositories. A stranger
		// installing a public app gains nothing: an installation is used
		// only after it is bound to an organization here, which takes a
		// signed-in admin whose GitHub account can access it.
		Public: true,
	}.JSON()
	if err != nil {
		return nil, err
	}
	return &farosv1.StartGitHubAppManifestResponse{
		ActionUrl: gh.ManifestActionURL(baseURL, owner, state),
		Manifest:  manifest,
	}, nil
}

func (c *codeProviderService) DeleteConnection(ctx context.Context, req *farosv1.DeleteConnectionRequest) (*farosv1.DeleteConnectionResponse, error) {
	org, err := c.s.orgAccess(ctx, req.GetOrg(), store.RoleMember)
	if err != nil {
		return nil, err
	}
	conn, err := c.s.store.ConnectionForOrg(ctx, org.ID, req.GetId())
	if err != nil {
		return nil, err
	}
	if !canManageConnection(conn, org, currentUser(ctx)) {
		if conn.OrgID == nil {
			return nil, status.Error(codes.PermissionDenied, "only an instance administrator can remove the shared GitHub App")
		}
		return nil, status.Error(codes.PermissionDenied, "only an owner can remove this organization's connections to GitHub")
	}
	if err := c.s.store.DeleteConnection(sharedScope(ctx, conn), conn.ID); err != nil {
		return nil, err
	}
	return &farosv1.DeleteConnectionResponse{}, nil
}

func (c *codeProviderService) StartInstallation(ctx context.Context, req *farosv1.StartInstallationRequest) (*farosv1.StartInstallationResponse, error) {
	org, err := c.s.orgAccess(ctx, req.GetOrg(), store.RoleAdmin)
	if err != nil {
		return nil, err
	}
	conn, err := c.s.store.ConnectionForOrg(ctx, org.ID, req.GetConnectionId())
	if err != nil {
		return nil, err
	}
	if conn.Kind != store.KindGitHub || conn.Slug == "" {
		return nil, status.Error(codes.FailedPrecondition, "this connection cannot be installed")
	}
	state, err := c.s.store.CreateSetup(ctx, store.Setup{
		Purpose:      store.SetupInstall,
		OrgID:        org.ID,
		UserID:       currentUser(ctx).ID,
		ConnectionID: &conn.ID,
	}, installSetupTTL)
	if err != nil {
		return nil, err
	}
	return &farosv1.StartInstallationResponse{
		Url: conn.BaseURL + "/apps/" + url.PathEscape(conn.Slug) + "/installations/new?state=" + url.QueryEscape(state),
	}, nil
}

func (c *codeProviderService) ListInstallations(ctx context.Context, req *farosv1.ListInstallationsRequest) (*farosv1.ListInstallationsResponse, error) {
	org, err := c.s.orgAccess(ctx, req.GetOrg(), store.RoleMember)
	if err != nil {
		return nil, err
	}
	insts, err := c.s.store.ListInstallations(ctx, org.ID)
	if err != nil {
		return nil, err
	}
	resp := &farosv1.ListInstallationsResponse{}
	for _, i := range insts {
		resp.Installations = append(resp.Installations, installationPB(i))
	}
	return resp, nil
}

func (c *codeProviderService) SyncInstallation(ctx context.Context, req *farosv1.SyncInstallationRequest) (*farosv1.Installation, error) {
	org, err := c.s.orgAccess(ctx, req.GetOrg(), store.RoleAdmin)
	if err != nil {
		return nil, err
	}
	inst, err := c.s.store.GetInstallation(ctx, org.ID, req.GetId())
	if err != nil {
		return nil, err
	}
	conn, err := c.s.store.Connection(ctx, inst.ConnectionID)
	if err != nil {
		return nil, err
	}
	if conn.Kind != store.KindGitHub {
		return nil, status.Error(codes.FailedPrecondition, "GitHub does not list what a user connection may review; its repositories are added by hand")
	}
	updated, err := c.s.syncInstallation(ctx, conn, org.ID, inst.ExternalID)
	if err != nil {
		var apiErr *gh.APIError
		if errors.As(err, &apiErr) && apiErr.Status == http.StatusNotFound {
			return nil, status.Error(codes.FailedPrecondition, "the app is no longer installed on this account at GitHub; disconnect it here")
		}
		return nil, githubError(err)
	}
	return installationPB(updated), nil
}

func (c *codeProviderService) DeleteInstallation(ctx context.Context, req *farosv1.DeleteInstallationRequest) (*farosv1.DeleteInstallationResponse, error) {
	org, err := c.s.orgAccess(ctx, req.GetOrg(), store.RoleAdmin)
	if err != nil {
		return nil, err
	}
	if err := c.s.store.DeleteInstallation(ctx, org.ID, req.GetId()); err != nil {
		return nil, err
	}
	return &farosv1.DeleteInstallationResponse{}, nil
}

func (c *codeProviderService) ListRepositories(ctx context.Context, req *farosv1.ListRepositoriesRequest) (*farosv1.ListRepositoriesResponse, error) {
	org, err := c.s.orgAccess(ctx, req.GetOrg(), store.RoleMember)
	if err != nil {
		return nil, err
	}
	repos, err := c.s.store.ListRepositories(ctx, org.ID)
	if err != nil {
		return nil, err
	}
	counts, err := c.s.store.OpenItemCounts(ctx, org.ID)
	if err != nil {
		return nil, err
	}
	resp := &farosv1.ListRepositoriesResponse{}
	for _, r := range repos {
		pb := repositoryPB(r)
		pb.OpenIssues = int32(counts[r.ID][store.ItemIssue])
		pb.OpenPullRequests = int32(counts[r.ID][store.ItemPull])
		resp.Repositories = append(resp.Repositories, pb)
	}
	return resp, nil
}

func (c *codeProviderService) UpdateRepository(ctx context.Context, req *farosv1.UpdateRepositoryRequest) (*farosv1.Repository, error) {
	org, err := c.s.orgAccess(ctx, req.GetOrg(), store.RoleAdmin)
	if err != nil {
		return nil, err
	}
	repo, err := c.s.store.GetRepository(ctx, org.ID, req.GetId())
	if err != nil {
		return nil, err
	}
	if req.GetAutoReview() && repo.Manual() {
		// Nothing tells the server about a pull request there: it only reads
		// the comments.
		return nil, status.Error(codes.FailedPrecondition, "automatic reviews need a GitHub App; a repository added by hand is reviewed when asked")
	}
	if req.Enabled != nil {
		if repo, err = c.s.store.SetRepositoryEnabled(ctx, org.ID, repo.ID, req.GetEnabled()); err != nil {
			return nil, err
		}
	}
	if req.AutoReview != nil && !repo.Manual() {
		if repo, err = c.s.store.SetRepositoryAutoReview(ctx, org.ID, repo.ID, req.GetAutoReview()); err != nil {
			return nil, err
		}
	}
	if req.FollowUpIssues != nil {
		if repo, err = c.s.store.SetRepositoryFollowUpIssues(ctx, org.ID, repo.ID, req.GetFollowUpIssues()); err != nil {
			return nil, err
		}
	}
	if req.ItemsTracked != nil {
		if repo, err = c.s.store.SetRepositoryItemsTracked(ctx, org.ID, repo.ID, req.GetItemsTracked()); err != nil {
			return nil, err
		}
	}
	return repositoryPB(repo), nil
}

func (c *codeProviderService) ListWebhookDeliveries(ctx context.Context, req *farosv1.ListWebhookDeliveriesRequest) (*farosv1.ListWebhookDeliveriesResponse, error) {
	org, err := c.s.orgAccess(ctx, req.GetOrg(), store.RoleMember)
	if err != nil {
		return nil, err
	}
	deliveries, err := c.s.store.ListDeliveries(ctx, org.ID, deliveryLimit)
	if err != nil {
		return nil, err
	}
	resp := &farosv1.ListWebhookDeliveriesResponse{}
	for _, d := range deliveries {
		st := farosv1.WebhookDelivery_STATUS_IGNORED
		switch d.Status {
		case store.DeliveryProcessed:
			st = farosv1.WebhookDelivery_STATUS_PROCESSED
		case store.DeliveryFailed:
			st = farosv1.WebhookDelivery_STATUS_FAILED
		}
		resp.Deliveries = append(resp.Deliveries, &farosv1.WebhookDelivery{
			Id:           d.ID,
			ConnectionId: d.ConnectionID,
			Kind:         kindPB(d.Kind),
			Event:        d.Event,
			Action:       d.Action,
			Repository:   d.Repository,
			Status:       st,
			Detail:       d.Detail,
			ReceivedAt:   ts(d.ReceivedAt),
		})
	}
	return resp, nil
}

// ---- browser callbacks from GitHub ----

// sessionUser returns the signed-in user of a browser request, or nil.
func (s *Server) sessionUser(r *http.Request) *store.User {
	cookie, err := r.Cookie(sessionCookie)
	if err != nil {
		return nil
	}
	user, err := s.store.UserBySession(r.Context(), cookie.Value)
	if err != nil {
		return nil
	}
	return user
}

// backTo sends the browser to a UI page with a one-shot notice in the query.
func backTo(w http.ResponseWriter, r *http.Request, orgSlug, page, key, value string) {
	http.Redirect(w, r, "/orgs/"+url.PathEscape(orgSlug)+"/"+page+"?"+url.Values{key: {value}}.Encode(), http.StatusFound)
}

// beginCallback validates the state of a returning flow. On failure it has
// already written the response and returns nil.
func (s *Server) beginCallback(w http.ResponseWriter, r *http.Request, purpose string) (*store.Setup, *store.User) {
	state := r.URL.Query().Get("state")
	if state == "" {
		http.Error(w, "This page completes a setup started in faros. Start again from the GitHub Apps page.", http.StatusBadRequest)
		return nil, nil
	}
	setup, err := s.store.PeekSetup(r.Context(), state, purpose)
	if err != nil {
		http.Error(w, "This setup link has expired or was already used. Start again from the GitHub Apps page.", http.StatusBadRequest)
		return nil, nil
	}
	user := s.sessionUser(r)
	if user == nil {
		// Come back here after signing in; the state is still valid.
		http.Redirect(w, r, "/login?redirect="+url.QueryEscape(r.URL.RequestURI()), http.StatusFound)
		return nil, nil
	}
	// Spending the state is what ties the flow to the user who started it
	// and makes the link single-use.
	if err := s.store.ConsumeSetup(r.Context(), state, purpose, user.ID); err != nil {
		http.Error(w, "This setup was started by a different user. Start again from the GitHub Apps page.", http.StatusForbidden)
		return nil, nil
	}
	return setup, user
}

// handleGitHubManifestCallback finishes creating a GitHub App: GitHub sends
// the user back with a code that is exchanged for the app's credentials.
func (s *Server) handleGitHubManifestCallback(w http.ResponseWriter, r *http.Request) {
	setup, user := s.beginCallback(w, r, store.SetupManifest)
	if setup == nil {
		return
	}
	fail := func(msg string, err error) {
		s.log.Error("GitHub App creation failed", "org", setup.OrgSlug, "error", err)
		backTo(w, r, setup.OrgSlug, "github-apps", "error", msg)
	}
	if s.box == nil {
		fail("The server has no encryption key, so the app's credentials cannot be stored.", errors.New("no encryption key"))
		return
	}
	created, err := gh.ConvertManifest(r.Context(), setup.APIURL, r.URL.Query().Get("code"))
	if err != nil {
		fail("GitHub did not hand over the new app's credentials. Delete the app on GitHub and try again.", err)
		return
	}
	id, err := s.store.NewID(r.Context())
	if err != nil {
		fail("Could not store the app.", err)
		return
	}
	conn := &store.Connection{
		ID:               id,
		Kind:             store.KindGitHub,
		Name:             created.Name,
		BaseURL:          setup.BaseURL,
		APIURL:           setup.APIURL,
		ExternalID:       strconv.FormatInt(created.ID, 10),
		Slug:             created.Slug,
		OwnerLogin:       created.Owner.Login,
		HTMLURL:          created.HTMLURL,
		ClientID:         created.ClientID,
		EncClientSecret:  s.box.Seal([]byte(created.ClientSecret), secretLabel(id, "client_secret")),
		EncPrivateKey:    s.box.Seal([]byte(created.PEM), secretLabel(id, "private_key")),
		EncWebhookSecret: s.box.Seal([]byte(created.WebhookSecret), secretLabel(id, "webhook_secret")),
		WebhooksActive:   s.webhooksActive,
		CreatedBy:        &user.ID,
	}
	if !setup.InstanceWide {
		conn.OrgID = &setup.OrgID
	}
	if _, err := s.store.InsertConnection(r.Context(), conn); err != nil {
		if errors.Is(err, store.ErrConflict) {
			fail("This instance already has a shared GitHub App. Delete the one just created on GitHub.", err)
			return
		}
		fail("Could not store the app. Delete the one just created on GitHub and try again.", err)
		return
	}
	s.log.Info("GitHub App connected", "app", created.Slug, "org", setup.OrgSlug, "instance_wide", setup.InstanceWide)
	backTo(w, r, setup.OrgSlug, "github-apps", "created", "1")
}

// handleGitHubInstalled finishes an installation. GitHub sends the user back
// with the installation ID and an OAuth code for the installing user. The
// installation ID alone proves nothing, since anyone can put any number in
// the URL, so the code is used to ask GitHub whether this user can actually
// see that installation before it is bound to the org.
func (s *Server) handleGitHubInstalled(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if q.Get("state") == "" && q.Get("setup_action") == "update" {
		// Repository access was changed from GitHub's own settings page.
		// The webhook carries the change; there is nothing to bind.
		http.Redirect(w, r, "/", http.StatusFound)
		return
	}
	setup, _ := s.beginCallback(w, r, store.SetupInstall)
	if setup == nil {
		return
	}
	fail := func(msg string, err error) {
		s.log.Warn("GitHub installation not bound", "org", setup.OrgSlug, "error", err)
		backTo(w, r, setup.OrgSlug, "repositories", "error", msg)
	}
	if q.Get("setup_action") == "request" {
		backTo(w, r, setup.OrgSlug, "repositories", "requested", "1")
		return
	}
	installationID := q.Get("installation_id")
	if _, err := strconv.ParseInt(installationID, 10, 64); err != nil || setup.ConnectionID == nil {
		fail("GitHub did not report which installation was created.", errors.New("missing installation_id"))
		return
	}
	conn, err := s.store.Connection(r.Context(), *setup.ConnectionID)
	if err != nil {
		fail("The GitHub App was removed from faros in the meantime.", err)
		return
	}
	app, err := s.githubApp(conn)
	if err != nil {
		fail("The server could not read the app's credentials.", err)
		return
	}
	if q.Get("code") == "" {
		// An app created here always sends one. An app connected from its
		// credentials does only when it is set up to.
		fail("GitHub did not say who installed the app. In the app's settings on GitHub, switch on \"Request user authorization (OAuth) during installation\" and set the callback URL to "+
			s.cfg.ExternalURL+githubInstallCallback+", then use Install on GitHub again.", errors.New("no OAuth code on install callback"))
		return
	}
	userToken, err := app.ExchangeUserCode(r.Context(), q.Get("code"))
	if err != nil {
		fail("GitHub did not confirm your identity for this installation. Try installing again.", err)
		return
	}
	ok, err := app.UserCanAccessInstallation(r.Context(), userToken, installationID)
	if err != nil {
		fail("Could not check the installation with GitHub. Try again.", err)
		return
	}
	if !ok {
		fail("Your GitHub account does not have access to that installation.", errors.New("user cannot access installation"))
		return
	}
	if _, err := s.syncInstallation(r.Context(), conn, setup.OrgID, installationID); err != nil {
		if errors.Is(err, store.ErrConflict) {
			fail("That GitHub account is already connected to another organization here. Disconnect it there first.", err)
			return
		}
		fail("The app was installed, but its repositories could not be read. Use Sync on the GitHub Apps page.", err)
		return
	}
	backTo(w, r, setup.OrgSlug, "repositories", "installed", "1")
}

// ---- webhooks ----

// handleGitHubWebhook receives every webhook for every GitHub App connected
// to this server. The app is identified by a header, then the signature is
// checked with that app's secret before anything in the body is trusted.
func (s *Server) handleGitHubWebhook(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxWebhookBody))
	if err != nil {
		http.Error(w, "body too large or unreadable", http.StatusRequestEntityTooLarge)
		return
	}
	appID := r.Header.Get(gh.HeaderTargetID)
	deliveryID := r.Header.Get(gh.HeaderDelivery)
	eventName := r.Header.Get(gh.HeaderEvent)
	if appID == "" || deliveryID == "" || eventName == "" {
		http.Error(w, "missing GitHub delivery headers", http.StatusBadRequest)
		return
	}
	// Unknown app and bad signature answer alike, so the endpoint does not
	// reveal which app IDs are connected.
	reject := func() { http.Error(w, "signature verification failed", http.StatusUnauthorized) }
	if s.box == nil {
		reject()
		return
	}
	conn, err := s.store.ConnectionByExternalID(r.Context(), store.KindGitHub, appID)
	if err != nil {
		reject()
		return
	}
	secret, err := s.box.Open(conn.EncWebhookSecret, secretLabel(conn.ID, "webhook_secret"))
	if err != nil || !gh.VerifySignature(secret, body, r.Header.Get(gh.HeaderSignature)) {
		reject()
		return
	}

	if seen, err := s.store.DeliverySeen(r.Context(), conn.ID, deliveryID); err == nil && seen {
		fmt.Fprintln(w, "duplicate delivery ignored")
		return
	}

	delivery := &store.Delivery{ConnectionID: conn.ID, DeliveryID: deliveryID, Event: eventName}
	event, err := gh.ParseEvent(body)
	if err != nil {
		delivery.Status, delivery.Detail = store.DeliveryFailed, "the payload could not be read"
	} else {
		delivery.Action = event.Action
		if event.Repository != nil {
			delivery.Repository = event.Repository.FullName
		}
		// GitHub waits 10 seconds for an answer. Processing does a few API
		// calls at most; it must not be cut short by the request ending.
		ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 30*time.Second)
		defer cancel()
		s.processGitHubEvent(ctx, conn, eventName, event, delivery)
	}
	if err := s.store.RecordDelivery(r.Context(), delivery); err != nil && !errors.Is(err, store.ErrConflict) {
		s.log.Error("could not record webhook delivery", "delivery", deliveryID, "error", err)
	}
	w.WriteHeader(http.StatusAccepted)
	fmt.Fprintln(w, delivery.Status+": "+delivery.Detail)
}

// processGitHubEvent acts on a verified event and fills in the delivery's
// org, status and detail.
func (s *Server) processGitHubEvent(ctx context.Context, conn *store.Connection, name string, event *gh.Event, d *store.Delivery) {
	ignore := func(detail string) { d.Status, d.Detail = store.DeliveryIgnored, detail }
	done := func(detail string) { d.Status, d.Detail = store.DeliveryProcessed, detail }
	failed := func(detail string, err error) {
		d.Status, d.Detail = store.DeliveryFailed, detail
		s.log.Error("webhook processing failed", "event", name, "action", event.Action, "delivery", d.DeliveryID, "error", err)
	}

	if name == "ping" {
		ignore("ping")
		return
	}
	if event.Installation == nil {
		ignore("not tied to an installation")
		return
	}
	externalID := strconv.FormatInt(event.Installation.ID, 10)
	inst, err := s.store.InstallationByExternalID(ctx, conn.ID, externalID)
	if errors.Is(err, store.ErrNotFound) {
		// Installations are bound by the browser flow, which proves who owns
		// them. A webhook alone never binds one.
		ignore("the installation is not connected to an organization here")
		return
	}
	if err != nil {
		failed("could not look up the installation", err)
		return
	}
	d.OrgID = &inst.OrgID

	switch name {
	case "installation":
		switch event.Action {
		case "deleted":
			if err := s.store.DeleteInstallation(ctx, inst.OrgID, inst.ID); err != nil {
				failed("could not remove the installation", err)
				return
			}
			done("the app was uninstalled from " + inst.AccountName + "; its repositories were removed")
		case "suspend", "unsuspend", "created", "new_permissions_accepted":
			if _, err := s.syncInstallation(ctx, conn, inst.OrgID, externalID); err != nil {
				failed("could not refresh the installation from GitHub", err)
				return
			}
			done("installation refreshed")
		default:
			ignore("no action needed")
		}
	case "installation_repositories":
		if _, err := s.syncInstallation(ctx, conn, inst.OrgID, externalID); err != nil {
			failed("could not refresh the repository list from GitHub", err)
			return
		}
		done("repository list updated")
	case "pull_request":
		if event.Repository == nil || event.PullRequest == nil {
			ignore("incomplete pull request event")
			return
		}
		status, detail, err := s.queueFromWebhook(ctx, inst, event)
		if err != nil {
			failed("could not queue the review", err)
			return
		}
		d.Status, d.Detail = status, detail
	case "issue_comment", "pull_request_review_comment":
		status, detail, err := s.queueFromComment(ctx, inst, event, name == "pull_request_review_comment")
		if err != nil {
			failed("could not queue the review", err)
			return
		}
		d.Status, d.Detail = status, detail
	default:
		ignore("no handler for this event yet")
	}
}
