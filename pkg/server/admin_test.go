package server

import (
	"context"
	"reflect"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	farosv1 "github.com/faros-dev/faros/api/gen/faros/v1"
	"github.com/faros-dev/faros/pkg/store"
)

func TestNormalizeAdminUsers(t *testing.T) {
	got := normalizeAdminUsers([]string{" Alice ,@bob", "", "alice", "carol"})
	if want := []string{"alice", "bob", "carol"}; !reflect.DeepEqual(got, want) {
		t.Errorf("normalizeAdminUsers = %v, want %v", got, want)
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

	// The interceptor refuses everyone else before a handler runs, and so
	// does each handler.
	const method = farosv1.AdminService_GetAdminOverview_FullMethodName
	if _, err := s.authorize(as(bob), method, &farosv1.GetAdminOverviewRequest{}); status.Code(err) != codes.Unauthenticated {
		t.Errorf("a caller with no credentials: %v", err)
	}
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
	if !bob.InstanceAdmin || s.isPlatformAdmin(bob) || !s.isPlatformAdmin(alice) {
		t.Errorf("bob: instance admin %v, platform admin %v; alice: platform admin %v", bob.InstanceAdmin, s.isPlatformAdmin(bob), s.isPlatformAdmin(alice))
	}

	// A digest run in bob's organization, which alice is not a member of.
	if _, _, _, err := s.store.QueueRun(ctx, store.NewRun{
		Kind: store.KindDigest, OrgID: org.ID, DigestID: &d.ID, Trigger: store.TriggerSchedule, Harness: "claude-code", Prompt: "digest",
	}); err != nil {
		t.Fatal(err)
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
}
