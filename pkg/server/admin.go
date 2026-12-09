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

// adminMethodPrefix is the gRPC service whose methods are for platform admins
// only and read across organizations.
const adminMethodPrefix = "/faros.v1.AdminService/"

// normalizeAdminUsers tidies the logins the server was started with: no
// blanks, no leading @, lower case, each once.
func normalizeAdminUsers(in []string) []string {
	var out []string
	seen := map[string]bool{}
	for _, v := range in {
		for _, login := range strings.Split(v, ",") {
			login = strings.ToLower(strings.TrimPrefix(strings.TrimSpace(login), "@"))
			if login != "" && !seen[login] {
				seen[login] = true
				out = append(out, login)
			}
		}
	}
	return out
}

// isPlatformAdmin reports whether the user is one the server was started with
// as an admin user. Logins compare without case, as GitHub's do.
func (s *Server) isPlatformAdmin(u *store.User) bool {
	if u == nil {
		return false
	}
	for _, login := range s.cfg.AdminUsers {
		if strings.EqualFold(login, u.Login) {
			return true
		}
	}
	return false
}

// adminAccess admits a platform admin and lifts the organization scope for
// them. The interceptor has done both already for calls through the API; the
// handlers ask again so that they are safe however they are reached.
func (s *Server) adminAccess(ctx context.Context) (context.Context, error) {
	id := identityFrom(ctx)
	if id == nil || !s.isPlatformAdmin(id.user) {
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
		pb.PlatformAdmin = a.s.isPlatformAdmin(&u.User)
		out.Users = append(out.Users, &farosv1.AdminUser{User: pb, Providers: u.Providers, Orgs: u.Orgs, LastSeenAt: tsPtr(u.LastSeenAt)})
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
