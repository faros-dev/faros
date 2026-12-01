package github

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestListsSayWhenTheyAreCutShort(t *testing.T) {
	var pages int
	perPage := 100
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		pages++
		var items []string
		for i := 0; i < perPage; i++ {
			items = append(items, fmt.Sprintf(`{"number":%d,"title":"t","html_url":"u","state":"open","user":{"login":"a"},"created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-01T00:00:00Z"}`, i))
		}
		fmt.Fprint(w, "["+strings.Join(items, ",")+"]")
	}))
	defer srv.Close()
	api := &API{APIURL: srv.URL, Token: "t"}

	issues, truncated, err := api.ListIssuesSince(context.Background(), "a/b", time.Time{})
	if err != nil || !truncated || len(issues) != digestPages*100 || pages != digestPages {
		t.Errorf("a list that never ends: %d issues, truncated=%t, %d pages, %v", len(issues), truncated, pages, err)
	}

	pages, perPage = 0, 3
	pulls, truncated, err := api.ListOpenPullRequests(context.Background(), "a/b")
	if err != nil || truncated || len(pulls) != 3 || pages != 1 {
		t.Errorf("a short list: %d pulls, truncated=%t, %d pages, %v", len(pulls), truncated, pages, err)
	}
}
