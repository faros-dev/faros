package github

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// RepoToken mints an installation token limited to one repository and the
// given permissions. Every token handed out for a run is made this way, so a
// leaked token cannot reach anything else the installation covers.
func (a *App) RepoToken(ctx context.Context, installationID, repositoryID string, permissions map[string]string) (string, error) {
	repoID, err := strconv.ParseInt(repositoryID, 10, 64)
	if err != nil {
		return "", fmt.Errorf("repository ID %q is not numeric", repositoryID)
	}
	var out struct {
		Token string `json:"token"`
	}
	body := map[string]any{"repository_ids": []int64{repoID}, "permissions": permissions}
	if err := a.asApp(ctx, http.MethodPost, "/app/installations/"+url.PathEscape(installationID)+"/access_tokens", body, &out); err != nil {
		return "", err
	}
	if out.Token == "" {
		return "", errors.New("GitHub returned an empty installation token")
	}
	return out.Token, nil
}

// PullRequest is the part of a pull request this server reads, both from the
// API and from webhook payloads.
type PullRequest struct {
	Number  int    `json:"number"`
	Title   string `json:"title"`
	HTMLURL string `json:"html_url"`
	State   string `json:"state"`
	Draft   bool   `json:"draft"`
	// Merged is only set when a pull request is read by itself or arrives in
	// a webhook, not in lists.
	Merged bool `json:"merged"`
	// MergeCommitSHA is the commit a merged pull request went in as. Like
	// Merged, it is only set when the pull request is read by itself.
	MergeCommitSHA string `json:"merge_commit_sha"`
	// Mergeable is false when the pull request conflicts with its base,
	// and nil while GitHub has not worked it out yet. MergeableState says
	// more: "dirty" is a conflict. Like Merged, both are only set when the
	// pull request is read by itself.
	Mergeable      *bool  `json:"mergeable"`
	MergeableState string `json:"mergeable_state"`
	Labels         []struct {
		Name string `json:"name"`
	} `json:"labels"`
	// User is the author. The rest of these come from the API, not from
	// every webhook payload.
	User               Actor   `json:"user"`
	Assignees          []Actor `json:"assignees"`
	RequestedReviewers []Actor `json:"requested_reviewers"`
	RequestedTeams     []struct {
		Slug string `json:"slug"`
	} `json:"requested_teams"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
	Head      struct {
		SHA  string `json:"sha"`
		Ref  string `json:"ref"`
		Repo *struct {
			ID    int64 `json:"id"`
			Owner Actor `json:"owner"`
		} `json:"repo"`
	} `json:"head"`
	Base struct {
		SHA  string `json:"sha"`
		Ref  string `json:"ref"`
		Repo *struct {
			ID int64 `json:"id"`
		} `json:"repo"`
	} `json:"base"`
}

// Conflicts reports whether GitHub found the pull request to conflict with
// its base. Not knowing yet is not a conflict.
func (p *PullRequest) Conflicts() bool {
	return p.State == "open" && p.Mergeable != nil && !*p.Mergeable && p.MergeableState == "dirty"
}

// HasLabel reports whether the pull request carries a label.
func (p *PullRequest) HasLabel(name string) bool {
	for _, l := range p.Labels {
		if l.Name == name {
			return true
		}
	}
	return false
}

// FromFork reports whether the pull request's commits come from a different
// repository than the one it targets.
func (p *PullRequest) FromFork() bool {
	return p.Head.Repo == nil || p.Base.Repo == nil || p.Head.Repo.ID != p.Base.Repo.ID
}

// repoPath escapes "owner/name" for use in a URL path.
func repoPath(fullName string) string {
	owner, name, _ := strings.Cut(fullName, "/")
	return url.PathEscape(owner) + "/" + url.PathEscape(name)
}

// API is a client acting with an installation token.
type API struct {
	APIURL string
	Token  string
}

func (c *API) call(ctx context.Context, method, path string, body, out any) error {
	return do(ctx, method, c.APIURL+path, "Bearer "+c.Token, body, out)
}

// GetPullRequest reads one pull request.
func (c *API) GetPullRequest(ctx context.Context, repo string, number int) (*PullRequest, error) {
	var pr PullRequest
	if err := c.call(ctx, http.MethodGet, fmt.Sprintf("/repos/%s/pulls/%d", repoPath(repo), number), nil, &pr); err != nil {
		return nil, err
	}
	return &pr, nil
}

// BranchHead returns the commit a branch of the repository is at.
func (c *API) BranchHead(ctx context.Context, repo, branch string) (string, error) {
	var out struct {
		Commit struct {
			SHA string `json:"sha"`
		} `json:"commit"`
	}
	if err := c.call(ctx, http.MethodGet, fmt.Sprintf("/repos/%s/branches/%s", repoPath(repo), url.PathEscape(branch)), nil, &out); err != nil {
		return "", err
	}
	if out.Commit.SHA == "" {
		return "", fmt.Errorf("GitHub did not say where branch %s of %s is", branch, repo)
	}
	return out.Commit.SHA, nil
}

// UserPermission returns a user's access to the repository: "admin", "write",
// "read" or "none". The maintain role reports as "write" and triage as "read".
func (c *API) UserPermission(ctx context.Context, repo, login string) (string, error) {
	var out struct {
		Permission string `json:"permission"`
	}
	path := fmt.Sprintf("/repos/%s/collaborators/%s/permission", repoPath(repo), url.PathEscape(login))
	err := c.call(ctx, http.MethodGet, path, nil, &out)
	var apiErr *APIError
	if errors.As(err, &apiErr) && apiErr.Status == http.StatusNotFound {
		return "none", nil
	}
	if err != nil {
		return "", err
	}
	return out.Permission, nil
}

// ReactToComment adds a reaction such as "eyes" to a pull request comment.
// reviewComment says whether the comment is on a line of the diff rather than
// on the conversation.
func (c *API) ReactToComment(ctx context.Context, repo string, commentID int64, reviewComment bool, content string) error {
	kind := "issues"
	if reviewComment {
		kind = "pulls"
	}
	path := fmt.Sprintf("/repos/%s/%s/comments/%d/reactions", repoPath(repo), kind, commentID)
	return c.call(ctx, http.MethodPost, path, map[string]string{"content": content}, nil)
}

// GetReviewComment reads one comment on a line of a pull request's diff.
func (c *API) GetReviewComment(ctx context.Context, repo string, commentID int64) (*Comment, error) {
	var out Comment
	if err := c.call(ctx, http.MethodGet, fmt.Sprintf("/repos/%s/pulls/comments/%d", repoPath(repo), commentID), nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ListThread returns the thread a comment on a line started: that comment and
// the replies to it, oldest first. GitHub has no call for one thread, so this
// reads the pull request's comments; see ListLineComments.
func (c *API) ListThread(ctx context.Context, repo string, number int, rootID int64) ([]Comment, error) {
	all, err := c.ListLineComments(ctx, repo, number)
	if err != nil {
		return nil, err
	}
	return Thread(all, rootID), nil
}

// ListLineComments returns the comments on lines of a pull request, oldest
// first, at most maxPages pages of them.
func (c *API) ListLineComments(ctx context.Context, repo string, number int) ([]Comment, error) {
	var all []Comment
	for page := 1; page <= maxPages; page++ {
		var batch []Comment
		path := fmt.Sprintf("/repos/%s/pulls/%d/comments?per_page=100&page=%d", repoPath(repo), number, page)
		if err := c.call(ctx, http.MethodGet, path, nil, &batch); err != nil {
			return nil, err
		}
		all = append(all, batch...)
		if len(batch) < 100 {
			break
		}
	}
	return all, nil
}

// Thread picks out of a pull request's line comments the thread rootID
// started: that comment and the replies to it, in the order given.
func Thread(comments []Comment, rootID int64) []Comment {
	var thread []Comment
	for _, m := range comments {
		if m.ID == rootID || m.InReplyToID == rootID {
			thread = append(thread, m)
		}
	}
	return thread
}

// ReplyInThread posts a reply in the thread a comment on a line started, and
// returns the reply's URL. rootID must be the comment that started the
// thread: GitHub does not take replies to replies.
func (c *API) ReplyInThread(ctx context.Context, repo string, number int, rootID int64, body string) (string, error) {
	var out struct {
		HTMLURL string `json:"html_url"`
	}
	path := fmt.Sprintf("/repos/%s/pulls/%d/comments/%d/replies", repoPath(repo), number, rootID)
	if err := c.call(ctx, http.MethodPost, path, map[string]string{"body": body}, &out); err != nil {
		return "", err
	}
	return out.HTMLURL, nil
}

// ChangedFile is one file of a pull request with its diff.
type ChangedFile struct {
	Filename string `json:"filename"`
	Status   string `json:"status"`
	// Patch is empty for binary files and for diffs GitHub considers too large.
	Patch string `json:"patch"`
}

// ListChangedFiles lists the files a pull request changes. GitHub serves at
// most 3000.
func (c *API) ListChangedFiles(ctx context.Context, repo string, number int) ([]ChangedFile, error) {
	var all []ChangedFile
	for page := 1; page <= 30; page++ {
		var files []ChangedFile
		path := fmt.Sprintf("/repos/%s/pulls/%d/files?per_page=100&page=%d", repoPath(repo), number, page)
		if err := c.call(ctx, http.MethodGet, path, nil, &files); err != nil {
			return nil, err
		}
		all = append(all, files...)
		if len(files) < 100 {
			break
		}
	}
	return all, nil
}

// ReviewComment is a comment on lines of a pull request's diff.
type ReviewComment struct {
	Path string `json:"path"`
	Body string `json:"body"`
	// Line is the last line the comment applies to, in the new version of the file.
	Line int    `json:"line"`
	Side string `json:"side"`
	// StartLine is set for a comment spanning several lines.
	StartLine int    `json:"start_line,omitempty"`
	StartSide string `json:"start_side,omitempty"`
}

// CreateReview posts a review as a comment, neither approving nor requesting
// changes, and returns its URL.
func (c *API) CreateReview(ctx context.Context, repo string, number int, commitSHA, body string, comments []ReviewComment) (string, error) {
	req := map[string]any{"commit_id": commitSHA, "event": "COMMENT", "body": body}
	if len(comments) > 0 {
		req["comments"] = comments
	}
	var out struct {
		HTMLURL string `json:"html_url"`
	}
	if err := c.call(ctx, http.MethodPost, fmt.Sprintf("/repos/%s/pulls/%d/reviews", repoPath(repo), number), req, &out); err != nil {
		return "", err
	}
	return out.HTMLURL, nil
}

// CheckRun is the status shown on a commit for a review.
type CheckRun struct {
	Name    string
	HeadSHA string
	// Status is queued, in_progress or completed.
	Status string
	// Conclusion is required when Status is completed: success, neutral,
	// failure, cancelled or skipped.
	Conclusion string
	Title      string
	Summary    string
	// DetailsURL may be empty.
	DetailsURL string
}

func (r CheckRun) body(create bool) map[string]any {
	doc := map[string]any{
		"status": r.Status,
		"output": map[string]any{"title": r.Title, "summary": r.Summary},
	}
	if create {
		doc["name"] = r.Name
		doc["head_sha"] = r.HeadSHA
	}
	if r.Conclusion != "" {
		doc["conclusion"] = r.Conclusion
	}
	if r.DetailsURL != "" {
		doc["details_url"] = r.DetailsURL
	}
	return doc
}

// CreateCheckRun creates a check and returns its ID.
func (c *API) CreateCheckRun(ctx context.Context, repo string, run CheckRun) (string, error) {
	var out struct {
		ID int64 `json:"id"`
	}
	if err := c.call(ctx, http.MethodPost, "/repos/"+repoPath(repo)+"/check-runs", run.body(true), &out); err != nil {
		return "", err
	}
	return strconv.FormatInt(out.ID, 10), nil
}

// UpdateCheckRun changes an existing check.
func (c *API) UpdateCheckRun(ctx context.Context, repo, checkRunID string, run CheckRun) error {
	return c.call(ctx, http.MethodPatch, "/repos/"+repoPath(repo)+"/check-runs/"+url.PathEscape(checkRunID), run.body(false), nil)
}

// CommentableLines parses a file's patch and returns, for each line of the
// new version that a review comment may attach to, the index of the hunk it
// is in. GitHub accepts comments only on lines inside the diff's hunks, and a
// multi-line comment must stay within one hunk.
func CommentableLines(patch string) map[int]int {
	lines := map[int]int{}
	hunk, next := -1, 0
	for _, l := range strings.Split(patch, "\n") {
		switch {
		case strings.HasPrefix(l, "@@"):
			// @@ -old,count +new,count @@
			plus := strings.Index(l, "+")
			if plus < 0 {
				continue
			}
			spec := l[plus+1:]
			if end := strings.IndexAny(spec, ", "); end >= 0 {
				spec = spec[:end]
			}
			start, err := strconv.Atoi(spec)
			if err != nil {
				continue
			}
			hunk++
			next = start
		case hunk < 0, l == "":
			// Before the first hunk header, or the empty string after a
			// trailing newline. A blank context line is a single space.
		case strings.HasPrefix(l, "-"), strings.HasPrefix(l, `\`):
			// Removed lines and "\ No newline at end of file" do not exist
			// in the new version.
		default:
			// Added and context lines.
			lines[next] = hunk
			next++
		}
	}
	return lines
}

// GetFile reads a text file from a repository at a commit. found is false
// when the file does not exist. Files larger than maxBytes are treated as not
// found rather than truncated, since half a document would mislead.
func (c *API) GetFile(ctx context.Context, repo, filePath, ref string, maxBytes int) (content string, found bool, err error) {
	target := fmt.Sprintf("%s/repos/%s/contents/%s?ref=%s", c.APIURL, repoPath(repo), (&url.URL{Path: filePath}).EscapedPath(), url.QueryEscape(ref))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return "", false, err
	}
	req.Header.Set("Accept", "application/vnd.github.raw+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("User-Agent", "faros")
	req.Header.Set("Authorization", "Bearer "+c.Token)
	resp, err := httpClient.Do(req)
	if err != nil {
		return "", false, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return "", false, nil
	}
	if resp.StatusCode != http.StatusOK {
		return "", false, &APIError{Status: resp.StatusCode, Message: http.StatusText(resp.StatusCode)}
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, int64(maxBytes)+1))
	if err != nil {
		return "", false, err
	}
	if len(data) > maxBytes || !utf8.Valid(data) {
		return "", false, nil
	}
	return string(data), true, nil
}
