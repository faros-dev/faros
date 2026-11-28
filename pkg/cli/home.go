package cli

import (
	"os"
	"os/user"
)

// ensureHome sets HOME when the session has none, from the account's entry in
// the system's user database. Some sessions come without it: a login over ssh
// as root on a minimal system, a container, a job started by an init system.
// Everything that keeps state per user reads HOME, in this process (the CLI's
// configuration, the runner's registration) and in the ones it starts (git,
// the coding harness), so it is settled once, here.
func ensureHome() {
	if os.Getenv("HOME") != "" {
		return
	}
	if u, err := user.Current(); err == nil && u.HomeDir != "" {
		_ = os.Setenv("HOME", u.HomeDir)
	}
}
