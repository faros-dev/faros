package server

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	gh "github.com/railgrid/reagent/pkg/codeprovider/github"
	"github.com/railgrid/reagent/pkg/store"
)

// With automatic reviews off, a pull request event queues nothing, and the
// delivery says how to get a review.
func TestWebhookWithAutoReviewOff(t *testing.T) {
	s := testServer(t)
	ctx := store.AsSystem(context.Background())
	user, err := s.store.SignIn(ctx, store.SignInParams{Provider: store.ProviderDev, Subject: "alice", Login: "alice", Name: "alice"})
	if err != nil {
		t.Fatal(err)
	}
	orgs, err := s.store.ListOrgs(ctx, user.ID)
	if err != nil || len(orgs) == 0 {
		t.Fatalf("orgs: %v, %v", orgs, err)
	}
	org := orgs[0]
	id, err := s.store.NewID(ctx)
	if err != nil {
		t.Fatal(err)
	}
	conn, err := s.store.InsertConnection(ctx, &store.Connection{ID: id, OrgID: &org.ID, Kind: store.KindGitHub, Name: "app",
		BaseURL: "https://github.invalid", APIURL: "https://api.github.invalid", ExternalID: "42"})
	if err != nil {
		t.Fatal(err)
	}
	inst, err := s.store.BindInstallation(ctx, conn.ID, org.ID, store.InstallationDetails{ExternalID: "1", AccountName: "upstream"})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.store.SyncRepositories(ctx, inst, []store.RepositoryDetails{{ExternalID: "500", FullName: "upstream/project"}}, true); err != nil {
		t.Fatal(err)
	}
	repos, err := s.store.ListRepositories(ctx, org.ID)
	if err != nil || len(repos) != 1 {
		t.Fatalf("repositories: %v, %v", repos, err)
	}
	if _, err := s.store.SetRepositoryAutoReview(ctx, org.ID, repos[0].ID, false); err != nil {
		t.Fatal(err)
	}

	var event gh.Event
	if err := json.Unmarshal([]byte(`{"action":"opened","repository":{"id":500,"full_name":"upstream/project"},
		"pull_request":{"number":7,"state":"open","head":{"sha":"aaa"},"base":{"sha":"bbb","ref":"main"}}}`), &event); err != nil {
		t.Fatal(err)
	}
	status, detail, err := s.queueFromWebhook(ctx, inst, &event)
	if err != nil {
		t.Fatal(err)
	}
	if status != store.DeliveryIgnored || !strings.Contains(detail, "automatic reviews are off") || !strings.Contains(detail, reviewCommand) {
		t.Errorf("delivery = %s %q", status, detail)
	}
	if runs, err := s.store.ListRuns(ctx, org.ID, "", 10); err != nil || len(runs) != 0 {
		t.Errorf("runs queued with automatic reviews off: %v, %v", runs, err)
	}
}
