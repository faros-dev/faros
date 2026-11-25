package runner

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Paths a person can really have: spaces, and characters XML and systemd
// treat specially.
var awkwardSpec = ServiceSpec{
	Executable: `/Users/a b/bin & co/reagent`,
	StateDir:   `/Users/a b/.local/state/100%/"reagent"/$runner`,
	Path:       `/opt/homebrew/bin:/usr/bin:/Users/a b/<tools>`,
	Home:       `/Users/a b`,
}

func TestLaunchdPlist(t *testing.T) {
	plist := launchdPlist(awkwardSpec)
	for _, want := range []string{
		"<string>/Users/a b/bin &amp; co/reagent</string>",
		"<string>runner</string>\n\t\t<string>start</string>\n\t\t<string>--state-dir</string>",
		"/Users/a b/&lt;tools&gt;</string>",
		"<key>KeepAlive</key>\n\t<true/>",
	} {
		if !strings.Contains(plist, want) {
			t.Errorf("plist lacks %q:\n%s", want, plist)
		}
	}
	plutil, err := exec.LookPath("plutil")
	if err != nil {
		t.Skip("plutil not available; skipping the syntax check")
	}
	file := filepath.Join(t.TempDir(), "runner.plist")
	if err := os.WriteFile(file, []byte(plist), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(plutil, "-lint", file).CombinedOutput(); err != nil {
		t.Fatalf("plutil rejects the plist: %v: %s", err, out)
	}
}

func TestSystemdUnitFile(t *testing.T) {
	unit := systemdUnitFile(awkwardSpec)
	for _, want := range []string{
		`ExecStart="/Users/a b/bin & co/reagent" runner start --state-dir "/Users/a b/.local/state/100%%/\"reagent\"/$$runner"`,
		`Environment="PATH=/opt/homebrew/bin:/usr/bin:/Users/a b/<tools>"`,
		"Restart=always",
		"WantedBy=default.target",
	} {
		if !strings.Contains(unit, want) {
			t.Errorf("unit lacks %q:\n%s", want, unit)
		}
	}
}

func TestShellQuote(t *testing.T) {
	for in, want := range map[string]string{
		"/home/a/Library/Logs/reagent-runner.log": "/home/a/Library/Logs/reagent-runner.log",
		"/Users/a b/x.log":                        "'/Users/a b/x.log'",
		"it's":                                    `'it'\''s'`,
	} {
		if got := shellQuote(in); got != want {
			t.Errorf("shellQuote(%q) = %s, want %s", in, got, want)
		}
	}
}
