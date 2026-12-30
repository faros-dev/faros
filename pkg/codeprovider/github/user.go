package github

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

// This file is what acting as an ordinary GitHub user needs, with a personal
// access token instead of an app: reading who the token belongs to, reading a
// repository by name, and polling a repository's comments and labels, since a
// user gets no webhooks for repositories they do not own.

// User is a GitHub account.
type User struct {
	ID      int64  `json:"id"`
	Login   string `json:"login"`
	HTMLURL string `json:"html_url"`
	// AvatarURL is the account's picture.
	AvatarURL string `json:"avatar_url"`
}

// GetUser reads the account a token belongs to.
func GetUser(ctx context.Context, apiURL, token string) (*User, error) {
	var u User
	if err := do(ctx, http.MethodGet, apiURL+"/user", "Bearer "+token, nil, &u); err != nil {
		return nil, err
	}
	if u.ID == 0 || u.Login == "" {
		return nil, errors.New("GitHub did not say whose token this is")
	}
	return &u, nil
}

// GetUserByLogin reads an account by its login. A login nobody has is a 404.
func (c *API) GetUserByLogin(ctx context.Context, login string) (*User, error) {
	var u User
	if err := c.call(ctx, http.MethodGet, "/users/"+url.PathEscape(login), nil, &u); err != nil {
		return nil, err
	}
	if u.ID == 0 || u.Login == "" {
		return nil, errors.New("GitHub did not say who " + login + " is")
	}
	return &u, nil
}

// GetRepository reads a repository by its "owner/name".
func (c *API) GetRepository(ctx context.Context, fullName string) (*Repository, error) {
	var r Repository
	if err := c.call(ctx, http.MethodGet, "/repos/"+repoPath(fullName), nil, &r); err != nil {
		return nil, err
	}
	return &r, nil
}

// PullNumber returns the number of the pull request a comment is on, or 0
// when it is on an issue or cannot be told.
func (c *Comment) PullNumber() int {
	u, err := url.Parse(c.HTMLURL)
	if err != nil {
		return 0
	}
	// /owner/name/pull/12
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	if len(parts) < 4 || parts[len(parts)-2] != "pull" {
		return 0
	}
	n, err := strconv.Atoi(parts[len(parts)-1])
	if err != nil || n < 1 {
		return 0
	}
	return n
}

// commentPages bounds one poll, at 100 comments per page.
const commentPages = 10

// ListCommentsSince lists the conversation comments of a repository's issues
// and pull requests that were written or edited at or after since, oldest
// change first.
//
// etag is the value an earlier call with the same since returned. When
// nothing changed, GitHub answers without counting the request against the
// rate limit and this returns ErrNotModified.
func (c *API) ListCommentsSince(ctx context.Context, repo string, since time.Time, etag string) (comments []Comment, newETag string, err error) {
	return c.listCommentsSince(ctx, repo, "issues", since, etag)
}

// ListReviewCommentsSince is ListCommentsSince for the comments on lines of
// the diffs of a repository's pull requests, which is where a reviewer's
// comments are replied to.
func (c *API) ListReviewCommentsSince(ctx context.Context, repo string, since time.Time, etag string) (comments []Comment, newETag string, err error) {
	return c.listCommentsSince(ctx, repo, "pulls", since, etag)
}

// listCommentsSince reads one of a repository's two comment lists: kind is
// "issues" for conversation comments and "pulls" for comments on lines.
func (c *API) listCommentsSince(ctx context.Context, repo, kind string, since time.Time, etag string) (comments []Comment, newETag string, err error) {
	query := "sort=updated&direction=asc&per_page=100&since=" + url.QueryEscape(since.UTC().Format(time.RFC3339))
	for page := 1; page <= commentPages; page++ {
		target := fmt.Sprintf("%s/repos/%s/%s/comments?%s&page=%d", c.APIURL, repoPath(repo), kind, query, page)
		var headers map[string]string
		if page == 1 && etag != "" {
			headers = map[string]string{"If-None-Match": etag}
		}
		var batch []Comment
		h, err := exchange(ctx, http.MethodGet, target, "Bearer "+c.Token, headers, nil, &batch)
		if err != nil {
			return nil, "", err
		}
		if page == 1 {
			newETag = h.Get("ETag")
		}
		comments = append(comments, batch...)
		if len(batch) < 100 {
			break
		}
	}
	return comments, newETag, nil
}

// IssueEvent is one entry of a repository's issue events: something done to
// an issue or a pull request, such as labelling it.
type IssueEvent struct {
	ID int64 `json:"id"`
	// Event is what was done, such as "labeled".
	Event string `json:"event"`
	// Actor is who did it.
	Actor     Actor     `json:"actor"`
	CreatedAt time.Time `json:"created_at"`
	// Label is set for "labeled" and "unlabeled".
	Label struct {
		Name string `json:"name"`
	} `json:"label"`
	Issue struct {
		Number int `json:"number"`
		// PullRequest is set when the issue is a pull request.
		PullRequest *struct{} `json:"pull_request"`
	} `json:"issue"`
}

// eventPages bounds one poll, at 100 events per page.
const eventPages = 10

// ListIssueEventsSince lists what was done to a repository's issues and pull
// requests at or after since, oldest first. GitHub lists them newest first
// and cannot be asked for a time, so this reads back until it gets there; of
// more than eventPages pages, only the newest are returned.
//
// etag works as for ListCommentsSince, except that it does not depend on
// since.
func (c *API) ListIssueEventsSince(ctx context.Context, repo string, since time.Time, etag string) (events []IssueEvent, newETag string, err error) {
	since = since.Truncate(time.Second) // as exact as GitHub's times are
pages:
	for page := 1; page <= eventPages; page++ {
		target := fmt.Sprintf("%s/repos/%s/issues/events?per_page=100&page=%d", c.APIURL, repoPath(repo), page)
		var headers map[string]string
		if page == 1 && etag != "" {
			headers = map[string]string{"If-None-Match": etag}
		}
		var batch []IssueEvent
		h, err := exchange(ctx, http.MethodGet, target, "Bearer "+c.Token, headers, nil, &batch)
		if err != nil {
			return nil, "", err
		}
		if page == 1 {
			newETag = h.Get("ETag")
		}
		for _, e := range batch {
			if e.CreatedAt.Before(since) {
				break pages
			}
			events = append(events, e)
		}
		if len(batch) < 100 {
			break
		}
	}
	slices.Reverse(events)
	return events, newETag, nil
}
