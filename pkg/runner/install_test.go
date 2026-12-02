package runner

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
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
		`ExecStart="/Users/a b/bin & co/reagent" "runner" "start" "--state-dir" "/Users/a b/.local/state/100%%/\"reagent\"/$$runner"`,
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

func TestParseLaunchdPrint(t *testing.T) {
	out := "gui/501/ai.railgrid.reagent.runner = {\n" +
		"\tactive count = 1\n" +
		"\tpath = /Users/a/Library/LaunchAgents/ai.railgrid.reagent.runner.plist\n" +
		"\tstate = running\n" +
		"\tprogram = /usr/local/bin/reagent\n" +
		"\tpid = 69053\n" +
		"\tlast exit code = (never exited)\n" +
		"\tendpoints = {\n\t\tstate = active\n\t\tpid = 1\n\t}\n" +
		"}\n"
	state, pid, lastExit := parseLaunchdPrint(out)
	if state != "running" || pid != 69053 || lastExit != "" {
		t.Errorf("got %q, %d, %q", state, pid, lastExit)
	}
	state, pid, lastExit = parseLaunchdPrint("x = {\n\tstate = spawn scheduled\n\tlast exit code = 1\n}\n")
	if state != "spawn scheduled" || pid != 0 || lastExit != "exit code 1" {
		t.Errorf("got %q, %d, %q", state, pid, lastExit)
	}
}

func TestParseSystemdShow(t *testing.T) {
	loaded, state, pid, lastExit := parseSystemdShow("LoadState=loaded\nActiveState=active\nSubState=running\nMainPID=4242\nResult=success\n")
	if !loaded || state != "active (running)" || pid != 4242 || lastExit != "" {
		t.Errorf("got %v, %q, %d, %q", loaded, state, pid, lastExit)
	}
	loaded, state, pid, lastExit = parseSystemdShow("LoadState=not-found\nActiveState=inactive\nSubState=dead\nMainPID=0\nResult=exit-code\n")
	if loaded || state != "inactive (dead)" || pid != 0 || lastExit != "exit-code" {
		t.Errorf("got %v, %q, %d, %q", loaded, state, pid, lastExit)
	}
}

func TestTailLines(t *testing.T) {
	if got := tailLines("a\n\nb\nc\n", 2); strings.Join(got, ",") != "b,c" {
		t.Errorf("got %v", got)
	}
	if got := tailLines("a\n", 5); strings.Join(got, ",") != "a" {
		t.Errorf("got %v", got)
	}
}

func TestStatusAdvice(t *testing.T) {
	running := func(log ...string) *Status {
		return &Status{Registered: true, Service: &ServiceStatus{
			Manager: "launchd", Installed: true, Loaded: true, Running: true, PID: 1,
			RestartCommand: "launchctl kickstart -k gui/501/x", Log: log,
		}}
	}
	connected := `level=INFO msg=connected runner=a`
	closed := `level=WARN msg="disconnected, retrying" error="tunnel closed"`
	old := "time=" + time.Now().Add(-3*time.Hour).Format(time.RFC3339Nano) + " "
	for name, tc := range map[string]struct {
		status *Status
		want   string // part of the only advice; empty for none
	}{
		"not registered": {&Status{StateDir: "/s"}, "No runner is registered in /s"},
		"healthy":        {running(), ""},
		"connected":      {running(connected), "launchctl kickstart -k gui/501/x"},
		"settled": {running(closed, closed, closed, "time="+time.Now().Add(-time.Hour).Format(time.RFC3339Nano)+" "+connected),
			"has held its connection since"},
		// Drops spread over a day are a runner's normal life, not a fight.
		"dropped long ago": {running(old+closed, old+closed, old+closed, "time="+time.Now().Format(time.RFC3339Nano)+" "+connected),
			"last word is that it connected"},
		"fought over":     {running(connected, closed, connected, closed, connected, closed, connected), "two processes"},
		"lost connection": {running(connected, `level=WARN msg="disconnected, retrying" error="dial wss://x: no such host"`), "lost its connection"},
		"deleted":         {running(`error: the server no longer accepts this runner's credential (was it deleted?)`), "it was deleted"},
		"no service":      {&Status{Registered: true, Service: &ServiceStatus{Manager: "launchd"}}, "No service is installed"},
		"not loaded":      {&Status{Registered: true, Service: &ServiceStatus{Manager: "launchd", Installed: true}}, "has not loaded it"},
		// A shell that cannot reach systemd must not be told to reinstall.
		"unreachable": {&Status{Registered: true, Service: &ServiceStatus{
			Manager: "systemd", Installed: true, ManagerProblem: "this shell cannot reach your user's systemd"}}, "could not be read: this shell cannot reach"},
		"crashing": {&Status{Registered: true, Service: &ServiceStatus{
			Manager: "systemd", Installed: true, Loaded: true, LastExit: "exit-code"}}, "is not running (exit-code)"},
	} {
		got := tc.status.Advice()
		if tc.want == "" {
			if len(got) != 0 {
				t.Errorf("%s: unexpected advice %q", name, got)
			}
			continue
		}
		if len(got) != 1 || !strings.Contains(got[0], tc.want) {
			t.Errorf("%s: advice %q lacks %q", name, got, tc.want)
		}
	}
}

func TestSystemdProblem(t *testing.T) {
	err := errors.New("exit status 1")
	// systemd's wording before and from v254.
	for _, out := range []string{
		"Failed to connect to bus: No medium found",
		"Failed to connect to user scope bus via local transport: No medium found",
		"Failed to connect to user scope bus via local transport: $DBUS_SESSION_BUS_ADDRESS and $XDG_RUNTIME_DIR not defined (consider using --machine=<user>@.host --user to connect to bus of other user)",
	} {
		if got := systemdProblem(out, err); !strings.Contains(got, "cannot reach your user's systemd ("+out+")") ||
			!strings.Contains(got, "loginctl enable-linger") {
			t.Errorf("bus failure %q explained as %q", out, got)
		}
	}
	if got := systemdProblem("Unit x.service not found.\nmore", err); got != "Unit x.service not found." {
		t.Errorf("other failure explained as %q", got)
	}
	if got := systemdProblem("", err); got != "exit status 1" {
		t.Errorf("silent failure explained as %q", got)
	}
}

// systemdEnv fills XDG_RUNTIME_DIR in only when it is unset and the runtime
// directory exists, and never overrides what the shell has.
func TestSystemdEnv(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", "/somewhere")
	if env := systemdEnv(); len(env) != 0 {
		t.Errorf("a set environment was changed: %q", env)
	}
	t.Setenv("XDG_RUNTIME_DIR", "")
	dir := "/run/user/" + strconv.Itoa(os.Getuid())
	env := systemdEnv()
	if st, err := os.Stat(dir); err != nil || !st.IsDir() {
		if len(env) != 0 {
			t.Errorf("%s does not exist, yet the environment got %q", dir, env)
		}
		return
	}
	if len(env) == 0 || env[0] != "XDG_RUNTIME_DIR="+dir {
		t.Errorf("XDG_RUNTIME_DIR was not filled in: %q", env)
	}
}
