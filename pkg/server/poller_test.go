package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/faros-dev/faros/pkg/secrets"
	"github.com/faros-dev/faros/pkg/store"
)

// testServer returns a Server on a fresh, migrated database, without its HTTP
// side. Like the store's tests it needs a real Postgres: run with
// `make test-db`, or set FAROS_TEST_DATABASE_URL.
func testServer(t *testing.T) *Server {
	t.Helper()
	admin := os.Getenv("FAROS_TEST_DATABASE_URL")
	if admin == "" {
		t.Skip("FAROS_TEST_DATABASE_URL is not set; run `make test-db`")
	}
	ctx := store.AsSystem(context.Background())
	name := fmt.Sprintf("faros_server_test_%d", time.Now().UnixNano())
	conn, err := pgx.Connect(ctx, admin)
	if err != nil {
		t.Fatalf("connect to test server: %v", err)
	}
	if _, err := conn.Exec(ctx, `CREATE DATABASE `+name); err != nil {
		t.Fatalf("create database: %v", err)
	}
	conn.Close(ctx)
	u, err := url.Parse(admin)
	if err != nil {
		t.Fatal(err)
	}
	u.Path = "/" + name
	st, err := store.Open(ctx, u.String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		st.Close()
		if conn, err := pgx.Connect(ctx, admin); err == nil {
			_, _ = conn.Exec(ctx, `DROP DATABASE `+name+` WITH (FORCE)`)
			conn.Close(ctx)
		}
	})
	if err := st.Migrate(ctx); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	return &Server{
		store: st, tunnels: newTunnelRegistry(), log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		box: secrets.NewInsecureDev(), runs: newRunTracker(), dispatchWake: make(chan struct{}, 1), ownedWake: make(chan struct{}, 1),
	}
}

// fakeGitHub is the part of GitHub a poll touches, for one repository.
type fakeGitHub struct {
	mu       sync.Mutex
	comments string // JSON array served for the comment list
	etag     string
	status   int // when not 0, every comment list answers with it
	// limitReset, when set, makes the comment list answer as GitHub does
	// when the hourly rate limit is used up.
	limitReset time.Time
	listed     int
	reactions  []string

	// What the comments on lines of the diff are served from.
	lineComments string            // JSON array for the list of the repository; empty means none
	byID         map[int]string    // one comment, by its ID
	thread       string            // JSON array for the comments of pull request 9
	fetched      []string          // IDs of the single comments asked for
	replies      map[string]string // posted replies, by the comment replied to
	// merged9 serves pull request 9 as merged into main, as merge9. It is
	// open otherwise, from a fork.
	merged9 bool
	// events is the JSON array served for the issue events, newest first;
	// empty means none.
	events       string
	eventsListed int
	// extend adds routes for what a test needs beyond this.
	extend func(mux *http.ServeMux)
}

func (f *fakeGitHub) handler(t *testing.T) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /repos/upstream/project/issues/comments", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.listed++
		if r.Header.Get("Authorization") != "Bearer the-token" {
			t.Errorf("comment list asked with %q", r.Header.Get("Authorization"))
		}
		switch {
		case !f.limitReset.IsZero():
			w.Header().Set("X-RateLimit-Remaining", "0")
			w.Header().Set("X-RateLimit-Reset", fmt.Sprint(f.limitReset.Unix()))
			w.WriteHeader(http.StatusForbidden)
			fmt.Fprint(w, `{"message":"API rate limit exceeded for user ID 7."}`)
		case f.status != 0:
			w.WriteHeader(f.status)
			fmt.Fprint(w, `{"message":"Bad credentials"}`)
		case f.etag != "" && r.Header.Get("If-None-Match") == f.etag:
			w.WriteHeader(http.StatusNotModified)
		default:
			w.Header().Set("ETag", f.etag)
			fmt.Fprint(w, f.comments)
		}
	})
	pull := func(number int, state string) string {
		return fmt.Sprintf(`{"number":%d,"title":"Add a thing","html_url":"https://github.invalid/upstream/project/pull/%d",
			"state":%q,"head":{"sha":"head%d","ref":"feature","repo":{"id":2}},"base":{"sha":"base%d","ref":"main","repo":{"id":1}}}`,
			number, number, state, number, number)
	}
	mux.HandleFunc("GET /repos/upstream/project/pulls/9", func(w http.ResponseWriter, _ *http.Request) {
		f.mu.Lock()
		merged := f.merged9
		f.mu.Unlock()
		if merged {
			fmt.Fprint(w, strings.Replace(pull(9, "closed"), `"state":"closed"`, `"state":"closed","merged":true,"merge_commit_sha":"merge9"`, 1))
			return
		}
		fmt.Fprint(w, pull(9, "open"))
	})
	mux.HandleFunc("GET /repos/upstream/project/pulls/10", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, pull(10, "closed")) })
	mux.HandleFunc("GET /repos/upstream/project/pulls/comments", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.etag != "" && r.Header.Get("If-None-Match") == f.etag {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("ETag", f.etag)
		if f.lineComments == "" {
			fmt.Fprint(w, "[]")
			return
		}
		fmt.Fprint(w, f.lineComments)
	})
	mux.HandleFunc("GET /repos/upstream/project/pulls/comments/{id}", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.fetched = append(f.fetched, r.PathValue("id"))
		id, _ := strconv.Atoi(r.PathValue("id"))
		if body, ok := f.byID[id]; ok {
			fmt.Fprint(w, body)
			return
		}
		w.WriteHeader(http.StatusNotFound)
		fmt.Fprint(w, `{"message":"Not Found"}`)
	})
	mux.HandleFunc("GET /repos/upstream/project/pulls/9/comments", func(w http.ResponseWriter, _ *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		fmt.Fprint(w, f.thread)
	})
	mux.HandleFunc("POST /repos/upstream/project/pulls/9/comments/{id}/replies", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Body string `json:"body"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			t.Errorf("reply body: %v", err)
		}
		f.mu.Lock()
		if f.replies == nil {
			f.replies = map[string]string{}
		}
		f.replies[r.PathValue("id")] = in.Body
		f.mu.Unlock()
		w.WriteHeader(http.StatusCreated)
		fmt.Fprint(w, `{"html_url":"https://github.invalid/upstream/project/pull/9#discussion_r900"}`)
	})
	mux.HandleFunc("POST /repos/upstream/project/pulls/comments/{id}/reactions", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.reactions = append(f.reactions, "line:"+r.PathValue("id"))
		f.mu.Unlock()
		w.WriteHeader(http.StatusCreated)
		fmt.Fprint(w, `{"id":1}`)
	})
	mux.HandleFunc("POST /repos/upstream/project/issues/comments/{id}/reactions", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.reactions = append(f.reactions, r.PathValue("id"))
		f.mu.Unlock()
		w.WriteHeader(http.StatusCreated)
		fmt.Fprint(w, `{"id":1}`)
	})
	mux.HandleFunc("GET /repos/upstream/project/issues/events", func(w http.ResponseWriter, _ *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.eventsListed++
		if f.events == "" {
			fmt.Fprint(w, "[]")
			return
		}
		fmt.Fprint(w, f.events)
	})
	if f.extend != nil {
		f.extend(mux)
	}
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		fmt.Fprint(w, `{"message":"Not Found"}`)
	})
	return mux
}

func comment(id int, login, kind string, number int, at time.Time, body string) string {
	return fmt.Sprintf(`{"id":%d,"body":%q,"user":{"login":%q,"type":"User"},
		"html_url":"https://github.invalid/upstream/project/%s/%d#issuecomment-%d","updated_at":%q}`,
		id, body, login, kind, number, id, at.Format(time.RFC3339))
}

// polledRepository is a server with one repository, upstream/project, added by
// hand through the GitHub user review-bot, whose commands alice may give too.
type polledRepository struct {
	s    *Server
	gh   *fakeGitHub
	org  *store.Org
	conn *store.Connection
	repo *store.Repository
}

func newPolledRepository(t *testing.T, extend ...func(mux *http.ServeMux)) *polledRepository {
	t.Helper()
	s := testServer(t)
	ctx := store.AsSystem(context.Background())
	gh := &fakeGitHub{etag: `"one"`}
	if len(extend) > 0 {
		gh.extend = extend[0]
	}
	srv := httptest.NewServer(gh.handler(t))
	t.Cleanup(srv.Close)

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
	conn, err := s.store.InsertConnection(ctx, &store.Connection{
		ID: id, OrgID: &org.ID, Kind: store.KindGitHubUser, Name: "review-bot", Slug: "review-bot",
		BaseURL: "https://github.invalid", APIURL: srv.URL, ExternalID: "7",
		EncToken:      s.box.Seal([]byte("the-token"), secretLabel(id, "token")),
		TriggerLogins: []string{"review-bot", "alice"},
	})
	if err != nil {
		t.Fatal(err)
	}
	inst, err := s.userInstallation(ctx, conn, org.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	repo, err := s.store.ImportRepository(ctx, inst, store.RepositoryDetails{ExternalID: "500", FullName: "upstream/project"})
	if err != nil {
		t.Fatal(err)
	}
	return &polledRepository{s: s, gh: gh, org: org, conn: conn, repo: repo}
}

// poll polls the repository once, starting from p.
func (f *polledRepository) poll(t *testing.T, p store.RepositoryPoll) bool {
	t.Helper()
	p.ID, p.OrgID, p.ConnectionID = f.repo.ID, f.org.ID, f.conn.ID
	return f.s.pollRepository(store.AsSystem(context.Background()), p)
}

func TestPollRepositoryQueuesReviewCommands(t *testing.T) {
	f := newPolledRepository(t)
	s, gh, org, conn, repo := f.s, f.gh, f.org, f.conn, f.repo
	ctx := store.AsSystem(context.Background())

	start := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	at := func(minutes int) time.Time { return start.Add(time.Duration(minutes) * time.Minute) }
	gh.comments = "[" + strings.Join([]string{
		comment(1, "alice", "pull", 9, at(1), "/review focus on the tests"),
		comment(2, "mallory", "pull", 9, at(2), "/review"),
		comment(3, "alice", "pull", 9, at(3), "nice work"),
		comment(4, "alice", "issues", 3, at(4), "/review"),
		comment(5, "alice", "pull", 10, at(5), "@review-bot review"),
	}, ",") + "]"

	poll := func(p store.RepositoryPoll) bool { t.Helper(); return f.poll(t, p) }
	// state reads back what the next poll would start from.
	state := func() (store.RepositoryPoll, *store.Repository) {
		t.Helper()
		next, err := s.store.RepositoryPollState(ctx, repo.ID)
		if err != nil {
			t.Fatal(err)
		}
		target, err := s.store.RepositoryTarget(ctx, org.ID, repo.ID)
		if err != nil {
			t.Fatal(err)
		}
		return *next, &target.Repository
	}
	check := func(wantRuns, wantDeliveries int) {
		t.Helper()
		runs, err := s.store.ListRuns(ctx, org.ID, "", 50)
		if err != nil || len(runs) != wantRuns {
			t.Fatalf("%d runs (%v), want %d", len(runs), err, wantRuns)
		}
		deliveries, err := s.store.ListDeliveries(ctx, org.ID, 50)
		if err != nil || len(deliveries) != wantDeliveries {
			t.Fatalf("%d deliveries (%v), want %d: %+v", len(deliveries), err, wantDeliveries, deliveries)
		}
	}

	poll(store.RepositoryPoll{Cursor: start})

	// One review: asked for by someone on the list, on an open pull request.
	check(1, 3)
	runs, _ := s.store.ListRuns(ctx, org.ID, "", 50)
	run := runs[0]
	if run.PRNumber != 9 || run.Trigger != store.TriggerComment || run.HeadSHA != "head9" || run.Status != store.RunQueued {
		t.Errorf("run = %+v", run)
	}
	full, err := s.store.GetRun(ctx, org.ID, run.ID)
	if err != nil || !strings.Contains(full.Prompt, "focus on the tests") {
		t.Errorf("the note did not reach the prompt: %v", err)
	}
	details := map[string]string{}
	deliveries, _ := s.store.ListDeliveries(ctx, org.ID, 50)
	for _, d := range deliveries {
		details[d.DeliveryID] = d.Status + ": " + d.Detail
		if d.Event != "issue_comment" || d.Action != "polled" || d.Repository != "upstream/project" {
			t.Errorf("delivery = %+v", d)
		}
	}
	for id, want := range map[string]string{
		"comment:1": "processed: pull request #9: review queued at the request of @alice",
		"comment:2": "ignored: pull request #9: @mallory is not among the people who may ask review-bot for reviews",
		"comment:5": "ignored: pull request #10: the pull request is closed",
	} {
		if details[id] != want {
			t.Errorf("%s = %q, want %q", id, details[id], want)
		}
	}
	// The eyes reaction is posted in the background.
	deadline := time.Now().Add(5 * time.Second)
	for {
		gh.mu.Lock()
		reactions := strings.Join(gh.reactions, ",")
		gh.mu.Unlock()
		if reactions == "1" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("reactions = %q, want one on comment 1", reactions)
		}
		time.Sleep(20 * time.Millisecond)
	}

	// The next poll starts at the newest comment seen and asks afresh.
	next, _ := state()
	if !next.Cursor.Equal(at(5)) || next.ETag != "" || next.ReviewETag != "" {
		t.Errorf("next poll = %+v, want cursor %s and no ETag", next, at(5))
	}
	// GitHub returns the comment at the cursor again; nothing is done twice.
	gh.comments = "[" + comment(5, "alice", "pull", 10, at(5), "@review-bot review") + "]"
	poll(next)
	check(1, 3)
	next, _ = state()
	if !next.Cursor.Equal(at(5)) || next.ETag != `"one"` || next.ReviewETag != `"one"` {
		t.Errorf("after an unchanged poll = %+v", next)
	}
	// Unchanged since: GitHub says so and nothing is read.
	poll(next)
	check(1, 3)

	// A rejected token is reported on the repository, and the cursor stays.
	gh.status = http.StatusUnauthorized
	poll(next)
	next, stored := state()
	if !strings.Contains(stored.PollError, "no longer accepts the token") || !next.Cursor.Equal(at(5)) {
		t.Errorf("after a 401: error %q, next %+v", stored.PollError, next)
	}
	// It clears once polling works again, even when nothing changed.
	gh.status = 0
	poll(next)
	if _, stored = state(); stored.PollError != "" {
		t.Errorf("the error stayed after a good poll: %q", stored.PollError)
	}

	// A rate limit is the token's: polling stops until GitHub says it lifts
	// and then goes on half as often. The cursor stays.
	gh.limitReset = time.Now().Add(20 * time.Minute).Truncate(time.Second)
	if !poll(next) {
		t.Error("a rate limit was not reported as one")
	}
	next, stored = state()
	slowed, err := s.store.Connection(ctx, conn.ID)
	if err != nil {
		t.Fatal(err)
	}
	if slowed.PollIntervalSeconds != 60 || slowed.EffectivePollSeconds() != 120 || slowed.PollLimitedAt == nil ||
		slowed.PollPausedUntil == nil || !slowed.PollPausedUntil.Equal(gh.limitReset) {
		t.Errorf("after a rate limit: %+v", slowed)
	}
	if !strings.Contains(stored.PollError, "rate limited") || !next.Cursor.Equal(at(5)) {
		t.Errorf("after a rate limit: error %q, next %+v", stored.PollError, next)
	}
	if due, err := s.store.ClaimRepositoriesToPoll(ctx, 10); err != nil || len(due) != 0 {
		t.Errorf("polled while GitHub said to wait: %+v, %v", due, err)
	}
	gh.limitReset = time.Time{}
	poll(next)
	if _, stored = state(); stored.PollError != "" {
		t.Errorf("the rate limit stayed on the repository after a good poll: %q", stored.PollError)
	}

	// A review asked for again replaces the one still waiting.
	gh.etag = `"two"`
	gh.comments = "[" + comment(6, "review-bot", "pull", 9, at(6), "@review-bot /review") + "]"
	poll(next)
	check(2, 4)
}

func TestPollRepositoryQueuesLabels(t *testing.T) {
	f := newPolledRepository(t)
	ctx := store.AsSystem(context.Background())
	start := time.Now().Add(time.Hour).UTC().Truncate(time.Second)
	event := func(id int, event, label, login string, number int, pull bool, minutes int) string {
		pr := ""
		if pull {
			pr = `,"pull_request":{}`
		}
		return fmt.Sprintf(`{"id":%d,"event":%q,"label":{"name":%q},"actor":{"login":%q},"created_at":%q,"issue":{"number":%d%s}}`,
			id, event, label, login, start.Add(time.Duration(minutes)*time.Minute).Format(time.RFC3339), number, pr)
	}
	f.gh.comments = "[]"
	// Newest first, as GitHub lists them.
	f.gh.events = "[" + strings.Join([]string{
		event(8, "labeled", "ai-review", "alice", 10, true, 7),
		event(7, "labeled", "ai-review", "alice", 3, false, 6),
		event(6, "unlabeled", "ai-review", "alice", 9, true, 5),
		event(5, "labeled", "bug", "alice", 9, true, 4),
		event(4, "labeled", "ai-review", "mallory", 9, true, 3),
		event(3, "labeled", "AI-Review", "alice", 9, true, 2),
		event(2, "labeled", "ai-review", "alice", 9, true, -5),
	}, ",") + "]"
	next := func() store.RepositoryPoll {
		t.Helper()
		p, err := f.s.store.RepositoryPollState(ctx, f.repo.ID)
		if err != nil {
			t.Fatal(err)
		}
		return *p
	}
	check := func(wantRuns, wantDeliveries int) map[string]string {
		t.Helper()
		runs, err := f.s.store.ListRuns(ctx, f.org.ID, "", 50)
		if err != nil || len(runs) != wantRuns {
			t.Fatalf("%d runs (%v), want %d", len(runs), err, wantRuns)
		}
		deliveries, err := f.s.store.ListDeliveries(ctx, f.org.ID, 50)
		if err != nil || len(deliveries) != wantDeliveries {
			t.Fatalf("%d deliveries (%v), want %d: %+v", len(deliveries), err, wantDeliveries, deliveries)
		}
		details := map[string]string{}
		for _, d := range deliveries {
			details[d.DeliveryID] = d.Status + ": " + d.Detail
		}
		return details
	}

	// Without labels on the connection, events are not even asked for.
	f.poll(t, next())
	check(0, 0)
	if f.gh.eventsListed != 0 {
		t.Errorf("events listed %d times without labels", f.gh.eventsListed)
	}

	f.conn.TriggerLabels = []string{"ai-review"}
	if _, err := f.s.store.UpdateConnection(ctx, f.conn); err != nil {
		t.Fatal(err)
	}
	from := next()
	from.EventCursor = start
	f.poll(t, from)
	details := check(1, 3)
	for id, want := range map[string]string{
		"labeled:3": `processed: pull request #9: review queued, @alice applied the label "AI-Review"`,
		"labeled:4": `ignored: pull request #9: @mallory applied the label "ai-review" but is not among the people who may ask review-bot for reviews`,
		"labeled:8": "ignored: pull request #10: the pull request is closed",
	} {
		if details[id] != want {
			t.Errorf("%s = %q, want %q", id, details[id], want)
		}
	}
	runs, _ := f.s.store.ListRuns(ctx, f.org.ID, "", 50)
	if runs[0].PRNumber != 9 || runs[0].Trigger != store.TriggerLabel || runs[0].HeadSHA != "head9" {
		t.Errorf("run = %+v", runs[0])
	}

	// The event at the cursor comes back; nothing is done twice.
	if got := next().EventCursor; !got.Equal(start.Add(7 * time.Minute)) {
		t.Errorf("event cursor = %s", got)
	}
	f.poll(t, next())
	check(1, 3)

	// Applying the label again asks again.
	f.gh.events = "[" + event(9, "labeled", "ai-review", "alice", 9, true, 8) + "]"
	f.poll(t, next())
	check(2, 4)
}
