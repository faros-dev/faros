package server

import (
	"fmt"
	"strings"
	"testing"

	"github.com/faros-dev/faros/pkg/store"
)

func TestParseCommand(t *testing.T) {
	for _, tc := range []struct {
		body string
		ok   bool
		note string
	}{
		// The plain command works as it does for an app.
		{"/review", true, ""},
		{"/review the locking", true, "the locking"},
		// Naming the account is the other way to ask.
		{"@review-bot review", true, ""},
		{"@Review-Bot review the locking", true, "the locking"},
		{"  @review-bot /review \"again\"\n", true, "again"},
		{"@review-bot\nreview", true, ""},
		{"@review-bot review. looks for breaking changes or change of behaviour", true, "looks for breaking changes or change of behaviour"},
		// Mentioning the account is not asking it for a review.
		{"@review-bot", false, ""},
		{"@review-bot what do you think?", false, ""},
		{"@review-bot reviewers are alice and bob", false, ""},
		{"@review-bot please review", false, ""},
		{"cc @review-bot review", false, ""},
		// Someone else whose login starts the same.
		{"@review-bot-two review", false, ""},
		{"@other review", false, ""},
	} {
		note, ok := parseCommand(tc.body, "review-bot")
		if ok != tc.ok || note != tc.note {
			t.Errorf("parseCommand(%q) = %q, %v; want %q, %v", tc.body, note, ok, tc.note, tc.ok)
		}
	}
}

func TestParseRepositoryRef(t *testing.T) {
	const base = "https://github.com"
	for in, want := range map[string]string{
		"acme/app":                                "acme/app",
		"  Acme/App.js  ":                         "Acme/App.js",
		"acme/app.git":                            "acme/app",
		"github.com/acme/app":                     "acme/app",
		"GitHub.com/Acme/App/pulls":               "Acme/App",
		"https://github.com/acme/app":             "acme/app",
		"https://github.com/acme/app/":            "acme/app",
		"https://www.github.com/acme/app":         "acme/app",
		"https://github.com/acme/app/pull/12":     "acme/app",
		"https://github.com/acme/app/pull/12#x":   "acme/app",
		"https://github.com/acme/app.git":         "acme/app",
		"https://github.com/acme/app/tree/main/a": "acme/app",
		"https://github.com/acme/app?tab=readme":  "acme/app",
	} {
		got, err := parseRepositoryRef(in, base)
		if err != nil || got != want {
			t.Errorf("parseRepositoryRef(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{
		"", "acme", "acme/", "/app", "https://github.com/acme", "https://gitlab.com/acme/app",
		"https://github.com.evil.example/acme/app", "ftp://github.com/acme/app", "acme/..", "acme/a b", "-acme/app",
		"acme/app?x", "acme/" + strings.Repeat("a", 101),
	} {
		if got, err := parseRepositoryRef(in, base); err == nil {
			t.Errorf("parseRepositoryRef(%q) = %q, want an error", in, got)
		}
	}
	// A connection to GitHub Enterprise Server takes its own URLs only.
	if got, err := parseRepositoryRef("https://ghe.example.com/acme/app/pull/1", "https://ghe.example.com"); err != nil || got != "acme/app" {
		t.Errorf("enterprise URL: %q, %v", got, err)
	}
	if _, err := parseRepositoryRef("https://github.com/acme/app", "https://ghe.example.com"); err == nil {
		t.Error("a github.com URL was accepted for an enterprise connection")
	}
}

func TestTriggerLogins(t *testing.T) {
	got, err := triggerLogins("review-bot", []string{" @alice ", "Review-Bot", "bob", "ALICE", ""})
	if err != nil || strings.Join(got, ",") != "review-bot,alice,bob" {
		t.Errorf("triggerLogins = %v, %v", got, err)
	}
	// The account itself may always ask.
	if got, err := triggerLogins("review-bot", nil); err != nil || len(got) != 1 || got[0] != "review-bot" {
		t.Errorf("empty list = %v, %v", got, err)
	}
	if _, err := triggerLogins("review-bot", []string{"not a login"}); err == nil {
		t.Error("an invalid login was accepted")
	}
	many := make([]string, maxTriggerLogins)
	for i := range many {
		many[i] = "user" + strings.Repeat("x", i%30) + string(rune('a'+i%26)) + string(rune('a'+i/26))
	}
	if _, err := triggerLogins("review-bot", many); err == nil {
		t.Error("more logins than the limit were accepted")
	}

	conn := &store.Connection{TriggerLogins: got}
	if !mayTrigger(conn, "ALICE") || !mayTrigger(conn, "review-bot") || mayTrigger(conn, "mallory") || mayTrigger(conn, "") {
		t.Error("mayTrigger does not follow the list")
	}
}

func TestPollInterval(t *testing.T) {
	for seconds, ok := range map[int32]bool{
		0: true, minPollIntervalSeconds: true, 60: true, maxPollIntervalSeconds: true,
		-1: false, minPollIntervalSeconds - 1: false, maxPollIntervalSeconds + 1: false,
	} {
		got, err := pollInterval(seconds)
		if (err == nil) != ok || (ok && got != seconds) {
			t.Errorf("pollInterval(%d) = %d, %v; want ok=%v", seconds, got, err, ok)
		}
	}
}

func TestTriggerLabels(t *testing.T) {
	got, err := triggerLabels([]string{" ai-review ", "AI-Review", "", "needs a look"})
	if err != nil || len(got) != 2 || got[0] != "ai-review" || got[1] != "needs a look" {
		t.Errorf("triggerLabels = %q, %v", got, err)
	}
	if got, err := triggerLabels(nil); err != nil || got == nil || len(got) != 0 {
		t.Errorf("no labels = %q, %v", got, err)
	}
	if _, err := triggerLabels([]string{strings.Repeat("x", maxLabelLength+1)}); err == nil {
		t.Error("a label longer than GitHub allows was accepted")
	}
	many := make([]string, maxTriggerLabels+1)
	for i := range many {
		many[i] = fmt.Sprintf("label-%d", i)
	}
	if _, err := triggerLabels(many); err == nil {
		t.Error("too many labels were accepted")
	}
}
