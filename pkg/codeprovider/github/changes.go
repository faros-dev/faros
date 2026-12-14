package github

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// This file is what opening a pull request and looking after it needs:
// writing a commit through the API, so that no machine that runs a pull
// request's code ever holds a token that can push, and reading how the
// checks on a commit went.

// FileChange is one file of a commit: its new content, or that it is gone.
type FileChange struct {
	Path    string
	Content []byte
	Deleted bool
	// Mode is the git file mode: 100644, 100755, or 120000 for a symbolic
	// link, whose Content is its target.
	Mode string
}

// Commit writes a commit that applies files on top of parent, which must be
// a commit of the repository, and returns its SHA. No ref points at it yet.
func (c *API) Commit(ctx context.Context, repo, parent, message string, files []FileChange) (string, error) {
	base := "/repos/" + repoPath(repo) + "/git"
	var parentCommit struct {
		Tree struct {
			SHA string `json:"sha"`
		} `json:"tree"`
	}
	if err := c.call(ctx, http.MethodGet, base+"/commits/"+url.PathEscape(parent), nil, &parentCommit); err != nil {
		return "", err
	}
	type entry struct {
		Path string `json:"path"`
		Mode string `json:"mode"`
		Type string `json:"type"`
		// SHA is null for a file to remove.
		SHA *string `json:"sha"`
	}
	entries := make([]entry, 0, len(files))
	for _, f := range files {
		e := entry{Path: f.Path, Mode: f.Mode, Type: "blob"}
		if f.Deleted {
			e.Mode = "100644"
		} else {
			var blob struct {
				SHA string `json:"sha"`
			}
			body := map[string]string{"content": base64.StdEncoding.EncodeToString(f.Content), "encoding": "base64"}
			if err := c.call(ctx, http.MethodPost, base+"/blobs", body, &blob); err != nil {
				return "", err
			}
			e.SHA = &blob.SHA
		}
		entries = append(entries, e)
	}
	var tree, commit struct {
		SHA string `json:"sha"`
	}
	if err := c.call(ctx, http.MethodPost, base+"/trees", map[string]any{"base_tree": parentCommit.Tree.SHA, "tree": entries}, &tree); err != nil {
		return "", err
	}
	body := map[string]any{"message": message, "tree": tree.SHA, "parents": []string{parent}}
	if err := c.call(ctx, http.MethodPost, base+"/commits", body, &commit); err != nil {
		return "", err
	}
	return commit.SHA, nil
}

// CreateBranch makes a new branch point at a commit.
func (c *API) CreateBranch(ctx context.Context, repo, branch, sha string) error {
	return c.call(ctx, http.MethodPost, "/repos/"+repoPath(repo)+"/git/refs",
		map[string]string{"ref": "refs/heads/" + branch, "sha": sha}, nil)
}

// AdvanceBranch moves a branch to a commit that descends from where it is.
// It fails when the branch has moved somewhere else in the meantime.
func (c *API) AdvanceBranch(ctx context.Context, repo, branch, sha string) error {
	return c.call(ctx, http.MethodPatch, "/repos/"+repoPath(repo)+"/git/refs/heads/"+(&url.URL{Path: branch}).EscapedPath(),
		map[string]any{"sha": sha, "force": false}, nil)
}

// ErrBranchMoved is what ReplaceBranch returns when the branch is no longer
// where the caller last saw it.
var ErrBranchMoved = errors.New("the branch moved")

// ReplaceBranch points a branch at a commit that need not descend from where
// it is, as a forced push does, but only while the branch is still at from.
// GitHub has no such condition on the update itself, so it is read first;
// what lands in between is lost, which a branch only the reviewer pushes to
// makes unlikely.
func (c *API) ReplaceBranch(ctx context.Context, repo, branch, from, sha string) error {
	ref := "/repos/" + repoPath(repo) + "/git/refs/heads/" + (&url.URL{Path: branch}).EscapedPath()
	var now struct {
		Object struct {
			SHA string `json:"sha"`
		} `json:"object"`
	}
	if err := c.call(ctx, http.MethodGet, "/repos/"+repoPath(repo)+"/git/ref/heads/"+(&url.URL{Path: branch}).EscapedPath(), nil, &now); err != nil {
		return err
	}
	if now.Object.SHA != from {
		return ErrBranchMoved
	}
	return c.call(ctx, http.MethodPatch, ref, map[string]any{"sha": sha, "force": true}, nil)
}

// Fork returns the fork of a repository in the token's own account, making
// it when there is none yet. A new fork is filled in after the call returns:
// HasCommit says when a commit has arrived.
func (c *API) Fork(ctx context.Context, repo string) (*Repository, error) {
	var r Repository
	// Only the default branch: the commits a pull request is built on are
	// reachable in a fork by their SHA whatever branches it has.
	if err := c.call(ctx, http.MethodPost, "/repos/"+repoPath(repo)+"/forks", map[string]bool{"default_branch_only": true}, &r); err != nil {
		return nil, err
	}
	if owner, name, ok := strings.Cut(r.FullName, "/"); !ok || owner == "" || name == "" {
		return nil, fmt.Errorf("GitHub did not name the fork of %s", repo)
	}
	return &r, nil
}

// HasCommit reports whether a repository can read a commit.
func (c *API) HasCommit(ctx context.Context, repo, sha string) (bool, error) {
	err := c.call(ctx, http.MethodGet, "/repos/"+repoPath(repo)+"/git/commits/"+url.PathEscape(sha), nil, nil)
	var apiErr *APIError
	if errors.As(err, &apiErr) && (apiErr.Status == http.StatusNotFound || apiErr.Status == http.StatusConflict) {
		// 409 is what an empty repository answers: the fork is not filled yet.
		return false, nil
	}
	return err == nil, err
}

// CreatePullRequest opens a pull request from head into base. head is a
// branch of the same repository, or "owner:branch" for one in owner's fork.
func (c *API) CreatePullRequest(ctx context.Context, repo, title, body, head, base string) (*PullRequest, error) {
	var pr PullRequest
	req := map[string]string{"title": title, "body": body, "head": head, "base": base}
	if err := c.call(ctx, http.MethodPost, "/repos/"+repoPath(repo)+"/pulls", req, &pr); err != nil {
		return nil, err
	}
	return &pr, nil
}

// CreateComment posts a comment on the conversation of a pull request and
// returns its URL.
func (c *API) CreateComment(ctx context.Context, repo string, number int, body string) (string, error) {
	var out struct {
		HTMLURL string `json:"html_url"`
	}
	path := fmt.Sprintf("/repos/%s/issues/%d/comments", repoPath(repo), number)
	if err := c.call(ctx, http.MethodPost, path, map[string]string{"body": body}, &out); err != nil {
		return "", err
	}
	return out.HTMLURL, nil
}

// ListPullComments lists what was said on one pull request since a time: the
// comments on its conversation and the comments on lines of its diff, each
// oldest first.
func (c *API) ListPullComments(ctx context.Context, repo string, number int, since time.Time) (conversation, onLines []Comment, err error) {
	query := "per_page=100&since=" + url.QueryEscape(since.UTC().Format(time.RFC3339))
	read := func(kind string) ([]Comment, error) {
		var all []Comment
		for page := 1; page <= commentPages; page++ {
			var batch []Comment
			path := fmt.Sprintf("/repos/%s/%s/%d/comments?%s&page=%d", repoPath(repo), kind, number, query, page)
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
	if conversation, err = read("issues"); err != nil {
		return nil, nil, err
	}
	if onLines, err = read("pulls"); err != nil {
		return nil, nil, err
	}
	return conversation, onLines, nil
}

// Check is one check on a commit: a check run, such as a job of GitHub
// Actions, or a commit status, which is what Prow and older CI systems set.
type Check struct {
	// ID is the check run's ID, 0 for a commit status. For a job of GitHub
	// Actions it is also the job's ID.
	ID   int64
	Name string
	// State is CheckPending, CheckPassed or CheckFailed.
	State string
	// Summary is what the check says about itself, if anything.
	Summary string
	URL     string
	// Actions says the check is a job of GitHub Actions, whose log can be
	// read with JobLog.
	Actions bool
}

// States of a Check.
const (
	CheckPending = "pending"
	CheckPassed  = "passed"
	CheckFailed  = "failed"
)

// ListChecks reads the checks on a commit: its check runs and its commit
// statuses, the latest of each name.
func (c *API) ListChecks(ctx context.Context, repo, sha string) ([]Check, error) {
	var checks []Check
	for page := 1; page <= maxPages; page++ {
		var out struct {
			CheckRuns []struct {
				ID         int64  `json:"id"`
				Name       string `json:"name"`
				Status     string `json:"status"`
				Conclusion string `json:"conclusion"`
				HTMLURL    string `json:"html_url"`
				Output     struct {
					Title   string `json:"title"`
					Summary string `json:"summary"`
				} `json:"output"`
				App struct {
					Slug string `json:"slug"`
				} `json:"app"`
			} `json:"check_runs"`
		}
		path := fmt.Sprintf("/repos/%s/commits/%s/check-runs?filter=latest&per_page=100&page=%d", repoPath(repo), url.PathEscape(sha), page)
		if err := c.call(ctx, http.MethodGet, path, nil, &out); err != nil {
			return nil, err
		}
		for _, r := range out.CheckRuns {
			check := Check{ID: r.ID, Name: r.Name, URL: r.HTMLURL, Actions: r.App.Slug == "github-actions",
				Summary: strings.TrimSpace(r.Output.Title + "\n" + r.Output.Summary)}
			switch {
			case r.Status != "completed":
				check.State = CheckPending
			case r.Conclusion == "success" || r.Conclusion == "neutral" || r.Conclusion == "skipped":
				check.State = CheckPassed
			default:
				// failure, timed_out, cancelled, action_required, stale.
				check.State = CheckFailed
			}
			checks = append(checks, check)
		}
		if len(out.CheckRuns) < 100 {
			break
		}
	}
	var combined struct {
		Statuses []struct {
			Context     string `json:"context"`
			State       string `json:"state"`
			Description string `json:"description"`
			TargetURL   string `json:"target_url"`
		} `json:"statuses"`
	}
	path := fmt.Sprintf("/repos/%s/commits/%s/status?per_page=100", repoPath(repo), url.PathEscape(sha))
	if err := c.call(ctx, http.MethodGet, path, nil, &combined); err != nil {
		return nil, err
	}
	for _, s := range combined.Statuses {
		check := Check{Name: s.Context, Summary: s.Description, URL: s.TargetURL}
		switch s.State {
		case "success":
			check.State = CheckPassed
		case "pending":
			check.State = CheckPending
		default:
			check.State = CheckFailed
		}
		checks = append(checks, check)
	}
	return checks, nil
}

// JobLog returns the end of the log of a job of GitHub Actions, at most
// maxBytes of it. It takes the "actions: read" permission.
func (c *API) JobLog(ctx context.Context, repo string, jobID int64, maxBytes int) (string, error) {
	target := fmt.Sprintf("%s/repos/%s/actions/jobs/%d/logs", c.APIURL, repoPath(repo), jobID)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("User-Agent", "faros")
	// GitHub answers with a redirect to where the log is kept. The client
	// does not send the token along to another host.
	req.Header.Set("Authorization", "Bearer "+c.Token)
	resp, err := httpClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", &APIError{Status: resp.StatusCode, Message: http.StatusText(resp.StatusCode)}
	}
	// Logs run to many megabytes and only the end says what failed.
	const most = 32 << 20
	data, err := io.ReadAll(io.LimitReader(resp.Body, most))
	if err != nil {
		return "", err
	}
	if len(data) > maxBytes {
		data = data[len(data)-maxBytes:]
		if i := strings.IndexByte(string(data), '\n'); i >= 0 {
			data = data[i+1:]
		}
	}
	return strings.ToValidUTF8(string(data), ""), nil
}
