package server

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"testing"
	"time"

	farosv1 "github.com/faros-dev/faros/api/gen/faros/v1"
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

// A pull request from a fork is not reviewed on its own, unless its author is
// one of the organization's trusted fork authors. The list is kept by
// UpdateOrg and shown by the preview too.
func TestWebhookTrustedFork(t *testing.T) {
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
	deliver := func(number int, author string) (string, string) {
		t.Helper()
		var event gh.Event
		payload := `{"action":"opened","repository":{"id":500,"full_name":"upstream/project"},
			"pull_request":{"number":` + strconv.Itoa(number) + `,"state":"open","user":{"login":"` + author + `"},
			"head":{"sha":"aaa","repo":{"id":900}},"base":{"sha":"bbb","ref":"main","repo":{"id":500}}}}`
		if err := json.Unmarshal([]byte(payload), &event); err != nil {
			t.Fatal(err)
		}
		status, detail, err := s.queueFromWebhook(ctx, inst, &event)
		if err != nil {
			t.Fatal(err)
		}
		return status, detail
	}

	// Nobody is trusted yet.
	if status, detail := deliver(7, "Bob"); status != store.DeliveryIgnored || !strings.Contains(detail, "from forks") {
		t.Errorf("fork of an unknown author: delivery = %s %q", status, detail)
	}

	// The owner trusts bob, typed with an @ and in another case.
	svc := &orgService{s: s}
	userCtx := context.WithValue(context.WithValue(ctx, scopedOrgKey{}, &scopedOrg{requested: org.Slug, org: org}), identityKey{}, &identity{user: user})
	updated, err := svc.UpdateOrg(userCtx, &farosv1.UpdateOrgRequest{Org: org.Slug, Name: org.Name, MaxConcurrentRuns: org.MaxConcurrentRuns,
		QueueTimeoutSeconds: org.QueueTimeoutSeconds, TrustedForkLogins: []string{" @bob ", "BOB", "carol"}})
	if err != nil {
		t.Fatal(err)
	}
	if got := updated.GetTrustedForkLogins(); len(got) != 2 || got[0] != "bob" || got[1] != "carol" {
		t.Errorf("trusted fork logins = %q, want [bob carol]", got)
	}
	if _, err := svc.UpdateOrg(userCtx, &farosv1.UpdateOrgRequest{Org: org.Slug, Name: org.Name, MaxConcurrentRuns: org.MaxConcurrentRuns,
		QueueTimeoutSeconds: org.QueueTimeoutSeconds, TrustedForkLogins: []string{"not a login"}}); err == nil {
		t.Error("a bad login was accepted")
	}

	// Bob's fork is reviewed; Dave's is not. Case does not matter.
	if status, detail := deliver(7, "Bob"); status != store.DeliveryProcessed {
		t.Errorf("fork of a trusted author: delivery = %s %q", status, detail)
	}
	if status, detail := deliver(8, "dave"); status != store.DeliveryIgnored || !strings.Contains(detail, "trusted fork author") {
		t.Errorf("fork of an untrusted author: delivery = %s %q", status, detail)
	}
	runs, err := s.store.ListRuns(ctx, org.ID, "", 10)
	if err != nil || len(runs) != 1 || runs[0].PRNumber != 7 {
		t.Fatalf("runs: %v, %v; want one for #7", runs, err)
	}

	// Clearing the list closes the door again.
	if _, err := svc.UpdateOrg(userCtx, &farosv1.UpdateOrgRequest{Org: org.Slug, Name: org.Name, MaxConcurrentRuns: org.MaxConcurrentRuns,
		QueueTimeoutSeconds: org.QueueTimeoutSeconds}); err != nil {
		t.Fatal(err)
	}
	if status, _ := deliver(9, "bob"); status != store.DeliveryIgnored {
		t.Errorf("fork after the list was cleared: delivery = %s", status)
	}
}
