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
	"unicode/utf8"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	farosv1 "github.com/faros-dev/faros/api/gen/faros/v1"
	gh "github.com/faros-dev/faros/pkg/codeprovider/github"
	"github.com/faros-dev/faros/pkg/store"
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
	answer := &farosv1.DigestAnswer{
		Note: "  two   lines ",
		Items: []*farosv1.DigestLine{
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
	if !strings.HasPrefix(text, "a/b\n- still no review after 6 days\n  https://github.invalid/a/b/pull/2\n") || !strings.HasSuffix(text, "\n\ntwo lines") {
		t.Errorf("text = %q", text)
	}
	kept, err := renderDigestMessage(lines, note)
	if err != nil {
		t.Fatal(err)
	}
	pb := digestMessagePB(kept)
	if pb == nil || pb.GetNote() != "two lines" || len(pb.GetLines()) != 2 || pb.GetLines()[0].GetKey() != "stale:a/b#2" ||
		!pb.GetLines()[0].GetRepeat() || pb.GetLines()[1].GetUrl() != "https://github.invalid/a/b/pull/1" || pb.GetLines()[1].GetNumber() != 1 {
		t.Errorf("kept message = %+v", pb)
	}
	if digestMessagePB(nil) != nil || digestMessagePB([]byte("nonsense")) != nil {
		t.Error("a run without a kept message got one")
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
	if !strings.HasPrefix(msg["text"], "*Up &amp; coming* · 2 items\n*a/b*\n• <https://github.invalid/a/b/pull/2|#2> still no review after 6 days\n• <https://github.invalid/a/b/pull/1|#1> alice opened &lt;#1&gt;\n_two lines_") {
		t.Errorf("slack text = %q", msg["text"])
	}
	d.Format = store.FormatJSON
	body, err := renderDigestPayload(d, lines, note, time.Unix(0, 0).UTC(), "https://faros.invalid/orgs/o/runs/r")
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
	// threads is the conversation of one issue, by number; "[]" when unset.
	threads map[int]string
	// threadsFail makes reading a thread fail, as GitHub sometimes does.
	threadsFail bool
	// limitReset, when set, makes every request answer as GitHub does when
	// the hourly rate limit is used up.
	limitReset time.Time
	requests   []string
}

func (f *digestForge) handler() http.Handler {
	mux := http.NewServeMux()
	serve := func(pattern string, body func(r *http.Request) string) {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			f.mu.Lock()
			f.requests = append(f.requests, r.URL.Path)
			if !f.limitReset.IsZero() {
				f.mu.Unlock()
				w.Header().Set("X-RateLimit-Remaining", "0")
				w.Header().Set("X-RateLimit-Reset", fmt.Sprint(f.limitReset.Unix()))
				w.WriteHeader(http.StatusForbidden)
				fmt.Fprint(w, `{"message":"API rate limit exceeded for user ID 7."}`)
				return
			}
			out := body(r)
			f.mu.Unlock()
			if out == "" {
				w.WriteHeader(http.StatusNotFound)
				fmt.Fprint(w, `{"message":"Not Found"}`)
				return
			}
			if out == "FAIL" {
				w.WriteHeader(http.StatusInternalServerError)
				fmt.Fprint(w, `{"message":"Server Error"}`)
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
	serve("GET /repos/upstream/project/issues/{n}/comments", func(r *http.Request) string {
		if f.threadsFail {
			return "FAIL"
		}
		var n int
		fmt.Sscanf(r.PathValue("n"), "%d", &n)
		if body, ok := f.threads[n]; ok {
			return body
		}
		return "[]"
	})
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

// digestFixtureNow and digestFixtureCursor are the time of the look and the
// digest's cursor that newDigestForge is built around.
var (
	digestFixtureNow    = time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	digestFixtureCursor = digestFixtureNow.Add(-time.Hour)
)

// newDigestForge is upstream/project as bob sees it: his own pull request #5
// with a reply, a change request and a failed check; alice's #3 asking him to
// review; dave's issue #7 mentioning him; erin's unreviewed #8; a bot's #11;
// gina's old issue #12 where bob commented before and hank now replied; and
// erin's closed #9.
func newDigestForge() *digestForge {
	now, cursor := digestFixtureNow, digestFixtureCursor
	return &digestForge{
		issues: "[" + strings.Join([]string{
			issueJSON(5, "pull", "bob", "Bob's change", "", now.Add(-48*time.Hour), "open"),
			issueJSON(3, "pull", "alice", "Alice's change", "Please look, this touches the API.", cursor.Add(10*time.Minute), "open"),
			issueJSON(7, "issues", "dave", "Crash on upgrade", "It crashes.", cursor.Add(20*time.Minute), "open"),
			issueJSON(9, "issues", "erin", "Old question", "", now.Add(-72*time.Hour), "closed"),
			issueJSON(8, "pull", "erin", "Erin's refactor", "", now.Add(-10*24*time.Hour), "open"),
			issueJSON(11, "pull", "dependabot[bot]", "Bump x", "", cursor.Add(5*time.Minute), "open"),
			issueJSON(12, "issues", "gina", "Flaky test", "", now.Add(-5*24*time.Hour), "open"),
		}, ",") + "]",
		comments: "[" + strings.Join([]string{
			commentJSON(51, "carol", "pull", 5, cursor.Add(30*time.Minute), "LGTM but one nit on the error path."),
			commentJSON(71, "dave", "issues", 7, cursor.Add(25*time.Minute), "@bob can you look? You wrote this part."),
			commentJSON(72, "frank", "issues", 7, cursor.Add(26*time.Minute), "me too"),
			commentJSON(40, "carol", "pull", 5, cursor.Add(-2*time.Hour), "an old comment, edited"),
			commentJSON(121, "hank", "issues", 12, cursor.Add(40*time.Minute), "I see it too, on arm64."),
		}, ",") + "]",
		threads: map[int]string{
			12: "[" + commentJSON(120, "bob", "issues", 12, now.Add(-4*24*time.Hour), "Which test exactly?") + "]",
		},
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
}

func TestGroupByRepository(t *testing.T) {
	line := func(repo string, n int) digestLine {
		return digestLine{Event: digestEvent{Repository: repo, Number: n}, Text: fmt.Sprint(n)}
	}
	groups := groupByRepository([]digestLine{line("platform-mesh/platform-mesh", 1), line("kcp-dev/kcp", 2), line("Kcp-dev/api-syncagent", 3), line("kcp-dev/kcp", 4)})
	var got []string
	for _, g := range groups {
		var ns []string
		for _, l := range g.Lines {
			ns = append(ns, l.Text)
		}
		got = append(got, g.Repository+":"+strings.Join(ns, ","))
	}
	if want := "Kcp-dev/api-syncagent:3|kcp-dev/kcp:2,4|platform-mesh/platform-mesh:1"; strings.Join(got, "|") != want {
		t.Errorf("groups = %v, want %s", got, want)
	}
}

func TestRenderDigestDiscord(t *testing.T) {
	d := &store.Digest{Name: "Up*stream", Format: store.FormatDiscord}
	var lines []digestLine
	for i := 1; i <= 40; i++ {
		repo := "a/b"
		if i > 25 {
			repo = "c/d"
		}
		lines = append(lines, digestLine{
			Event: digestEvent{Repository: repo, Number: i, URL: fmt.Sprintf("https://github.invalid/%s/pull/%d", repo, i)},
			Text:  fmt.Sprintf("line %d with @everyone and some_text that is long enough to count, really it is", i),
		})
	}
	bodies, err := renderDigestPayloads(d, lines, "a note", time.Unix(0, 0), "")
	if err != nil {
		t.Fatal(err)
	}
	if len(bodies) < 2 {
		t.Fatalf("40 long lines fit in %d message(s)", len(bodies))
	}
	var all strings.Builder
	for i, body := range bodies {
		var msg discordMessage
		if err := json.Unmarshal(body, &msg); err != nil {
			t.Fatal(err)
		}
		if n := utf8.RuneCountInString(msg.Content); n > maxDiscordContent {
			t.Errorf("message %d is %d characters, over Discord's %d", i+1, n, maxDiscordContent)
		}
		if !strings.Contains(string(body), `"allowed_mentions":{"parse":[]}`) {
			t.Errorf("message %d does not switch mentions off: %s", i+1, body)
		}
		// Every message says which repository its lines are about.
		if i > 0 && !strings.HasPrefix(msg.Content, "**a/b**\n") && !strings.HasPrefix(msg.Content, "**c/d**\n") {
			t.Errorf("message %d starts without a repository: %q", i+1, msg.Content[:40])
		}
		all.WriteString(msg.Content + "\n")
	}
	content := all.String()
	if !strings.HasPrefix(content, "**Up\\*stream** · 40 items\n**a/b**\n• [#1](https://github.invalid/a/b/pull/1) line 1 with @everyone and some\\_text") {
		t.Errorf("first message starts %q", content[:120])
	}
	for i := 1; i <= 40; i++ {
		if !strings.Contains(content, fmt.Sprintf("[#%d](", i)) {
			t.Errorf("line %d was not sent", i)
		}
	}
	if strings.Contains(content, "more; see the run") || !strings.HasSuffix(strings.TrimSpace(content), "_a note_") {
		t.Errorf("content ends %q", content[len(content)-80:])
	}
	if discordEscape(`a \* b`) != `a \\\* b` {
		t.Errorf("an escape the model wrote is not kept: %q", discordEscape(`a \* b`))
	}

	// Counted in characters: two lines that fit in characters but not in
	// bytes go in one message.
	short := []digestLine{lines[0], lines[1]}
	short[1].Text = strings.Repeat("ž", 1700)
	bodies, _ = renderDigestPayloads(d, short, "", time.Unix(0, 0), "")
	if len(bodies) != 1 {
		t.Errorf("two lines that fit in characters took %d messages", len(bodies))
	}

	// Past the most messages a digest sends, the rest is counted.
	var many []digestLine
	for i := 1; i <= 400; i++ {
		many = append(many, digestLine{Event: digestEvent{Repository: "a/b", Number: i, URL: "https://github.invalid/a/b/pull/1"}, Text: strings.Repeat("x", 120)})
	}
	bodies, _ = renderDigestPayloads(d, many, "", time.Unix(0, 0), "")
	var last discordMessage
	_ = json.Unmarshal(bodies[len(bodies)-1], &last)
	if len(bodies) != maxDiscordMessages || !strings.Contains(last.Content, "more; see the run") || utf8.RuneCountInString(last.Content) > maxDiscordContent {
		t.Errorf("400 lines: %d messages, last ends %q", len(bodies), last.Content[len(last.Content)-40:])
	}

	// JSON and Slack stay one message.
	d.Format = store.FormatSlack
	if bodies, _ := renderDigestPayloads(d, lines, "", time.Unix(0, 0), ""); len(bodies) != 1 {
		t.Errorf("Slack took %d messages", len(bodies))
	}
}

func TestParseRetryAfter(t *testing.T) {
	for v, want := range map[string]time.Duration{"": 0, "x": 0, "-1": 0, "2": 2 * time.Second, "0.35": 350 * time.Millisecond, "600": maxRetryAfter} {
		if got := parseRetryAfter(v); got != want {
			t.Errorf("parseRetryAfter(%q) = %s, want %s", v, got, want)
		}
	}
}

func TestDeliverDigestInParts(t *testing.T) {
	s := testServer(t)
	s.cfg.WebhookAllowPrivate = true
	ctx := store.AsSystem(context.Background())
	old := digestPartGap
	digestPartGap = 0
	defer func() { digestPartGap = old }()

	var mu sync.Mutex
	var got []string
	limited := false
	hook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		defer mu.Unlock()
		// The second message is rate limited once, as Discord does.
		if len(got) == 1 && !limited {
			limited = true
			w.Header().Set("Retry-After", "0.05")
			w.WriteHeader(http.StatusTooManyRequests)
			fmt.Fprint(w, `{"message":"You are being rate limited.","retry_after":0.05}`)
			return
		}
		got = append(got, string(body))
		w.WriteHeader(http.StatusNoContent)
	}))
	defer hook.Close()
	org, d := newDigestFixture(t, s, "https://api.github.invalid", hook.URL)
	d.Format = store.FormatDiscord
	run, _, _, err := s.store.QueueRun(ctx, store.NewRun{Kind: store.KindDigest, OrgID: org.ID, DigestID: &d.ID, Trigger: store.TriggerManual, Harness: "claude-code", Prompt: "p"})
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	if err := s.deliverDigest(ctx, d, run, [][]byte{[]byte(`{"content":"one"}`), []byte(`{"content":"two"}`), []byte(`{"content":"three"}`)}); err != nil {
		t.Fatal(err)
	}
	if time.Since(start) > 3*time.Second {
		t.Errorf("the rate limit was waited out by the backoff, not by Retry-After: %s", time.Since(start))
	}
	mu.Lock()
	defer mu.Unlock()
	if strings.Join(got, "|") != `{"content":"one"}|{"content":"two"}|{"content":"three"}` {
		t.Errorf("webhook got %v", got)
	}
	deliveries, _ := s.store.ListDigestDeliveries(ctx, org.ID, d.ID, 10)
	if len(deliveries) != 4 {
		t.Errorf("recorded %d attempts, want 4 (three messages, one retried)", len(deliveries))
	}
}

func TestRunDigest(t *testing.T) {
	s := testServer(t)
	ctx := store.AsSystem(context.Background())
	forge := newDigestForge()
	srv := httptest.NewServer(forge.handler())
	defer srv.Close()
	org, d := newDigestFixture(t, s, srv.URL, "")
	user, err := s.store.UserByLogin(ctx, "bob")
	if err != nil {
		t.Fatal(err)
	}
	asBob := context.WithValue(context.WithValue(ctx, scopedOrgKey{}, &scopedOrg{requested: org.Slug, org: org}), identityKey{}, &identity{user: user})
	svc := &digestService{s: s}

	// The answer comes at once; the look goes on behind it.
	resp, err := svc.RunDigest(asBob, &farosv1.RunDigestRequest{Org: org.Slug, Id: d.ID})
	if err != nil || resp.GetRun() != nil || !strings.Contains(resp.GetMessage(), "looking at 1 repositories") {
		t.Fatalf("RunDigest = %+v, %v", resp, err)
	}
	// Meanwhile the digest is taken.
	if _, err := svc.RunDigest(asBob, &farosv1.RunDigestRequest{Org: org.Slug, Id: d.ID}); status.Code(err) != codes.FailedPrecondition {
		t.Errorf("a second Run now while the first looks: %v", err)
	}
	waitLook := func(after *time.Time) *store.Digest {
		deadline := time.Now().Add(15 * time.Second)
		for time.Now().Before(deadline) {
			got, err := s.store.GetDigest(ctx, org.ID, d.ID)
			if err != nil {
				t.Fatal(err)
			}
			if got.LookedAt != nil && (after == nil || got.LookedAt.After(*after)) {
				return got
			}
			time.Sleep(50 * time.Millisecond)
		}
		t.Fatal("the look did not finish")
		return nil
	}
	// The fixture itself recorded a look, so wait for one after it.
	after := waitLook(d.LookedAt)
	if !strings.HasPrefix(after.LastOutcome, "run queued") || after.LastRunID == nil {
		t.Errorf("after the look: %+v", after)
	}
	runs, _ := s.store.ListDigestRuns(ctx, org.ID, d.ID, 10)
	if len(runs) != 1 || runs[0].Trigger != store.TriggerManual {
		t.Fatalf("runs = %+v", runs)
	}
	// With a run in flight, Run now is refused; once it is gone and GitHub
	// is quiet, a look says so where the page can see it.
	if _, err := svc.RunDigest(asBob, &farosv1.RunDigestRequest{Org: org.Slug, Id: d.ID}); status.Code(err) != codes.FailedPrecondition {
		t.Errorf("Run now with a run queued: %v", err)
	}
	if _, err := s.store.CancelRun(ctx, org.ID, runs[0].ID); err != nil {
		t.Fatal(err)
	}
	forge.mu.Lock()
	forge.issues, forge.comments, forge.line, forge.pulls = "[]", "[]", "[]", "[]"
	forge.mu.Unlock()
	if _, err := svc.RunDigest(asBob, &farosv1.RunDigestRequest{Org: org.Slug, Id: d.ID}); err != nil {
		t.Fatal(err)
	}
	quiet := waitLook(after.LookedAt)
	if quiet.LastOutcome != "nothing new to say" || quiet.LastError != "" {
		t.Errorf("after a quiet look: %+v", quiet)
	}
	if runs, _ := s.store.ListDigestRuns(ctx, org.ID, d.ID, 10); len(runs) != 1 {
		t.Errorf("a quiet look queued a run: %+v", runs)
	}
}

func TestFormatForWebhook(t *testing.T) {
	tests := []struct {
		url, format string
		ok          bool
	}{
		{"", store.FormatJSON, true},
		{"https://hooks.slack.com/services/T/B/x", store.FormatSlack, true},
		{"https://hooks.slack.com/services/T/B/x", store.FormatJSON, false},
		{"https://discord.com/api/webhooks/1/x", store.FormatDiscord, true},
		{"https://discord.com/api/webhooks/1/x", store.FormatSlack, false},
		{"https://ptb.discord.com/api/webhooks/1/x", store.FormatJSON, false},
		{"https://canary.discordapp.com/api/webhooks/1/x", store.FormatJSON, false},
		{"https://discord.com/api/webhooks/1/x/slack", store.FormatSlack, true},
		{"https://discord.com/api/webhooks/1/x/slack/", store.FormatSlack, true},
		{"https://discord.com/api/webhooks/1/x/slack", store.FormatDiscord, false},
		{"https://mattermost.example.com/hooks/x", store.FormatSlack, true},
		{"https://example.com/hook", store.FormatDiscord, true},
	}
	for _, tc := range tests {
		if err := formatForWebhook(tc.url, tc.format); (err == nil) != tc.ok {
			t.Errorf("formatForWebhook(%q, %s) = %v, want ok=%t", tc.url, tc.format, err, tc.ok)
		}
	}
}

func TestLookAtDigest(t *testing.T) {
	now, cursor := digestFixtureNow, digestFixtureCursor
	forge := newDigestForge()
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
			"replied:upstream/project#12:121",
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
		if m := memory["memory:upstream/project#12"]; !m.Participant || !m.ParticipantChecked {
			t.Errorf("memory of #12 = %+v", m)
		}
	})

	t.Run("a thread that could not be read is asked about again", func(t *testing.T) {
		forge.mu.Lock()
		forge.threadsFail = true
		forge.mu.Unlock()
		defer func() {
			forge.mu.Lock()
			forge.threadsFail = false
			forge.mu.Unlock()
		}()
		look, err := lookAtDigest(context.Background(), d, api, now, nil, log)
		if err != nil {
			t.Fatal(err)
		}
		if keys := strings.Join(eventKeys(look.Events), "\n"); strings.Contains(keys, "replied:upstream/project#12") {
			t.Errorf("a reply was told without knowing bob is in the thread:\n%s", keys)
		}
		for _, m := range look.Memory {
			if m.Key == "memory:upstream/project#12" {
				var tm targetMemory
				_ = json.Unmarshal(m.State, &tm)
				if tm.ParticipantChecked {
					t.Errorf("the thread counts as checked after a failed read: %+v", tm)
				}
			}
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
			"replied:upstream/project#12:121",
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

// newDigestFixture signs bob in, connects his token against apiURL and
// creates a digest of upstream/project with every switch on, sending to
// webhookURL (empty for none), with its cursor at digestFixtureCursor.
func newDigestFixture(t *testing.T, s *Server, apiURL, webhookURL string) (*store.Org, *store.Digest) {
	t.Helper()
	ctx := store.AsSystem(context.Background())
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
		BaseURL: "https://github.invalid", APIURL: apiURL, ExternalID: "77",
		EncToken: s.box.Seal([]byte("t"), secretLabel(connID, "token"))}); err != nil {
		t.Fatal(err)
	}
	digestID, _ := s.store.NewID(ctx)
	d, err := s.store.InsertDigest(ctx, &store.Digest{
		ID: digestID, OrgID: org.ID, ConnectionID: connID, Name: "mornings", Login: "bob",
		Repositories:      []store.DigestRepository{{FullName: "upstream/project", PullRequests: true, Issues: true, Unreviewed: true}},
		IntervalSeconds:   3600,
		StaleAfterSeconds: 4 * 24 * 3600, RemindEverySeconds: 24 * 3600,
		WebhookURL: webhookURL, EncWebhookSecret: s.box.Seal([]byte("s3cret"), digestSecretLabel(digestID)),
		Format: store.FormatJSON, Enabled: true, TimeZone: "UTC",
	})
	if err != nil {
		t.Fatal(err)
	}
	next := time.Now().Add(time.Hour)
	cursor := digestFixtureCursor
	if err := s.store.SetDigestLooked(ctx, d.ID, &next, &cursor, "", ""); err != nil {
		t.Fatal(err)
	}
	d, err = s.store.GetDigest(ctx, org.ID, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	return org, d
}

func TestWebhookClientRefusesPrivateAddresses(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "ok") }))
	defer srv.Close()
	if _, err := newWebhookClient(false).Get(srv.URL); err == nil || !strings.Contains(err.Error(), "not a public address") {
		t.Errorf("dialling 127.0.0.1 without --webhook-allow-private: %v, want a refusal", err)
	}
	resp, err := newWebhookClient(true).Get(srv.URL)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("dialling 127.0.0.1 with --webhook-allow-private: %v", err)
	}
	resp.Body.Close()
}

func TestDigestScheduleValidation(t *testing.T) {
	tests := []struct {
		name  string
		sched *farosv1.DigestSchedule
		ok    bool
	}{
		{"interval", &farosv1.DigestSchedule{IntervalSeconds: 3600}, true},
		{"interval too short", &farosv1.DigestSchedule{IntervalSeconds: 600}, false},
		{"interval too long", &farosv1.DigestSchedule{IntervalSeconds: 8 * 24 * 3600}, false},
		{"times", &farosv1.DigestSchedule{Times: []string{"09:00", "17:30"}, Weekdays: []int32{1, 3, 5}, TimeZone: "Europe/Vilnius"}, true},
		{"times default weekdays", &farosv1.DigestSchedule{Times: []string{"09:00"}}, true},
		{"bad time", &farosv1.DigestSchedule{Times: []string{"9am"}}, false},
		{"bad weekday", &farosv1.DigestSchedule{Times: []string{"09:00"}, Weekdays: []int32{7}}, false},
		{"bad zone", &farosv1.DigestSchedule{Times: []string{"09:00"}, TimeZone: "Mars/Olympus"}, false},
		{"nothing", &farosv1.DigestSchedule{}, false},
		{"nil", nil, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			d := &store.Digest{}
			err := digestSchedule(d, tc.sched)
			if (err == nil) != tc.ok {
				t.Fatalf("digestSchedule = %v, want ok=%t", err, tc.ok)
			}
			if tc.ok && tc.sched.GetIntervalSeconds() == 0 && len(d.Weekdays) == 0 {
				t.Errorf("weekdays were not defaulted: %+v", d)
			}
		})
	}
	if got, err := seconds(0, digestDefaultStale, digestMinStale, digestMaxStale, "x"); err != nil || got != 4*24*3600 {
		t.Errorf("seconds(0) = %d, %v", got, err)
	}
	if _, err := seconds(60, digestDefaultStale, digestMinStale, digestMaxStale, "x"); err == nil {
		t.Error("a minute passed as a stale period")
	}
}

func TestLookDigest(t *testing.T) {
	s := testServer(t)
	ctx := store.AsSystem(context.Background())
	forge := newDigestForge()
	srv := httptest.NewServer(forge.handler())
	defer srv.Close()
	org, d := newDigestFixture(t, s, srv.URL, "")
	f := &polledRepository{s: s, org: org}

	// Something to say: a run is queued with the events and what was
	// learned, which is not remembered until the run is done.
	run, msg, err := s.lookDigest(ctx, d, store.TriggerManual)
	if err != nil || run == nil {
		t.Fatalf("look: run=%v msg=%q err=%v", run, msg, err)
	}
	if run.Kind != store.KindDigest || len(run.DigestEvents) == 0 || len(run.DigestMemory) == 0 || run.DigestCursor == nil {
		t.Errorf("run = %+v", run)
	}
	if !strings.Contains(run.Prompt, `"key": "opened:upstream/project#3"`) || !strings.Contains(run.Prompt, "bob") {
		t.Errorf("prompt = %q", run.Prompt)
	}
	if items, _ := s.store.ListDigestItems(ctx, d.ID); len(items) != 0 {
		t.Errorf("remembered before the run was done: %+v", items)
	}
	after, _ := s.store.GetDigest(ctx, org.ID, d.ID)
	if !after.CursorAt.Equal(d.CursorAt) || after.LastRunID == nil || *after.LastRunID != run.ID || after.NextDueAt == nil || !after.NextDueAt.After(time.Now()) {
		t.Errorf("digest after the look: %+v", after)
	}
	if _, err := s.store.CancelRun(ctx, org.ID, run.ID); err != nil {
		t.Fatal(err)
	}

	// Once the message is sent, what was learned is remembered.
	run2, _, err := s.lookDigest(ctx, after, store.TriggerManual)
	if err != nil || run2 == nil {
		t.Fatalf("second look: %v", err)
	}
	claimed := f.claim(t, run2.ID)
	s.finishDigest(ctx, claimed, &farosv1.RunResult{Digest: &farosv1.DigestAnswer{
		Items: []*farosv1.DigestLine{{Key: "opened:upstream/project#3", Text: "alice opened #3"}},
	}}, func(string, string) {})
	items, _ := s.store.ListDigestItems(ctx, d.ID)
	keys := map[string]bool{}
	for _, i := range items {
		keys[i.Key] = true
	}
	if !keys["memory:upstream/project#5"] || !keys["opened:upstream/project#3"] {
		t.Errorf("items after sending: %v", keys)
	}
	after, _ = s.store.GetDigest(ctx, org.ID, d.ID)
	if !after.CursorAt.After(d.CursorAt) {
		t.Errorf("cursor did not move: %s", after.CursorAt)
	}

	// Nothing new: the cursor moves without a run.
	forge.mu.Lock()
	forge.issues, forge.comments, forge.line, forge.pulls = "[]", "[]", "[]", "[]"
	forge.mu.Unlock()
	before := after.CursorAt
	run3, msg, err := s.lookDigest(ctx, after, store.TriggerSchedule)
	if err != nil || run3 != nil || msg != "nothing new to say" {
		t.Fatalf("quiet look: run=%v msg=%q err=%v", run3, msg, err)
	}
	after, _ = s.store.GetDigest(ctx, org.ID, d.ID)
	if !after.CursorAt.After(before) || after.LastError != "" {
		t.Errorf("digest after a quiet look: %+v", after)
	}

	// GitHub rate limits the token: recorded, and the next look waits.
	reset := time.Now().Add(40 * time.Minute).Truncate(time.Second)
	forge.mu.Lock()
	forge.limitReset = reset
	forge.mu.Unlock()
	before = after.CursorAt
	if _, msg, err := s.lookDigest(ctx, after, store.TriggerSchedule); err == nil || !strings.Contains(msg, "rate limited") {
		t.Fatalf("limited look: msg=%q err=%v", msg, err)
	}
	after, _ = s.store.GetDigest(ctx, org.ID, d.ID)
	if !strings.Contains(after.LastError, "rate limited") || !after.CursorAt.Equal(before) || after.NextDueAt == nil || after.NextDueAt.Before(reset) {
		t.Errorf("digest after a rate limit: %+v", after)
	}
}

func TestRerunDigest(t *testing.T) {
	s := testServer(t)
	ctx := store.AsSystem(context.Background())
	forge := newDigestForge()
	srv := httptest.NewServer(forge.handler())
	defer srv.Close()
	org, d := newDigestFixture(t, s, srv.URL, "")
	user, err := s.store.UserByLogin(ctx, "bob")
	if err != nil {
		t.Fatal(err)
	}
	asBob := context.WithValue(context.WithValue(ctx, scopedOrgKey{}, &scopedOrg{requested: org.Slug, org: org}), identityKey{}, &identity{user: user})
	rs := &runService{s: s}
	retry := func(id string) (*farosv1.Run, error) {
		return rs.RetryRun(asBob, &farosv1.RetryRunRequest{Org: org.Slug, Id: id})
	}

	first, _, err := s.lookDigest(ctx, d, store.TriggerSchedule)
	if err != nil || first == nil {
		t.Fatalf("look: %v", err)
	}
	// A run still waiting needs no second one.
	if _, err := retry(first.ID); status.Code(err) != codes.FailedPrecondition {
		t.Errorf("rerunning a queued digest run: %v", err)
	}
	if _, err := s.store.CancelRun(ctx, org.ID, first.ID); err != nil {
		t.Fatal(err)
	}

	// One that ended without its message is queued again with what it found.
	again, err := retry(first.ID)
	if err != nil {
		t.Fatalf("rerunning a cancelled digest run: %v", err)
	}
	rerun, err := s.store.GetRun(ctx, org.ID, again.GetId())
	if err != nil {
		t.Fatal(err)
	}
	if rerun.ID == first.ID || rerun.Status != store.RunQueued || rerun.Kind != store.KindDigest || rerun.Trigger != store.TriggerRetry ||
		rerun.Prompt != first.Prompt || string(rerun.DigestEvents) != string(first.DigestEvents) ||
		string(rerun.DigestMemory) != string(first.DigestMemory) || rerun.DigestCursor == nil || !rerun.DigestCursor.Equal(*first.DigestCursor) {
		t.Errorf("the rerun: %+v", rerun)
	}
	after, _ := s.store.GetDigest(ctx, org.ID, d.ID)
	if after.LastRunID == nil || *after.LastRunID != rerun.ID {
		t.Errorf("the digest's run after the rerun: %v", after.LastRunID)
	}

	// The earlier run is no longer the digest's latest.
	if _, err := s.store.CancelRun(ctx, org.ID, rerun.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := retry(first.ID); status.Code(err) != codes.FailedPrecondition {
		t.Errorf("rerunning a run that is not the latest: %v", err)
	}

	// Once a rerun's message is sent, the digest has moved past it.
	third, err := retry(rerun.ID)
	if err != nil {
		t.Fatal(err)
	}
	f := &polledRepository{s: s, org: org}
	s.finishDigest(ctx, f.claim(t, third.GetId()), &farosv1.RunResult{Digest: &farosv1.DigestAnswer{
		Items: []*farosv1.DigestLine{{Key: "opened:upstream/project#3", Text: "alice opened #3"}},
	}}, func(string, string) {})
	if done, _ := s.store.GetRun(ctx, org.ID, third.GetId()); done.Status != store.RunSucceeded {
		t.Fatalf("the rerun ended %s (%s)", done.Status, done.StatusDetail)
	}
	after, _ = s.store.GetDigest(ctx, org.ID, d.ID)
	if !after.CursorAt.After(d.CursorAt) {
		t.Errorf("cursor did not move: %s", after.CursorAt)
	}
	if _, err := retry(third.GetId()); status.Code(err) != codes.FailedPrecondition {
		t.Errorf("rerunning a digest run that succeeded: %v", err)
	}
}

func TestFinishDigest(t *testing.T) {
	s := testServer(t)
	s.cfg.ExternalURL = "https://faros.invalid"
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

	org, d := newDigestFixture(t, s, "https://api.github.invalid", hook.URL)
	cursorBefore := d.CursorAt
	events := []digestEvent{
		{Key: "opened:upstream/project#3", Kind: eventOpened, Repository: "upstream/project", Number: 3, Title: "Alice's change", URL: "https://github.invalid/upstream/project/pull/3", Author: "alice"},
		{Key: "stale:upstream/project#8", Kind: eventStale, Repository: "upstream/project", Number: 8, URL: "https://github.invalid/upstream/project/pull/8"},
	}
	eventsJSON, _ := json.Marshal(events)
	f := &polledRepository{s: s, org: org}
	// What the look learned travels with the run; memoryKey names it.
	queue := func(memoryKey string) *store.Run {
		cursor := time.Now().Truncate(time.Second)
		memory, _ := json.Marshal([]store.DigestItem{{DigestID: d.ID, OrgID: org.ID, Key: memoryKey, Kind: itemMemory,
			Repository: "upstream/project", Number: 3, State: []byte(`{"head":"aaa"}`)}})
		run, _, _, err := s.store.QueueRun(ctx, store.NewRun{
			Kind: store.KindDigest, OrgID: org.ID, DigestID: &d.ID, DigestEvents: eventsJSON, DigestMemory: memory, DigestCursor: &cursor,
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
	run := queue("memory:upstream/project#3")
	s.finishDigest(ctx, run, &farosv1.RunResult{Digest: &farosv1.DigestAnswer{
		Items: []*farosv1.DigestLine{{Key: "opened:upstream/project#3", Text: "alice opened #3 and asked you"}, {Key: "nope", Text: "x"}},
		Note:  "quiet otherwise",
	}}, logLine)
	finished, err := s.store.GetRun(ctx, org.ID, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if finished.Status != store.RunSucceeded || !strings.Contains(finished.Summary, "alice opened #3") || !strings.Contains(finished.Summary, "quiet otherwise") {
		t.Fatalf("run = %s %q (%s)", finished.Status, finished.Summary, finished.StatusDetail)
	}
	if kept := digestMessagePB(finished.DigestMessage); kept == nil || len(kept.GetLines()) != 1 || kept.GetLines()[0].GetUrl() != "https://github.invalid/upstream/project/pull/3" || kept.GetNote() != "quiet otherwise" {
		t.Errorf("the run keeps the message as %+v", kept)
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
	if err != nil || len(items) != 2 {
		t.Fatalf("items = %+v, %v", items, err)
	}
	byKey := map[string]store.DigestItem{}
	for _, i := range items {
		byKey[i.Key] = i
	}
	if o := byKey["opened:upstream/project#3"]; o.LastSentAt == nil || o.Text != "alice opened #3 and asked you" {
		t.Errorf("opened = %+v", o)
	}
	if _, ok := byKey["memory:upstream/project#3"]; !ok {
		t.Errorf("what the look learned was not remembered after sending: %v", byKey)
	}

	// A delivery that never works fails the run and leaves the cursor, so
	// the next look says the same things.
	cursorNow := after.CursorAt
	got.fail = 10
	run = queue("memory:upstream/project#9")
	s.finishDigest(ctx, run, &farosv1.RunResult{Digest: &farosv1.DigestAnswer{
		Items: []*farosv1.DigestLine{{Key: "stale:upstream/project#8", Text: "#8 has no review"}},
	}}, logLine)
	failed, _ := s.store.GetRun(ctx, org.ID, run.ID)
	if failed.Status != store.RunFailed || !strings.Contains(failed.StatusDetail, "could not be delivered") {
		t.Fatalf("run = %s %q", failed.Status, failed.StatusDetail)
	}
	// The message that never arrived can still be read on the run.
	if !strings.Contains(string(failed.DigestMessage), "#8 has no review") {
		t.Errorf("a failed delivery's run keeps message %s", failed.DigestMessage)
	}
	after, _ = s.store.GetDigest(ctx, org.ID, d.ID)
	if !after.CursorAt.Equal(cursorNow) || after.LastError == "" {
		t.Errorf("digest after a failed delivery: cursor %s (was %s), error %q", after.CursorAt, cursorNow, after.LastError)
	}
	items, _ = s.store.ListDigestItems(ctx, d.ID)
	for _, i := range items {
		if i.Key == "memory:upstream/project#9" {
			t.Error("what a failed run's look learned was remembered, so its events would be lost")
		}
	}

	// Nothing worth saying moves the cursor without sending.
	got.fail = 0
	run = queue("memory:upstream/project#3")
	s.finishDigest(ctx, run, &farosv1.RunResult{Digest: &farosv1.DigestAnswer{}}, logLine)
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
