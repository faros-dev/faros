package github

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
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
