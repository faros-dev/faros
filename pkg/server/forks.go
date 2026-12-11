package server

import (
	"strings"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	gh "github.com/faros-dev/faros/pkg/codeprovider/github"
)

// A pull request from a fork carries code from outside the repository, and a
// review runs it on the organization's runners. So it is reviewed on its own
// only when the organization trusts its author; otherwise a member's /review
// comment, or a review started by hand, is the approval.

// forkSkip is why a pull request from a fork was not reviewed on its own.
const forkSkip = "pull requests from forks are reviewed only when started by hand, unless the author is a trusted fork author in the organization's settings"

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

// trustedFork reports whether a pull request from a fork may be reviewed
// without being asked: its author is one of the trusted logins. The author
// is who pushes to the fork's branch; a fork owned by someone else does not
// matter, nor does who pushed the latest commit.
func trustedFork(trusted []string, pr *gh.PullRequest) bool {
	if pr.User.Login == "" {
		return false
	}
	for _, l := range trusted {
		if strings.EqualFold(l, pr.User.Login) {
			return true
		}
	}
	return false
}
