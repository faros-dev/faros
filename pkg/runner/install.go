package runner

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
)

// The runner is installed as a service of the current user, not of the
// system: reviews run the user's coding harness with the login kept in their
// home directory, and nothing here needs root.
const (
	launchdLabel = "ai.railgrid.reagent.runner"
	systemdUnit  = "reagent-runner.service"
)

// ServiceSpec is what the installed service runs.
type ServiceSpec struct {
	// Executable is the absolute path of the reagent binary.
	Executable string
	// StateDir is the absolute path of the registered runner's state.
	StateDir string
	// Path is the PATH the service gets. A service manager starts with a bare
	// one that has neither the harness nor, on macOS, a current git.
	Path string
	// Home is the user's home directory.
	Home string
}

// Installed describes an installed service for the person who ran the command.
type Installed struct {
	// Manager is "launchd" or "systemd".
	Manager string
	// File is the service definition that was written.
	File string
	// LogCommand shows the runner's log.
	LogCommand string
	// Notes are things the person should know, one sentence each.
	Notes []string
}

// Register makes sure this machine holds a runner credential, spending the
// registration token in o if it does not yet, and returns the runner's name
// and organization. It fills in o's defaults.
func Register(ctx context.Context, o *Options) (name, org string, err error) {
	st, err := ensureRegistered(ctx, o)
	if err != nil {
		return "", "", err
	}
	return st.Name, st.Org, nil
}

// CurrentServiceSpec describes a service that runs this binary as this user
// with the PATH of the calling shell.
func CurrentServiceSpec(stateDir string) (ServiceSpec, error) {
	exe, err := os.Executable()
	if err != nil {
		return ServiceSpec{}, fmt.Errorf("find this binary: %w", err)
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	if stateDir == "" {
		stateDir = DefaultStateDir()
	}
	if stateDir, err = filepath.Abs(stateDir); err != nil {
		return ServiceSpec{}, err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ServiceSpec{}, fmt.Errorf("find the home directory: %w", err)
	}
	return ServiceSpec{Executable: exe, StateDir: stateDir, Path: os.Getenv("PATH"), Home: home}, nil
}

// InstallService writes the service definition for this operating system and
// starts the service, replacing one installed earlier.
func InstallService(ctx context.Context, spec ServiceSpec) (*Installed, error) {
	if os.Geteuid() == 0 {
		return nil, errors.New("run this as the user whose coding harness should do the reviews, not as root: the service is installed for the current user")
	}
	switch runtime.GOOS {
	case "darwin":
		return installLaunchd(ctx, spec)
	case "linux":
		return installSystemd(ctx, spec)
	}
	return nil, fmt.Errorf("installing a service is not supported on %s; run `reagent runner start` under a supervisor of your choice", runtime.GOOS)
}

// UninstallService stops and removes the service. It reports whether one was
// installed. The runner stays registered and its state stays on disk.
func UninstallService(ctx context.Context) (bool, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return false, err
	}
	var file string
	switch runtime.GOOS {
	case "darwin":
		file = launchdPath(home)
	case "linux":
		file = systemdPath(home)
	default:
		return false, fmt.Errorf("no service is installed by reagent on %s", runtime.GOOS)
	}
	if _, err := os.Stat(file); errors.Is(err, os.ErrNotExist) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	switch runtime.GOOS {
	case "darwin":
		// Fails when the service is not loaded, which is fine.
		_, _ = run(ctx, "launchctl", "bootout", launchdTarget()+"/"+launchdLabel)
	case "linux":
		if out, err := run(ctx, "systemctl", "--user", "disable", "--now", systemdUnit); err != nil {
			return false, fmt.Errorf("stop the service: %w: %s", err, out)
		}
	}
	if err := os.Remove(file); err != nil {
		return false, err
	}
	if runtime.GOOS == "linux" {
		_, _ = run(ctx, "systemctl", "--user", "daemon-reload")
	}
	return true, nil
}

func run(ctx context.Context, name string, args ...string) (string, error) {
	out, err := exec.CommandContext(ctx, name, args...).CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

// ---- macOS ----

func launchdPath(home string) string {
	return filepath.Join(home, "Library", "LaunchAgents", launchdLabel+".plist")
}

func launchdLogPath(home string) string {
	return filepath.Join(home, "Library", "Logs", "reagent-runner.log")
}

// launchdTarget is the domain of the user's login session.
func launchdTarget() string { return "gui/" + strconv.Itoa(os.Getuid()) }

func xmlText(s string) string {
	var b bytes.Buffer
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}

// launchdPlist renders the agent definition. KeepAlive restarts the runner
// when it exits for any reason; ThrottleInterval keeps a runner that cannot
// start (a deleted one, say) from spinning.
func launchdPlist(spec ServiceSpec) string {
	log := xmlText(launchdLogPath(spec.Home))
	return `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>Label</key>
	<string>` + launchdLabel + `</string>
	<key>ProgramArguments</key>
	<array>
		<string>` + xmlText(spec.Executable) + `</string>
		<string>runner</string>
		<string>start</string>
		<string>--state-dir</string>
		<string>` + xmlText(spec.StateDir) + `</string>
	</array>
	<key>EnvironmentVariables</key>
	<dict>
		<key>PATH</key>
		<string>` + xmlText(spec.Path) + `</string>
		<key>HOME</key>
		<string>` + xmlText(spec.Home) + `</string>
	</dict>
	<key>WorkingDirectory</key>
	<string>` + xmlText(spec.Home) + `</string>
	<key>RunAtLoad</key>
	<true/>
	<key>KeepAlive</key>
	<true/>
	<key>ThrottleInterval</key>
	<integer>30</integer>
	<key>ProcessType</key>
	<string>Background</string>
	<key>StandardOutPath</key>
	<string>` + log + `</string>
	<key>StandardErrorPath</key>
	<string>` + log + `</string>
</dict>
</plist>
`
}

func installLaunchd(ctx context.Context, spec ServiceSpec) (*Installed, error) {
	file := launchdPath(spec.Home)
	for _, dir := range []string{filepath.Dir(file), filepath.Dir(launchdLogPath(spec.Home))} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, err
		}
	}
	if err := os.WriteFile(file, []byte(launchdPlist(spec)), 0o644); err != nil {
		return nil, err
	}
	// Replace a service loaded from an earlier install; fails when there is none.
	_, _ = run(ctx, "launchctl", "bootout", launchdTarget()+"/"+launchdLabel)
	if out, err := run(ctx, "launchctl", "bootstrap", launchdTarget(), file); err != nil {
		return nil, fmt.Errorf("wrote %s but launchd did not load it: %w: %s (this needs a desktop login session; over SSH alone it does not work)", file, err, out)
	}
	return &Installed{
		Manager:    "launchd",
		File:       file,
		LogCommand: "tail -f " + shellQuote(launchdLogPath(spec.Home)),
		Notes: []string{
			"It runs while you are logged in to this Mac and starts again at every login.",
			"macOS may ask once whether a background item from this binary is allowed.",
		},
	}, nil
}

// ---- Linux ----

func systemdPath(home string) string {
	dir := os.Getenv("XDG_CONFIG_HOME")
	if dir == "" {
		dir = filepath.Join(home, ".config")
	}
	return filepath.Join(dir, "systemd", "user", systemdUnit)
}

// systemdQuote quotes one word of a unit file value: double quotes, with the
// characters systemd itself interprets escaped.
func systemdQuote(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `"`, `\"`, `%`, `%%`, `$`, `$$`)
	return `"` + r.Replace(s) + `"`
}

// systemdUnitFile renders the user unit. A runner that exits with an error
// (a lost network at boot, a deleted runner) is started again after a pause.
func systemdUnitFile(spec ServiceSpec) string {
	return `[Unit]
Description=reagent runner
Documentation=https://github.com/railgrid/reagent
After=network-online.target
Wants=network-online.target

[Service]
ExecStart=` + systemdQuote(spec.Executable) + ` runner start --state-dir ` + systemdQuote(spec.StateDir) + `
Environment=` + systemdQuote("PATH="+spec.Path) + `
WorkingDirectory=` + strings.ReplaceAll(spec.Home, "%", "%%") + `
Restart=always
RestartSec=15

[Install]
WantedBy=default.target
`
}

func installSystemd(ctx context.Context, spec ServiceSpec) (*Installed, error) {
	if _, err := exec.LookPath("systemctl"); err != nil {
		return nil, errors.New("systemctl was not found: this machine does not use systemd; run `reagent runner start` under a supervisor of your choice")
	}
	file := systemdPath(spec.Home)
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		return nil, err
	}
	if err := os.WriteFile(file, []byte(systemdUnitFile(spec)), 0o644); err != nil {
		return nil, err
	}
	for _, args := range [][]string{
		{"--user", "daemon-reload"},
		{"--user", "enable", systemdUnit},
		// Not `enable --now`: that leaves a service from an earlier install
		// running the old definition.
		{"--user", "restart", systemdUnit},
	} {
		if out, err := run(ctx, "systemctl", args...); err != nil {
			return nil, fmt.Errorf("wrote %s but `systemctl %s` failed: %w: %s", file, strings.Join(args, " "), err, out)
		}
	}
	res := &Installed{
		Manager:    "systemd",
		File:       file,
		LogCommand: "journalctl --user -u " + systemdUnit + " -f",
	}
	// Without lingering, a user's services stop when their last session ends.
	name := os.Getenv("USER")
	if u, err := user.Current(); err == nil {
		name = u.Username
	}
	if out, err := run(ctx, "loginctl", "enable-linger", name); err != nil {
		res.Notes = append(res.Notes, fmt.Sprintf(
			"It stops when you log out, because lingering could not be switched on (%s). To keep it running, run: sudo loginctl enable-linger %s",
			firstLine(out, err), name))
	} else {
		res.Notes = append(res.Notes, "It keeps running after you log out and starts again at boot.")
	}
	return res, nil
}

func firstLine(out string, err error) string {
	if line, _, _ := strings.Cut(out, "\n"); line != "" {
		return line
	}
	return err.Error()
}

// shellQuote quotes s for pasting into a shell, only when it needs it.
func shellQuote(s string) string {
	if s != "" && !strings.ContainsAny(s, " \t\n'\"\\$`!*?[]{}()<>|&;#~") {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
