package cli

import (
	"strings"
	"testing"

	farosv1 "github.com/faros-dev/faros/api/gen/faros/v1"
)

func TestRunnerNameFor(t *testing.T) {
	for host, want := range map[string]string{
		"Mangirdas-MacBook.local": "mangirdas-macbook",
		"ci box 1":                "ci-box-1",
		"...":                     "runner",
		"":                        "runner",
		strings.Repeat("a", 80):   strings.Repeat("a", 63),
	} {
		if got := runnerNameFor(host); got != want {
			t.Errorf("runnerNameFor(%q) = %q, want %q", host, got, want)
		}
	}
}

func testApp(id, name string, scope farosv1.ConnectionScope) *farosv1.Connection {
	return &farosv1.Connection{Id: id, Name: name, Scope: scope, Provider: &farosv1.Connection_Github{Github: &farosv1.GitHubApp{Slug: strings.ToLower(name)}}}
}

func TestPickGitHubApp(t *testing.T) {
	shared := testApp("1", "faros-core", farosv1.ConnectionScope_CONNECTION_SCOPE_INSTANCE)
	own := testApp("2", "acme-reviews", farosv1.ConnectionScope_CONNECTION_SCOPE_ORG)
	account := &farosv1.Connection{Id: "3", Provider: &farosv1.Connection_GithubUser{GithubUser: &farosv1.GitHubUser{Login: "bot"}}}

	// The shared app wins over an org's own when nothing is named.
	got, err := pickGitHubApp(&farosv1.ListConnectionsResponse{Connections: []*farosv1.Connection{own, shared, account}}, "")
	if err != nil || got.GetId() != "1" {
		t.Errorf("default = %v, %v; want the shared app", got.GetName(), err)
	}
	// A name, slug or ID picks one.
	for _, name := range []string{"acme-reviews", "ACME-REVIEWS", "2"} {
		got, err := pickGitHubApp(&farosv1.ListConnectionsResponse{Connections: []*farosv1.Connection{shared, own}}, name)
		if err != nil || got.GetId() != "2" {
			t.Errorf("%q = %v, %v; want acme-reviews", name, got.GetName(), err)
		}
	}
	// Two org apps and no shared one is ambiguous.
	other := testApp("4", "other", farosv1.ConnectionScope_CONNECTION_SCOPE_ORG)
	if _, err := pickGitHubApp(&farosv1.ListConnectionsResponse{Connections: []*farosv1.Connection{own, other}}, ""); err == nil || !strings.Contains(err.Error(), "name one") {
		t.Errorf("two org apps: err = %v", err)
	}
	// An account alone is not an app to install.
	if _, err := pickGitHubApp(&farosv1.ListConnectionsResponse{Connections: []*farosv1.Connection{account}}, ""); err == nil || !strings.Contains(err.Error(), "no GitHub App") {
		t.Errorf("account only: err = %v", err)
	}
	if _, err := pickGitHubApp(&farosv1.ListConnectionsResponse{CanCreateInstanceConnection: true}, ""); err == nil || !strings.Contains(err.Error(), "instance administrator") {
		t.Errorf("admin without an app: err = %v", err)
	}
}

func TestChooseRepositories(t *testing.T) {
	list := []*farosv1.Repository{
		{Id: "a", FullName: "acme/api"},
		{Id: "b", FullName: "acme/web"},
	}
	for _, name := range []string{"acme/api", "ACME/API", "https://github.com/acme/api", "https://github.com/acme/api/pull/12", "github.com/acme/api.git"} {
		got, err := chooseRepositories(list, []string{name}, false)
		if err != nil || len(got) != 1 || got[0].GetId() != "a" {
			t.Errorf("%q = %v, %v; want acme/api", name, got, err)
		}
	}
	if _, err := chooseRepositories(list, []string{"acme/nope"}, false); err == nil {
		t.Error("an unknown repository was accepted")
	}
	if got, _ := chooseRepositories(list, nil, true); len(got) != 2 {
		t.Errorf("all = %d repositories", len(got))
	}
}
