package server

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	farosv1 "github.com/faros-dev/faros/api/gen/faros/v1"
	"github.com/faros-dev/faros/pkg/store"
	"github.com/faros-dev/faros/pkg/version"
)

const (
	cliLoginTTL          = 10 * time.Minute
	registrationTokenTTL = time.Hour
	maxRunnerParallel    = 64

	// maxOrgConcurrentRuns caps what an org can set for itself. Reviews run
	// on the org's own runners, so this protects the control plane, not
	// anyone's compute.
	maxOrgConcurrentRuns   = 20
	minQueueTimeoutSeconds = 5 * 60
	maxQueueTimeoutSeconds = 7 * 24 * 60 * 60
)

func ts(t time.Time) *timestamppb.Timestamp { return timestamppb.New(t) }

func tsPtr(t *time.Time) *timestamppb.Timestamp {
	if t == nil {
		return nil
	}
	return timestamppb.New(*t)
}

func userPB(u *store.User) *farosv1.User {
	return &farosv1.User{
		Id:            u.ID,
		Login:         u.Login,
		Name:          u.Name,
		Email:         u.Email,
		AvatarUrl:     u.AvatarURL,
		InstanceAdmin: u.InstanceAdmin,
		CreatedAt:     ts(u.CreatedAt),
	}
}

func rolePB(r store.Role) farosv1.Role {
	switch r {
	case store.RoleOwner:
		return farosv1.Role_ROLE_OWNER
	case store.RoleAdmin:
		return farosv1.Role_ROLE_ADMIN
	case store.RoleMember:
		return farosv1.Role_ROLE_MEMBER
	}
	return farosv1.Role_ROLE_UNSPECIFIED
}

func roleFromPB(r farosv1.Role) (store.Role, error) {
	switch r {
	case farosv1.Role_ROLE_OWNER:
		return store.RoleOwner, nil
	case farosv1.Role_ROLE_ADMIN:
		return store.RoleAdmin, nil
	case farosv1.Role_ROLE_MEMBER:
		return store.RoleMember, nil
	}
	return "", status.Error(codes.InvalidArgument, "role must be ROLE_MEMBER, ROLE_ADMIN or ROLE_OWNER")
}

func orgPB(o *store.Org) *farosv1.Org {
	return &farosv1.Org{
		Id:                     o.ID,
		Slug:                   o.Slug,
		Name:                   o.Name,
		Personal:               o.Personal,
		Role:                   rolePB(o.Role),
		MaxConcurrentRuns:      o.MaxConcurrentRuns,
		CreatedAt:              ts(o.CreatedAt),
		QueueTimeoutSeconds:    o.QueueTimeoutSeconds,
		MaxConcurrentRunsLimit: maxOrgConcurrentRuns,
		TrustedForkLogins:      trustedForkLoginsPB(o.TrustedForkAuthors),
	}
}

func memberPB(m *store.Member) *farosv1.Member {
	return &farosv1.Member{User: userPB(&m.User), Role: rolePB(m.Role), JoinedAt: ts(m.JoinedAt)}
}

func runnerPB(r *store.Runner) *farosv1.Runner {
	st := farosv1.Runner_STATUS_OFFLINE
	switch {
	case !r.Registered:
		st = farosv1.Runner_STATUS_PENDING
	case r.Online():
		st = farosv1.Runner_STATUS_ONLINE
	}
	return &farosv1.Runner{
		Id:                    r.ID,
		Name:                  r.Name,
		Labels:                r.Labels,
		MaxParallel:           r.MaxParallel,
		Status:                st,
		Hostname:              r.Hostname,
		Harnesses:             r.Harnesses,
		Version:               r.Version,
		DeepDive:              r.DeepDive,
		ModelCredentialId:     deref(r.ModelCredentialID),
		LastSeenAt:            tsPtr(r.LastSeenAt),
		CreatedAt:             ts(r.CreatedAt),
		RegistrationExpiresAt: tsPtr(r.RegistrationExpiresAt),
	}
}

// orgAccess loads an org the caller belongs to and checks their role. A caller
// who is not a member gets NotFound, the same as for an org that does not
// exist.
func (s *Server) orgAccess(ctx context.Context, slug string, min store.Role) (*store.Org, error) {
	// The interceptor has already resolved the organization the request names
	// and confined the database to it. Using anything else here would run the
	// handler for one organization under another's scope.
	scoped, _ := ctx.Value(scopedOrgKey{}).(*scopedOrg)
	if scoped == nil || scoped.requested != slug {
		if slug == "" {
			return nil, status.Error(codes.InvalidArgument, "org is required")
		}
		return nil, status.Errorf(codes.Internal, "the request was not scoped to organization %q", slug)
	}
	org := scoped.org
	if !org.Role.AtLeast(min) {
		return nil, status.Errorf(codes.PermissionDenied, "this requires the %s role in %s", min, slug)
	}
	return org, nil
}

// ---- AuthService ----

type authService struct {
	farosv1.UnimplementedAuthServiceServer
	s *Server
}

func (a *authService) GetAuthConfig(ctx context.Context, _ *farosv1.GetAuthConfigRequest) (*farosv1.AuthConfig, error) {
	cfg := &farosv1.AuthConfig{DevLoginEnabled: a.s.cfg.Dev}
	if a.s.githubSignIn(ctx) != nil {
		cfg.IdentityProviders = append(cfg.IdentityProviders, &farosv1.IdentityProvider{
			Id:               providerGitHub,
			CodeProviderKind: farosv1.CodeProviderKind_CODE_PROVIDER_KIND_GITHUB,
			DisplayName:      "GitHub",
			LoginPath:        "/auth/" + providerGitHub + "/login",
		})
	}
	if a.s.oidc != nil {
		cfg.IdentityProviders = append(cfg.IdentityProviders, &farosv1.IdentityProvider{
			Id:          providerOIDC,
			DisplayName: a.s.cfg.OIDCName,
			LoginPath:   "/auth/" + providerOIDC + "/login",
		})
	}
	return cfg, nil
}

func (a *authService) GetCurrentUser(ctx context.Context, _ *farosv1.GetCurrentUserRequest) (*farosv1.User, error) {
	u := userPB(currentUser(ctx))
	admin, err := a.s.isPlatformAdmin(ctx, currentUser(ctx))
	if err != nil {
		return nil, err
	}
	u.PlatformAdmin = admin
	return u, nil
}

func (a *authService) Logout(ctx context.Context, _ *farosv1.LogoutRequest) (*farosv1.LogoutResponse, error) {
	id := identityFrom(ctx)
	if id.session == "" {
		return nil, status.Error(codes.FailedPrecondition, "not a browser session; revoke the API token instead")
	}
	if err := a.s.store.DeleteSession(ctx, id.session); err != nil {
		return nil, err
	}
	// The gateway turns this into a Set-Cookie header that clears the cookie.
	_ = grpc.SetHeader(ctx, metadata.Pairs("set-cookie", a.s.sessionCookie("", -1).String()))
	return &farosv1.LogoutResponse{}, nil
}

func (a *authService) ListAPITokens(ctx context.Context, _ *farosv1.ListAPITokensRequest) (*farosv1.ListAPITokensResponse, error) {
	tokens, err := a.s.store.ListAPITokens(ctx, currentUser(ctx).ID)
	if err != nil {
		return nil, err
	}
	resp := &farosv1.ListAPITokensResponse{}
	for _, t := range tokens {
		resp.Tokens = append(resp.Tokens, &farosv1.APIToken{
			Id: t.ID, Name: t.Name, CreatedAt: ts(t.CreatedAt), LastUsedAt: tsPtr(t.LastUsedAt),
		})
	}
	return resp, nil
}

func (a *authService) DeleteAPIToken(ctx context.Context, req *farosv1.DeleteAPITokenRequest) (*farosv1.DeleteAPITokenResponse, error) {
	if err := a.s.store.DeleteAPIToken(ctx, currentUser(ctx).ID, req.GetId()); err != nil {
		return nil, err
	}
	return &farosv1.DeleteAPITokenResponse{}, nil
}

func cliLoginPB(l *store.CLILogin) *farosv1.CLILogin {
	return &farosv1.CLILogin{
		UserCode:    l.UserCode,
		MachineName: l.MachineName,
		Approved:    l.Approved,
		ExpiresAt:   ts(l.ExpiresAt),
	}
}

func (a *authService) CreateCLILogin(ctx context.Context, req *farosv1.CreateCLILoginRequest) (*farosv1.CreateCLILoginResponse, error) {
	machine := strings.TrimSpace(req.GetMachineName())
	if len(machine) > 100 {
		machine = machine[:100]
	}
	login, pollToken, err := a.s.store.CreateCLILogin(ctx, machine, cliLoginTTL)
	if err != nil {
		return nil, err
	}
	return &farosv1.CreateCLILoginResponse{
		UserCode:        login.UserCode,
		PollToken:       pollToken,
		VerificationUrl: fmt.Sprintf("%s/cli/login?code=%s", a.s.cfg.ExternalURL, login.UserCode),
		ExpiresAt:       ts(login.ExpiresAt),
	}, nil
}

func normalizeUserCode(code string) string { return strings.ToUpper(strings.TrimSpace(code)) }

func (a *authService) GetCLILogin(ctx context.Context, req *farosv1.GetCLILoginRequest) (*farosv1.CLILogin, error) {
	login, err := a.s.store.GetCLILogin(ctx, normalizeUserCode(req.GetUserCode()))
	if errors.Is(err, store.ErrNotFound) {
		return nil, status.Error(codes.NotFound, "this code is unknown or has expired; run `faros login` again")
	}
	if err != nil {
		return nil, err
	}
	return cliLoginPB(login), nil
}

func (a *authService) ApproveCLILogin(ctx context.Context, req *farosv1.ApproveCLILoginRequest) (*farosv1.CLILogin, error) {
	login, err := a.s.store.ApproveCLILogin(ctx, normalizeUserCode(req.GetUserCode()), currentUser(ctx).ID)
	if errors.Is(err, store.ErrNotFound) {
		return nil, status.Error(codes.NotFound, "this code is unknown, expired or already approved")
	}
	if err != nil {
		return nil, err
	}
	return cliLoginPB(login), nil
}

func (a *authService) PollCLILogin(ctx context.Context, req *farosv1.PollCLILoginRequest) (*farosv1.PollCLILoginResponse, error) {
	st, token, user, err := a.s.store.PollCLILogin(ctx, req.GetPollToken())
	if errors.Is(err, store.ErrNotFound) {
		return nil, status.Error(codes.NotFound, "unknown login request")
	}
	if err != nil {
		return nil, err
	}
	switch st {
	case store.CLIPollApproved:
		return &farosv1.PollCLILoginResponse{
			Status: farosv1.PollCLILoginResponse_STATUS_APPROVED, ApiToken: token, User: userPB(user),
		}, nil
	case store.CLIPollExpired:
		return &farosv1.PollCLILoginResponse{Status: farosv1.PollCLILoginResponse_STATUS_EXPIRED}, nil
	}
	return &farosv1.PollCLILoginResponse{Status: farosv1.PollCLILoginResponse_STATUS_PENDING}, nil
}

// ---- OrgService ----

type orgService struct {
	farosv1.UnimplementedOrgServiceServer
	s *Server
}

func (o *orgService) ListOrgs(ctx context.Context, _ *farosv1.ListOrgsRequest) (*farosv1.ListOrgsResponse, error) {
	orgs, err := o.s.store.ListOrgs(ctx, currentUser(ctx).ID)
	if err != nil {
		return nil, err
	}
	resp := &farosv1.ListOrgsResponse{}
	for _, org := range orgs {
		resp.Orgs = append(resp.Orgs, orgPB(org))
	}
	return resp, nil
}

func (o *orgService) CreateOrg(ctx context.Context, req *farosv1.CreateOrgRequest) (*farosv1.Org, error) {
	slug := strings.TrimSpace(req.GetSlug())
	if !store.ValidSlug(slug) {
		return nil, status.Error(codes.InvalidArgument, "slug must be 1-40 lowercase letters, digits and dashes, and cannot be \"new\"")
	}
	name := strings.TrimSpace(req.GetName())
	if name == "" {
		name = slug
	}
	if len(name) > 100 {
		return nil, status.Error(codes.InvalidArgument, "name must be at most 100 characters")
	}
	org, err := o.s.store.CreateOrg(ctx, slug, name, currentUser(ctx).ID)
	if errors.Is(err, store.ErrConflict) {
		return nil, status.Errorf(codes.AlreadyExists, "the slug %q is taken", slug)
	}
	if err != nil {
		return nil, err
	}
	return orgPB(org), nil
}

func (o *orgService) GetOrg(ctx context.Context, req *farosv1.GetOrgRequest) (*farosv1.Org, error) {
	org, err := o.s.orgAccess(ctx, req.GetOrg(), store.RoleMember)
	if err != nil {
		return nil, err
	}
	return orgPB(org), nil
}

func (o *orgService) UpdateOrg(ctx context.Context, req *farosv1.UpdateOrgRequest) (*farosv1.Org, error) {
	org, err := o.s.orgAccess(ctx, req.GetOrg(), store.RoleOwner)
	if err != nil {
		return nil, err
	}
	name := strings.TrimSpace(req.GetName())
	if name == "" || len(name) > 100 {
		return nil, status.Error(codes.InvalidArgument, "name must be 1-100 characters")
	}
	if n := req.GetMaxConcurrentRuns(); n < 1 || n > maxOrgConcurrentRuns {
		return nil, status.Errorf(codes.InvalidArgument, "max_concurrent_runs must be between 1 and %d", maxOrgConcurrentRuns)
	}
	if t := req.GetQueueTimeoutSeconds(); t < minQueueTimeoutSeconds || t > maxQueueTimeoutSeconds {
		return nil, status.Error(codes.InvalidArgument, "queue timeout must be between 5 minutes and 7 days")
	}
	authors, err := o.s.trustedForkAuthors(ctx, org, req.GetTrustedForkLogins())
	if err != nil {
		return nil, err
	}
	updated, err := o.s.store.UpdateOrg(ctx, org.ID, currentUser(ctx).ID, name, req.GetMaxConcurrentRuns(), req.GetQueueTimeoutSeconds(), authors)
	if err != nil {
		return nil, err
	}
	// A higher limit may let waiting reviews start.
	o.s.wakeDispatcher()
	return orgPB(updated), nil
}

func (o *orgService) DeleteOrg(ctx context.Context, req *farosv1.DeleteOrgRequest) (*farosv1.DeleteOrgResponse, error) {
	org, err := o.s.orgAccess(ctx, req.GetOrg(), store.RoleOwner)
	if err != nil {
		return nil, err
	}
	if req.GetConfirmSlug() != org.Slug {
		return nil, status.Error(codes.InvalidArgument, "confirm_slug must equal the organization's slug")
	}
	runnerIDs, runIDs, err := o.s.store.DeleteOrg(ctx, org.ID)
	if errors.Is(err, store.ErrConflict) {
		return nil, status.Error(codes.FailedPrecondition, "a personal organization cannot be deleted")
	}
	if err != nil {
		return nil, err
	}
	// The rows are gone; now stop what was running on their behalf.
	for _, id := range runIDs {
		o.s.runs.stop(id)
	}
	for _, id := range runnerIDs {
		o.s.tunnels.drop(id)
	}
	o.s.log.Info("organization deleted", "org", org.Slug, "by", currentUser(ctx).Login)
	return &farosv1.DeleteOrgResponse{}, nil
}

func (o *orgService) ListMembers(ctx context.Context, req *farosv1.ListMembersRequest) (*farosv1.ListMembersResponse, error) {
	org, err := o.s.orgAccess(ctx, req.GetOrg(), store.RoleMember)
	if err != nil {
		return nil, err
	}
	members, err := o.s.store.ListMembers(ctx, org.ID)
	if err != nil {
		return nil, err
	}
	resp := &farosv1.ListMembersResponse{}
	for _, m := range members {
		resp.Members = append(resp.Members, memberPB(m))
	}
	return resp, nil
}

func (o *orgService) AddMember(ctx context.Context, req *farosv1.AddMemberRequest) (*farosv1.Member, error) {
	org, err := o.s.orgAccess(ctx, req.GetOrg(), store.RoleOwner)
	if err != nil {
		return nil, err
	}
	role, err := roleFromPB(req.GetRole())
	if err != nil {
		return nil, err
	}
	login := strings.TrimPrefix(strings.TrimSpace(req.GetLogin()), "@")
	user, err := o.s.store.UserByLogin(ctx, login)
	if errors.Is(err, store.ErrNotFound) {
		return nil, status.Errorf(codes.NotFound, "no user %q has signed in to this instance yet", login)
	}
	if err != nil {
		return nil, err
	}
	m, err := o.s.store.AddMember(ctx, org.ID, user.ID, role)
	if errors.Is(err, store.ErrConflict) {
		return nil, status.Errorf(codes.AlreadyExists, "%s is already a member", login)
	}
	if err != nil {
		return nil, err
	}
	return memberPB(m), nil
}

func (o *orgService) UpdateMember(ctx context.Context, req *farosv1.UpdateMemberRequest) (*farosv1.Member, error) {
	org, err := o.s.orgAccess(ctx, req.GetOrg(), store.RoleOwner)
	if err != nil {
		return nil, err
	}
	role, err := roleFromPB(req.GetRole())
	if err != nil {
		return nil, err
	}
	m, err := o.s.store.UpdateMemberRole(ctx, org.ID, req.GetUserId(), role)
	if err != nil {
		return nil, err
	}
	return memberPB(m), nil
}

func (o *orgService) RemoveMember(ctx context.Context, req *farosv1.RemoveMemberRequest) (*farosv1.RemoveMemberResponse, error) {
	// Owners can remove anyone; any member can remove themselves.
	min := store.RoleOwner
	if req.GetUserId() == currentUser(ctx).ID {
		min = store.RoleMember
	}
	org, err := o.s.orgAccess(ctx, req.GetOrg(), min)
	if err != nil {
		return nil, err
	}
	if err := o.s.store.RemoveMember(ctx, org.ID, req.GetUserId()); err != nil {
		return nil, err
	}
	return &farosv1.RemoveMemberResponse{}, nil
}

// ---- HarnessProviderService ----

type providerService struct {
	farosv1.UnimplementedHarnessProviderServiceServer
	s *Server
}

var (
	runnerNameRE = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,62}$`)
	labelRE      = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._:/=-]{0,62}$`)
)

// agentInstallCommand installs the same runner as a cluster agent.
func (p *providerService) agentInstallCommand(token string) string {
	return fmt.Sprintf("helm upgrade --install faros-agent oci://ghcr.io/faros-dev/charts/faros-agent \\\n"+
		"  --namespace faros-agent --create-namespace \\\n  --set server=%s \\\n  --set registrationToken=%s",
		p.s.cfg.ExternalURL, token)
}

func (p *providerService) startCommand(token string) string {
	return fmt.Sprintf("faros runner start --server %s --token %s", p.s.cfg.ExternalURL, token)
}

// serviceInstallCommand registers the same runner and leaves it running as a
// service of the user.
func (p *providerService) serviceInstallCommand(token string) string {
	return fmt.Sprintf("faros runner install --server %s --token %s", p.s.cfg.ExternalURL, token)
}

func (p *providerService) ListRunners(ctx context.Context, req *farosv1.ListRunnersRequest) (*farosv1.ListRunnersResponse, error) {
	org, err := p.s.orgAccess(ctx, req.GetOrg(), store.RoleMember)
	if err != nil {
		return nil, err
	}
	runners, err := p.s.store.ListRunners(ctx, org.ID)
	if err != nil {
		return nil, err
	}
	active, err := p.s.store.ActiveRunCounts(ctx, org.ID)
	if err != nil {
		return nil, err
	}
	resp := &farosv1.ListRunnersResponse{ServerVersion: version.Version, UpgradeCommand: p.s.runnerUpgradeCommand()}
	for _, r := range runners {
		pb := runnerPB(r)
		pb.UpgradeAvailable = olderVersion(r.Version, version.Version)
		pb.ActiveRuns = active[r.ID]
		resp.Runners = append(resp.Runners, pb)
	}
	return resp, nil
}

func (p *providerService) CreateRunner(ctx context.Context, req *farosv1.CreateRunnerRequest) (*farosv1.CreateRunnerResponse, error) {
	org, err := p.s.orgAccess(ctx, req.GetOrg(), store.RoleAdmin)
	if err != nil {
		return nil, err
	}
	name, labels, maxParallel, err := runnerSettings(req.GetName(), req.GetLabels(), req.GetMaxParallel())
	if err != nil {
		return nil, err
	}
	cred, err := p.runnerModelCredential(ctx, org.ID, req.GetModelCredentialId())
	if err != nil {
		return nil, err
	}
	r, token, err := p.s.store.CreateRunner(ctx, org.ID, name, labels, maxParallel, req.GetDeepDive(), cred, registrationTokenTTL)
	if errors.Is(err, store.ErrConflict) {
		return nil, status.Errorf(codes.AlreadyExists, "a runner named %q already exists in %s", name, org.Slug)
	}
	if err != nil {
		return nil, err
	}
	return &farosv1.CreateRunnerResponse{Runner: runnerPB(r), RegistrationToken: token, StartCommand: p.startCommand(token), AgentInstallCommand: p.agentInstallCommand(token), ServiceInstallCommand: p.serviceInstallCommand(token), InstallCommand: p.s.cliInstallCommand()}, nil
}

// runnerModelCredential checks the credential named for a runner. Empty means
// none, which leaves the runner on the organization's default.
func (p *providerService) runnerModelCredential(ctx context.Context, orgID, id string) (*string, error) {
	if id == "" {
		return nil, nil
	}
	if _, err := p.s.store.GetModelCredential(ctx, orgID, id); errors.Is(err, store.ErrNotFound) {
		return nil, status.Error(codes.InvalidArgument, "the selected model credential does not exist")
	} else if err != nil {
		return nil, err
	}
	return &id, nil
}

// runnerSettings validates what a user may set on a runner.
func runnerSettings(rawName string, rawLabels []string, maxParallel int32) (string, []string, int32, error) {
	name := strings.TrimSpace(rawName)
	if !runnerNameRE.MatchString(name) {
		return "", nil, 0, status.Error(codes.InvalidArgument, "name must be 1-63 letters, digits, dots, dashes or underscores, starting with a letter or digit")
	}
	var labels []string
	seen := map[string]bool{}
	for _, l := range rawLabels {
		l = strings.TrimSpace(l)
		if l == "" || seen[l] {
			continue
		}
		if !labelRE.MatchString(l) {
			return "", nil, 0, status.Errorf(codes.InvalidArgument, "invalid label %q", l)
		}
		seen[l] = true
		labels = append(labels, l)
	}
	if len(labels) > 20 {
		return "", nil, 0, status.Error(codes.InvalidArgument, "at most 20 labels")
	}
	if maxParallel == 0 {
		maxParallel = 1
	}
	if maxParallel < 1 || maxParallel > maxRunnerParallel {
		return "", nil, 0, status.Errorf(codes.InvalidArgument, "max_parallel must be between 1 and %d", maxRunnerParallel)
	}
	return name, labels, maxParallel, nil
}

func (p *providerService) UpdateRunner(ctx context.Context, req *farosv1.UpdateRunnerRequest) (*farosv1.Runner, error) {
	org, err := p.s.orgAccess(ctx, req.GetOrg(), store.RoleAdmin)
	if err != nil {
		return nil, err
	}
	name, labels, maxParallel, err := runnerSettings(req.GetName(), req.GetLabels(), req.GetMaxParallel())
	if err != nil {
		return nil, err
	}
	cred, err := p.runnerModelCredential(ctx, org.ID, req.GetModelCredentialId())
	if err != nil {
		return nil, err
	}
	r, err := p.s.store.UpdateRunner(ctx, org.ID, req.GetId(), name, labels, maxParallel, req.GetDeepDive(), cred)
	if errors.Is(err, store.ErrConflict) {
		return nil, status.Errorf(codes.AlreadyExists, "a runner named %q already exists in %s", name, org.Slug)
	}
	if err != nil {
		return nil, err
	}
	// More room or new labels may let a queued run start.
	p.s.wakeDispatcher()
	return runnerPB(r), nil
}

func (p *providerService) GetRunner(ctx context.Context, req *farosv1.GetRunnerRequest) (*farosv1.Runner, error) {
	org, err := p.s.orgAccess(ctx, req.GetOrg(), store.RoleMember)
	if err != nil {
		return nil, err
	}
	r, err := p.s.store.GetRunner(ctx, org.ID, req.GetId())
	if err != nil {
		return nil, err
	}
	return runnerPB(r), nil
}

func (p *providerService) RegenerateRunnerToken(ctx context.Context, req *farosv1.RegenerateRunnerTokenRequest) (*farosv1.CreateRunnerResponse, error) {
	org, err := p.s.orgAccess(ctx, req.GetOrg(), store.RoleAdmin)
	if err != nil {
		return nil, err
	}
	r, token, err := p.s.store.RegenerateRunnerToken(ctx, org.ID, req.GetId(), registrationTokenTTL)
	if errors.Is(err, store.ErrConflict) {
		return nil, status.Error(codes.FailedPrecondition, "this runner has already registered; delete it and create a new one to re-register")
	}
	if err != nil {
		return nil, err
	}
	return &farosv1.CreateRunnerResponse{Runner: runnerPB(r), RegistrationToken: token, StartCommand: p.startCommand(token), AgentInstallCommand: p.agentInstallCommand(token), ServiceInstallCommand: p.serviceInstallCommand(token), InstallCommand: p.s.cliInstallCommand()}, nil
}

func (p *providerService) DeleteRunner(ctx context.Context, req *farosv1.DeleteRunnerRequest) (*farosv1.DeleteRunnerResponse, error) {
	org, err := p.s.orgAccess(ctx, req.GetOrg(), store.RoleAdmin)
	if err != nil {
		return nil, err
	}
	if err := p.s.store.DeleteRunner(ctx, org.ID, req.GetId()); err != nil {
		return nil, err
	}
	p.s.tunnels.drop(req.GetId())
	return &farosv1.DeleteRunnerResponse{}, nil
}

// ---- RunnerRegistrationService ----

type registrationService struct {
	farosv1.UnimplementedRunnerRegistrationServiceServer
	s *Server
}

func (r *registrationService) Register(ctx context.Context, req *farosv1.RegisterRequest) (*farosv1.RegisterResponse, error) {
	runner, orgSlug, credential, err := r.s.store.RegisterRunner(ctx, req.GetRegistrationToken(), req.GetHostname(), req.GetVersion())
	if errors.Is(err, store.ErrNotFound) {
		return nil, status.Error(codes.Unauthenticated, "registration token is invalid, expired or already used; regenerate it in the UI")
	}
	if err != nil {
		return nil, err
	}
	r.s.log.Info("runner registered", "runner", runner.Name, "org", orgSlug, "hostname", req.GetHostname())
	return &farosv1.RegisterResponse{
		RunnerId:   runner.ID,
		Credential: credential,
		RunnerName: runner.Name,
		Org:        orgSlug,
	}, nil
}
