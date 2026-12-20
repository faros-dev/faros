package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"testing"

	gh "github.com/faros-dev/faros/pkg/codeprovider/github"
	"github.com/faros-dev/faros/pkg/store"
)

func TestReviewState(t *testing.T) {
	labels := func(names ...string) []store.ItemLabel {
		var out []store.ItemLabel
		for _, n := range names {
			out = append(out, store.ItemLabel{Name: n})
		}
		return out
	}
	review := func(login, state string) store.ItemReview { return store.ItemReview{Login: login, State: state} }
	open := func(it store.Item) *store.Item {
		it.Kind, it.State = store.ItemPull, store.ItemOpen
		return &it
	}
	for name, tc := range map[string]struct {
		item *store.Item
		want string
	}{
		"an issue has none":            {&store.Item{Kind: store.ItemIssue, State: store.ItemOpen}, ""},
		"a merged pull request":        {&store.Item{Kind: store.ItemPull, State: store.ItemMerged}, ""},
		"nothing yet":                  {open(store.Item{}), reviewNeeded},
		"a draft":                      {open(store.Item{Draft: true}), reviewDraft},
		"work in progress, by label":   {open(store.Item{Labels: labels("do-not-merge/work-in-progress", "lgtm", "approved")}), reviewDraft},
		"on hold":                      {open(store.Item{Labels: labels("do-not-merge/hold", "lgtm", "approved")}), reviewBlocked},
		"needs a rebase":               {open(store.Item{Labels: labels("needs-rebase")}), reviewBlocked},
		"prow: lgtm only":              {open(store.Item{Labels: labels("lgtm")}), reviewApproved},
		"prow: approved only":          {open(store.Item{Labels: labels("approved")}), reviewApproved},
		"prow: both":                   {open(store.Item{Labels: labels("lgtm", "approved")}), reviewReady},
		"prow: both, checks failing":   {open(store.Item{Labels: labels("lgtm", "approved"), Checks: "FAILURE"}), reviewApproved},
		"prow ignores GitHub reviews":  {open(store.Item{Labels: labels("lgtm", "approved"), Reviews: []store.ItemReview{review("a", "CHANGES_REQUESTED")}}), reviewReady},
		"one approval, more required":  {open(store.Item{ReviewDecision: "REVIEW_REQUIRED", Reviews: []store.ItemReview{review("a", "APPROVED")}}), reviewApproved},
		"approved as required":         {open(store.Item{ReviewDecision: "APPROVED", Checks: "SUCCESS"}), reviewReady},
		"approved, checks erroring":    {open(store.Item{ReviewDecision: "APPROVED", Checks: "ERROR"}), reviewApproved},
		"changes requested by someone": {open(store.Item{Reviews: []store.ItemReview{review("a", "APPROVED"), review("b", "CHANGES_REQUESTED")}}), reviewChangesRequested},
		"changes requested, decision":  {open(store.Item{ReviewDecision: "CHANGES_REQUESTED"}), reviewChangesRequested},
		"only comments":                {open(store.Item{Reviews: []store.ItemReview{review("a", "COMMENTED")}}), reviewNeeded},
	} {
		if got := reviewState(tc.item); got != tc.want {
			t.Errorf("%s: reviewState = %q, want %q", name, got, tc.want)
		}
	}
}

func TestItemSyncProblem(t *testing.T) {
	target := &store.RepositoryTarget{Connection: &store.Connection{Slug: "faros-alice"}}
	unreachable := &url.Error{Op: "Post", URL: "https://api.github.com/graphql", Err: &net.OpError{Op: "dial", Err: errors.New("refused")}}
	var syntaxErr error = &json.SyntaxError{}
	for name, tc := range map[string]struct {
		err  error
		want string
	}{
		"no connection":     {unreachable, "GitHub could not be reached"},
		"timed out":         {fmt.Errorf("list: %w", context.DeadlineExceeded), "reading from GitHub took too long"},
		"unreadable answer": {fmt.Errorf("decode: %w", syntaxErr), "GitHub's answer could not be read"},
		"anything else":     {errors.New("something odd"), "the server could not read from GitHub"},
		"unauthorized":      {&gh.APIError{Status: http.StatusUnauthorized}, "GitHub no longer accepts the credentials of faros-alice"},
		"not found":         {&gh.APIError{Status: http.StatusNotFound}, "faros-alice can no longer see this repository"},
	} {
		if got := itemSyncProblem(tc.err, target); got != tc.want {
			t.Errorf("%s: itemSyncProblem = %q, want %q", name, got, tc.want)
		}
	}
}
