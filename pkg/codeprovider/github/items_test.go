package github

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestGraphQLURL(t *testing.T) {
	for api, want := range map[string]string{
		DefaultAPIURL:                     "https://api.github.com/graphql",
		"https://ghe.example.com/api/v3":  "https://ghe.example.com/api/graphql",
		"https://ghe.example.com/api/v3/": "https://ghe.example.com/api/graphql",
		"http://127.0.0.1:9000":           "http://127.0.0.1:9000/graphql",
	} {
		if got := graphQLURL(api); got != want {
			t.Errorf("graphQLURL(%q) = %q, want %q", api, got, want)
		}
	}
}

func TestLatestReviews(t *testing.T) {
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	reviews := func(pairs ...string) gqlReviews {
		var r gqlReviews
		for i := 0; i < len(pairs); i += 2 {
			r.Nodes = append(r.Nodes, struct {
				Author      *gqlLogin `json:"author"`
				State       string    `json:"state"`
				SubmittedAt time.Time `json:"submittedAt"`
			}{&gqlLogin{pairs[i]}, pairs[i+1], at})
		}
		return r
	}
	got := latestReviews(
		reviews("ann", "COMMENTED", "bob", "COMMENTED", "cid", "DISMISSED", "dee", "PENDING"),
		reviews("ann", "APPROVED"),
	)
	want := []ItemReview{{"ann", "APPROVED", at}, {"bob", "COMMENTED", at}}
	if len(got) != len(want) {
		t.Fatalf("latestReviews = %+v, want %+v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("review %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}

// graphQLServer answers each request with the next of pages, and records the
// variables it was asked with.
func graphQLServer(t *testing.T, pages ...string) (*API, *[]map[string]any) {
	t.Helper()
	var seen []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/graphql" || r.Header.Get("Authorization") != "Bearer tok" {
			t.Errorf("request %s %s", r.URL.Path, r.Header.Get("Authorization"))
		}
		var body struct {
			Variables map[string]any `json:"variables"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		seen = append(seen, body.Variables)
		if len(seen) > len(pages) {
			t.Fatalf("unexpected request %d", len(seen))
		}
		_, _ = w.Write([]byte(pages[len(seen)-1]))
	}))
	t.Cleanup(srv.Close)
	return &API{APIURL: srv.URL, Token: "tok"}, &seen
}

func TestListItemsPagesAndStopsAtSince(t *testing.T) {
	api, seen := graphQLServer(t,
		`{"data":{"repository":{"pullRequests":{"pageInfo":{"hasNextPage":true,"endCursor":"c1"},"nodes":[
			{"number":3,"title":"three","state":"OPEN","updatedAt":"2026-01-03T00:00:00Z","isDraft":true,
			 "author":{"login":"ann"},"labels":{"nodes":[{"name":"lgtm","color":"15dd18"}]},
			 "reviewRequests":{"nodes":[{"requestedReviewer":{"__typename":"User","login":"bob"}},{"requestedReviewer":{"__typename":"Team","slug":"core"}}]},
			 "commits":{"nodes":[{"commit":{"statusCheckRollup":{"state":"SUCCESS"}}}]}}]}}}}`,
		`{"data":{"repository":{"pullRequests":{"pageInfo":{"hasNextPage":true,"endCursor":"c2"},"nodes":[
			{"number":2,"title":"two","state":"MERGED","updatedAt":"2026-01-02T00:00:00Z"},
			{"number":1,"title":"one","state":"CLOSED","updatedAt":"2025-12-01T00:00:00Z"}]}}}}`,
	)
	since := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	list, err := api.ListItems(context.Background(), "acme/app", true, false, since, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(list.Items) != 2 || list.Truncated {
		t.Fatalf("items = %+v, truncated %v; want #3 and #2", list.Items, list.Truncated)
	}
	first := list.Items[0]
	if !first.Pull || first.Number != 3 || !first.Draft || first.Author != "ann" || first.Checks != "SUCCESS" ||
		len(first.Labels) != 1 || first.Labels[0].Color != "15dd18" ||
		len(first.RequestedReviewers) != 1 || first.RequestedReviewers[0] != "bob" ||
		len(first.RequestedTeams) != 1 || first.RequestedTeams[0] != "core" {
		t.Errorf("first item = %+v", first)
	}
	if v := (*seen)[1]; v["after"] != "c1" || v["owner"] != "acme" || v["name"] != "app" || v["states"] != nil {
		t.Errorf("second page asked with %v", v)
	}
}

func TestListItemsIssuesSinceAndTruncation(t *testing.T) {
	page := `{"data":{"repository":{"issues":{"pageInfo":{"hasNextPage":true,"endCursor":"c"},"nodes":[
		{"number":9,"title":"nine","state":"OPEN","updatedAt":"2026-01-03T00:00:00Z","stateReason":"REOPENED"}]}}}}`
	api, seen := graphQLServer(t, page, page)
	since := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	list, err := api.ListItems(context.Background(), "acme/app", false, true, since, 2)
	if err != nil {
		t.Fatal(err)
	}
	if !list.Truncated || len(list.Items) != 2 || list.Items[0].Pull {
		t.Errorf("list = %+v", list)
	}
	v := (*seen)[0]
	if v["since"] != "2026-01-01T00:00:00Z" {
		t.Errorf("since = %v", v["since"])
	}
	if states, _ := v["states"].([]any); len(states) != 1 || states[0] != "OPEN" {
		t.Errorf("states = %v", v["states"])
	}
}

func TestListItemsErrors(t *testing.T) {
	for name, tc := range map[string]struct {
		body        string
		status      int
		rateLimited bool
	}{
		"rate limited": {`{"errors":[{"type":"RATE_LIMITED","message":"API rate limit exceeded"}]}`, http.StatusForbidden, true},
		"not found":    {`{"errors":[{"type":"NOT_FOUND","message":"Could not resolve to a Repository"}]}`, http.StatusNotFound, false},
		"no repo":      {`{"data":{"repository":null}}`, http.StatusNotFound, false},
	} {
		api, _ := graphQLServer(t, tc.body)
		_, err := api.ListItems(context.Background(), "acme/app", false, true, time.Time{}, 3)
		var apiErr *APIError
		if !errors.As(err, &apiErr) || apiErr.Status != tc.status || apiErr.RateLimited != tc.rateLimited {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}
