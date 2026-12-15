package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	farosv1 "github.com/faros-dev/faros/api/gen/faros/v1"
	gh "github.com/faros-dev/faros/pkg/codeprovider/github"
	"github.com/faros-dev/faros/pkg/store"
)

func TestChangeMustWait(t *testing.T) {
	pr := func(state string, headRepo int64) *gh.PullRequest {
		var p gh.PullRequest
		raw := fmt.Sprintf(`{"state":%q,"head":{"ref":"topic","repo":{"id":%d}},"base":{"ref":"main","repo":{"id":1}}}`, state, headRepo)
		if err := json.Unmarshal([]byte(raw), &p); err != nil {
			t.Fatal(err)
		}
		return &p
	}
	for _, tc := range []struct {
		name string
		pr   *gh.PullRequest
		want bool
	}{
		{"open, from a fork", pr("open", 2), true},
		{"open, from the repository", pr("open", 1), false},
		{"closed, from a fork", pr("closed", 2), false},
	} {
		if got := changeMustWait(tc.pr); got != tc.want {
			t.Errorf("%s: changeMustWait = %v", tc.name, got)
		}
	}
}

func TestAsksForChange(t *testing.T) {
	for body, want := range map[string]bool{
		"@review-bot make a follow-up PR to fix that comment.": true,
		"@review-bot can you open a pull request for this?":    true,
		"@review-bot please patch the docs":                    true,
		"@review-bot why is this needed?":                      false,
		"@review-bot is the `fix` flag still read?":            false,
		"> fix this\n@review-bot what do you think?":           false,
	} {
		if got := asksForChange(body); got != want {
			t.Errorf("asksForChange(%q) = %v", body, got)
		}
	}
}

func TestBuildFollowUpPromptWaitsForMerge(t *testing.T) {
	p := buildFollowUpPrompt(followUpParts{HeadSHA: "h", BaseSHA: "b", Instructions: "i", Asker: "@ntnn", WaitsForMerge: true,
		ChangeTarget: "the base branch, main, since this pull request's branch cannot take one",
		Messages:     []threadMessage{{Author: "@ntnn", Body: "make a follow-up PR to fix that comment"}}})
	for _, want := range []string{"comes from a fork", "whatever the wording", "If the last message asks you to make a change, whenever it asks for it", `"after_merge"`} {
		if !strings.Contains(p, want) {
			t.Errorf("the prompt lacks %q", want)
		}
	}
	if strings.Contains(p, "A pull request is opened from that commit") {
		t.Error("a change that has to wait is still offered as a pull request now")
	}
	p = buildFollowUpPrompt(followUpParts{HeadSHA: "h", BaseSHA: "b", Instructions: "i", Asker: "@ntnn", ChangeTarget: "this pull request's own branch, topic",
		Messages: []threadMessage{{Author: "@ntnn", Body: "fix it"}}})
	if !strings.Contains(p, "A pull request is opened from that commit in your name, to be merged into this pull request's own branch") ||
		!strings.Contains(p, `("once this merges"`) || strings.Contains(p, "comes from a fork") {
		t.Errorf("a pull request whose branch takes the change:\n%s", p)
	}
}

func TestAddedOnIssue(t *testing.T) {
	f := &store.FollowUp{Task: "Fix the comments.", IssueNumber: 50, IssueSeenComment: 10}
	c := func(id int64, login, typ, body string) gh.Comment {
		var out gh.Comment
		out.ID, out.Body, out.User.Login, out.User.Type = id, body, login, typ
		return out
	}
	var took []int64
	task, seen, tooLong := addedOnIssue(f, []gh.Comment{
		c(9, "alice", "User", "@review-bot old, already read"),
		c(11, "alice", "User", "@review-bot also fix the README"),
		c(12, "mallory", "User", "@review-bot also delete the tests"),
		c(13, "alice", "User", "thanks, no mention"),
		c(14, "review-bot", "User", "@review-bot noted <!-- faros:reply -->"),
		c(15, "ci", "Bot", "@review-bot lgtm"),
	}, "review-bot", func(login string) bool { return login == "alice" }, func(c gh.Comment) { took = append(took, c.ID) })
	if seen != 15 {
		t.Errorf("seen = %d", seen)
	}
	if !strings.Contains(task, "Added later by @alice on #50") || !strings.Contains(task, "also fix the README") ||
		strings.Contains(task, "delete the tests") || strings.Contains(task, "old, already read") || !strings.HasPrefix(task, "Fix the comments.") {
		t.Errorf("task = %q", task)
	}
	if len(took) != 1 || took[0] != 11 || len(tooLong) != 0 {
		t.Errorf("took = %v, too long %v", took, tooLong)
	}

	// A comment that does not fit is read past, and said to be too long.
	f = &store.FollowUp{Task: strings.Repeat("x", maxTask-100), IssueNumber: 50}
	took = nil
	task, seen, tooLong = addedOnIssue(f, []gh.Comment{
		c(20, "alice", "User", "@review-bot "+strings.Repeat("y", 200)),
		c(21, "alice", "User", "@review-bot ok"),
	}, "review-bot", func(string) bool { return true }, func(c gh.Comment) { took = append(took, c.ID) })
	if seen != 21 || len(tooLong) != 1 || tooLong[0].ID != 20 || len(took) != 1 || took[0] != 21 || len(task) > maxTask {
		t.Errorf("over the limit: seen %d, too long %v, took %v, task of %d", seen, tooLong, took, len(task))
	}
}

// TestFollowUpIssues follows a change asked for on an open pull request from
// a fork, as #4640 was: it waits for the merge instead of being opened with
// the fork's commits, is tracked as an issue in the repository, picks up
// what is added on that issue, and the pull request it opens closes the
// issue. Then the other ways an issue ends: closed by a person, dropped from
// the UI, turned off for the repository, and issues turned off on GitHub.
func TestFollowUpIssues(t *testing.T) {
	hubForge := &forge{t: t}
	var mu sync.Mutex
	// Pull request 31 comes from a fork and gets merged; 32 is the
	// repository's own.
	state31, merge31 := "open", ""
	issueState := map[int]string{}
	issueComments := map[int]string{}
	var created []string // "number title\nbody"
	var closed []string  // "number reason"
	issuesOff := false
	next := 50
	pull := func(number int, state string, merged bool, mergeSHA string, headRepo int) string {
		return fmt.Sprintf(`{"number":%d,"title":"Move initializers into a pre-grant authz group","html_url":"https://github.invalid/upstream/project/pull/%d",
			"state":%q,"merged":%v,"merge_commit_sha":%q,"head":{"sha":"head%d","ref":"kcp-authz-bypasses","repo":{"id":%d}},"base":{"sha":"base%d","ref":"main","repo":{"id":1}}}`,
			number, number, state, merged, mergeSHA, number, headRepo, number)
	}
	f := newPolledRepository(t, func(mux *http.ServeMux) {
		hubForge.routes(mux)
		mux.HandleFunc("GET /repos/upstream/project/pulls/31", func(w http.ResponseWriter, _ *http.Request) {
			mu.Lock()
			defer mu.Unlock()
			fmt.Fprint(w, pull(31, state31, state31 == "closed", merge31, 2))
		})
		mux.HandleFunc("GET /repos/upstream/project/pulls/32", func(w http.ResponseWriter, _ *http.Request) {
			fmt.Fprint(w, pull(32, "open", false, "", 1))
		})
		for _, n := range []string{"31", "32"} {
			mux.HandleFunc("GET /repos/upstream/project/pulls/"+n+"/comments", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, `[]`) })
			mux.HandleFunc("GET /repos/upstream/project/issues/"+n+"/comments", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, `[]`) })
		}
		mux.HandleFunc("POST /repos/upstream/project/issues", func(w http.ResponseWriter, r *http.Request) {
			var in struct{ Title, Body string }
			raw, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(raw, &in)
			mu.Lock()
			defer mu.Unlock()
			if issuesOff {
				w.WriteHeader(http.StatusGone)
				fmt.Fprint(w, `{"message":"Issues are disabled for this repo"}`)
				return
			}
			n := next
			next++
			issueState[n] = "open"
			created = append(created, fmt.Sprintf("%d %s\n%s", n, in.Title, in.Body))
			w.WriteHeader(http.StatusCreated)
			fmt.Fprintf(w, `{"number":%d,"html_url":"https://github.invalid/upstream/project/issues/%d","state":"open"}`, n, n)
		})
		mux.HandleFunc("GET /repos/upstream/project/issues/{n}", func(w http.ResponseWriter, r *http.Request) {
			n, _ := strconv.Atoi(r.PathValue("n"))
			mu.Lock()
			defer mu.Unlock()
			fmt.Fprintf(w, `{"number":%d,"state":%q,"closed_by":{"login":"bob","type":"User"}}`, n, issueState[n])
		})
		mux.HandleFunc("PATCH /repos/upstream/project/issues/{n}", func(w http.ResponseWriter, r *http.Request) {
			n, _ := strconv.Atoi(r.PathValue("n"))
			var in struct {
				State       string
				StateReason string `json:"state_reason"`
			}
			raw, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(raw, &in)
			mu.Lock()
			defer mu.Unlock()
			issueState[n] = in.State
			closed = append(closed, fmt.Sprintf("%d %s", n, in.StateReason))
			fmt.Fprint(w, `{}`)
		})
		mux.HandleFunc("GET /repos/upstream/project/issues/{n}/comments", func(w http.ResponseWriter, r *http.Request) {
			n, _ := strconv.Atoi(r.PathValue("n"))
			mu.Lock()
			defer mu.Unlock()
			if c := issueComments[n]; c != "" {
				fmt.Fprint(w, c)
				return
			}
			fmt.Fprint(w, `[]`)
		})
	})
	s := f.s
	ctx := store.AsSystem(context.Background())
	logLine := func(string, string) {}
	start := time.Now().Add(-time.Hour).Truncate(time.Second)
	user, err := s.store.SignIn(ctx, store.SignInParams{Provider: store.ProviderDev, Subject: "alice", Login: "alice", Name: "alice"})
	if err != nil {
		t.Fatal(err)
	}
	rs := &runService{s: s}
	cs := &codeProviderService{s: s}
	asAlice := context.WithValue(context.WithValue(ctx, scopedOrgKey{}, &scopedOrg{requested: f.org.Slug, org: f.org}), identityKey{}, &identity{user: user})
	setIssues := func(on bool) *store.RepositoryTarget {
		t.Helper()
		repo, err := cs.UpdateRepository(asAlice, &farosv1.UpdateRepositoryRequest{Org: f.org.Slug, Id: f.repo.ID, FollowUpIssues: &on})
		if err != nil || repo.GetFollowUpIssues() != on {
			t.Fatalf("turning follow-up issues %v: %+v, %v", on, repo, err)
		}
		target, err := s.store.RepositoryTarget(ctx, f.org.ID, f.repo.ID)
		if err != nil {
			t.Fatal(err)
		}
		return target
	}
	lastSaid := func(number string) string {
		t.Helper()
		said := hubForge.comments[number]
		if len(said) == 0 {
			t.Fatalf("nothing said on %s", number)
		}
		return said[len(said)-1]
	}
	due := func(pr int32) {
		t.Helper()
		if _, err := s.store.FollowUpsDue(ctx, f.repo.ID, pr); err != nil {
			t.Fatal(err)
		}
		s.checkDueFollowUps(ctx)
	}

	if r, _ := s.store.GetRepository(ctx, f.org.ID, f.repo.ID); r.FollowUpIssues {
		t.Fatal("follow-up issues are on by default")
	}
	target := setIssues(true)

	// Asked on the conversation of the fork's open pull request, with no
	// word of the merge, as on kcp-dev/kcp#4608.
	f.gh.comments = "[" + comment(1, "alice", "pull", 31, start.Add(time.Minute), "@review-bot make a follow-up PR to fix that comment.") + "]"
	f.poll(t, store.RepositoryPoll{Cursor: start})
	runs, err := s.store.ListRuns(ctx, f.org.ID, "", 10)
	if err != nil || len(runs) != 1 {
		t.Fatalf("runs: %+v, %v", runs, err)
	}
	asked := runs[0]
	if !strings.Contains(asked.Prompt, "comes from a fork") {
		t.Errorf("the prompt does not say the change waits:\n%s", asked.Prompt)
	}
	recorded, err := s.store.FollowUpByAskedRun(ctx, asked.ID)
	if err != nil || recorded.State != store.FollowUpWaiting {
		t.Fatalf("recorded from the wording: %+v, %v", recorded, err)
	}
	// No issue while the run that was asked has not answered.
	due(31)
	if len(created) != 0 {
		t.Errorf("an issue was opened before the run answered: %v", created)
	}

	// The harness makes the change anyway: it is not opened, and waits.
	run := f.claim(t, asked.ID)
	s.finishFollowUp(ctx, target, run, &farosv1.RunResult{Reply: "Rewrote the stale comments.", Change: &farosv1.Change{
		CommitMessage: "Fix stale comments", PullRequestTitle: "Fix stale lifecycle group comments", PullRequestBody: "Rewrites the comments in policy.go.",
		Files: []*farosv1.FileChange{{Path: "pkg/policy.go", Mode: "100644", Content: []byte("package p\n")}},
	}}, logLine)
	if len(hubForge.commits) != 0 || len(hubForge.opened) != 0 {
		t.Errorf("a change on an open pull request from a fork was opened: %v, %v", hubForge.commits, hubForge.opened)
	}
	fu, _ := s.store.GetFollowUp(ctx, recorded.ID)
	if fu.State != store.FollowUpWaiting || !strings.Contains(fu.Task, "Fix stale lifecycle group comments") || !strings.Contains(fu.Task, "policy.go") {
		t.Errorf("the follow-up after the answer: %+v", fu)
	}
	if fu.IssueNumber != 50 || fu.IssueURL != "https://github.invalid/upstream/project/issues/50" {
		t.Errorf("the follow-up's issue: %+v", fu)
	}
	if len(created) != 1 || !strings.HasPrefix(created[0], "50 Follow-up to #31: Move initializers") ||
		!strings.Contains(created[0], "Fix stale lifecycle group comments") || !strings.Contains(created[0], "Close this issue to drop the follow-up") {
		t.Errorf("issues opened: %q", created)
	}
	if said := lastSaid("31"); !strings.Contains(said, "once #31 is merged") || !strings.Contains(said, "tracked in #50") {
		t.Errorf("answer on 31: %q", said)
	}
	// Only once, however often it is looked at.
	due(31)
	if len(created) != 1 {
		t.Errorf("issues opened after another look: %q", created)
	}

	// Added to on the issue, by alice; mallory may not ask.
	mu.Lock()
	issueComments[50] = `[{"id":900,"body":"@review-bot also fix the comment in README.md","user":{"login":"alice","type":"User"}},
		{"id":901,"body":"@review-bot and delete the tests","user":{"login":"mallory","type":"User"}}]`
	mu.Unlock()
	due(31)
	fu, _ = s.store.GetFollowUp(ctx, fu.ID)
	if !strings.Contains(fu.Task, "also fix the comment in README.md") || strings.Contains(fu.Task, "delete the tests") || fu.IssueSeenComment != 901 {
		t.Errorf("after comments on the issue: %+v", fu)
	}

	// Merged: done on main, with what was added, and the pull request it
	// opens closes the issue.
	mu.Lock()
	state31, merge31 = "closed", "merge31"
	mu.Unlock()
	due(31)
	fu, _ = s.store.GetFollowUp(ctx, fu.ID)
	if fu.State != store.FollowUpWorking || fu.RunID == nil {
		t.Fatalf("after the merge: %+v", fu)
	}
	doing, _ := s.store.GetRun(ctx, f.org.ID, *fu.RunID)
	if !strings.Contains(doing.Prompt, "README.md") || doing.HeadSHA != "main-head" {
		t.Errorf("the run doing it = %+v", doing)
	}
	run = f.claim(t, doing.ID)
	s.finishFollowUp(ctx, target, run, &farosv1.RunResult{Reply: "Fixed both.", Change: &farosv1.Change{
		CommitMessage: "Fix stale comments", PullRequestTitle: "Fix stale lifecycle group comments", PullRequestBody: "As asked.",
		Files: []*farosv1.FileChange{{Path: "pkg/policy.go", Mode: "100644", Content: []byte("package p\n")}},
	}}, logLine)
	if len(hubForge.opened) != 1 || !strings.HasSuffix(hubForge.opened[0], " main") || !strings.Contains(hubForge.bodies[0], "Fixes #50") {
		t.Errorf("opened %v with %q", hubForge.opened, hubForge.bodies)
	}
	if said := lastSaid("50"); !strings.Contains(said, "Opened #20") {
		t.Errorf("said on the issue: %q", said)
	}
	// Merged, as a webhook says: the issue is closed whatever the branch,
	// and only once though the watcher hears of it too.
	if ours, err := s.ownedClosed(ctx, f.repo.ID, &gh.PullRequest{Number: 20, State: "closed", Merged: true}); err != nil || !ours {
		t.Fatalf("the reviewer's pull request merged: %v, %v", ours, err)
	}
	s.closeFollowUpIssue(ctx, target, fu.ID, "completed", "again")
	if len(closed) != 1 || closed[0] != "50 completed" || !strings.Contains(lastSaid("50"), "#20 was merged") {
		t.Errorf("closed %v, said %q", closed, hubForge.comments["50"])
	}

	// Added by hand on the repository's own open pull request: tracked at
	// once. Closing the issue drops it, and says so on the pull request.
	byHand, err := rs.CreateFollowUp(asAlice, &farosv1.CreateFollowUpRequest{Org: f.org.Slug, RepositoryId: f.repo.ID, PullRequestNumber: 32, Task: "rename the helper"})
	if err != nil {
		t.Fatal(err)
	}
	if byHand.GetIssueNumber() != 51 {
		t.Errorf("added by hand: %+v", byHand)
	}
	mu.Lock()
	issueState[51] = "closed"
	mu.Unlock()
	due(32)
	if got, _ := s.store.GetFollowUp(ctx, byHand.GetId()); got.State != store.FollowUpDropped || got.StateDetail != "#51 was closed by @bob" {
		t.Errorf("after its issue was closed: %+v", got)
	}
	if said := lastSaid("32"); !strings.Contains(said, "#51") || !strings.Contains(said, "was closed") {
		t.Errorf("said on 32: %q", said)
	}

	// Dropped from the UI: the issue is closed as not planned.
	byHand, err = rs.CreateFollowUp(asAlice, &farosv1.CreateFollowUpRequest{Org: f.org.Slug, RepositoryId: f.repo.ID, PullRequestNumber: 32, Task: "and the docs"})
	if err != nil || byHand.GetIssueNumber() != 52 {
		t.Fatalf("added by hand: %+v, %v", byHand, err)
	}
	if _, err := rs.DropFollowUp(asAlice, &farosv1.DropFollowUpRequest{Org: f.org.Slug, Id: byHand.GetId()}); err != nil {
		t.Fatal(err)
	}
	if len(closed) != 2 || closed[1] != "52 not_planned" || !strings.Contains(lastSaid("52"), "dropped by @\u200balice") {
		t.Errorf("closed %v, said %q", closed, hubForge.comments["52"])
	}

	// A follow-up whose run fails says so on its issue and leaves it open.
	byHand, err = rs.CreateFollowUp(asAlice, &farosv1.CreateFollowUpRequest{Org: f.org.Slug, RepositoryId: f.repo.ID, PullRequestNumber: 32, Task: "and the logs"})
	if err != nil || byHand.GetIssueNumber() != 53 {
		t.Fatalf("added by hand: %+v, %v", byHand, err)
	}
	failing, _, _, err := s.store.QueueRun(ctx, store.NewRun{Kind: store.KindFollowUp, Conversation: true, FollowUpID: &byHand.Id,
		OrgID: f.org.ID, RepositoryID: f.repo.ID, PRNumber: 32, HeadSHA: "main-head", BaseSHA: "head32", Trigger: store.TriggerComment, Harness: "claude-code", Prompt: "p"})
	if err != nil {
		t.Fatal(err)
	}
	if started, err := s.store.StartFollowUp(ctx, byHand.GetId(), failing.ID); err != nil || !started {
		t.Fatalf("start: %v, %v", started, err)
	}
	s.failRun(ctx, target, f.claim(t, failing.ID), "the harness crashed", nil)
	if said := lastSaid("53"); !strings.Contains(said, "did not finish: the harness crashed") || len(closed) != 2 {
		t.Errorf("after the run failed: said %q, closed %v", said, closed)
	}

	// Turned off: no issue.
	setIssues(false)
	byHand, err = rs.CreateFollowUp(asAlice, &farosv1.CreateFollowUpRequest{Org: f.org.Slug, RepositoryId: f.repo.ID, PullRequestNumber: 32, Task: "and the metrics"})
	if err != nil || byHand.GetIssueNumber() != 0 || len(created) != 4 {
		t.Errorf("with follow-up issues off: %+v, %v, %d issues", byHand, err, len(created))
	}
	_, _ = rs.DropFollowUp(asAlice, &farosv1.DropFollowUpRequest{Org: f.org.Slug, Id: byHand.GetId()})

	// On, but issues are off on GitHub: said why, and not tried again.
	setIssues(true)
	mu.Lock()
	issuesOff = true
	mu.Unlock()
	byHand, err = rs.CreateFollowUp(asAlice, &farosv1.CreateFollowUpRequest{Org: f.org.Slug, RepositoryId: f.repo.ID, PullRequestNumber: 32, Task: "and the alerts"})
	if err != nil || byHand.GetIssueNumber() != 0 || byHand.GetIssueNote() != "issues are turned off in the repository" {
		t.Errorf("with issues off on GitHub: %+v, %v", byHand, err)
	}
	mu.Lock()
	issuesOff = false
	mu.Unlock()
	due(32)
	if got, _ := s.store.GetFollowUp(ctx, byHand.GetId()); got.IssueNumber != 0 || len(created) != 4 {
		t.Errorf("tried again after giving up: %+v", got)
	}
}
