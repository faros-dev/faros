package github

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestGetUserAndRepository(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /user", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer good" {
			w.WriteHeader(http.StatusUnauthorized)
			fmt.Fprint(w, `{"message":"Bad credentials"}`)
			return
		}
		fmt.Fprint(w, `{"id":7,"login":"review-bot","html_url":"https://github.com/review-bot","avatar_url":"https://a/7"}`)
	})
	mux.HandleFunc("GET /repos/acme/app", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `{"id":55,"full_name":"Acme/App","default_branch":"main","private":false,"html_url":"https://github.com/Acme/App"}`)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	ctx := context.Background()

	u, err := GetUser(ctx, srv.URL, "good")
	if err != nil || u.ID != 7 || u.Login != "review-bot" || u.AvatarURL != "https://a/7" {
		t.Errorf("GetUser = %+v, %v", u, err)
	}
	var apiErr *APIError
	if _, err := GetUser(ctx, srv.URL, "bad"); !errors.As(err, &apiErr) || apiErr.Status != http.StatusUnauthorized {
		t.Errorf("a rejected token: %v, want a 401", err)
	}
	// GitHub answers with the repository's own spelling of its name.
	r, err := (&API{APIURL: srv.URL, Token: "good"}).GetRepository(ctx, "acme/app")
	if err != nil || r.ID != 55 || r.FullName != "Acme/App" || r.DefaultBranch != "main" {
		t.Errorf("GetRepository = %+v, %v", r, err)
	}
}

func TestCommentPullNumber(t *testing.T) {
	for url, want := range map[string]int{
		"https://github.com/acme/app/pull/12#issuecomment-34":    12,
		"https://ghe.example.com/acme/app/pull/7#issuecomment-1": 7,
		"https://github.com/acme/app/issues/12#issuecomment-34":  0,
		"https://github.com/acme/pull/issues/3#issuecomment-1":   0,
		"https://github.com/acme/app/pull/abc#issuecomment-1":    0,
		"": 0,
		"https://github.com/acme/app/pull/12/files#issuecomment-34": 0,
	} {
		if got := (&Comment{HTMLURL: url}).PullNumber(); got != want {
			t.Errorf("PullNumber(%q) = %d, want %d", url, got, want)
		}
	}
}

func TestListCommentsSince(t *testing.T) {
	since := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	var asked []string
	mux := http.NewServeMux()
	mux.HandleFunc("GET /repos/acme/app/issues/comments", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		asked = append(asked, q.Get("page")+" "+r.Header.Get("If-None-Match"))
		if q.Get("since") != "2026-01-02T03:04:05Z" || q.Get("sort") != "updated" || q.Get("direction") != "asc" {
			t.Errorf("query = %s", r.URL.RawQuery)
		}
		if r.Header.Get("If-None-Match") == `"v2"` {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("ETag", `"v2"`)
		switch q.Get("page") {
		case "1":
			// A full page: there may be more.
			items := make([]string, 100)
			for i := range items {
				items[i] = fmt.Sprintf(`{"id":%d,"body":"hello","updated_at":"2026-01-02T03:05:00Z"}`, i+1)
			}
			fmt.Fprint(w, "["+strings.Join(items, ",")+"]")
		default:
			fmt.Fprint(w, `[{"id":101,"body":"/review","user":{"login":"alice","type":"User"},
				"html_url":"https://github.com/acme/app/pull/9#issuecomment-101","updated_at":"2026-01-02T03:06:00Z"}]`)
		}
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	api := &API{APIURL: srv.URL, Token: "t"}
	ctx := context.Background()

	comments, etag, err := api.ListCommentsSince(ctx, "acme/app", since, `"v1"`)
	if err != nil || len(comments) != 101 || etag != `"v2"` {
		t.Fatalf("got %d comments, etag %q, err %v", len(comments), etag, err)
	}
	last := comments[100]
	if last.ID != 101 || last.User.Login != "alice" || last.PullNumber() != 9 || !last.UpdatedAt.Equal(time.Date(2026, 1, 2, 3, 6, 0, 0, time.UTC)) {
		t.Errorf("last comment = %+v", last)
	}
	// Only the first page is asked conditionally: the ETag is that page's.
	if len(asked) != 2 || asked[0] != `1 "v1"` || asked[1] != "2 " {
		t.Errorf("requests = %q", asked)
	}
	if _, _, err := api.ListCommentsSince(ctx, "acme/app", since, etag); !errors.Is(err, ErrNotModified) {
		t.Errorf("an unchanged repository: %v, want ErrNotModified", err)
	}
}

func TestRateLimited(t *testing.T) {
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	reset := now.Add(17 * time.Minute)
	for _, tc := range []struct {
		name    string
		status  int
		headers map[string]string
		message string
		limited bool
		retryAt time.Time
	}{
		{"hourly limit", 403, map[string]string{"X-RateLimit-Remaining": "0", "X-RateLimit-Reset": fmt.Sprint(reset.Unix())}, "API rate limit exceeded", true, reset},
		{"hourly limit as 429", 429, map[string]string{"X-RateLimit-Remaining": "0", "X-RateLimit-Reset": fmt.Sprint(reset.Unix())}, "", true, reset},
		{"secondary limit", 403, map[string]string{"Retry-After": "90", "X-RateLimit-Remaining": "4000"}, "You have exceeded a secondary rate limit", true, now.Add(90 * time.Second)},
		{"only said in words", 403, nil, "You have exceeded a secondary rate limit.", true, time.Time{}},
		{"bare 429", 429, nil, "Too Many Requests", true, time.Time{}},
		// Not allowed is not the same as too often.
		{"forbidden", 403, map[string]string{"X-RateLimit-Remaining": "4999"}, "Resource not accessible by personal access token", false, time.Time{}},
		{"not found", 404, map[string]string{"X-RateLimit-Remaining": "0"}, "Not Found", false, time.Time{}},
	} {
		resp := &http.Response{StatusCode: tc.status, Header: http.Header{}}
		for k, v := range tc.headers {
			resp.Header.Set(k, v)
		}
		limited, retryAt := rateLimited(resp, tc.message, now)
		if limited != tc.limited || !retryAt.Equal(tc.retryAt) {
			t.Errorf("%s: %v, %s; want %v, %s", tc.name, limited, retryAt, tc.limited, tc.retryAt)
		}
	}
}

func TestThreads(t *testing.T) {
	var asked []string
	mux := http.NewServeMux()
	mux.HandleFunc("GET /repos/acme/app/pulls/comments", func(w http.ResponseWriter, r *http.Request) {
		asked = append(asked, r.URL.Query().Get("since"))
		fmt.Fprint(w, `[{"id":7,"body":"is it?","in_reply_to_id":5,"user":{"login":"alice","type":"User"},
			"html_url":"https://github.com/acme/app/pull/9#discussion_r7","updated_at":"2026-01-02T03:06:00Z"}]`)
	})
	mux.HandleFunc("GET /repos/acme/app/pulls/comments/5", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `{"id":5,"body":"nil is not handled","pull_request_review_id":80,"path":"a.go","line":null,
			"original_line":12,"original_start_line":10,"diff_hunk":"@@ -1 +1 @@"}`)
	})
	mux.HandleFunc("GET /repos/acme/app/pulls/9/comments", func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Query().Get("page") {
		case "1":
			items := []string{`{"id":5,"body":"nil is not handled"}`, `{"id":6,"body":"elsewhere","in_reply_to_id":4}`}
			for i := len(items); i < 100; i++ {
				items = append(items, fmt.Sprintf(`{"id":%d,"body":"other"}`, 1000+i))
			}
			fmt.Fprint(w, "["+strings.Join(items, ",")+"]")
		default:
			fmt.Fprint(w, `[{"id":7,"body":"is it?","in_reply_to_id":5}]`)
		}
	})
	mux.HandleFunc("POST /repos/acme/app/pulls/9/comments/5/replies", func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if string(body) != `{"body":"it is"}` {
			t.Errorf("reply posted as %s", body)
		}
		w.WriteHeader(http.StatusCreated)
		fmt.Fprint(w, `{"html_url":"https://github.com/acme/app/pull/9#discussion_r8"}`)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	api := &API{APIURL: srv.URL, Token: "t"}
	ctx := context.Background()

	comments, _, err := api.ListReviewCommentsSince(ctx, "acme/app", time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC), "")
	if err != nil || len(comments) != 1 || comments[0].InReplyToID != 5 || comments[0].PullNumber() != 9 || asked[0] != "2026-01-02T03:04:05Z" {
		t.Fatalf("comments on lines: %+v, %v (asked since %q)", comments, err, asked)
	}
	root, err := api.GetReviewComment(ctx, "acme/app", 5)
	if err != nil || root.ReviewID != 80 || root.Path != "a.go" || root.Line != 0 || root.OriginalLine != 12 || root.OriginalStartLine != 10 {
		t.Fatalf("root = %+v, %v", root, err)
	}
	thread, err := api.ListThread(ctx, "acme/app", 9, 5)
	if err != nil || len(thread) != 2 || thread[0].ID != 5 || thread[1].ID != 7 {
		t.Fatalf("thread = %+v, %v", thread, err)
	}
	if url, err := api.ReplyInThread(ctx, "acme/app", 9, 5, "it is"); err != nil || !strings.HasSuffix(url, "#discussion_r8") {
		t.Errorf("reply: %q, %v", url, err)
	}
}

func TestForkAndHasCommit(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /repos/upstream/project/forks", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusAccepted)
		fmt.Fprint(w, `{"id":501,"full_name":"review-bot/project"}`)
	})
	mux.HandleFunc("POST /repos/upstream/locked/forks", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		fmt.Fprint(w, `{"message":"Forking is disabled"}`)
	})
	mux.HandleFunc("POST /repos/upstream/odd/forks", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusAccepted)
		fmt.Fprint(w, `{"id":502}`)
	})
	mux.HandleFunc("GET /repos/review-bot/project/git/commits/{sha}", func(w http.ResponseWriter, r *http.Request) {
		switch r.PathValue("sha") {
		case "there":
			fmt.Fprint(w, `{"sha":"there","tree":{"sha":"t"}}`)
		case "missing":
			w.WriteHeader(http.StatusNotFound)
			fmt.Fprint(w, `{"message":"Not Found"}`)
		case "empty":
			w.WriteHeader(http.StatusConflict)
			fmt.Fprint(w, `{"message":"Git Repository is empty."}`)
		default:
			w.WriteHeader(http.StatusInternalServerError)
			fmt.Fprint(w, `{"message":"boom"}`)
		}
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	ctx := context.Background()
	api := &API{APIURL: srv.URL, Token: "good"}

	if fork, err := api.Fork(ctx, "upstream/project"); err != nil || fork.FullName != "review-bot/project" {
		t.Errorf("Fork = %+v, %v", fork, err)
	}
	var apiErr *APIError
	if _, err := api.Fork(ctx, "upstream/locked"); !errors.As(err, &apiErr) || apiErr.Status != http.StatusForbidden {
		t.Errorf("a refused fork: %v, want a 403", err)
	}
	if _, err := api.Fork(ctx, "upstream/odd"); err == nil {
		t.Error("a fork without a name was accepted")
	}
	for sha, want := range map[string]bool{"there": true, "missing": false, "empty": false} {
		if got, err := api.HasCommit(ctx, "review-bot/project", sha); err != nil || got != want {
			t.Errorf("HasCommit(%s) = %v, %v, want %v", sha, got, err, want)
		}
	}
	if _, err := api.HasCommit(ctx, "review-bot/project", "broken"); err == nil {
		t.Error("a server error was taken for a missing commit")
	}
}

func TestListIssueEventsSince(t *testing.T) {
	since := time.Date(2026, 1, 2, 3, 0, 0, 0, time.UTC)
	var asked []string
	mux := http.NewServeMux()
	mux.HandleFunc("GET /repos/acme/app/issues/events", func(w http.ResponseWriter, r *http.Request) {
		page := r.URL.Query().Get("page")
		asked = append(asked, page+" "+r.Header.Get("If-None-Match"))
		if r.Header.Get("If-None-Match") == `"v2"` {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("ETag", `"v`+map[string]string{"1": "2", "2": "x"}[page]+`"`)
		// Newest first, a full page each: the second reaches past since.
		n, _ := strconv.Atoi(page)
		items := make([]string, 100)
		for i := range items {
			age := (n-1)*100 + i
			items[i] = fmt.Sprintf(`{"id":%d,"event":"labeled","label":{"name":"ai-review"},"actor":{"login":"alice"},
				"created_at":%q,"issue":{"number":9,"pull_request":{"url":"x"}}}`,
				1000-age, since.Add(time.Duration(149-age)*time.Second).Format(time.RFC3339))
		}
		fmt.Fprint(w, "["+strings.Join(items, ",")+"]")
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	api := &API{APIURL: srv.URL, Token: "t"}

	events, etag, err := api.ListIssueEventsSince(context.Background(), "acme/app", since.Add(300*time.Millisecond), `"v1"`)
	if err != nil || len(events) != 150 || etag != `"v2"` {
		t.Fatalf("got %d events, etag %q, err %v", len(events), etag, err)
	}
	if first := events[0]; !first.CreatedAt.Equal(since) || first.Label.Name != "ai-review" || first.Actor.Login != "alice" ||
		first.Issue.Number != 9 || first.Issue.PullRequest == nil {
		t.Errorf("oldest event = %+v", first)
	}
	if events[149].ID != 1000 {
		t.Errorf("the newest event is not last: %+v", events[149])
	}
	if len(asked) != 2 || asked[0] != `1 "v1"` || asked[1] != "2 " {
		t.Errorf("requests = %q", asked)
	}
	if _, _, err := api.ListIssueEventsSince(context.Background(), "acme/app", since, etag); !errors.Is(err, ErrNotModified) {
		t.Errorf("an unchanged repository: %v, want ErrNotModified", err)
	}
}
