package server

import (
	_ "embed"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/railgrid/reagent/pkg/version"
)

// A runner is the same binary as the server, on someone's laptop or VM. The
// server hands that binary out itself, so installing a runner needs nothing
// but the server: no access to the source repository or its releases, and the
// binary is the server's own version.
//
//	GET /install.sh               a script that installs the binary
//	GET /download/<archive>       reagent_<os>_<arch>.tar.gz, holding `reagent`
//	GET /download/checksums.txt   SHA-256 of each archive, as sha256sum prints
//
// The archives come from Config.DownloadsDir, which the published image fills
// in. Both routes are public: the binary holds no secrets, and the script
// runs before there is anything to sign in with.

const (
	installScriptPath = "/install.sh"
	downloadPath      = "/download/"
	checksumsFile     = "checksums.txt"
)

//go:embed install.sh
var installScript string

// downloadRE is the only shape of file name the server hands out.
var downloadRE = regexp.MustCompile(`^reagent_(linux|darwin)_(amd64|arm64)\.tar\.gz$`)

// hasDownloads reports whether this server carries binaries to hand out.
func (s *Server) hasDownloads() bool {
	if s.cfg.DownloadsDir == "" {
		return false
	}
	_, err := os.Stat(filepath.Join(s.cfg.DownloadsDir, checksumsFile))
	return err == nil
}

// cliInstallCommand installs the reagent binary on a machine, or is empty
// when this server has none to hand out.
func (s *Server) cliInstallCommand() string {
	if !s.hasDownloads() {
		return ""
	}
	return "curl -fsSL " + strings.TrimRight(s.cfg.ExternalURL, "/") + installScriptPath + " | sh"
}

const noDownloads = "this reagent server carries no binaries to install; build reagent from source, or ask whoever runs the server to set --downloads-dir"

// runnerUpgradeCommand upgrades reagent on a runner's machine and restarts
// the runner service there on the new binary. `runner restart` changes
// nothing where no service is installed and says what to do instead. The
// path is where install.sh puts the binary unless told otherwise; naming it
// keeps an older reagent elsewhere on PATH from being the one that is run.
func (s *Server) runnerUpgradeCommand() string {
	install := s.cliInstallCommand()
	if install == "" {
		return ""
	}
	return install + " && ~/.local/bin/reagent runner restart"
}

var releaseRE = regexp.MustCompile(`^v?(\d+)\.(\d+)\.(\d+)`)

// olderVersion reports whether a runner's version is a release older than
// the server's. Only the release numbers count: a build a few commits past a
// tag, or with local changes, is as new as that tag. A version that is not a
// release, such as "dev", is never called older, and neither is anything when
// the server itself is not a release.
func olderVersion(runner, server string) bool {
	r, s := releaseRE.FindStringSubmatch(runner), releaseRE.FindStringSubmatch(server)
	if r == nil || s == nil {
		return false
	}
	for i := 1; i <= 3; i++ {
		a, _ := strconv.Atoi(r[i])
		b, _ := strconv.Atoi(s[i])
		if a != b {
			return a < b
		}
	}
	return false
}

func (s *Server) handleInstallScript(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/x-shellscript; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	if !s.hasDownloads() {
		// Still a script, so `curl | sh` says why instead of running an
		// error page. The status makes `curl -f` fail as well.
		w.WriteHeader(http.StatusNotFound)
		w.Write([]byte("#!/bin/sh\necho 'install.sh: " + noDownloads + "' >&2\nexit 1\n")) //nolint:errcheck
		return
	}
	w.Write([]byte(renderInstallScript(s.cfg.ExternalURL, version.Version))) //nolint:errcheck
}

// shellUnsafe is what is removed from values written into the script, so they
// cannot end the string they sit in. The URL comes from configuration, not
// from a request, but a script people pipe into a shell should not depend on
// that.
var shellUnsafe = regexp.MustCompile("[^A-Za-z0-9._~:/?&=%@+\\[\\]-]")

func renderInstallScript(externalURL, ver string) string {
	clean := func(v string) string { return shellUnsafe.ReplaceAllString(v, "") }
	return strings.NewReplacer(
		"@@SERVER@@", clean(strings.TrimRight(externalURL, "/")),
		"@@VERSION@@", clean(ver),
	).Replace(installScript)
}

func (s *Server) handleDownload(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimPrefix(r.URL.Path, downloadPath)
	if name != checksumsFile && !downloadRE.MatchString(name) {
		http.NotFound(w, r)
		return
	}
	if !s.hasDownloads() {
		http.Error(w, noDownloads, http.StatusNotFound)
		return
	}
	file := filepath.Join(s.cfg.DownloadsDir, name)
	if info, err := os.Stat(file); err != nil || info.IsDir() {
		http.Error(w, "this reagent server has no "+name, http.StatusNotFound)
		return
	}
	// The same URL serves another build after the server is upgraded.
	w.Header().Set("Cache-Control", "no-cache")
	if name == checksumsFile {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	} else {
		w.Header().Set("Content-Type", "application/gzip")
	}
	http.ServeFile(w, r, file)
}
