package server

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func downloadsMux(s *Server) *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+installScriptPath, s.handleInstallScript)
	mux.HandleFunc("GET "+downloadPath, s.handleDownload)
	return mux
}

func get(t *testing.T, h http.Handler, path string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	return rec
}

func TestDownloads(t *testing.T) {
	dir := t.TempDir()
	for name, content := range map[string]string{
		"reagent_linux_amd64.tar.gz": "archive",
		checksumsFile:                "abc  reagent_linux_amd64.tar.gz\n",
		"secret.txt":                 "not for handing out",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	s := &Server{cfg: Config{ExternalURL: "https://reagent.example.com/", DownloadsDir: dir}}
	mux := downloadsMux(s)

	if got := s.cliInstallCommand(); got != "curl -fsSL https://reagent.example.com/install.sh | sh" {
		t.Errorf("install command = %q", got)
	}

	rec := get(t, mux, "/install.sh")
	script := rec.Body.String()
	if rec.Code != http.StatusOK || !strings.HasPrefix(script, "#!/bin/sh") {
		t.Fatalf("install.sh: %d %q", rec.Code, script[:min(len(script), 40)])
	}
	if strings.Contains(script, "@@") {
		t.Error("install.sh still has placeholders")
	}
	if !strings.Contains(script, `SERVER="https://reagent.example.com"`) {
		t.Error("install.sh does not name the server without its trailing slash")
	}

	for path, want := range map[string]int{
		"/download/reagent_linux_amd64.tar.gz":   http.StatusOK,
		"/download/checksums.txt":                http.StatusOK,
		"/download/reagent_darwin_arm64.tar.gz":  http.StatusNotFound, // not in the directory
		"/download/secret.txt":                   http.StatusNotFound, // there, but not a download
		"/download/reagent_windows_amd64.tar.gz": http.StatusNotFound,
		"/download/":                             http.StatusNotFound,
		"/download/sub/checksums.txt":            http.StatusNotFound,
	} {
		if rec := get(t, mux, path); rec.Code != want {
			t.Errorf("GET %s = %d, want %d", path, rec.Code, want)
		}
	}
	if body := get(t, mux, "/download/reagent_linux_amd64.tar.gz").Body.String(); body != "archive" {
		t.Errorf("archive body = %q", body)
	}
}

func TestNoDownloads(t *testing.T) {
	for name, s := range map[string]*Server{
		"not configured":  {cfg: Config{ExternalURL: "https://x"}},
		"empty directory": {cfg: Config{ExternalURL: "https://x", DownloadsDir: t.TempDir()}},
	} {
		mux := downloadsMux(s)
		if got := s.cliInstallCommand(); got != "" {
			t.Errorf("%s: install command = %q, want none", name, got)
		}
		rec := get(t, mux, "/install.sh")
		// A failing script, so `curl | sh` without -f still says why.
		if rec.Code != http.StatusNotFound || !strings.HasPrefix(rec.Body.String(), "#!/bin/sh") || !strings.Contains(rec.Body.String(), "exit 1") {
			t.Errorf("%s: install.sh = %d %q", name, rec.Code, rec.Body.String())
		}
		if rec := get(t, mux, "/download/checksums.txt"); rec.Code != http.StatusNotFound {
			t.Errorf("%s: checksums = %d", name, rec.Code)
		}
	}
}

func TestRenderInstallScriptKeepsValuesInsideTheirQuotes(t *testing.T) {
	script := renderInstallScript(`https://x"; rm -rf ~; echo "`, "v1$(id)")
	if !strings.Contains(script, `SERVER="https://xrm-rf~echo"`) || !strings.Contains(script, `VERSION="v1id"`) {
		t.Errorf("values were not cleaned:\n%s", script[:400])
	}
}

func TestOlderVersion(t *testing.T) {
	for _, tc := range []struct {
		runner, server string
		want           bool
	}{
		{"v0.0.3", "v0.0.5", true},
		{"v0.0.3-dirty", "v0.0.5", true},
		{"v0.0.9", "v0.0.10", true},
		{"v0.9.9", "v1.0.0", true},
		{"v0.0.5", "v0.0.5", false},
		{"v0.0.5-3-gabc1234-dirty", "v0.0.5", false},
		{"v0.0.6", "v0.0.5", false},
		{"dev", "v0.0.5", false},
		{"", "v0.0.5", false},
		{"v0.0.3", "dev", false},
	} {
		if got := olderVersion(tc.runner, tc.server); got != tc.want {
			t.Errorf("olderVersion(%q, %q) = %v, want %v", tc.runner, tc.server, got, tc.want)
		}
	}
}
