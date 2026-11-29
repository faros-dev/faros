package server

import (
	"log/slog"
	"strings"
	"testing"
)

func TestPermissionChecks(t *testing.T) {
	checks, missing := permissionChecks(map[string]string{
		"metadata": "read", "contents": "write", "pull_requests": "read", "checks": "write",
		"actions": "read", "statuses": "read",
	})
	got := map[string]bool{}
	for _, c := range checks {
		got[c.Name] = c.Ok
		if c.Purpose == "" || c.Required == "" {
			t.Errorf("%s has no purpose or level", c.Name)
		}
	}
	want := map[string]bool{"metadata": true, "contents": true, "pull_requests": false, "checks": true, "issues": false}
	for name, ok := range want {
		if got[name] != ok {
			t.Errorf("%s ok = %v, want %v", name, got[name], ok)
		}
	}
	if strings.Join(missing, "; ") != "pull_requests: write; issues: write" {
		t.Errorf("missing = %v", missing)
	}
	if _, missing := permissionChecks(nil); len(missing) != len(checks) {
		t.Errorf("an app with no permissions is missing %d of %d", len(missing), len(checks))
	}
}

func TestPermissionProblem(t *testing.T) {
	checks, _ := permissionChecks(map[string]string{"contents": "read"})
	got := map[string]string{}
	for _, c := range checks {
		if !c.Ok {
			got[c.Name] = permissionProblem(c)
		}
	}
	for name, want := range map[string]string{
		"contents": "Under **Repository permissions**, change **Contents** from **Read-only** to **Read and write**. Needed for ",
		"statuses": "Under **Repository permissions**, change **Commit statuses** from **No access** to **Read-only**. Needed for ",
	} {
		if !strings.HasPrefix(got[name], want) {
			t.Errorf("%s: %q", name, got[name])
		}
	}
}

func TestGitHubBaseURL(t *testing.T) {
	s := &Server{log: slog.Default()}
	for raw, want := range map[string]string{
		"":                             "https://github.com",
		" https://ghe.example.com/ ":   "https://ghe.example.com",
		"http://ghe.example.com":       "",
		"https://ghe.example.com/x":    "",
		"https://user@ghe.example.com": "",
		"https://10.0.0.5":             "",
		"https://localhost":            "",
	} {
		got, err := s.githubBaseURL(raw)
		if (err != nil) != (want == "") || got != want {
			t.Errorf("githubBaseURL(%q) = %q, %v; want %q", raw, got, err, want)
		}
	}
	// A development server may point at a GitHub on the local network.
	s.cfg.Dev = true
	if got, err := s.githubBaseURL("https://10.0.0.5"); err != nil || got != "https://10.0.0.5" {
		t.Errorf("dev: %q, %v", got, err)
	}
}

func TestSameURL(t *testing.T) {
	if !sameURL("https://a.example/webhooks/github/", "https://a.example/webhooks/github") {
		t.Error("a trailing slash made URLs differ")
	}
	if sameURL("", "") || sameURL("https://a.example/x", "https://b.example/x") {
		t.Error("different or empty URLs compared equal")
	}
}
