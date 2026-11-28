package cli

import (
	"os"
	"os/user"
	"testing"
)

func TestEnsureHome(t *testing.T) {
	u, err := user.Current()
	if err != nil || u.HomeDir == "" {
		t.Skip("this account has no home directory to fall back to")
	}
	// A HOME that is set is left alone, whatever it is.
	t.Setenv("HOME", "/somewhere/else")
	ensureHome()
	if got := os.Getenv("HOME"); got != "/somewhere/else" {
		t.Errorf("HOME was changed to %q", got)
	}
	// One that is missing is taken from the account, so that
	// os.UserHomeDir works for everything after it.
	os.Unsetenv("HOME")
	ensureHome()
	if got, err := os.UserHomeDir(); err != nil || got != u.HomeDir {
		t.Errorf("home directory = %q, %v; want %q", got, err, u.HomeDir)
	}
}
