package server

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	gh "github.com/faros-dev/faros/pkg/codeprovider/github"
	"github.com/faros-dev/faros/pkg/store"
)

// A pull request from a fork carries code from outside the repository, and a
// review runs it on the organization's runners. So it is reviewed on its own
// only when the organization trusts everyone behind it; otherwise a member's
// /review comment, or a review started by hand, is the approval.
//
// Trust is by account number, not login: GitHub logins can be renamed and the
// old name registered by someone else. The logins typed into the settings are
// looked up when they are saved.

// forkSkip is why a pull request from a fork was not reviewed on its own.
const forkSkip = "pull requests from forks are reviewed only when started by hand, unless everyone behind it is a trusted fork author in the organization's settings"

// maxTrustedForkLogins bounds the list of trusted fork authors.
const maxTrustedForkLogins = 100

// trustedForkLogins cleans up the list of people whose forks are reviewed
// automatically: trimmed, without a leading @, each once.
func trustedForkLogins(logins []string) ([]string, error) {
	out := []string{}
	seen := map[string]bool{}
	for _, l := range logins {
		l = strings.TrimPrefix(strings.TrimSpace(l), "@")
		if l == "" || seen[strings.ToLower(l)] {
			continue
		}
		if !githubOwnerRE.MatchString(l) {
			return nil, status.Errorf(codes.InvalidArgument, "trusted_fork_logins: %q is not a GitHub login", l)
		}
		seen[strings.ToLower(l)] = true
		out = append(out, l)
	}
	if len(out) > maxTrustedForkLogins {
		return nil, status.Errorf(codes.InvalidArgument, "trusted_fork_logins: at most %d logins", maxTrustedForkLogins)
	}
	return out, nil
}

// trustedForkAuthors turns the logins typed into an org's settings into
// accounts. A login the org already trusts keeps the number it was saved
// with; a new one is looked up on GitHub, so a typo or a login nobody has is
// refused rather than stored.
func (s *Server) trustedForkAuthors(ctx context.Context, org *store.Org, logins []string) ([]store.TrustedForkAuthor, error) {
	logins, err := trustedForkLogins(logins)
	if err != nil {
		return nil, err
	}
	known := map[string]store.TrustedForkAuthor{}
	for _, a := range org.TrustedForkAuthors {
		known[strings.ToLower(a.Login)] = a
	}
	out := []store.TrustedForkAuthor{}
	var api *gh.API
	for _, l := range logins {
		if a, ok := known[strings.ToLower(l)]; ok {
			out = append(out, a)
			continue
		}
		if api == nil {
			if api, err = s.lookupAPI(ctx, org.ID); err != nil {
				return nil, err
			}
		}
		u, err := api.GetUserByLogin(ctx, l)
		var apiErr *gh.APIError
		if errors.As(err, &apiErr) && apiErr.Status == http.StatusNotFound {
			return nil, status.Errorf(codes.InvalidArgument, "trusted_fork_logins: there is no GitHub account %q", l)
		}
		if err != nil {
			return nil, githubError(err)
		}
		out = append(out, store.TrustedForkAuthor{Login: u.Login, ID: u.ID})
	}
	return out, nil
}

// lookupAPI returns a client that can read public accounts on the GitHub the
// org's connections reach: a GitHub account's own token, else an installation
// token of one of its apps. An org without a connection cannot look anyone up.
func (s *Server) lookupAPI(ctx context.Context, orgID string) (*gh.API, error) {
	conns, err := s.store.ListConnections(ctx, orgID)
	if err != nil {
		return nil, err
	}
	for _, conn := range conns {
		if conn.Kind != store.KindGitHubUser || conn.OrgID == nil {
			continue
		}
		token, err := s.userToken(conn)
		if err != nil {
			continue
		}
		return &gh.API{APIURL: conn.APIURL, Token: token}, nil
	}
	insts, err := s.store.ListInstallations(ctx, orgID)
	if err != nil {
		return nil, err
	}
	for _, inst := range insts {
		var conn *store.Connection
		for _, c := range conns {
			if c.ID == inst.ConnectionID {
				conn = c
			}
		}
		if conn == nil || conn.Kind == store.KindGitHubUser || inst.Suspended {
			continue
		}
		app, err := s.githubApp(conn)
		if err != nil {
			continue
		}
		token, _, err := app.InstallationToken(ctx, inst.ExternalID, map[string]string{"metadata": "read"})
		if err != nil {
			return nil, githubError(err)
		}
		return &gh.API{APIURL: conn.APIURL, Token: token}, nil
	}
	return nil, status.Error(codes.FailedPrecondition, "connect a GitHub account or install a GitHub App before trusting fork authors: that is how their accounts are looked up")
}

// trustedFork reports whether a pull request from a fork may be reviewed
// without being asked. Everyone behind the code has to be trusted: the
// author, the owner of the fork the branch lives in (its collaborators can
// push to the branch too), and whoever caused the event, since on a push it
// is the pusher's code that would run. Accounts are matched by number, and
// an account without one is not trusted.
func trustedFork(trusted []store.TrustedForkAuthor, pr *gh.PullRequest, actors ...gh.Actor) bool {
	actors = append(actors, pr.User)
	if pr.Head.Repo != nil {
		actors = append(actors, pr.Head.Repo.Owner)
	}
	for _, a := range actors {
		if !trustedActor(trusted, a) {
			return false
		}
	}
	return true
}

func trustedActor(trusted []store.TrustedForkAuthor, a gh.Actor) bool {
	if a.ID == 0 {
		return false
	}
	for _, t := range trusted {
		if t.ID == a.ID {
			return true
		}
	}
	return false
}

func trustedForkLoginsPB(authors []store.TrustedForkAuthor) []string {
	out := make([]string, 0, len(authors))
	for _, a := range authors {
		out = append(out, a.Login)
	}
	return out
}
