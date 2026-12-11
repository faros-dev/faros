// Package github talks to GitHub on behalf of a GitHub App: creating the app
// from a manifest, authenticating as it, reading installations and
// repositories, and verifying webhooks.
package github

import (
	"bytes"
	"context"
	"crypto"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Default endpoints for github.com.
const (
	DefaultBaseURL = "https://github.com"
	DefaultAPIURL  = "https://api.github.com"
)

// APIURLFor derives the REST API URL from a web URL: api.github.com for
// github.com, and <host>/api/v3 for GitHub Enterprise Server.
func APIURLFor(baseURL string) string {
	if baseURL == DefaultBaseURL {
		return DefaultAPIURL
	}
	return strings.TrimRight(baseURL, "/") + "/api/v3"
}

var httpClient = &http.Client{Timeout: 20 * time.Second}

// APIError is a non-success response from GitHub.
type APIError struct {
	Status  int
	Message string
	// RateLimited says GitHub refused because the caller made too many
	// requests, rather than because it may not make this one.
	RateLimited bool
	// RetryAt is when GitHub said to come back. Zero when it did not say.
	RetryAt time.Time
}

func (e *APIError) Error() string {
	return fmt.Sprintf("GitHub responded %d: %s", e.Status, e.Message)
}

// ErrNotModified is returned for a conditional request whose answer has not
// changed since the ETag it was made with.
var ErrNotModified = errors.New("GitHub: not modified")

// decode reads JSON data into out.
func decode(data []byte, out any) error { return json.Unmarshal(data, out) }

// do sends a request and decodes a JSON response into out (which may be nil).
func do(ctx context.Context, method, target, authorization string, body, out any) error {
	_, err := exchange(ctx, method, target, authorization, nil, body, out)
	return err
}

// exchange is do with extra request headers, and returns the response's.
func exchange(ctx context.Context, method, target, authorization string, headers map[string]string, body, out any) (http.Header, error) {
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		reader = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, target, reader)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("User-Agent", "faros")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if authorization != "" {
		req.Header.Set("Authorization", authorization)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotModified {
		return resp.Header, ErrNotModified
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		var msg struct {
			Message string `json:"message"`
		}
		_ = json.Unmarshal(data, &msg)
		if msg.Message == "" {
			msg.Message = http.StatusText(resp.StatusCode)
		}
		apiErr := &APIError{Status: resp.StatusCode, Message: msg.Message}
		apiErr.RateLimited, apiErr.RetryAt = rateLimited(resp, msg.Message, time.Now())
		return resp.Header, apiErr
	}
	if out == nil || len(data) == 0 {
		return resp.Header, nil
	}
	return resp.Header, json.Unmarshal(data, out)
}

// rateLimited reads from a refusal whether it is a rate limit and when it
// lifts. GitHub has two: the hourly one, which answers 403 or 429 with
// X-RateLimit-Remaining at 0 and the reset time, and the secondary one
// against bursts, which answers with Retry-After or only says so in words.
func rateLimited(resp *http.Response, message string, now time.Time) (bool, time.Time) {
	if resp.StatusCode != http.StatusForbidden && resp.StatusCode != http.StatusTooManyRequests {
		return false, time.Time{}
	}
	if secs, err := strconv.Atoi(resp.Header.Get("Retry-After")); err == nil && secs >= 0 {
		return true, now.Add(time.Duration(secs) * time.Second)
	}
	if resp.Header.Get("X-RateLimit-Remaining") == "0" {
		if reset, err := strconv.ParseInt(resp.Header.Get("X-RateLimit-Reset"), 10, 64); err == nil && reset > 0 {
			return true, time.Unix(reset, 0)
		}
		return true, time.Time{}
	}
	if resp.StatusCode == http.StatusTooManyRequests || strings.Contains(strings.ToLower(message), "rate limit") {
		return true, time.Time{}
	}
	return false, time.Time{}
}

// ---- manifest flow ----

// Manifest describes the app to create.
type Manifest struct {
	Name        string
	HomepageURL string
	// WebhookURL receives events. WebhooksActive false creates the app with
	// its webhook switched off.
	WebhookURL     string
	WebhooksActive bool
	// RedirectURL is where GitHub sends the user after creating the app.
	RedirectURL string
	// CallbackURLs are allowed OAuth redirect targets. The first is where
	// GitHub sends the user after installing the app.
	CallbackURLs []string
	Public       bool
}

// Permissions and events the app asks for. Installation events are always
// delivered to an app and are not listed.
var (
	defaultPermissions = map[string]string{
		"metadata":      "read",
		"contents":      "write",
		"actions":       "read",
		"statuses":      "read",
		"pull_requests": "write",
		"checks":        "write",
		"issues":        "write",
	}
	defaultEvents = []string{"pull_request", "issue_comment", "pull_request_review_comment"}
)

// JSON renders the manifest in the form GitHub expects.
func (m Manifest) JSON() (string, error) {
	doc := map[string]any{
		"name":          m.Name,
		"url":           m.HomepageURL,
		"redirect_url":  m.RedirectURL,
		"callback_urls": m.CallbackURLs,
		"public":        m.Public,
		// Installing also authorizes the installing user, which is how the
		// server later proves the installation is theirs.
		"request_oauth_on_install": true,
		"default_permissions":      defaultPermissions,
	}
	// GitHub validates the webhook URL even for an inactive webhook and
	// rejects one it cannot reach, such as localhost. Without a reachable
	// URL the manifest therefore carries no webhook at all.
	if m.WebhooksActive {
		doc["hook_attributes"] = map[string]any{"url": m.WebhookURL, "active": true}
		doc["default_events"] = defaultEvents
	}
	data, err := json.Marshal(doc)
	return string(data), err
}

// ManifestActionURL is where the browser posts the manifest. An empty owner
// creates the app under the user's personal account.
func ManifestActionURL(baseURL, owner, state string) string {
	path := "/settings/apps/new"
	if owner != "" {
		path = "/organizations/" + url.PathEscape(owner) + "/settings/apps/new"
	}
	return baseURL + path + "?state=" + url.QueryEscape(state)
}

// CreatedApp is what GitHub returns for a new app, including its secrets.
type CreatedApp struct {
	ID            int64  `json:"id"`
	Slug          string `json:"slug"`
	Name          string `json:"name"`
	HTMLURL       string `json:"html_url"`
	ClientID      string `json:"client_id"`
	ClientSecret  string `json:"client_secret"`
	WebhookSecret string `json:"webhook_secret"`
	PEM           string `json:"pem"`
	Owner         struct {
		Login string `json:"login"`
	} `json:"owner"`
}

// ConvertManifest exchanges the temporary code from the manifest flow for the
// created app's credentials.
func ConvertManifest(ctx context.Context, apiURL, code string) (*CreatedApp, error) {
	var app CreatedApp
	if err := do(ctx, http.MethodPost, apiURL+"/app-manifests/"+url.PathEscape(code)+"/conversions", "", nil, &app); err != nil {
		return nil, err
	}
	if app.ID == 0 || app.PEM == "" {
		return nil, errors.New("GitHub returned an incomplete app")
	}
	return &app, nil
}

// ---- acting as the app ----

// App holds what is needed to act as one GitHub App.
type App struct {
	BaseURL      string
	APIURL       string
	AppID        string
	ClientID     string
	ClientSecret string
	PrivateKey   []byte // PEM
}

func b64(data []byte) string { return base64.RawURLEncoding.EncodeToString(data) }

// jwt signs a short-lived token that authenticates as the app itself.
func (a *App) jwt() (string, error) {
	block, _ := pem.Decode(a.PrivateKey)
	if block == nil {
		return "", errors.New("app private key is not PEM")
	}
	var key *rsa.PrivateKey
	if k, err := x509.ParsePKCS1PrivateKey(block.Bytes); err == nil {
		key = k
	} else if k, err := x509.ParsePKCS8PrivateKey(block.Bytes); err == nil {
		rsaKey, ok := k.(*rsa.PrivateKey)
		if !ok {
			return "", errors.New("app private key is not RSA")
		}
		key = rsaKey
	} else {
		return "", errors.New("app private key could not be parsed")
	}
	now := time.Now()
	header := b64([]byte(`{"alg":"RS256","typ":"JWT"}`))
	claims, err := json.Marshal(map[string]any{
		// Backdated to tolerate clock drift between this server and GitHub.
		"iat": now.Add(-60 * time.Second).Unix(),
		"exp": now.Add(9 * time.Minute).Unix(),
		"iss": a.AppID,
	})
	if err != nil {
		return "", err
	}
	signing := header + "." + b64(claims)
	digest := sha256.Sum256([]byte(signing))
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, digest[:])
	if err != nil {
		return "", err
	}
	return signing + "." + b64(sig), nil
}

func (a *App) asApp(ctx context.Context, method, path string, body, out any) error {
	token, err := a.jwt()
	if err != nil {
		return err
	}
	return do(ctx, method, a.APIURL+path, "Bearer "+token, body, out)
}

// Installation is the app installed on one account.
type Installation struct {
	ID      int64 `json:"id"`
	Account struct {
		Login     string `json:"login"`
		Type      string `json:"type"`
		AvatarURL string `json:"avatar_url"`
	} `json:"account"`
	HTMLURL             string  `json:"html_url"`
	RepositorySelection string  `json:"repository_selection"` // "all" or "selected"
	SuspendedAt         *string `json:"suspended_at"`
	// What the account has accepted. It lags behind the app's own permissions
	// until the account's owner approves a change.
	Permissions map[string]string `json:"permissions"`
	Events      []string          `json:"events"`
}

// GetInstallation reads one installation of the app.
func (a *App) GetInstallation(ctx context.Context, installationID string) (*Installation, error) {
	var inst Installation
	if err := a.asApp(ctx, http.MethodGet, "/app/installations/"+url.PathEscape(installationID), nil, &inst); err != nil {
		return nil, err
	}
	return &inst, nil
}

// InstallationToken mints a token that can act on the installation's
// repositories. Passing permissions narrows it; nil keeps the app's own.
func (a *App) InstallationToken(ctx context.Context, installationID string, permissions map[string]string) (string, time.Time, error) {
	var body any
	if permissions != nil {
		body = map[string]any{"permissions": permissions}
	}
	var out struct {
		Token     string    `json:"token"`
		ExpiresAt time.Time `json:"expires_at"`
	}
	if err := a.asApp(ctx, http.MethodPost, "/app/installations/"+url.PathEscape(installationID)+"/access_tokens", body, &out); err != nil {
		return "", time.Time{}, err
	}
	return out.Token, out.ExpiresAt, nil
}

// Repository is a repository an installation can access.
type Repository struct {
	ID            int64  `json:"id"`
	FullName      string `json:"full_name"`
	DefaultBranch string `json:"default_branch"`
	Private       bool   `json:"private"`
	HTMLURL       string `json:"html_url"`
	// Permissions is what the token's account may do in the repository. It
	// is nil when GitHub does not say, as for an app's token.
	Permissions *struct {
		Push bool `json:"push"`
	} `json:"permissions"`
}

// maxPages bounds every paginated read, at 100 items per page.
const maxPages = 50

// ListRepositories lists every repository the installation covers.
func (a *App) ListRepositories(ctx context.Context, installationID string) ([]Repository, error) {
	token, _, err := a.InstallationToken(ctx, installationID, map[string]string{"metadata": "read"})
	if err != nil {
		return nil, err
	}
	var all []Repository
	for page := 1; page <= maxPages; page++ {
		var out struct {
			TotalCount   int          `json:"total_count"`
			Repositories []Repository `json:"repositories"`
		}
		target := fmt.Sprintf("%s/installation/repositories?per_page=100&page=%d", a.APIURL, page)
		if err := do(ctx, http.MethodGet, target, "Bearer "+token, nil, &out); err != nil {
			return nil, err
		}
		all = append(all, out.Repositories...)
		if len(out.Repositories) < 100 || len(all) >= out.TotalCount {
			return all, nil
		}
	}
	return nil, fmt.Errorf("installation covers more than %d repositories", maxPages*100)
}

// ExchangeUserCode turns the OAuth code GitHub sends after an installation
// into a token that acts as the installing user.
func (a *App) ExchangeUserCode(ctx context.Context, code string) (string, error) {
	form := url.Values{"client_id": {a.ClientID}, "client_secret": {a.ClientSecret}, "code": {code}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.BaseURL+"/login/oauth/access_token", strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	resp, err := httpClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	var out struct {
		AccessToken string `json:"access_token"`
		Error       string `json:"error_description"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&out); err != nil {
		return "", err
	}
	if out.AccessToken == "" {
		return "", fmt.Errorf("GitHub did not issue a user token: %s", out.Error)
	}
	return out.AccessToken, nil
}

// UserCanAccessInstallation reports whether the user behind userToken can see
// the installation. GitHub only lists installations on accounts the user
// belongs to, which is what makes this a proof of ownership.
func (a *App) UserCanAccessInstallation(ctx context.Context, userToken, installationID string) (bool, error) {
	for page := 1; page <= maxPages; page++ {
		var out struct {
			Installations []struct {
				ID int64 `json:"id"`
			} `json:"installations"`
		}
		target := fmt.Sprintf("%s/user/installations?per_page=100&page=%d", a.APIURL, page)
		if err := do(ctx, http.MethodGet, target, "Bearer "+userToken, nil, &out); err != nil {
			return false, err
		}
		for _, inst := range out.Installations {
			if strconv.FormatInt(inst.ID, 10) == installationID {
				return true, nil
			}
		}
		if len(out.Installations) < 100 {
			return false, nil
		}
	}
	return false, nil
}

// ---- webhooks ----

// Webhook headers.
const (
	HeaderEvent     = "X-GitHub-Event"
	HeaderDelivery  = "X-GitHub-Delivery"
	HeaderSignature = "X-Hub-Signature-256"
	// HeaderTargetID carries the app ID for deliveries sent to a GitHub App.
	HeaderTargetID = "X-GitHub-Hook-Installation-Target-ID"
)

// VerifySignature checks the HMAC GitHub computed over the raw body.
func VerifySignature(secret, body []byte, header string) bool {
	hexSig, ok := strings.CutPrefix(header, "sha256=")
	if !ok || len(secret) == 0 {
		return false
	}
	got, err := hex.DecodeString(hexSig)
	if err != nil {
		return false
	}
	mac := hmac.New(sha256.New, secret)
	mac.Write(body)
	return hmac.Equal(got, mac.Sum(nil))
}

// Event is the part of a webhook payload this server reads.
type Event struct {
	Action       string `json:"action"`
	Installation *struct {
		ID int64 `json:"id"`
	} `json:"installation"`
	Repository *struct {
		ID       int64  `json:"id"`
		FullName string `json:"full_name"`
	} `json:"repository"`
	PullRequest *PullRequest `json:"pull_request"`
	// Sender is who caused the event: who opened the pull request, pushed to
	// it, wrote the comment.
	Sender Actor `json:"sender"`
	// Issue is set on issue_comment events. Its PullRequest is non-nil when
	// the issue is a pull request.
	Issue *struct {
		Number      int       `json:"number"`
		PullRequest *struct{} `json:"pull_request"`
	} `json:"issue"`
	Comment *Comment `json:"comment"`
}

// Comment is a comment on a pull request: on the conversation (issue_comment)
// or on a line of the diff (pull_request_review_comment).
type Comment struct {
	ID   int64  `json:"id"`
	Body string `json:"body"`
	User struct {
		Login string `json:"login"`
		// Type is "User", "Bot" or "Organization".
		Type string `json:"type"`
	} `json:"user"`
	// HTMLURL says what the comment is on: ".../pull/12#issuecomment-34" for
	// a pull request, ".../issues/12#..." for an issue.
	HTMLURL   string    `json:"html_url"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`

	// The rest is set only for a comment on a line of the diff.

	// InReplyToID is the comment that started the thread, when this one is a
	// reply. GitHub keeps threads flat: a reply to a reply names the first
	// comment too.
	InReplyToID int64 `json:"in_reply_to_id"`
	// ReviewID is the review the comment was posted with. Every reply makes
	// a review of its own.
	ReviewID int64  `json:"pull_request_review_id"`
	Path     string `json:"path"`
	// Line and StartLine are the lines commented on, in the file as it is at
	// the pull request's head. They are 0 once the pull request no longer
	// has those lines; OriginalLine and OriginalStartLine are the same in
	// the commit the comment was made on.
	Line              int `json:"line"`
	StartLine         int `json:"start_line"`
	OriginalLine      int `json:"original_line"`
	OriginalStartLine int `json:"original_start_line"`
	// DiffHunk is the part of the diff the comment is attached to, ending at
	// the commented line.
	DiffHunk string `json:"diff_hunk"`
}

// ParseEvent decodes a webhook body.
func ParseEvent(body []byte) (*Event, error) {
	var e Event
	if err := json.Unmarshal(body, &e); err != nil {
		return nil, fmt.Errorf("webhook body is not JSON: %w", err)
	}
	return &e, nil
}
