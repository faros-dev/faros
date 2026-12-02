package runner

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"html"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"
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

// startArgs are the arguments after the executable.
func (spec ServiceSpec) startArgs() []string {
	return []string{"runner", "start", "--state-dir", spec.StateDir}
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
		if out, err := runSystemd(ctx, "systemctl", "--user", "disable", "--now", systemdUnit); err != nil {
			return false, fmt.Errorf("stop the service: %s", systemdProblem(out, err))
		}
	}
	if err := os.Remove(file); err != nil {
		return false, err
	}
	if runtime.GOOS == "linux" {
		_, _ = runSystemd(ctx, "systemctl", "--user", "daemon-reload")
	}
	return true, nil
}

func run(ctx context.Context, name string, args ...string) (string, error) {
	out, err := exec.CommandContext(ctx, name, args...).CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

// runSystemd runs a systemd command (systemctl, journalctl, loginctl) with the
// environment it needs to reach the user's own systemd.
//
// `systemctl --user` finds the user manager through XDG_RUNTIME_DIR. A shell
// reached with `su -` or `sudo -u`, or a login that logind did not register,
// has no such variable, and systemctl fails with "Failed to connect to bus:
// No medium found" although the manager is running. The runtime directory is
// always /run/user/<uid>, so this fills the variable in when it is missing and
// that directory exists.
func runSystemd(ctx context.Context, name string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = append(os.Environ(), systemdEnv()...)
	out, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

// systemdEnv is what runSystemd adds to the environment: XDG_RUNTIME_DIR,
// only when it is unset and the runtime directory exists. That is all
// systemctl --user needs to find the manager; it reaches the manager's own
// socket under that directory, not the session bus.
func systemdEnv() []string {
	if os.Getenv("XDG_RUNTIME_DIR") != "" {
		return nil
	}
	dir := "/run/user/" + strconv.Itoa(os.Getuid())
	if st, err := os.Stat(dir); err != nil || !st.IsDir() {
		return nil
	}
	return []string{"XDG_RUNTIME_DIR=" + dir}
}

// currentUserName is the name of the user this process runs as, for advice
// that names them.
func currentUserName() string {
	name := os.Getenv("USER")
	if u, err := user.Current(); err == nil {
		name = u.Username
	}
	return name
}

// systemdProblem says, for a person, why a systemctl --user command failed:
// a manager that could not be reached is told apart from the command itself
// failing, since the first is cured by logging in again, not by reinstalling.
// systemd has worded that failure as "Failed to connect to bus: ..." and,
// from v254, as "Failed to connect to user scope bus via local transport:
// ..."; both say "Failed to connect to" something with "bus" in it.
func systemdProblem(out string, err error) string {
	line := firstLine(out, err)
	if !strings.Contains(out, "Failed to connect to") || !strings.Contains(out, "bus") {
		return line
	}
	name := currentUserName()
	return "this shell cannot reach your user's systemd (" + line + "). That happens in a shell opened with su or sudo -u, " +
		"or in a login that logind does not know about. Log in again as " + name + " directly, over SSH or at the desktop, and retry; " +
		"if that does not help, run: sudo loginctl enable-linger " + name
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
	var args string
	for _, a := range spec.startArgs() {
		args += "\t\t<string>" + xmlText(a) + "</string>\n"
	}
	return `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>Label</key>
	<string>` + launchdLabel + `</string>
	<key>ProgramArguments</key>
	<array>
		<string>` + xmlText(spec.Executable) + `</string>
` + args + `	</array>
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

// reloadLaunchd loads the service from file, replacing one loaded from an
// earlier install.
//
// `launchctl bootout` returns before the old service is gone: it first has to
// stop the runner. A `bootstrap` in that window fails with "Bootstrap failed:
// 5: Input/output error", which is what replacing a running service did. So
// this waits for the old one to leave, and tries the bootstrap again while
// launchd still says it is busy.
func reloadLaunchd(ctx context.Context, file string) (string, error) {
	service := launchdTarget() + "/" + launchdLabel
	// Fails when no service is loaded, which is fine.
	_, _ = run(ctx, "launchctl", "bootout", service)
	wait := func(d time.Duration) bool {
		select {
		case <-ctx.Done():
			return false
		case <-time.After(d):
			return true
		}
	}
	// `print` fails once launchd no longer knows the service.
	for i := 0; i < 40; i++ {
		if _, err := run(ctx, "launchctl", "print", service); err != nil || !wait(250*time.Millisecond) {
			break
		}
	}
	var out string
	var err error
	for i := 0; i < 5; i++ {
		if out, err = run(ctx, "launchctl", "bootstrap", launchdTarget(), file); err == nil || !wait(time.Second) {
			break
		}
	}
	return out, err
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
	if out, err := reloadLaunchd(ctx, file); err != nil {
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
	var args string
	for _, a := range spec.startArgs() {
		args += " " + systemdQuote(a)
	}
	return `[Unit]
Description=reagent runner
Documentation=https://github.com/railgrid/reagent
After=network-online.target
Wants=network-online.target

[Service]
ExecStart=` + systemdQuote(spec.Executable) + args + `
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
		if out, err := runSystemd(ctx, "systemctl", args...); err != nil {
			return nil, fmt.Errorf("wrote %s but `systemctl %s` failed: %s", file, strings.Join(args, " "), systemdProblem(out, err))
		}
	}
	res := &Installed{
		Manager:    "systemd",
		File:       file,
		LogCommand: "journalctl --user -u " + systemdUnit + " -f",
	}
	// Without lingering, a user's services stop when their last session ends.
	name := currentUserName()
	if out, err := runSystemd(ctx, "loginctl", "enable-linger", name); err != nil {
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

// ---- Reading an installed service back ----

var (
	plistArgsRE   = regexp.MustCompile(`(?s)<key>ProgramArguments</key>\s*<array>(.*?)</array>`)
	plistStringRE = regexp.MustCompile(`(?s)<string>(.*?)</string>`)
)

// InstalledService is the service `runner install` left on this machine.
type InstalledService struct {
	// Manager is "launchd" or "systemd".
	Manager string
	// Executable is the binary the service runs.
	Executable string
	// StateDir is what it starts the runner with, or empty when the service
	// names none.
	StateDir string
}

// ReadInstalledService returns the service installed for this user, or nil
// when there is none. Replacing the service, to upgrade it for one, must not
// lose how it was set up.
func ReadInstalledService() (*InstalledService, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, fmt.Errorf("find the home directory: %w", err)
	}
	var manager, file string
	var parse func(string) []string
	switch runtime.GOOS {
	case "darwin":
		manager, file, parse = "launchd", launchdPath(home), plistArgs
	case "linux":
		manager, file, parse = "systemd", systemdPath(home), unitArgs
	default:
		return nil, nil
	}
	data, err := os.ReadFile(file)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	argv := parse(string(data))
	if len(argv) == 0 {
		return nil, fmt.Errorf("%s does not say what it runs; remove it with `reagent runner uninstall` and install again", file)
	}
	svc := &InstalledService{Manager: manager, Executable: argv[0]}
	for i := 1; i+1 < len(argv); i++ {
		if argv[i] == "--state-dir" {
			svc.StateDir = argv[i+1]
		}
	}
	return svc, nil
}

// plistArgs reads ProgramArguments from a plist written by launchdPlist.
func plistArgs(plist string) []string {
	m := plistArgsRE.FindStringSubmatch(plist)
	if m == nil {
		return nil
	}
	var argv []string
	for _, s := range plistStringRE.FindAllStringSubmatch(m[1], -1) {
		argv = append(argv, html.UnescapeString(s[1]))
	}
	return argv
}

// unitArgs reads ExecStart from a unit written by systemdUnitFile: words
// apart by spaces, some in double quotes, undoing what systemdQuote escapes.
func unitArgs(unit string) []string {
	var line string
	for _, l := range strings.Split(unit, "\n") {
		if rest, ok := strings.CutPrefix(l, "ExecStart="); ok {
			line = rest
		}
	}
	var argv []string
	var word strings.Builder
	inWord, quoted := false, false
	flush := func() {
		if inWord {
			argv = append(argv, word.String())
			word.Reset()
			inWord = false
		}
	}
	for i := 0; i < len(line); i++ {
		c := line[i]
		switch {
		case c == '\\' && i+1 < len(line):
			i++
			word.WriteByte(line[i])
			inWord = true
		case (c == '%' || c == '$') && i+1 < len(line) && line[i+1] == c:
			i++
			word.WriteByte(c)
			inWord = true
		case c == '"':
			quoted = !quoted
			inWord = true
		case c == ' ' && !quoted:
			flush()
		default:
			word.WriteByte(c)
			inWord = true
		}
	}
	flush()
	return argv
}
