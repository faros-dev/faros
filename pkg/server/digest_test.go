package server

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	reagentv1 "github.com/railgrid/reagent/api/gen/reagent/v1"
	gh "github.com/railgrid/reagent/pkg/codeprovider/github"
	"github.com/railgrid/reagent/pkg/store"
)

func TestNextDigestDue(t *testing.T) {
	vilnius, err := time.LoadLocation("Europe/Vilnius")
	if err != nil {
		t.Fatal(err)
	}
	// Friday afternoon.
	friday := time.Date(2026, 12, 4, 15, 0, 0, 0, vilnius)
	tests := []struct {
		name string
		d    store.Digest
		now  time.Time
		want time.Time
	}{
		{"interval", store.Digest{IntervalSeconds: 7200}, friday, friday.Add(2 * time.Hour)},
		{"later today", store.Digest{Times: []string{"09:00", "16:30"}, Weekdays: []int32{1, 2, 3, 4, 5}, TimeZone: "Europe/Vilnius"},
			friday, time.Date(2026, 12, 4, 16, 30, 0, 0, vilnius)},
		{"skips the weekend", store.Digest{Times: []string{"09:00", "14:00"}, Weekdays: []int32{1, 2, 3, 4, 5}, TimeZone: "Europe/Vilnius"},
			friday, time.Date(2026, 12, 7, 9, 0, 0, 0, vilnius)},
		{"weekdays default to Monday to Friday", store.Digest{Times: []string{"09:00"}, TimeZone: "Europe/Vilnius"},
			friday, time.Date(2026, 12, 7, 9, 0, 0, 0, vilnius)},
		{"a weekend digest", store.Digest{Times: []string{"10:00"}, Weekdays: []int32{0, 6}, TimeZone: "Europe/Vilnius"},
			friday, time.Date(2026, 12, 5, 10, 0, 0, 0, vilnius)},
		{"unknown zone is UTC", store.Digest{Times: []string{"09:00"}, Weekdays: []int32{5}, TimeZone: "Mars/Olympus"},
			friday, time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := nextDigestDue(&tc.d, tc.now); !got.Equal(tc.want) {
				t.Errorf("next due = %s, want %s", got, tc.want)
			}
		})
	}
}

func TestValidateWebhookURL(t *testing.T) {
	tests := []struct {
		raw     string
		private bool
		ok      bool
	}{
		{"https://hooks.slack.com/services/T/B/x", false, true},
		{" https://example.com/hook ", false, true},
		{"http://example.com/hook", false, false},
		{"http://example.com/hook", true, true},
		{"https://localhost/hook", false, false},
		{"https://relay.localhost/hook", false, false},
		{"https://127.0.0.1/hook", false, false},
		{"https://[::1]/hook", false, false},
		{"https://10.1.2.3/hook", false, false},
		{"https://100.64.0.9/hook", false, false},
		{"https://169.254.169.254/latest", false, false},
		{"https://10.1.2.3/hook", true, true},
		{"https://user:pw@example.com/hook", false, false},
		{"https://example.com/hook#frag", false, false},
		{"ftp://example.com/hook", false, false},
		{"example.com/hook", false, false},
		{"", false, false},
	}
	for _, tc := range tests {
		_, err := validateWebhookURL(tc.raw, tc.private)
		if (err == nil) != tc.ok {
			t.Errorf("validateWebhookURL(%q, private=%t) = %v, want ok=%t", tc.raw, tc.private, err, tc.ok)
		}
	}
}

func TestValidateDigestAnswer(t *testing.T) {
	events := []digestEvent{
		{Key: "opened:a/b#1", Kind: eventOpened, Repository: "a/b", Number: 1, URL: "https://github.invalid/a/b/pull/1", Title: "One"},
		{Key: "stale:a/b#2", Kind: eventStale, Repository: "a/b", Number: 2, URL: "https://github.invalid/a/b/pull/2", Repeat: true},
	}
	answer := &reagentv1.DigestAnswer{
		Note: "  two   lines ",
		Items: []*reagentv1.DigestLine{
			{Key: "stale:a/b#2", Text: "still  no review\nafter 6 days"},
			{Key: "opened:a/b#1", Text: "alice opened <#1>"},
			{Key: "opened:a/b#1", Text: "again"},
			{Key: "made:up#9", Text: "invented"},
			{Key: "stale:a/b#2", Text: "   "},
		},
	}
	lines, note, dropped := validateDigestAnswer(events, answer)
	if dropped != 3 || note != "two lines" || len(lines) != 2 {
		t.Fatalf("lines=%d note=%q dropped=%d", len(lines), note, dropped)
	}
	if lines[0].Text != "still no review after 6 days" || lines[1].Event.Key != "opened:a/b#1" {
		t.Errorf("lines = %+v", lines)
	}
	text := renderDigestText(lines, note)
	if !strings.Contains(text, "- still no review after 6 days\n  https://github.invalid/a/b/pull/2\n") || !strings.HasSuffix(text, "\n\ntwo lines") {
		t.Errorf("text = %q", text)
	}
	d := &store.Digest{Name: "Up & coming", Login: "bob", Format: store.FormatSlack}
	slack, err := renderDigestPayload(d, lines, note, time.Unix(0, 0), "")
	if err != nil {
		t.Fatal(err)
	}
	var msg map[string]string
	if err := json.Unmarshal(slack, &msg); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(msg["text"], "*Up &amp; coming* · 2 items\n• <https://github.invalid/a/b/pull/2|a/b#2> still no review after 6 days\n• <https://github.invalid/a/b/pull/1|a/b#1> alice opened &lt;#1&gt;\n_two lines_") {
		t.Errorf("slack text = %q", msg["text"])
	}
	d.Format = store.FormatJSON
	body, err := renderDigestPayload(d, lines, note, time.Unix(0, 0).UTC(), "https://reagent.invalid/orgs/o/runs/r")
	if err != nil {
		t.Fatal(err)
	}
	var payload digestPayload
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Digest != "Up & coming" || payload.Login != "bob" || len(payload.Items) != 2 || !payload.Items[0].Repeat ||
		payload.Items[1].Text != "alice opened <#1>" || payload.RunURL == "" {
		t.Errorf("payload = %+v", payload)
	}
}

// digestForge is the part of GitHub a digest reads, for upstream/project.
type digestForge struct {
	mu       sync.Mutex
	issues   string
	comments string
	line     string
	pulls    string
	reviews  map[int]string
	checks   map[string]string
	requests []string
}

func (f *digestForge) handler() http.Handler {
	mux := http.NewServeMux()
	serve := func(pattern string, body func(r *http.Request) string) {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			f.mu.Lock()
			f.requests = append(f.requests, r.URL.Path)
			out := body(r)
			f.mu.Unlock()
			if out == "" {
				w.WriteHeader(http.StatusNotFound)
				fmt.Fprint(w, `{"message":"Not Found"}`)
				return
			}
			fmt.Fprint(w, out)
		})
	}
	serve("GET /repos/upstream/project/issues", func(*http.Request) string { return f.issues })
	serve("GET /repos/upstream/project/issues/comments", func(*http.Request) string { return f.comments })
	serve("GET /repos/upstream/project/pulls/comments", func(*http.Request) string { return f.line })
	serve("GET /repos/upstream/project/pulls", func(*http.Request) string { return f.pulls })
	serve("GET /repos/upstream/project/pulls/{n}/reviews", func(r *http.Request) string {
		var n int
		fmt.Sscanf(r.PathValue("n"), "%d", &n)
		if body, ok := f.reviews[n]; ok {
			return body
		}
		return "[]"
	})
	serve("GET /repos/upstream/project/commits/{sha}/check-runs", func(r *http.Request) string {
		if body, ok := f.checks[r.PathValue("sha")]; ok {
			return body
		}
		return `{"check_runs":[]}`
	})
	serve("GET /repos/upstream/project/commits/{sha}/status", func(*http.Request) string { return `{"state":"success","statuses":[]}` })
	serve("GET /repos/upstream/project/issues/{n}/comments", func(*http.Request) string { return "[]" })
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.requests = append(f.requests, "MISS "+r.URL.Path)
		f.mu.Unlock()
		w.WriteHeader(http.StatusNotFound)
		fmt.Fprint(w, `{"message":"Not Found"}`)
	})
	return mux
}

func issueJSON(n int, kind, login, title, body string, created time.Time, state string, assignees ...string) string {
	pr := ""
	if kind == "pull" {
		pr = `"pull_request":{},`
	}
	var as []string
	for _, a := range assignees {
		as = append(as, fmt.Sprintf(`{"login":%q,"type":"User"}`, a))
	}
	return fmt.Sprintf(`{"number":%d,"title":%q,"html_url":"https://github.invalid/upstream/project/%s/%d","state":%q,"body":%q,
		"user":{"login":%q,"type":"User"},%s"assignees":[%s],"labels":[{"name":"kind/bug"}],"created_at":%q,"updated_at":%q}`,
		n, title, kind, n, state, body, login, pr, strings.Join(as, ","), created.Format(time.RFC3339), created.Add(time.Minute).Format(time.RFC3339))
}

func pullJSON(n int, login, title, head string, created time.Time, draft bool, requested ...string) string {
	var rs []string
	for _, r := range requested {
		rs = append(rs, fmt.Sprintf(`{"login":%q,"type":"User"}`, r))
	}
	return fmt.Sprintf(`{"number":%d,"title":%q,"html_url":"https://github.invalid/upstream/project/pull/%d","state":"open","draft":%t,
		"user":{"login":%q,"type":"User"},"requested_reviewers":[%s],"assignees":[],"labels":[],
		"head":{"sha":%q,"ref":"feature"},"base":{"sha":"base","ref":"main"},"created_at":%q,"updated_at":%q}`,
		n, title, n, draft, login, strings.Join(rs, ","), head, created.Format(time.RFC3339), created.Format(time.RFC3339))
}

func commentJSON(id int, login, kind string, n int, at time.Time, body string) string {
	return fmt.Sprintf(`{"id":%d,"body":%q,"user":{"login":%q,"type":"User"},
		"html_url":"https://github.invalid/upstream/project/%s/%d#issuecomment-%d","created_at":%q,"updated_at":%q}`,
		id, body, login, kind, n, id, at.Format(time.RFC3339), at.Format(time.RFC3339))
}

func eventKeys(events []digestEvent) []string {
	keys := make([]string, 0, len(events))
	for _, e := range events {
		keys = append(keys, e.Key)
	}
	sort.Strings(keys)
	return keys
}

func TestLookAtDigest(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	cursor := now.Add(-time.Hour)
	forge := &digestForge{
		issues: "[" + strings.Join([]string{
			issueJSON(5, "pull", "bob", "Bob's change", "", now.Add(-48*time.Hour), "open"),
			issueJSON(3, "pull", "alice", "Alice's change", "Please look, this touches the API.", cursor.Add(10*time.Minute), "open"),
			issueJSON(7, "issues", "dave", "Crash on upgrade", "It crashes.", cursor.Add(20*time.Minute), "open"),
			issueJSON(9, "issues", "erin", "Old question", "", now.Add(-72*time.Hour), "closed"),
			issueJSON(8, "pull", "erin", "Erin's refactor", "", now.Add(-10*24*time.Hour), "open"),
			issueJSON(11, "pull", "dependabot[bot]", "Bump x", "", cursor.Add(5*time.Minute), "open"),
		}, ",") + "]",
		comments: "[" + strings.Join([]string{
			commentJSON(51, "carol", "pull", 5, cursor.Add(30*time.Minute), "LGTM but one nit on the error path."),
			commentJSON(71, "dave", "issues", 7, cursor.Add(25*time.Minute), "@bob can you look? You wrote this part."),
			commentJSON(72, "frank", "issues", 7, cursor.Add(26*time.Minute), "me too"),
			commentJSON(40, "carol", "pull", 5, cursor.Add(-2*time.Hour), "an old comment, edited"),
		}, ",") + "]",
		line: "[]",
		pulls: "[" + strings.Join([]string{
			pullJSON(8, "erin", "Erin's refactor", "ccc0000000000000000000000000000000000000", now.Add(-10*24*time.Hour), false),
			pullJSON(5, "bob", "Bob's change", "bbb0000000000000000000000000000000000000", now.Add(-48*time.Hour), false),
			pullJSON(3, "alice", "Alice's change", "aaa0000000000000000000000000000000000000", cursor.Add(10*time.Minute), false, "bob"),
			pullJSON(11, "dependabot[bot]", "Bump x", "ddd0000000000000000000000000000000000000", cursor.Add(5*time.Minute), false),
		}, ",") + "]",
		reviews: map[int]string{
			5: fmt.Sprintf(`[{"id":500,"user":{"login":"carol","type":"User"},"state":"CHANGES_REQUESTED","commit_id":"bbb0000000000000000000000000000000000000","submitted_at":%q}]`,
				cursor.Add(31*time.Minute).Format(time.RFC3339)),
		},
		checks: map[string]string{
			"bbb0000000000000000000000000000000000000": `{"check_runs":[{"id":1,"name":"unit","status":"completed","conclusion":"failure","html_url":"","app":{"slug":"github-actions"}},
				{"id":2,"name":"lint","status":"completed","conclusion":"success","app":{"slug":"github-actions"}}]}`,
		},
	}
	srv := httptest.NewServer(forge.handler())
	defer srv.Close()
	api := &gh.API{APIURL: srv.URL, Token: "t"}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))

	d := &store.Digest{
		ID: "d1", OrgID: "o1", Login: "bob", CursorAt: cursor,
		Repositories:      []store.DigestRepository{{FullName: "upstream/project", PullRequests: true, Issues: true, Unreviewed: true}},
		StaleAfterSeconds: 4 * 24 * 3600, RemindEverySeconds: 24 * 3600,
	}

	t.Run("everything, first look", func(t *testing.T) {
		look, err := lookAtDigest(context.Background(), d, api, now, nil, log)
		if err != nil {
			t.Fatal(err)
		}
		want := []string{
			"changes_requested:upstream/project#5:500",
			"checks_failed:upstream/project#5:bbb0000",
			"mentioned:upstream/project#7:72",
			"opened:upstream/project#11",
			"opened:upstream/project#3",
			"opened:upstream/project#7",
			"replied:upstream/project#5:51",
			"review_requested:upstream/project#3",
			"stale:upstream/project#8",
		}
		if got := eventKeys(look.Events); strings.Join(got, "\n") != strings.Join(want, "\n") {
			t.Errorf("events:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
		}
		byKey := map[string]digestEvent{}
		for _, e := range look.Events {
			byKey[e.Key] = e
		}
		if e := byKey["opened:upstream/project#3"]; !strings.HasPrefix(e.Detail, "you were asked to review it.") || e.Author != "alice" || e.Issue {
			t.Errorf("opened #3 = %+v", e)
		}
		if e := byKey["opened:upstream/project#7"]; !e.Issue || len(e.Labels) != 1 {
			t.Errorf("opened #7 = %+v", e)
		}
		if e := byKey["mentioned:upstream/project#7:72"]; strings.Join(e.By, ",") != "dave" || !strings.Contains(e.Detail, "can you look") {
			t.Errorf("mentioned = %+v", e)
		}
		if e := byKey["replied:upstream/project#5:51"]; strings.Join(e.By, ",") != "carol" || e.Detail != "LGTM but one nit on the error path." {
			t.Errorf("replied = %+v", e)
		}
		if e := byKey["checks_failed:upstream/project#5:bbb0000"]; e.Detail != "failed: unit" {
			t.Errorf("checks = %+v", e)
		}
		if e := byKey["stale:upstream/project#8"]; e.Repeat || e.Since == nil || !e.Since.Equal(now.Add(-10*24*time.Hour)) {
			t.Errorf("stale = %+v", e)
		}
		if len(look.Forget) != 1 || look.Forget[0].Number != 9 {
			t.Errorf("forget = %+v", look.Forget)
		}
		if !look.Cursor.Equal(now) {
			t.Errorf("cursor = %s", look.Cursor)
		}
		memory := map[string]targetMemory{}
		for _, m := range look.Memory {
			var tm targetMemory
			_ = json.Unmarshal(m.State, &tm)
			memory[m.Key] = tm
		}
		if m := memory["memory:upstream/project#5"]; m.Head != "bbb0000000000000000000000000000000000000" || !m.Reviewed || m.ChecksState != "failed" {
			t.Errorf("memory of #5 = %+v", m)
		}
		if m, ok := memory["memory:upstream/project#8"]; !ok || m.Reviewed {
			t.Errorf("memory of #8 = %+v (%t)", m, ok)
		}
	})

	t.Run("only mine", func(t *testing.T) {
		mine := *d
		mine.Repositories = []store.DigestRepository{{FullName: "upstream/project"}}
		look, err := lookAtDigest(context.Background(), &mine, api, now, nil, log)
		if err != nil {
			t.Fatal(err)
		}
		want := []string{
			"changes_requested:upstream/project#5:500",
			"checks_failed:upstream/project#5:bbb0000",
			"mentioned:upstream/project#7:72",
			"opened:upstream/project#3",
			"replied:upstream/project#5:51",
			"review_requested:upstream/project#3",
		}
		if got := eventKeys(look.Events); strings.Join(got, "\n") != strings.Join(want, "\n") {
			t.Errorf("events:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
		}
	})

	t.Run("only issues, not pull requests", func(t *testing.T) {
		issues := *d
		issues.Repositories = []store.DigestRepository{{FullName: "upstream/project", Issues: true}}
		look, err := lookAtDigest(context.Background(), &issues, api, now, nil, log)
		if err != nil {
			t.Fatal(err)
		}
		keys := strings.Join(eventKeys(look.Events), "\n")
		if !strings.Contains(keys, "opened:upstream/project#7") || strings.Contains(keys, "opened:upstream/project#11") || strings.Contains(keys, "stale:") {
			t.Errorf("events:\n%s", keys)
		}
	})

	t.Run("a day later", func(t *testing.T) {
		later := now.Add(25 * time.Hour)
		again := *d
		again.CursorAt = now.Add(24 * time.Hour)
		twoHoursAgo := later.Add(-2 * time.Hour)
		dayAgo := now
		head3, _ := json.Marshal(targetMemory{Head: "0ld0000000000000000000000000000000000000", HeadAt: now, ReviewedByMe: true, Participant: true})
		// What the first look said: the request is a day old, the stale and
		// the waiting reminders were repeated two hours ago, the failed check
		// was told.
		items := []store.DigestItem{
			{Key: "review_requested:upstream/project#3", Kind: eventReviewRequested, FirstSeenAt: dayAgo, LastSentAt: &dayAgo},
			{Key: "stale:upstream/project#8", Kind: eventStale, FirstSeenAt: dayAgo, LastSentAt: &twoHoursAgo},
			{Key: "waiting:upstream/project#5", Kind: eventWaiting, FirstSeenAt: dayAgo, LastSentAt: &twoHoursAgo},
			{Key: "checks_failed:upstream/project#5:bbb0000", Kind: eventChecksFailed, FirstSeenAt: dayAgo, LastSentAt: &dayAgo},
			{Key: "memory:upstream/project#3", Kind: itemMemory, State: head3},
		}
		look, err := lookAtDigest(context.Background(), &again, api, later, items, log)
		if err != nil {
			t.Fatal(err)
		}
		want := []string{
			"pushed:upstream/project#3:aaa0000",
			"waiting:upstream/project#3",
		}
		if got := eventKeys(look.Events); strings.Join(got, "\n") != strings.Join(want, "\n") {
			t.Errorf("events:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
		}
		for _, e := range look.Events {
			if e.Key == "waiting:upstream/project#3" && (e.Repeat || e.Since == nil || !e.Since.Equal(dayAgo)) {
				t.Errorf("waiting = %+v", e)
			}
		}
	})
}

func TestFinishDigest(t *testing.T) {
	s := testServer(t)
	s.cfg.ExternalURL = "https://reagent.invalid"
	s.cfg.WebhookAllowPrivate = true
	ctx := store.AsSystem(context.Background())

	var got struct {
		mu        sync.Mutex
		bodies    []string
		signature string
		fail      int
	}
	hook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		got.mu.Lock()
		defer got.mu.Unlock()
		if got.fail > 0 {
			got.fail--
			w.WriteHeader(http.StatusBadGateway)
			fmt.Fprint(w, "nope")
			return
		}
		got.bodies = append(got.bodies, string(body))
		got.signature = r.Header.Get(digestSignatureHeader)
		fmt.Fprint(w, "ok")
	}))
	defer hook.Close()

	user, err := s.store.SignIn(ctx, store.SignInParams{Provider: store.ProviderDev, Subject: "bob", Login: "bob", Name: "bob"})
	if err != nil {
		t.Fatal(err)
	}
	orgs, err := s.store.ListOrgs(ctx, user.ID)
	if err != nil || len(orgs) == 0 {
		t.Fatalf("orgs: %v, %v", orgs, err)
	}
	org := orgs[0]
	connID, _ := s.store.NewID(ctx)
	if _, err := s.store.InsertConnection(ctx, &store.Connection{ID: connID, OrgID: &org.ID, Kind: store.KindGitHubUser, Name: "bob", Slug: "bob",
		BaseURL: "https://github.invalid", APIURL: "https://api.github.invalid", ExternalID: "77",
		EncToken: s.box.Seal([]byte("t"), secretLabel(connID, "token"))}); err != nil {
		t.Fatal(err)
	}
	digestID, _ := s.store.NewID(ctx)
	cursorBefore := time.Now().Add(-time.Hour).Truncate(time.Second)
	d, err := s.store.InsertDigest(ctx, &store.Digest{
		ID: digestID, OrgID: org.ID, ConnectionID: connID, Name: "mornings", Login: "bob",
		Repositories:      []store.DigestRepository{{FullName: "upstream/project"}},
		IntervalSeconds:   3600,
		StaleAfterSeconds: 4 * 24 * 3600, RemindEverySeconds: 24 * 3600,
		WebhookURL: hook.URL, EncWebhookSecret: s.box.Seal([]byte("s3cret"), digestSecretLabel(digestID)),
		Format: store.FormatJSON, Enabled: true, TimeZone: "UTC",
	})
	if err != nil {
		t.Fatal(err)
	}
	next := time.Now().Add(time.Hour)
	if err := s.store.SetDigestLooked(ctx, d.ID, &next, &cursorBefore, ""); err != nil {
		t.Fatal(err)
	}
	events := []digestEvent{
		{Key: "opened:upstream/project#3", Kind: eventOpened, Repository: "upstream/project", Number: 3, Title: "Alice's change", URL: "https://github.invalid/upstream/project/pull/3", Author: "alice"},
		{Key: "stale:upstream/project#8", Kind: eventStale, Repository: "upstream/project", Number: 8, URL: "https://github.invalid/upstream/project/pull/8"},
	}
	eventsJSON, _ := json.Marshal(events)
	f := &polledRepository{s: s, org: org}
	queue := func() *store.Run {
		cursor := time.Now().Truncate(time.Second)
		run, _, _, err := s.store.QueueRun(ctx, store.NewRun{
			Kind: store.KindDigest, OrgID: org.ID, DigestID: &d.ID, DigestEvents: eventsJSON, DigestCursor: &cursor,
			Trigger: store.TriggerSchedule, Harness: "claude-code", Prompt: "digest", PRTitle: d.Name,
		})
		if err != nil {
			t.Fatal(err)
		}
		return f.claim(t, run.ID)
	}
	logLine := func(string, string) {}

	// Delivery fails twice and then works: three attempts, one message.
	got.fail = 2
	run := queue()
	s.finishDigest(ctx, run, &reagentv1.RunResult{Digest: &reagentv1.DigestAnswer{
		Items: []*reagentv1.DigestLine{{Key: "opened:upstream/project#3", Text: "alice opened #3 and asked you"}, {Key: "nope", Text: "x"}},
		Note:  "quiet otherwise",
	}}, logLine)
	finished, err := s.store.GetRun(ctx, org.ID, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if finished.Status != store.RunSucceeded || !strings.Contains(finished.Summary, "alice opened #3") || !strings.Contains(finished.Summary, "quiet otherwise") {
		t.Fatalf("run = %s %q (%s)", finished.Status, finished.Summary, finished.StatusDetail)
	}
	got.mu.Lock()
	if len(got.bodies) != 1 {
		t.Fatalf("webhook got %d messages", len(got.bodies))
	}
	mac := hmac.New(sha256.New, []byte("s3cret"))
	mac.Write([]byte(got.bodies[0]))
	if got.signature != "sha256="+hex.EncodeToString(mac.Sum(nil)) {
		t.Errorf("signature = %q", got.signature)
	}
	var payload digestPayload
	if err := json.Unmarshal([]byte(got.bodies[0]), &payload); err != nil {
		t.Fatal(err)
	}
	got.mu.Unlock()
	if payload.Digest != "mornings" || len(payload.Items) != 1 || payload.Items[0].URL != "https://github.invalid/upstream/project/pull/3" ||
		!strings.Contains(payload.RunURL, "/orgs/"+org.Slug+"/runs/"+run.ID) {
		t.Errorf("payload = %+v", payload)
	}
	deliveries, err := s.store.ListDigestDeliveries(ctx, org.ID, d.ID, 10)
	if err != nil || len(deliveries) != 3 {
		t.Fatalf("deliveries = %+v, %v", deliveries, err)
	}
	if deliveries[0].StatusCode != 200 || deliveries[0].Response != "ok" || deliveries[2].StatusCode != 502 || deliveries[2].Error == "" {
		t.Errorf("deliveries = %+v", deliveries)
	}
	after, err := s.store.GetDigest(ctx, org.ID, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !after.CursorAt.After(cursorBefore) || after.LastSentAt == nil {
		t.Errorf("digest after sending: cursor %s, last sent %v", after.CursorAt, after.LastSentAt)
	}
	items, err := s.store.ListDigestItems(ctx, d.ID)
	if err != nil || len(items) != 1 || items[0].Key != "opened:upstream/project#3" || items[0].LastSentAt == nil || items[0].Text != "alice opened #3 and asked you" {
		t.Errorf("items = %+v, %v", items, err)
	}

	// A delivery that never works fails the run and leaves the cursor, so
	// the next look says the same things.
	cursorNow := after.CursorAt
	got.fail = 10
	run = queue()
	s.finishDigest(ctx, run, &reagentv1.RunResult{Digest: &reagentv1.DigestAnswer{
		Items: []*reagentv1.DigestLine{{Key: "stale:upstream/project#8", Text: "#8 has no review"}},
	}}, logLine)
	failed, _ := s.store.GetRun(ctx, org.ID, run.ID)
	if failed.Status != store.RunFailed || !strings.Contains(failed.StatusDetail, "could not be delivered") {
		t.Fatalf("run = %s %q", failed.Status, failed.StatusDetail)
	}
	after, _ = s.store.GetDigest(ctx, org.ID, d.ID)
	if !after.CursorAt.Equal(cursorNow) || after.LastError == "" {
		t.Errorf("digest after a failed delivery: cursor %s (was %s), error %q", after.CursorAt, cursorNow, after.LastError)
	}

	// Nothing worth saying moves the cursor without sending.
	got.fail = 0
	run = queue()
	s.finishDigest(ctx, run, &reagentv1.RunResult{Digest: &reagentv1.DigestAnswer{}}, logLine)
	quiet, _ := s.store.GetRun(ctx, org.ID, run.ID)
	if quiet.Status != store.RunSucceeded || quiet.StatusDetail != "nothing worth saying" {
		t.Errorf("run = %s %q", quiet.Status, quiet.StatusDetail)
	}
	got.mu.Lock()
	if len(got.bodies) != 1 {
		t.Errorf("webhook got %d messages, want still 1", len(got.bodies))
	}
	got.mu.Unlock()
}
