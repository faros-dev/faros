package server

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	farosv1 "github.com/faros-dev/faros/api/gen/faros/v1"
	gh "github.com/faros-dev/faros/pkg/codeprovider/github"
	"github.com/faros-dev/faros/pkg/store"
)

// This file covers a connection that is a GitHub user rather than a GitHub
// App: the personal access token of an ordinary account, often a machine
// user. It exists for repositories where nobody can or will install an app.
//
// Three things differ from an app, and each has its counterpart here or in
// poller.go:
//
//   - GitHub does not list what the account may review, so repositories are
//     added by hand (ImportRepository).
//   - GitHub sends no webhooks, so the comments of those repositories are
//     polled for review commands, and their events for labels that ask for
//     a review.
//   - The repositories belong to someone else, so who may ask for a review
//     cannot rest on write access to them: the logins are named on the
//     connection.

// maxTriggerLogins bounds the list of people who may ask for reviews.
const maxTriggerLogins = 50

// maxTriggerLabels bounds the list of labels that ask for a review, and
// maxLabelLength is how long GitHub lets a label's name be.
const (
	maxTriggerLabels = 20
	maxLabelLength   = 50
)

// Bounds of a connection's polling interval. GitHub asks pollers not to come
// more often than once a minute; half that is allowed for someone with few
// repositories and patience for the consequences. Above a day, a review
// command would be answered too late to be one.
const (
	minPollIntervalSeconds = 30
	maxPollIntervalSeconds = 24 * 60 * 60
	// maxPollBackoffSeconds is as far as the server slows down by itself
	// when GitHub rate limits a token, unless the chosen interval is longer.
	maxPollBackoffSeconds = 60 * 60
)

// pollInterval validates a polling interval from a request. 0 means "not
// given" and is returned as it is.
func pollInterval(seconds int32) (int32, error) {
	if seconds != 0 && (seconds < minPollIntervalSeconds || seconds > maxPollIntervalSeconds) {
		return 0, status.Errorf(codes.InvalidArgument, "poll_interval_seconds must be between %d and %d", minPollIntervalSeconds, maxPollIntervalSeconds)
	}
	return seconds, nil
}

// userToken opens the stored token of a GitHub user connection.
func (s *Server) userToken(conn *store.Connection) (string, error) {
	if s.box == nil {
		return "", status.Error(codes.FailedPrecondition, "the server has no encryption key, so stored credentials cannot be read")
	}
	token, err := s.box.Open(conn.EncToken, secretLabel(conn.ID, "token"))
	if err != nil {
		return "", errors.New("connection " + conn.ID + " token: " + err.Error())
	}
	return string(token), nil
}

// readUser asks GitHub whose token this is, turning failures into something
// the person pasting it can act on.
func readUser(ctx context.Context, apiURL, token string) (*gh.User, error) {
	user, err := gh.GetUser(ctx, apiURL, token)
	var apiErr *gh.APIError
	switch {
	case err == nil:
		return user, nil
	case errors.As(err, &apiErr) && apiErr.Status == http.StatusUnauthorized:
		return nil, status.Error(codes.FailedPrecondition, "GitHub did not accept this token. Check that it was copied whole and has not expired or been revoked")
	case errors.As(err, &apiErr):
		return nil, status.Errorf(codes.FailedPrecondition, "GitHub refused the request: %s", apiErr.Message)
	default:
		return nil, status.Errorf(codes.Unavailable, "could not reach GitHub at %s: %v", apiURL, err)
	}
}

// triggerLogins cleans up the list of people who may ask an account for
// reviews. The account itself is always on it, first.
func triggerLogins(account string, logins []string) ([]string, error) {
	out := []string{account}
	seen := map[string]bool{strings.ToLower(account): true}
	for _, l := range logins {
		l = strings.TrimPrefix(strings.TrimSpace(l), "@")
		if l == "" || seen[strings.ToLower(l)] {
			continue
		}
		if !githubOwnerRE.MatchString(l) {
			return nil, status.Errorf(codes.InvalidArgument, "trigger_logins: %q is not a GitHub login", l)
		}
		seen[strings.ToLower(l)] = true
		out = append(out, l)
	}
	if len(out) > maxTriggerLogins {
		return nil, status.Errorf(codes.InvalidArgument, "trigger_logins: at most %d logins", maxTriggerLogins)
	}
	return out, nil
}

// mayTrigger reports whether a login is among those a connection acts for.
func mayTrigger(conn *store.Connection, login string) bool {
	for _, l := range conn.TriggerLogins {
		if strings.EqualFold(l, login) {
			return true
		}
	}
	return false
}

// triggerLabels cleans up the list of labels that ask for a review.
func triggerLabels(labels []string) ([]string, error) {
	out := []string{}
	for _, l := range labels {
		l = strings.TrimSpace(l)
		if l == "" || hasLabel(out, l) {
			continue
		}
		if utf8.RuneCountInString(l) > maxLabelLength || strings.ContainsFunc(l, unicode.IsControl) {
			return nil, status.Errorf(codes.InvalidArgument, "trigger_labels: %q is not a GitHub label", l)
		}
		out = append(out, l)
	}
	if len(out) > maxTriggerLabels {
		return nil, status.Errorf(codes.InvalidArgument, "trigger_labels: at most %d labels", maxTriggerLabels)
	}
	return out, nil
}

// hasLabel reports whether a label is on a list. GitHub does not tell labels
// apart by case.
func hasLabel(labels []string, name string) bool {
	return slices.ContainsFunc(labels, func(l string) bool { return strings.EqualFold(l, name) })
}

var githubRepoNameRE = regexp.MustCompile(`^[A-Za-z0-9._-]{1,100}$`)

// parseRepositoryRef reads what a person types to name a repository:
// "owner/name", or any URL below it on the connection's GitHub, such as that
// of a pull request.
func parseRepositoryRef(input, baseURL string) (string, error) {
	bad := status.Error(codes.InvalidArgument, "repository must be owner/name or a GitHub URL of the repository")
	ref := strings.TrimSpace(input)
	host := ""
	if b, err := url.Parse(baseURL); err == nil {
		host = strings.ToLower(b.Host)
	}
	if strings.Contains(ref, "://") {
		u, err := url.Parse(ref)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") {
			return "", bad
		}
		if got := strings.TrimPrefix(strings.ToLower(u.Host), "www."); got != host {
			return "", status.Errorf(codes.InvalidArgument, "that URL is on %s, but this connection is for %s", u.Host, host)
		}
		ref = u.Path
	} else if rest, ok := strings.CutPrefix(strings.ToLower(ref), host+"/"); ok && host != "" {
		// "github.com/owner/name", pasted without the scheme.
		ref = ref[len(ref)-len(rest):]
	}
	parts := strings.Split(strings.Trim(ref, "/"), "/")
	if len(parts) < 2 {
		return "", bad
	}
	owner, name := parts[0], strings.TrimSuffix(parts[1], ".git")
	if !githubOwnerRE.MatchString(owner) || !githubRepoNameRE.MatchString(name) || name == "." || name == ".." {
		return "", bad
	}
	return owner + "/" + name, nil
}

// userInstallation returns the stand-in installation of a GitHub user
// connection, creating it if it is missing. Repositories hang off an
// installation everywhere else, so a user connection has exactly one, for the
// account itself.
func (s *Server) userInstallation(ctx context.Context, conn *store.Connection, orgID, avatarURL string) (*store.Installation, error) {
	inst, err := s.store.InstallationByExternalID(ctx, conn.ID, conn.ExternalID)
	if err == nil || !errors.Is(err, store.ErrNotFound) {
		return inst, err
	}
	return s.store.BindInstallation(ctx, conn.ID, orgID, store.InstallationDetails{
		ExternalID:       conn.ExternalID,
		AccountName:      conn.Slug,
		AccountType:      "User",
		AccountAvatarURL: avatarURL,
		HTMLURL:          conn.HTMLURL,
	})
}

func (c *codeProviderService) ConnectGitHubUser(ctx context.Context, req *farosv1.ConnectGitHubUserRequest) (*farosv1.Connection, error) {
	s := c.s
	if s.box == nil {
		return nil, status.Error(codes.FailedPrecondition, "set an encryption key on the server before connecting a code provider (--encryption-key)")
	}
	org, err := s.orgAccess(ctx, req.GetOrg(), store.RoleOwner)
	if err != nil {
		return nil, err
	}
	baseURL, err := s.githubBaseURL(req.GetBaseUrl())
	if err != nil {
		return nil, err
	}
	token := strings.TrimSpace(req.GetToken())
	if token == "" {
		return nil, status.Error(codes.InvalidArgument, "token is required")
	}
	apiURL := gh.APIURLFor(baseURL)
	account, err := readUser(ctx, apiURL, token)
	if err != nil {
		return nil, err
	}
	logins, err := triggerLogins(account.Login, req.GetTriggerLogins())
	if err != nil {
		return nil, err
	}
	labels, err := triggerLabels(req.GetTriggerLabels())
	if err != nil {
		return nil, err
	}
	interval, err := pollInterval(req.GetPollIntervalSeconds())
	if err != nil {
		return nil, err
	}

	user := currentUser(ctx)
	id, err := s.store.NewID(ctx)
	if err != nil {
		return nil, err
	}
	stored, err := s.store.InsertConnection(ctx, &store.Connection{
		ID:            id,
		OrgID:         &org.ID,
		Kind:          store.KindGitHubUser,
		Name:          account.Login,
		BaseURL:       baseURL,
		APIURL:        apiURL,
		ExternalID:    strconv.FormatInt(account.ID, 10),
		Slug:          account.Login,
		OwnerLogin:    account.Login,
		HTMLURL:       account.HTMLURL,
		EncToken:      s.box.Seal([]byte(token), secretLabel(id, "token")),
		TriggerLogins: logins,
		TriggerLabels: labels,
		// 0 becomes the default in the store.
		PollIntervalSeconds: interval,
		CreatedBy:           &user.ID,
	})
	if errors.Is(err, store.ErrConflict) {
		// One account, one connection: two organizations polling as the same
		// account would both answer the same comment.
		return nil, status.Errorf(codes.AlreadyExists, "the GitHub account %s is already connected to this server", account.Login)
	}
	if err != nil {
		return nil, err
	}
	if _, err := s.userInstallation(ctx, stored, org.ID, account.AvatarURL); err != nil {
		return nil, err
	}
	s.log.Info("GitHub user connected", "login", account.Login, "org", org.Slug)
	return c.connectionPB(stored, org, user), nil
}

func (c *codeProviderService) UpdateGitHubUser(ctx context.Context, req *farosv1.UpdateGitHubUserRequest) (*farosv1.Connection, error) {
	s := c.s
	org, err := s.orgAccess(ctx, req.GetOrg(), store.RoleOwner)
	if err != nil {
		return nil, err
	}
	conn, err := s.store.ConnectionForOrg(ctx, org.ID, req.GetId())
	if err != nil {
		return nil, err
	}
	if conn.Kind != store.KindGitHubUser {
		return nil, status.Error(codes.FailedPrecondition, "this connection is not a GitHub user")
	}
	if token := strings.TrimSpace(req.GetToken()); token != "" {
		if s.box == nil {
			return nil, status.Error(codes.FailedPrecondition, "the server has no encryption key, so credentials cannot be stored")
		}
		account, err := readUser(ctx, conn.APIURL, token)
		if err != nil {
			return nil, err
		}
		if strconv.FormatInt(account.ID, 10) != conn.ExternalID {
			return nil, status.Errorf(codes.InvalidArgument, "this token belongs to a different account (%s). To switch accounts, remove this one and connect the other", account.Login)
		}
		conn.EncToken = s.box.Seal([]byte(token), secretLabel(conn.ID, "token"))
		// The account may have been renamed on GitHub.
		conn.Name, conn.Slug, conn.OwnerLogin, conn.HTMLURL = account.Login, account.Login, account.Login, account.HTMLURL
	}
	if conn.TriggerLogins, err = triggerLogins(conn.Slug, req.GetTriggerLogins()); err != nil {
		return nil, err
	}
	if conn.TriggerLabels, err = triggerLabels(req.GetTriggerLabels()); err != nil {
		return nil, err
	}
	interval, err := pollInterval(req.GetPollIntervalSeconds())
	if err != nil {
		return nil, err
	}
	if interval != 0 {
		// A person chose: what the server slowed down to by itself no longer
		// applies. If the choice is too fast, GitHub will say so again.
		conn.PollIntervalSeconds = interval
		conn.PollBackoffSeconds, conn.PollLimitedAt, conn.PollPausedUntil = 0, nil, nil
	}
	stored, err := s.store.UpdateConnection(ctx, conn)
	if err != nil {
		return nil, err
	}
	return c.connectionPB(stored, org, currentUser(ctx)), nil
}

func (c *codeProviderService) ImportRepository(ctx context.Context, req *farosv1.ImportRepositoryRequest) (*farosv1.Repository, error) {
	s := c.s
	org, err := s.orgAccess(ctx, req.GetOrg(), store.RoleAdmin)
	if err != nil {
		return nil, err
	}
	conn, err := s.store.ConnectionForOrg(ctx, org.ID, req.GetConnectionId())
	if err != nil {
		return nil, err
	}
	if conn.Kind != store.KindGitHubUser {
		return nil, status.Error(codes.FailedPrecondition, "a GitHub App's repositories are chosen where it is installed on GitHub; only a GitHub user connection takes repositories added by hand")
	}
	fullName, err := parseRepositoryRef(req.GetRepository(), conn.BaseURL)
	if err != nil {
		return nil, err
	}
	token, err := s.userToken(conn)
	if err != nil {
		return nil, err
	}
	api := &gh.API{APIURL: conn.APIURL, Token: token}
	remote, err := api.GetRepository(ctx, fullName)
	var apiErr *gh.APIError
	if errors.As(err, &apiErr) && apiErr.Status == http.StatusNotFound {
		return nil, status.Errorf(codes.NotFound, "%s cannot see %s: it does not exist, or it is private and the account has no access to it", conn.Slug, fullName)
	}
	if err != nil {
		return nil, githubError(err)
	}

	// One repository reviewed through two connections would get every review twice.
	known, err := s.store.ListRepositories(ctx, org.ID)
	if err != nil {
		return nil, err
	}
	externalID := strconv.FormatInt(remote.ID, 10)
	for _, r := range known {
		if r.ExternalID == externalID && !r.Manual() {
			return nil, status.Errorf(codes.AlreadyExists, "%s is already connected through a GitHub App", r.FullName)
		}
	}

	inst, err := s.userInstallation(ctx, conn, org.ID, "")
	if errors.Is(err, store.ErrConflict) {
		return nil, status.Error(codes.FailedPrecondition, "this account is connected to another organization")
	}
	if err != nil {
		return nil, err
	}
	repo, err := s.store.ImportRepository(ctx, inst, store.RepositoryDetails{
		ExternalID:    externalID,
		FullName:      remote.FullName,
		DefaultBranch: remote.DefaultBranch,
		Private:       remote.Private,
		HTMLURL:       remote.HTMLURL,
	})
	if err != nil {
		return nil, err
	}
	s.log.Info("repository added by hand", "repository", repo.FullName, "account", conn.Slug, "org", org.Slug)
	return repositoryPB(repo), nil
}

func (c *codeProviderService) DeleteRepository(ctx context.Context, req *farosv1.DeleteRepositoryRequest) (*farosv1.DeleteRepositoryResponse, error) {
	org, err := c.s.orgAccess(ctx, req.GetOrg(), store.RoleAdmin)
	if err != nil {
		return nil, err
	}
	t, err := c.s.store.RepositoryTarget(ctx, org.ID, req.GetId())
	if err != nil {
		return nil, err
	}
	if !t.Repository.Manual() {
		return nil, status.Error(codes.FailedPrecondition, "this repository comes from a GitHub App; change which repositories the app can read on GitHub, or turn its reviews off here")
	}
	if err := c.s.store.DeleteRepository(ctx, org.ID, t.Repository.ID); err != nil {
		return nil, err
	}
	return &farosv1.DeleteRepositoryResponse{}, nil
}
