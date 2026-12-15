package github

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// This file is what a digest reads: the issues and pull requests of a
// repository changed since a time, its open pull requests, the reviews of
// one pull request and the comments of one issue.

// Issue is a pull request or an issue as the issues list returns it, which
// lists both.
type Issue struct {
	Number  int    `json:"number"`
	Title   string `json:"title"`
	HTMLURL string `json:"html_url"`
	State   string `json:"state"`
	// StateReason is why a closed issue was closed: "completed",
	// "not_planned" or "duplicate".
	StateReason string `json:"state_reason"`
	// ClosedBy is who closed it. Only reading one issue says.
	ClosedBy *Actor `json:"closed_by"`
	Body     string `json:"body"`
	Draft    bool   `json:"draft"`
	User     Actor  `json:"user"`
	// PullRequest is set when the issue is a pull request.
	PullRequest *struct{} `json:"pull_request"`
	Assignees   []Actor   `json:"assignees"`
	Labels      []struct {
		Name string `json:"name"`
	} `json:"labels"`
	Comments  int       `json:"comments"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// IsPullRequest reports whether the issue is a pull request.
func (i *Issue) IsPullRequest() bool { return i.PullRequest != nil }

// Actor is who did something: a user or a bot.
type Actor struct {
	// ID is the account's number, which survives a rename of the login.
	ID    int64  `json:"id"`
	Login string `json:"login"`
	// Type is "User", "Bot" or "Organization".
	Type string `json:"type"`
}

// Bot reports whether the actor is an app rather than a person.
func (a Actor) Bot() bool {
	return a.Type == "Bot" || strings.HasSuffix(a.Login, "[bot]")
}

// Review is one review of a pull request.
type Review struct {
	ID    int64  `json:"id"`
	User  Actor  `json:"user"`
	State string `json:"state"` // APPROVED | CHANGES_REQUESTED | COMMENTED | DISMISSED | PENDING
	// CommitID is the head the review was of.
	CommitID    string    `json:"commit_id"`
	SubmittedAt time.Time `json:"submitted_at"`
}

// Pages a digest reads of one list, at 100 items per page.
const digestPages = 5

// list reads up to digestPages pages of a list at path, which must already
// carry its query string. truncated says the list went on past the last
// page read.
func (c *API) list(ctx context.Context, path string, each func(page []byte) (n int, err error)) (truncated bool, err error) {
	for page := 1; page <= digestPages; page++ {
		target := fmt.Sprintf("%s%s&per_page=100&page=%d", c.APIURL, path, page)
		var raw jsonRaw
		if err := do(ctx, http.MethodGet, target, "Bearer "+c.Token, nil, &raw); err != nil {
			return false, err
		}
		n, err := each(raw)
		if err != nil {
			return false, err
		}
		if n < 100 {
			return false, nil
		}
	}
	return true, nil
}

// jsonRaw keeps a response as it came, for decoding into a page's type.
type jsonRaw []byte

func (r *jsonRaw) UnmarshalJSON(data []byte) error {
	*r = append((*r)[:0], data...)
	return nil
}

// ListIssuesSince lists the issues and pull requests of a repository, open or
// closed, updated at or after since, oldest change first. truncated says
// there were more than it read: the caller must not take the time it asked
// for as read up to.
func (c *API) ListIssuesSince(ctx context.Context, repo string, since time.Time) (issues []Issue, truncated bool, err error) {
	path := "/repos/" + repoPath(repo) + "/issues?state=all&sort=updated&direction=asc&since=" + url.QueryEscape(since.UTC().Format(time.RFC3339))
	truncated, err = c.list(ctx, path, func(page []byte) (int, error) {
		var batch []Issue
		if err := decode(page, &batch); err != nil {
			return 0, err
		}
		issues = append(issues, batch...)
		return len(batch), nil
	})
	return issues, truncated, err
}

// ListOpenPullRequests lists a repository's open pull requests, oldest first.
// truncated says there were more than it read.
func (c *API) ListOpenPullRequests(ctx context.Context, repo string) (pulls []PullRequest, truncated bool, err error) {
	path := "/repos/" + repoPath(repo) + "/pulls?state=open&sort=created&direction=asc"
	truncated, err = c.list(ctx, path, func(page []byte) (int, error) {
		var batch []PullRequest
		if err := decode(page, &batch); err != nil {
			return 0, err
		}
		pulls = append(pulls, batch...)
		return len(batch), nil
	})
	return pulls, truncated, err
}

// ListReviews lists the reviews of a pull request, oldest first. A pull
// request with more than digestPages pages of reviews is read in part.
func (c *API) ListReviews(ctx context.Context, repo string, number int) ([]Review, error) {
	var all []Review
	path := fmt.Sprintf("/repos/%s/pulls/%d/reviews?", repoPath(repo), number)
	_, err := c.list(ctx, path, func(page []byte) (int, error) {
		var batch []Review
		if err := decode(page, &batch); err != nil {
			return 0, err
		}
		all = append(all, batch...)
		return len(batch), nil
	})
	return all, err
}

// ListIssueComments lists the conversation comments of one issue or pull
// request, oldest first. A thread with more than digestPages pages is read in
// part.
func (c *API) ListIssueComments(ctx context.Context, repo string, number int) ([]Comment, error) {
	var all []Comment
	path := fmt.Sprintf("/repos/%s/issues/%d/comments?", repoPath(repo), number)
	_, err := c.list(ctx, path, func(page []byte) (int, error) {
		var batch []Comment
		if err := decode(page, &batch); err != nil {
			return 0, err
		}
		all = append(all, batch...)
		return len(batch), nil
	})
	return all, err
}

// GetIssue reads one issue or pull request.
func (c *API) GetIssue(ctx context.Context, repo string, number int) (*Issue, error) {
	var i Issue
	if err := c.call(ctx, http.MethodGet, fmt.Sprintf("/repos/%s/issues/%d", repoPath(repo), number), nil, &i); err != nil {
		return nil, err
	}
	return &i, nil
}

// CreateIssue opens an issue in a repository.
func (c *API) CreateIssue(ctx context.Context, repo, title, body string) (*Issue, error) {
	var i Issue
	req := map[string]string{"title": title, "body": body}
	if err := c.call(ctx, http.MethodPost, "/repos/"+repoPath(repo)+"/issues", req, &i); err != nil {
		return nil, err
	}
	return &i, nil
}

// CloseIssue closes an issue, with reason "completed" or "not_planned".
func (c *API) CloseIssue(ctx context.Context, repo string, number int, reason string) error {
	req := map[string]string{"state": "closed", "state_reason": reason}
	return c.call(ctx, http.MethodPatch, fmt.Sprintf("/repos/%s/issues/%d", repoPath(repo), number), req, nil)
}

// Number returns the number of the issue or pull request a comment is on, or
// 0 when it cannot be told.
func (c *Comment) Number() int {
	u, err := url.Parse(c.HTMLURL)
	if err != nil {
		return 0
	}
	// /owner/name/pull/12 or /owner/name/issues/12
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	if len(parts) < 4 || (parts[len(parts)-2] != "pull" && parts[len(parts)-2] != "issues") {
		return 0
	}
	n, err := strconv.Atoi(parts[len(parts)-1])
	if err != nil || n < 1 {
		return 0
	}
	return n
}
