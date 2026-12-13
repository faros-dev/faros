package server

import (
	"context"
	"reflect"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	farosv1 "github.com/faros-dev/faros/api/gen/faros/v1"
	"github.com/faros-dev/faros/pkg/store"
)

func TestNormalizeAdminUsers(t *testing.T) {
	got := normalizeAdminUsers([]string{" Alice ,@bob", "", "alice", "carol", "GitHub:@Dave", ":eve", "oidc:", "github:dave"})
	if want := []string{"alice", "bob", "carol", "github:dave"}; !reflect.DeepEqual(got, want) {
		t.Errorf("normalizeAdminUsers = %v, want %v", got, want)
	}
}

func TestMatchesAdminUser(t *testing.T) {
	// alice signed in through GitHub as Alice, and through the issuer as a
	// name that was taken here already.
	alice := &store.User{ID: "1", Login: "Alice"}
	ids := []store.Identity{{Provider: "github", Subject: "1", Login: "Alice"}, {Provider: "oidc", Subject: "x", Login: "carol"}}
	for _, tc := range []struct {
		admins []string
		want   bool
	}{
		{nil, false},
		{[]string{"alice"}, true},
		{[]string{"bob"}, false},
		{[]string{"github:alice"}, true},
		{[]string{"oidc:alice"}, false},
		{[]string{"oidc:carol"}, true},
		{[]string{"github:carol"}, false},
		{[]string{"bob", "oidc:carol"}, true},
	} {
		if got := matchesAdminUser(tc.admins, alice, ids); got != tc.want {
			t.Errorf("matchesAdminUser(%v) = %v, want %v", tc.admins, got, tc.want)
		}
	}
	if matchesAdminUser([]string{"alice"}, nil, nil) {
		t.Error("nobody matched an admin user")
	}
}

func TestAdminPages(t *testing.T) {
	s := testServer(t)
	s.cfg.AdminUsers = []string{"alice"}
	ctx := store.AsSystem(context.Background())
	// bob signs in first and so is the instance admin of old; that is not
	// what opens the admin pages.
	org, d := newDigestFixture(t, s, "https://api.github.invalid", "")
	bob, err := s.store.UserByLogin(ctx, "bob")
	if err != nil {
		t.Fatal(err)
	}
	alice, err := s.store.SignIn(ctx, store.SignInParams{Provider: store.ProviderDev, Subject: "alice", Login: "Alice", Name: "Alice"})
	if err != nil {
		t.Fatal(err)
	}
	// As the API sees a caller: with no organization in scope.
	as := func(u *store.User) context.Context {
		return context.WithValue(store.WithoutOrg(context.Background()), identityKey{}, &identity{user: u})
	}
	isAdmin := func(u *store.User) bool {
		ok, err := s.isPlatformAdmin(ctx, u)
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}

	// A digest run in bob's organization, which alice is not a member of.
	if _, _, _, err := s.store.QueueRun(ctx, store.NewRun{
		Kind: store.KindDigest, OrgID: org.ID, DigestID: &d.ID, Trigger: store.TriggerSchedule, Harness: "claude-code", Prompt: "digest",
	}); err != nil {
		t.Fatal(err)
	}

	// The interceptor refuses everyone else before a handler runs: with no
	// credentials, and with bob's session. alice, with an API token, comes
	// out with a scope that reads across organizations.
	const method = farosv1.AdminService_GetAdminOverview_FullMethodName
	if _, err := s.authorize(store.WithoutOrg(context.Background()), method, &farosv1.GetAdminOverviewRequest{}); status.Code(err) != codes.Unauthenticated {
		t.Errorf("a caller with no credentials: %v", err)
	}
	bobSession, err := s.store.CreateSession(ctx, bob.ID, "test", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	bobCtx := metadata.NewIncomingContext(context.Background(), metadata.Pairs("grpcgateway-cookie", sessionCookie+"="+bobSession))
	if _, err := s.authorize(bobCtx, method, &farosv1.GetAdminOverviewRequest{}); status.Code(err) != codes.PermissionDenied {
		t.Errorf("bob through the interceptor: %v", err)
	}
	if _, err := s.authorize(bobCtx, farosv1.AdminService_ListAdminUsers_FullMethodName, &farosv1.ListAdminUsersRequest{}); status.Code(err) != codes.PermissionDenied {
		t.Errorf("bob through the interceptor: %v", err)
	}
	aliceToken := apiTokenFor(t, s, alice)
	aliceCtx := metadata.NewIncomingContext(context.Background(), metadata.Pairs("authorization", "Bearer "+aliceToken))
	adminCtx, err := s.authorize(aliceCtx, method, &farosv1.GetAdminOverviewRequest{})
	if err != nil {
		t.Fatalf("alice through the interceptor: %v", err)
	}
	if id := identityFrom(adminCtx); id == nil || id.user.ID != alice.ID {
		t.Errorf("identity after the interceptor = %+v", id)
	}
	// An admin user is an instance admin as well, on every method, so the
	// shared GitHub App is not left to whoever signed in first; bob keeps
	// what signing in first gave him.
	userCtx, err := s.authorize(aliceCtx, farosv1.AuthService_GetCurrentUser_FullMethodName, &farosv1.GetCurrentUserRequest{})
	if err != nil {
		t.Fatalf("alice on an ordinary method: %v", err)
	}
	if !identityFrom(userCtx).user.InstanceAdmin {
		t.Error("alice is an admin user but not an instance admin")
	}
	userCtx, err = s.authorize(bobCtx, farosv1.AuthService_GetCurrentUser_FullMethodName, &farosv1.GetCurrentUserRequest{})
	if err != nil {
		t.Fatalf("bob on an ordinary method: %v", err)
	}
	if !identityFrom(userCtx).user.InstanceAdmin {
		t.Error("bob signed in first but is not an instance admin")
	}
	// Runs are tenant data: under any scope but the system's, bob's run is
	// not there to be counted.
	if o, err := s.store.AdminOverview(adminCtx); err != nil || o.Runs != 1 {
		t.Errorf("reading across organizations as alice: runs = %v, %v", o, err)
	}
	// The lift is for the admin methods only: with the same token, any other
	// method keeps alice out of bob's organization.
	if _, err := s.authorize(aliceCtx, farosv1.RunService_ListRuns_FullMethodName, &farosv1.ListRunsRequest{Org: org.Slug}); status.Code(err) != codes.NotFound {
		t.Errorf("alice naming bob's organization: %v", err)
	}

	// And so does each handler.
	svc := &adminService{s: s}
	if _, err := svc.GetAdminOverview(as(bob), &farosv1.GetAdminOverviewRequest{}); status.Code(err) != codes.PermissionDenied {
		t.Errorf("the overview for someone who is not an admin user: %v", err)
	}
	if _, err := svc.ListAdminUsers(as(bob), &farosv1.ListAdminUsersRequest{}); status.Code(err) != codes.PermissionDenied {
		t.Errorf("the users for someone who is not an admin user: %v", err)
	}
	if _, err := svc.ListAdminOrgs(as(bob), &farosv1.ListAdminOrgsRequest{}); status.Code(err) != codes.PermissionDenied {
		t.Errorf("the organizations for someone who is not an admin user: %v", err)
	}
	if _, err := svc.ListAdminRepositories(as(bob), &farosv1.ListAdminRepositoriesRequest{}); status.Code(err) != codes.PermissionDenied {
		t.Errorf("the repositories for someone who is not an admin user: %v", err)
	}
	if !bob.InstanceAdmin || isAdmin(bob) || !isAdmin(alice) {
		t.Errorf("bob: instance admin %v, platform admin %v; alice: platform admin %v", bob.InstanceAdmin, isAdmin(bob), isAdmin(alice))
	}

	overview, err := svc.GetAdminOverview(as(alice), &farosv1.GetAdminOverviewRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if overview.GetUsers() != 2 || overview.GetUsersNew_7D() != 2 || overview.GetOrgs() != 2 || overview.GetOrgsShared() != 0 ||
		overview.GetRuns() != 1 || overview.GetRuns_24H() != 1 || overview.GetRunsQueued() != 1 || overview.GetOrgsActive_30D() != 1 ||
		overview.GetConnections() != 1 || overview.GetDigests() != 1 {
		t.Errorf("overview = %+v", overview)
	}
	days := overview.GetDays()
	if len(days) != 30 || days[29].GetRuns() != 1 || days[29].GetUsersNew() != 2 || days[0].GetRuns() != 0 {
		t.Errorf("days = %+v", days)
	}
	if kinds := overview.GetRunsByKind_30D(); len(kinds) != 1 || kinds[0].GetName() != store.KindDigest || kinds[0].GetCount() != 1 {
		t.Errorf("runs by kind = %+v", kinds)
	}

	users, err := svc.ListAdminUsers(as(alice), &farosv1.ListAdminUsersRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if len(users.GetUsers()) != 2 {
		t.Fatalf("users = %+v", users)
	}
	for _, u := range users.GetUsers() {
		if u.GetUser().GetPlatformAdmin() != (u.GetUser().GetLogin() == "Alice") || len(u.GetOrgs()) != 1 ||
			!reflect.DeepEqual(u.GetProviders(), []string{store.ProviderDev}) {
			t.Errorf("user = %+v", u)
		}
	}

	orgs, err := svc.ListAdminOrgs(as(alice), &farosv1.ListAdminOrgsRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if len(orgs.GetOrgs()) != 2 {
		t.Fatalf("orgs = %+v", orgs)
	}
	for _, o := range orgs.GetOrgs() {
		wantRuns := int64(0)
		if o.GetId() == org.ID {
			wantRuns = 1
		}
		if o.GetRuns() != wantRuns || o.GetMembers() != 1 || len(o.GetOwners()) != 1 || !o.GetPersonal() || (wantRuns == 1) != (o.GetLastRunAt() != nil) {
			t.Errorf("org = %+v", o)
		}
	}

	if repos, err := svc.ListAdminRepositories(as(alice), &farosv1.ListAdminRepositoriesRequest{}); err != nil || len(repos.GetRepositories()) != 0 {
		t.Errorf("repositories = %+v, %v", repos, err)
	}

	// Being an admin user opens the admin pages and nothing else: an
	// organization alice is not a member of stays closed to her.
	if _, err := s.store.OrgForUser(ctx, org.Slug, alice.ID); err != store.ErrNotFound {
		t.Errorf("alice in bob's organization: %v", err)
	}

	// Another provider's account under the admin's name, in another case,
	// does not take the name and is not an admin user. Naming the admin by
	// the provider admits the account that provider knows by the name, and
	// only that one, whatever login it got here.
	other, err := s.store.SignIn(ctx, store.SignInParams{Provider: providerOIDC, Subject: "u-1", Login: "ALICE", Name: "Someone"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.EqualFold(other.Login, "alice") || isAdmin(other) {
		t.Errorf("an OIDC account named ALICE: login %q, platform admin %v", other.Login, isAdmin(other))
	}
	s.cfg.AdminUsers = []string{"oidc:alice"}
	if isAdmin(alice) || !isAdmin(other) {
		t.Errorf("admin users %v: alice %v, the OIDC account %v", s.cfg.AdminUsers, isAdmin(alice), isAdmin(other))
	}
	if _, err := s.authorize(aliceCtx, method, &farosv1.GetAdminOverviewRequest{}); status.Code(err) != codes.PermissionDenied {
		t.Errorf("alice through the interceptor once the admin user is named by another provider: %v", err)
	}
	users, err = svc.ListAdminUsers(as(other), &farosv1.ListAdminUsersRequest{})
	if err != nil {
		t.Fatal(err)
	}
	for _, u := range users.GetUsers() {
		if u.GetUser().GetPlatformAdmin() != (u.GetUser().GetId() == other.ID) {
			t.Errorf("user = %+v", u)
		}
	}
}

// apiTokenFor mints an API token for a user the way the CLI gets one.
func apiTokenFor(t *testing.T, s *Server, u *store.User) string {
	t.Helper()
	ctx := store.AsSystem(context.Background())
	login, poll, err := s.store.CreateCLILogin(ctx, "test", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.store.ApproveCLILogin(ctx, login.UserCode, u.ID); err != nil {
		t.Fatal(err)
	}
	st, token, _, err := s.store.PollCLILogin(ctx, poll)
	if err != nil || st != store.CLIPollApproved || token == "" {
		t.Fatalf("poll = %v, %q, %v", st, token, err)
	}
	return token
}
