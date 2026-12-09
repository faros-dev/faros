package server

import (
	"context"
	"strings"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	farosv1 "github.com/faros-dev/faros/api/gen/faros/v1"
	"github.com/faros-dev/faros/pkg/store"
	"github.com/faros-dev/faros/pkg/version"
)

// The admin pages show the whole instance, across organizations: who signed
// up, what they connected, how much is run. Who may see them is not kept in
// the database but given to the server when it starts (--admin-users), so
// nothing done through the API, and no sign-in order, can grant it.
//
// An admin user is named either by login, "alice", which is the name the
// account has on this instance, or by the name a sign-in provider knows the
// account by, "github:alice". Logins are unique on the instance without
// regard to case, so a bare name is one account; but it is whichever account
// took the name first, from any enabled provider, and so is safe only while
// there is one provider that assigns names. The qualified form holds whatever
// login the account got here, and is the one to use when several providers
// are enabled.

// adminMethodPrefix is the gRPC service whose methods are for platform admins
// only and read across organizations.
const adminMethodPrefix = "/faros.v1.AdminService/"

// normalizeAdminUsers tidies the names the server was started with: no
// blanks, no leading @, lower case, each once.
func normalizeAdminUsers(in []string) []string {
	var out []string
	seen := map[string]bool{}
	for _, v := range in {
		for _, entry := range strings.Split(strings.ToLower(v), ",") {
			provider, login, qualified := strings.Cut(entry, ":")
			if !qualified {
				provider, login = "", provider
			}
			provider, login = strings.TrimSpace(provider), strings.TrimPrefix(strings.TrimSpace(login), "@")
			if login == "" || (qualified && provider == "") {
				continue
			}
			if qualified {
				login = provider + ":" + login
			}
			if !seen[login] {
				seen[login] = true
				out = append(out, login)
			}
		}
	}
	return out
}

// matchesAdminUser reports whether a user, who signs in through the given
// identities, is one of the admin users. A bare name is compared with the
// login the user has here, a provider-qualified one with the name that
// provider knows the user by; both without case, as GitHub's logins are.
func matchesAdminUser(adminUsers []string, u *store.User, identities []store.Identity) bool {
	if u == nil {
		return false
	}
	for _, entry := range adminUsers {
		provider, login, qualified := strings.Cut(entry, ":")
		if !qualified {
			if strings.EqualFold(entry, u.Login) {
				return true
			}
			continue
		}
		for _, id := range identities {
			if id.Provider == provider && strings.EqualFold(id.Login, login) {
				return true
			}
		}
	}
	return false
}

// isPlatformAdmin reports whether the user is one the server was started with
// as an admin user. The user's identities are read only when an admin user is
// named by provider.
func (s *Server) isPlatformAdmin(ctx context.Context, u *store.User) (bool, error) {
	if u == nil {
		return false, nil
	}
	var identities []store.Identity
	for _, entry := range s.cfg.AdminUsers {
		if strings.Contains(entry, ":") {
			var err error
			if identities, err = s.store.Identities(ctx, u.ID); err != nil {
				return false, err
			}
			break
		}
	}
	return matchesAdminUser(s.cfg.AdminUsers, u, identities), nil
}

// adminAccess admits a platform admin and lifts the organization scope for
// them. The interceptor has done both already for calls through the API; the
// handlers ask again so that they are safe however they are reached.
func (s *Server) adminAccess(ctx context.Context) (context.Context, error) {
	id := identityFrom(ctx)
	if id == nil {
		return nil, status.Error(codes.PermissionDenied, "only this instance's admin users can see this")
	}
	ok, err := s.isPlatformAdmin(ctx, id.user)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, status.Error(codes.PermissionDenied, "only this instance's admin users can see this")
	}
	return store.AsSystem(ctx), nil
}

type adminService struct {
	farosv1.UnimplementedAdminServiceServer
	s *Server
}

func (a *adminService) GetAdminOverview(ctx context.Context, _ *farosv1.GetAdminOverviewRequest) (*farosv1.AdminOverview, error) {
	ctx, err := a.s.adminAccess(ctx)
	if err != nil {
		return nil, err
	}
	o, err := a.s.store.AdminOverview(ctx)
	if err != nil {
		return nil, err
	}
	out := &farosv1.AdminOverview{
		Version: version.Version,
		Users:   o.Users, UsersNew_7D: o.UsersNew7d, UsersNew_30D: o.UsersNew30d, UsersActive_7D: o.UsersActive7d,
		Orgs: o.Orgs, OrgsShared: o.OrgsShared, OrgsActive_30D: o.OrgsActive30d,
		Runners: o.Runners, RunnersOnline: o.RunnersOnline,
		Repositories: o.Repositories, RepositoriesEnabled: o.RepositoriesEnabled, RepositoriesNew_30D: o.RepositoriesNew30d,
		Connections: o.Connections, Digests: o.Digests,
		Runs: o.Runs, Runs_24H: o.Runs24h, Runs_7D: o.Runs7d, Runs_30D: o.Runs30d,
		RunsQueued: o.RunsQueued, RunsRunning: o.RunsRunning, RunsSucceeded_7D: o.RunsSucceeded7d, RunsFailed_7D: o.RunsFailed7d,
	}
	for _, d := range o.Days {
		out.Days = append(out.Days, &farosv1.AdminDay{
			Date: d.Date.Format("2006-01-02"), Runs: d.Runs, RunsFailed: d.RunsFailed, UsersNew: d.UsersNew,
		})
	}
	for _, c := range o.RunsByKind30d {
		out.RunsByKind_30D = append(out.RunsByKind_30D, &farosv1.AdminCount{Name: c.Name, Count: c.Count})
	}
	return out, nil
}

func (a *adminService) ListAdminUsers(ctx context.Context, _ *farosv1.ListAdminUsersRequest) (*farosv1.ListAdminUsersResponse, error) {
	ctx, err := a.s.adminAccess(ctx)
	if err != nil {
		return nil, err
	}
	users, truncated, err := a.s.store.AdminUsers(ctx)
	if err != nil {
		return nil, err
	}
	out := &farosv1.ListAdminUsersResponse{Truncated: truncated}
	for _, u := range users {
		pb := userPB(&u.User)
		pb.PlatformAdmin = matchesAdminUser(a.s.cfg.AdminUsers, &u.User, u.Identities)
		out.Users = append(out.Users, &farosv1.AdminUser{User: pb, Providers: u.Providers(), Orgs: u.Orgs, LastSeenAt: tsPtr(u.LastSeenAt)})
	}
	return out, nil
}

func (a *adminService) ListAdminOrgs(ctx context.Context, _ *farosv1.ListAdminOrgsRequest) (*farosv1.ListAdminOrgsResponse, error) {
	ctx, err := a.s.adminAccess(ctx)
	if err != nil {
		return nil, err
	}
	orgs, truncated, err := a.s.store.AdminOrgs(ctx)
	if err != nil {
		return nil, err
	}
	out := &farosv1.ListAdminOrgsResponse{Truncated: truncated}
	for _, o := range orgs {
		out.Orgs = append(out.Orgs, &farosv1.AdminOrg{
			Id: o.ID, Slug: o.Slug, Name: o.Name, Personal: o.Personal, CreatedAt: ts(o.CreatedAt), Owners: o.Owners,
			Members: o.Members, Runners: o.Runners, RunnersOnline: o.RunnersOnline, Repositories: o.Repositories,
			RepositoriesEnabled: o.RepositoriesEnabled, Runs: o.Runs, Runs_30D: o.Runs30d, LastRunAt: tsPtr(o.LastRunAt),
		})
	}
	return out, nil
}

func (a *adminService) ListAdminRepositories(ctx context.Context, _ *farosv1.ListAdminRepositoriesRequest) (*farosv1.ListAdminRepositoriesResponse, error) {
	ctx, err := a.s.adminAccess(ctx)
	if err != nil {
		return nil, err
	}
	repos, truncated, err := a.s.store.AdminRepositories(ctx)
	if err != nil {
		return nil, err
	}
	out := &farosv1.ListAdminRepositoriesResponse{Truncated: truncated}
	for _, r := range repos {
		out.Repositories = append(out.Repositories, &farosv1.AdminRepository{
			Id: r.ID, FullName: r.FullName, HtmlUrl: r.HTMLURL, OrgSlug: r.OrgSlug, Private: r.Private, Enabled: r.Enabled,
			CreatedAt: ts(r.CreatedAt), Runs: r.Runs, LastRunAt: tsPtr(r.LastRunAt),
		})
	}
	return out, nil
}
