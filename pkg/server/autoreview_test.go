package server

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	gh "github.com/faros-dev/faros/pkg/codeprovider/github"
	"github.com/faros-dev/faros/pkg/store"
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

// A push to a pull request that was reviewed puts that review, with its
// findings, into the new run's prompt, so the review continues rather than
// starts over. The first review of a pull request gets no such section.
func TestWebhookReviewCarriesTheEarlierOne(t *testing.T) {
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
	deliver := func(action, head string) *store.Run {
		t.Helper()
		var event gh.Event
		payload := `{"action":"` + action + `","repository":{"id":500,"full_name":"upstream/project"},
			"pull_request":{"number":7,"state":"open","head":{"sha":"` + head + `","repo":{"id":500}},"base":{"sha":"bbb","ref":"main","repo":{"id":500}}}}`
		if err := json.Unmarshal([]byte(payload), &event); err != nil {
			t.Fatal(err)
		}
		status, detail, err := s.queueFromWebhook(ctx, inst, &event)
		if err != nil {
			t.Fatal(err)
		}
		if status != store.DeliveryProcessed {
			t.Fatalf("delivery = %s %q", status, detail)
		}
		runs, err := s.store.ListRuns(ctx, org.ID, "", 1)
		if err != nil || len(runs) != 1 {
			t.Fatalf("runs: %v, %v", runs, err)
		}
		return runs[0]
	}

	first := deliver("opened", "aaa")
	if strings.Contains(first.Prompt, "Your earlier review") {
		t.Error("the first review was told about an earlier one")
	}
	// The review runs and posts.
	_, token, err := s.store.CreateRunner(ctx, org.ID, "runner", nil, 8, false, nil, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	runner, _, _, err := s.store.RegisterRunner(ctx, token, "host", "v1")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.store.RunnerSeen(ctx, runner.ID, "host", "v1", []string{"claude-code"}); err != nil {
		t.Fatal(err)
	}
	if claimed, err := s.store.ClaimRun(ctx, []string{runner.ID}); err != nil || claimed == nil || claimed.ID != first.ID {
		t.Fatalf("claimed %+v (%v), want run %s", claimed, err, first.ID)
	}
	findings := []store.FindingRow{{Path: "a.go", StartLine: 3, EndLine: 4, Severity: "error", Body: "nil deref", Inline: true}}
	if ok, err := s.store.FinishRun(ctx, first.ID, store.RunSucceeded, "", "One problem.", "https://github.invalid/upstream/project/pull/7#pullrequestreview-1", findings); err != nil || !ok {
		t.Fatalf("finish: %v, %v", ok, err)
	}

	second := deliver("synchronize", "ccc")
	if second.ID == first.ID {
		t.Fatal("the push did not queue a new run")
	}
	for _, want := range []string{"You reviewed this pull request before, at commit aaa.", "One problem.", "- error, a.go:3-4: nil deref"} {
		if !strings.Contains(second.Prompt, want) {
			t.Errorf("the second review's prompt is missing %q", want)
		}
	}
}
