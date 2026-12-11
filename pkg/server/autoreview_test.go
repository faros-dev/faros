package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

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

// fakeUsers serves GET /users/{login} for the accounts named, counting the
// lookups, and 404 for anyone else.
type fakeUsers struct {
	ids     map[string]int64
	lookups int
}

func (f *fakeUsers) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /users/{login}", func(w http.ResponseWriter, r *http.Request) {
		f.lookups++
		login := r.PathValue("login")
		for l, id := range f.ids {
			if strings.EqualFold(l, login) {
				fmt.Fprintf(w, `{"id":%d,"login":%q}`, id, l)
				return
			}
		}
		w.WriteHeader(http.StatusNotFound)
		fmt.Fprint(w, `{"message":"Not Found"}`)
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		fmt.Fprint(w, `{"message":"Not Found"}`)
	})
	return mux
}

// A pull request from a fork is not reviewed on its own, unless everyone
// behind it is one of the organization's trusted fork authors: the author,
// the fork's owner, and whoever pushed. The list is kept by UpdateOrg, which
// looks the accounts up so they are matched by number, not by login.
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
	// Accounts are looked up through a GitHub account connection of the org.
	users := &fakeUsers{ids: map[string]int64{"bob": 100, "carol": 101, "dave": 102}}
	srv := httptest.NewServer(users.handler())
	t.Cleanup(srv.Close)
	lookupID, err := s.store.NewID(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.store.InsertConnection(ctx, &store.Connection{ID: lookupID, OrgID: &org.ID, Kind: store.KindGitHubUser, Name: "review-bot", Slug: "review-bot",
		BaseURL: "https://github.invalid", APIURL: srv.URL, ExternalID: "7", EncToken: s.box.Seal([]byte("the-token"), secretLabel(lookupID, "token"))}); err != nil {
		t.Fatal(err)
	}

	type actor struct {
		login string
		id    int64
	}
	// deliver opens or pushes to a pull request by author, from a fork owned
	// by owner, the event sent by sender.
	// Every event carries a new head: each one is a different push.
	heads := 0
	deliver := func(action string, number int, author, owner, sender actor) (string, string) {
		t.Helper()
		heads++
		var event gh.Event
		payload := fmt.Sprintf(`{"action":%q,"repository":{"id":500,"full_name":"upstream/project"},
			"sender":{"login":%q,"id":%d},
			"pull_request":{"number":%d,"state":"open","user":{"login":%q,"id":%d},
			"head":{"sha":"sha%d","repo":{"id":900,"owner":{"login":%q,"id":%d}}},"base":{"sha":"bbb","ref":"main","repo":{"id":500}}}}`,
			action, sender.login, sender.id, number, author.login, author.id, heads, owner.login, owner.id)
		if err := json.Unmarshal([]byte(payload), &event); err != nil {
			t.Fatal(err)
		}
		status, detail, err := s.queueFromWebhook(ctx, inst, &event)
		if err != nil {
			t.Fatal(err)
		}
		return status, detail
	}
	bob, carol, dave, mallory := actor{"bob", 100}, actor{"carol", 101}, actor{"dave", 102}, actor{"mallory", 666}

	// Nobody is trusted yet.
	if status, detail := deliver("opened", 7, bob, bob, bob); status != store.DeliveryIgnored || !strings.Contains(detail, "from forks") {
		t.Errorf("fork of an unknown author: delivery = %s %q", status, detail)
	}

	svc := &orgService{s: s}
	// asOwner acts as alice with the org as the interceptor would load it now.
	asOwner := func() context.Context {
		t.Helper()
		orgs, err := s.store.ListOrgs(ctx, user.ID)
		if err != nil || len(orgs) == 0 {
			t.Fatalf("orgs: %v, %v", orgs, err)
		}
		return context.WithValue(context.WithValue(ctx, scopedOrgKey{}, &scopedOrg{requested: org.Slug, org: orgs[0]}), identityKey{}, &identity{user: user})
	}
	save := func(logins ...string) (*farosv1.Org, error) {
		return svc.UpdateOrg(asOwner(), &farosv1.UpdateOrgRequest{Org: org.Slug, Name: org.Name, MaxConcurrentRuns: org.MaxConcurrentRuns,
			QueueTimeoutSeconds: org.QueueTimeoutSeconds, TrustedForkLogins: logins})
	}
	// The owner trusts bob and carol, typed with an @ and in another case.
	updated, err := save(" @bob ", "BOB", "carol")
	if err != nil {
		t.Fatal(err)
	}
	if got := updated.GetTrustedForkLogins(); len(got) != 2 || got[0] != "bob" || got[1] != "carol" {
		t.Errorf("trusted fork logins = %q, want [bob carol]", got)
	}
	if users.lookups != 2 {
		t.Errorf("%d lookups to save two new logins, want 2", users.lookups)
	}
	if _, err := save("bob", "not a login"); status.Code(err) != codes.InvalidArgument {
		t.Errorf("a bad login: %v, want InvalidArgument", err)
	}
	if _, err := save("bob", "nobody-here"); status.Code(err) != codes.InvalidArgument || !strings.Contains(err.Error(), "no GitHub account") {
		t.Errorf("a login nobody has: %v, want InvalidArgument", err)
	}
	// Saving again, with carol dropped, looks nobody up: bob is known.
	if _, err := save("bob"); err != nil {
		t.Fatal(err)
	}
	if users.lookups != 3 {
		t.Errorf("%d lookups after re-saving a known login, want 3", users.lookups)
	}

	// Bob's own fork, pushed by bob: reviewed. Case does not matter.
	if status, detail := deliver("opened", 7, actor{"Bob", 100}, bob, bob); status != store.DeliveryProcessed {
		t.Errorf("fork of a trusted author: delivery = %s %q", status, detail)
	}
	// Dave is not trusted.
	if status, detail := deliver("opened", 8, dave, dave, dave); status != store.DeliveryIgnored || !strings.Contains(detail, "trusted fork author") {
		t.Errorf("fork of an untrusted author: delivery = %s %q", status, detail)
	}
	// Carol was dropped from the list.
	if status, _ := deliver("opened", 9, carol, carol, carol); status != store.DeliveryIgnored {
		t.Errorf("fork of an author no longer trusted: delivery = %s", status)
	}
	// Mallory pushes to bob's branch: mallory's code does not run.
	if status, detail := deliver("synchronize", 7, bob, bob, mallory); status != store.DeliveryIgnored {
		t.Errorf("push by an untrusted collaborator: delivery = %s %q", status, detail)
	}
	// Bob opens a pull request from mallory's fork, which mallory can push to.
	if status, detail := deliver("opened", 10, bob, mallory, bob); status != store.DeliveryIgnored {
		t.Errorf("trusted author on an untrusted fork: delivery = %s %q", status, detail)
	}
	// Someone took over the login "bob" after the real bob renamed: the
	// account number is not the one that was trusted.
	fakeBob := actor{"bob", 999}
	if status, detail := deliver("opened", 11, fakeBob, fakeBob, fakeBob); status != store.DeliveryIgnored {
		t.Errorf("a reassigned login: delivery = %s %q", status, detail)
	}
	// Bob pushes again: the new head is reviewed.
	if status, detail := deliver("synchronize", 7, bob, bob, bob); status != store.DeliveryProcessed {
		t.Errorf("push by the trusted author: delivery = %s %q", status, detail)
	}
	runs, err := s.store.ListRuns(ctx, org.ID, "", 10)
	if err != nil || len(runs) != 2 || runs[0].PRNumber != 7 || runs[1].PRNumber != 7 {
		t.Fatalf("runs: %v, %v; want two for #7", runs, err)
	}

	// Clearing the list closes the door again.
	if _, err := save(); err != nil {
		t.Fatal(err)
	}
	if status, _ := deliver("opened", 12, bob, bob, bob); status != store.DeliveryIgnored {
		t.Errorf("fork after the list was cleared: delivery = %s", status)
	}
}

// The review preview applies the same rule to a pull request from a fork.
func TestPreviewTrustedFork(t *testing.T) {
	users := &fakeUsers{ids: map[string]int64{"bob": 100}}
	f := newPolledRepository(t, func(mux *http.ServeMux) {
		mux.HandleFunc("GET /repos/upstream/project/pulls/11", func(w http.ResponseWriter, _ *http.Request) {
			fmt.Fprint(w, `{"number":11,"title":"From a fork","html_url":"https://github.invalid/upstream/project/pull/11","state":"open",
				"user":{"login":"bob","id":100},
				"head":{"sha":"head11","ref":"feature","repo":{"id":2,"owner":{"login":"bob","id":100}}},
				"base":{"sha":"base11","ref":"main","repo":{"id":1}}}`)
		})
		mux.Handle("GET /users/{login}", users.handler())
	})
	s := f.s
	ctx := store.AsSystem(context.Background())
	user, err := s.store.SignIn(ctx, store.SignInParams{Provider: store.ProviderDev, Subject: "alice", Login: "alice", Name: "alice"})
	if err != nil {
		t.Fatal(err)
	}
	asAlice := func() context.Context {
		t.Helper()
		orgs, err := s.store.ListOrgs(ctx, user.ID)
		if err != nil || len(orgs) == 0 {
			t.Fatalf("orgs: %v, %v", orgs, err)
		}
		return context.WithValue(context.WithValue(ctx, scopedOrgKey{}, &scopedOrg{requested: f.org.Slug, org: orgs[0]}), identityKey{}, &identity{user: user})
	}
	preview := func() *farosv1.PreviewReviewResponse {
		t.Helper()
		resp, err := (&configService{s: s}).PreviewReview(asAlice(), &farosv1.PreviewReviewRequest{Org: f.org.Slug, RepositoryId: f.repo.ID, PullRequestNumber: 11})
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}
	save := func(logins ...string) {
		t.Helper()
		if _, err := (&orgService{s: s}).UpdateOrg(asAlice(), &farosv1.UpdateOrgRequest{Org: f.org.Slug, Name: f.org.Name, MaxConcurrentRuns: f.org.MaxConcurrentRuns,
			QueueTimeoutSeconds: f.org.QueueTimeoutSeconds, TrustedForkLogins: logins}); err != nil {
			t.Fatal(err)
		}
	}

	if p := preview(); p.GetWouldReview() || p.GetSkipReason() != forkSkip {
		t.Errorf("preview before trusting bob: would review %v, skip %q", p.GetWouldReview(), p.GetSkipReason())
	}
	save("bob")
	if p := preview(); !p.GetWouldReview() || p.GetSkipReason() != "" {
		t.Errorf("preview with bob trusted: would review %v, skip %q", p.GetWouldReview(), p.GetSkipReason())
	}
	save()
	if p := preview(); p.GetWouldReview() || p.GetSkipReason() != forkSkip {
		t.Errorf("preview after clearing the list: would review %v, skip %q", p.GetWouldReview(), p.GetSkipReason())
	}
}
