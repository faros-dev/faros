package runner

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// Status is what `reagent runner status` reports: everything on this machine
// that decides whether the runner shows as online. The server's side of it,
// whether the runner is connected right now, is on the Runners page.
type Status struct {
	// StateDir is where the registration was looked for.
	StateDir string
	// Registered is false when StateDir holds no registration.
	Registered bool
	// Name, Org and Server are the registration's.
	Name, Org, Server string
	// ServerProblem is why the server could not be reached, or empty.
	ServerProblem string
	// Service is nil where reagent installs no service.
	Service *ServiceStatus
}

// ServiceStatus describes the service installed by `runner install`.
type ServiceStatus struct {
	// Manager is "launchd" or "systemd".
	Manager string
	// File is the service definition.
	File string
	// Installed is whether File exists.
	Installed bool
	// Loaded is whether the service manager knows the service.
	Loaded bool
	// Running is whether its process is alive, and PID which one.
	Running bool
	PID     int
	// State is the service manager's word for it, such as "running".
	State string
	// LastExit is how the process last ended, when the manager says.
	LastExit string
	// ManagerProblem is why the service manager could not be asked about the
	// service, or empty. Loaded and Running are unknown, not false, when set.
	ManagerProblem string
	// LogCommand follows the log; RestartCommand restarts the service.
	LogCommand, RestartCommand string
	// Log is the end of the runner's log, and LogProblem why it is missing.
	Log        []string
	LogProblem string
}

// ReadStatus looks at the registration in stateDir, the server it names and
// the installed service. logLines is how much of the log to include.
func ReadStatus(ctx context.Context, stateDir string, logLines int) (*Status, error) {
	if stateDir == "" {
		stateDir = DefaultStateDir()
	}
	s := &Status{StateDir: stateDir}
	st, err := loadState(ctx, fileState{dir: stateDir})
	if err != nil {
		return nil, err
	}
	if st != nil {
		s.Registered, s.Name, s.Org, s.Server = true, st.Name, st.Org, st.Server
		s.ServerProblem = serverProblem(ctx, st.Server)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, fmt.Errorf("find the home directory: %w", err)
	}
	switch runtime.GOOS {
	case "darwin":
		s.Service = launchdStatus(ctx, home, logLines)
	case "linux":
		s.Service = systemdStatus(ctx, home, logLines)
	}
	return s, nil
}

// serverProblem says why the server's health endpoint did not answer. It does
// not open a tunnel: that would take the place of the running runner's.
func serverProblem(ctx context.Context, server string) string {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(server, "/")+"/healthz", nil)
	if err != nil {
		return err.Error()
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err.Error()
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "it answered " + resp.Status
	}
	return ""
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// ---- macOS ----

func launchdStatus(ctx context.Context, home string, logLines int) *ServiceStatus {
	target := launchdTarget() + "/" + launchdLabel
	logFile := launchdLogPath(home)
	s := &ServiceStatus{
		Manager:        "launchd",
		File:           launchdPath(home),
		LogCommand:     "tail -f " + shellQuote(logFile),
		RestartCommand: "launchctl kickstart -k " + target,
	}
	s.Installed = fileExists(s.File)
	// Fails when the service is not loaded.
	if out, err := run(ctx, "launchctl", "print", target); err == nil {
		s.Loaded = true
		s.State, s.PID, s.LastExit = parseLaunchdPrint(out)
		s.Running = s.PID > 0
	}
	data, err := os.ReadFile(logFile)
	switch {
	case errors.Is(err, os.ErrNotExist):
		s.LogProblem = "there is no log yet at " + logFile
	case err != nil:
		s.LogProblem = err.Error()
	default:
		s.Log = tailLines(string(data), logLines)
	}
	return s
}

// parseLaunchdPrint reads the state, process and last exit of a service from
// what `launchctl print` says about it. The output nests other blocks with
// keys of the same name, so only the service's own, indented once, count.
func parseLaunchdPrint(out string) (state string, pid int, lastExit string) {
	for _, line := range strings.Split(out, "\n") {
		if !strings.HasPrefix(line, "\t") || strings.HasPrefix(line, "\t\t") {
			continue
		}
		key, value, ok := strings.Cut(strings.TrimSpace(line), " = ")
		if !ok {
			continue
		}
		switch key {
		case "state":
			state = value
		case "pid":
			pid, _ = strconv.Atoi(value)
		case "last exit code":
			if value != "(never exited)" {
				lastExit = "exit code " + value
			}
		}
	}
	return state, pid, lastExit
}

// ---- Linux ----

func systemdStatus(ctx context.Context, home string, logLines int) *ServiceStatus {
	s := &ServiceStatus{
		Manager:        "systemd",
		File:           systemdPath(home),
		LogCommand:     "journalctl --user -u " + systemdUnit + " -f",
		RestartCommand: "systemctl --user restart " + systemdUnit,
	}
	s.Installed = fileExists(s.File)
	if _, err := exec.LookPath("systemctl"); err != nil {
		s.LogProblem = "systemctl was not found: this machine does not use systemd"
		return s
	}
	// `show` succeeds for a unit systemd does not know, with LoadState=not-found;
	// it fails only when systemd itself could not be asked.
	if out, err := runSystemd(ctx, "systemctl", "--user", "show", systemdUnit,
		"-p", "LoadState", "-p", "ActiveState", "-p", "SubState", "-p", "MainPID", "-p", "Result"); err == nil {
		s.Loaded, s.State, s.PID, s.LastExit = parseSystemdShow(out)
		s.Running = s.PID > 0
	} else {
		s.ManagerProblem = systemdProblem(out, err)
	}
	out, err := runSystemd(ctx, "journalctl", "--user", "-u", systemdUnit, "-n", strconv.Itoa(logLines), "--no-pager", "-o", "cat")
	if err != nil {
		s.LogProblem = "journalctl could not read the log: " + firstLine(out, err)
	} else {
		s.Log = tailLines(out, logLines)
	}
	return s
}

// parseSystemdShow reads the key=value lines of `systemctl show`.
func parseSystemdShow(out string) (loaded bool, state string, pid int, lastExit string) {
	var active, sub string
	for _, line := range strings.Split(out, "\n") {
		key, value, _ := strings.Cut(strings.TrimSpace(line), "=")
		switch key {
		case "LoadState":
			loaded = value == "loaded"
		case "ActiveState":
			active = value
		case "SubState":
			sub = value
		case "MainPID":
			pid, _ = strconv.Atoi(value)
		case "Result":
			if value != "" && value != "success" {
				lastExit = value
			}
		}
	}
	state = active
	if sub != "" && sub != active {
		state += " (" + sub + ")"
	}
	return loaded, state, pid, lastExit
}

// tailLines returns the last n non-empty lines of text.
func tailLines(text string, n int) []string {
	var lines []string
	for _, line := range strings.Split(text, "\n") {
		if strings.TrimSpace(line) != "" {
			lines = append(lines, line)
		}
	}
	if n < 0 {
		n = 0
	}
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return lines
}

// Advice says what the status means and what to do about it, most pressing
// first. It is empty when nothing looks wrong from this machine.
func (s *Status) Advice() []string {
	var advice []string
	if !s.Registered {
		return []string{"No runner is registered in " + s.StateDir + ". Create one on the Runners page and run the `reagent runner install` command it shows. A runner registered with --state-dir needs the same flag here."}
	}
	if s.ServerProblem != "" {
		advice = append(advice, "The server could not be reached from this machine ("+s.ServerProblem+"). The runner retries by itself once it can.")
	}
	svc := s.Service
	if svc == nil {
		return advice
	}
	switch {
	case !svc.Installed:
		return append(advice, "No service is installed for this user, so the runner is online only while `reagent runner start` is open in a terminal. `reagent runner install` keeps it running; it needs no token on a machine that is already registered.")
	case svc.ManagerProblem != "":
		// Whether the service runs is unknown; the log below still tells.
		advice = append(advice, "Whether the service is running could not be read: "+svc.ManagerProblem)
	case !svc.Loaded:
		advice = append(advice, "The service is installed but "+svc.Manager+" has not loaded it. Run `reagent runner install` again from a terminal on this machine's desktop session.")
	case !svc.Running:
		why := "is not running"
		if svc.LastExit != "" {
			why += " (" + svc.LastExit + ")"
		}
		advice = append(advice, "The service "+why+"; "+svc.Manager+" starts it again by itself, so it keeps failing for the reason in the log below.")
	}
	return append(advice, logAdvice(svc, time.Now())...)
}

// logTime reads the time a line of the runner's log was written, if it says.
func logTime(line string) (time.Time, bool) {
	_, rest, ok := strings.Cut(line, "time=")
	if !ok {
		return time.Time{}, false
	}
	stamp, _, _ := strings.Cut(rest, " ")
	at, err := time.Parse(time.RFC3339Nano, stamp)
	return at, err == nil
}

// settled is how long a connection has to have lasted before earlier
// disconnects in the log are taken to be over.
const settled = time.Minute

// flapWindow is how recent disconnects have to be to count as the runner
// being dropped over and over.
const flapWindow = 2 * time.Minute

// logAdvice reads the end of the runner's log for the failures it is known to
// write.
func logAdvice(svc *ServiceStatus, now time.Time) []string {
	if len(svc.Log) == 0 {
		return nil
	}
	last := svc.Log[len(svc.Log)-1]
	// Only drops that just happened count. The end of the log can span days,
	// and a runner loses its connection now and then: whenever the server is
	// redeployed, for one.
	dropped := 0
	for _, line := range svc.Log {
		if !strings.Contains(line, "tunnel closed") {
			continue
		}
		if at, ok := logTime(line); !ok || now.Sub(at) < flapWindow {
			dropped++
		}
	}
	connected := strings.Contains(last, "msg=connected") && svc.Running
	if at, ok := logTime(last); ok && connected && now.Sub(at) >= settled {
		return []string{"The runner has held its connection since " + at.Local().Format("15:04 on 2 January") + ". If the Runners page still shows it offline, the connection died without the runner noticing; restart it with: " + svc.RestartCommand}
	}
	switch {
	case strings.Contains(last, "no longer accepts this runner's credential"):
		return []string{"The server no longer knows this runner: it was deleted. Create a new one on the Runners page, remove the old state directory and run the new `reagent runner install` command."}
	case dropped >= 3:
		return []string{"The runner connects and is dropped again within moments, over and over. That is what two processes sharing one registration look like, each taking the other's place: look for a second one with `pgrep -fl \"reagent runner\"` (a `reagent runner start` left open in a terminal, or a copy of the state directory on another machine) and stop it."}
	case strings.Contains(last, "disconnected, retrying"):
		return []string{"The runner lost its connection and is retrying; the error in the last log line says why. Nothing needs doing unless it stays this way."}
	case connected:
		return []string{"The runner's last word is that it connected. If the Runners page still shows it offline, the connection died without the runner noticing; restart it with: " + svc.RestartCommand}
	}
	return nil
}
