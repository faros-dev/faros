package github

import (
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"net/url"
	"sort"
	"strings"
)

// Requirement is one permission or event reviews depend on, and what stops
// working without it.
type Requirement struct {
	Name string
	// Level is "read" or "write" for a permission, empty for an event.
	Level   string
	Purpose string
}

// RequiredPermissions are the permissions an app needs, in the order they are
// shown. The manifest asks for exactly these.
func RequiredPermissions() []Requirement {
	return []Requirement{
		{"metadata", "read", "listing the repositories an installation covers"},
		{"contents", "write", "checking out the pull request, and pushing to the pull requests the reviewer is asked to open"},
		{"actions", "read", "reading the logs of failed checks on those pull requests"},
		{"statuses", "read", "seeing whether the checks on those pull requests passed, where CI reports them as commit statuses"},
		{"pull_requests", "write", "reading pull requests and posting the review"},
		{"checks", "write", "showing the review's progress as a check on the pull request"},
		{"issues", "write", "reacting to comments addressed to the reviewer, and answering on the conversation"},
	}
}

// RequiredEvents are the webhook events an app must subscribe to.
func RequiredEvents() []Requirement {
	return []Requirement{
		{"pull_request", "", "starting a review when a pull request is opened or updated"},
		{"issue_comment", "", "starting a review from a /review comment, and answering comments that mention the reviewer"},
		{"pull_request_review_comment", "", "starting a review from a /review comment on a line, and answering replies in the reviewer's threads that mention it"},
	}
}

func init() {
	// The manifest and the check must never disagree.
	for _, r := range RequiredPermissions() {
		if defaultPermissions[r.Name] != r.Level {
			panic("github: RequiredPermissions and the manifest disagree on " + r.Name)
		}
		if permissionLabels[r.Name] == "" {
			panic("github: no settings-page label for the permission " + r.Name)
		}
	}
	if len(RequiredPermissions()) != len(defaultPermissions) || len(RequiredEvents()) != len(defaultEvents) {
		panic("github: requirements and the manifest list different things")
	}
}

// permissionLabels are the names GitHub's settings pages give the permissions,
// which is what a person has to find there.
var permissionLabels = map[string]string{
	"metadata":      "Metadata",
	"contents":      "Contents",
	"actions":       "Actions",
	"statuses":      "Commit statuses",
	"pull_requests": "Pull requests",
	"checks":        "Checks",
	"issues":        "Issues",
}

// PermissionLabel is a permission's name on GitHub's settings pages.
func PermissionLabel(name string) string {
	if l, ok := permissionLabels[name]; ok {
		return l
	}
	return name
}

// EventLabel is a webhook event's name on GitHub's settings pages.
func EventLabel(name string) string {
	switch name {
	case "pull_request":
		return "Pull request"
	case "issue_comment":
		return "Issue comment"
	case "pull_request_review_comment":
		return "Pull request review comment"
	}
	return name
}

// LevelLabel is an access level as GitHub's settings pages word it. An empty
// level is no access.
func LevelLabel(level string) string {
	switch level {
	case "":
		return "No access"
	case "read":
		return "Read-only"
	case "write":
		return "Read and write"
	case "admin":
		return "Admin"
	}
	return level
}

var levels = map[string]int{"read": 1, "write": 2, "admin": 3}

// Satisfies reports whether a granted permission level covers a required one.
// An unknown or empty granted level covers nothing.
func Satisfies(granted, required string) bool {
	return levels[granted] > 0 && levels[granted] >= levels[required]
}

// AppInfo is what GitHub reports about the app a key belongs to.
type AppInfo struct {
	ID       int64  `json:"id"`
	Slug     string `json:"slug"`
	Name     string `json:"name"`
	HTMLURL  string `json:"html_url"`
	ClientID string `json:"client_id"`
	Owner    struct {
		Login string `json:"login"`
		// "User", "Organization" or "Enterprise".
		Type string `json:"type"`
	} `json:"owner"`
	Permissions map[string]string `json:"permissions"`
	Events      []string          `json:"events"`
}

// SettingsURL is the page where the app's owner changes its permissions and
// events. GitHub does not report it; it follows from who owns the app.
func (i *AppInfo) SettingsURL(baseURL string) string {
	if i.Slug == "" {
		return ""
	}
	prefix := "/settings/apps/"
	if i.Owner.Type == "Organization" {
		prefix = "/organizations/" + url.PathEscape(i.Owner.Login) + prefix
	}
	return strings.TrimRight(baseURL, "/") + prefix + url.PathEscape(i.Slug) + "/permissions"
}

// Subscribed reports whether the app receives an event.
func (i *AppInfo) Subscribed(event string) bool {
	for _, e := range i.Events {
		if e == event {
			return true
		}
	}
	return false
}

// GetApp reads the app itself. It succeeds only with a private key that
// belongs to the app, which makes it the test of pasted credentials.
func (a *App) GetApp(ctx context.Context) (*AppInfo, error) {
	var info AppInfo
	if err := a.asApp(ctx, http.MethodGet, "/app", nil, &info); err != nil {
		return nil, err
	}
	if info.ID == 0 {
		return nil, errors.New("GitHub returned an incomplete app")
	}
	sort.Strings(info.Events)
	return &info, nil
}

// CheckPrivateKey reports whether the key can be used to sign as an app,
// without talking to GitHub.
func (a *App) CheckPrivateKey() error {
	_, err := a.jwt()
	return err
}

// WebhookURL returns the URL the app's webhook is set to, or "" when the app
// has none.
func (a *App) WebhookURL(ctx context.Context) (string, error) {
	var out struct {
		URL string `json:"url"`
	}
	err := a.asApp(ctx, http.MethodGet, "/app/hook/config", nil, &out)
	var apiErr *APIError
	if errors.As(err, &apiErr) && apiErr.Status == http.StatusNotFound {
		return "", nil
	}
	return out.URL, err
}

// ClientSecretRejected reports whether GitHub refuses the app's client ID and
// secret. It asks GitHub to look up a token that cannot exist: with good
// credentials the answer is "no such token", with bad ones "unauthorized".
// Any other outcome is reported as not rejected, so that an outage or an
// unexpected answer never blocks connecting an app.
func (a *App) ClientSecretRejected(ctx context.Context) bool {
	basic := "Basic " + base64.StdEncoding.EncodeToString([]byte(a.ClientID+":"+a.ClientSecret))
	body := map[string]string{"access_token": "reagent-credential-check"}
	err := do(ctx, http.MethodPost, a.APIURL+"/applications/"+url.PathEscape(a.ClientID)+"/token", basic, body, nil)
	var apiErr *APIError
	return errors.As(err, &apiErr) && apiErr.Status == http.StatusUnauthorized
}
