package github

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestSatisfies(t *testing.T) {
	cases := []struct {
		granted, required string
		want              bool
	}{
		{"write", "write", true},
		{"admin", "write", true},
		{"write", "read", true},
		{"read", "write", false},
		{"", "read", false},
		{"bogus", "read", false},
	}
	for _, c := range cases {
		if got := Satisfies(c.granted, c.required); got != c.want {
			t.Errorf("Satisfies(%q, %q) = %v, want %v", c.granted, c.required, got, c.want)
		}
	}
}

func TestGetAppAndWebhookURL(t *testing.T) {
	key, keyPEM := testKey(t)
	hook := `{"url":"https://reagent.example.com/webhooks/github","content_type":"json"}`
	hookStatus := http.StatusOK
	mux := http.NewServeMux()
	mux.HandleFunc("GET /app", func(w http.ResponseWriter, r *http.Request) {
		verifyAppJWT(t, r.Header.Get("Authorization"), &key.PublicKey, "Iv1.abc")
		fmt.Fprint(w, `{"id":4242,"slug":"acme-review","name":"Acme Review","client_id":"Iv1.abc",
			"html_url":"https://github.com/apps/acme-review","owner":{"login":"acme","type":"Organization"},
			"permissions":{"metadata":"read","contents":"read","pull_requests":"read"},
			"events":["pull_request","issue_comment"]}`)
	})
	mux.HandleFunc("GET /app/hook/config", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(hookStatus)
		fmt.Fprint(w, hook)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	// The client ID works as the issuer; the numeric ID comes back from GitHub.
	app := &App{BaseURL: DefaultBaseURL, APIURL: srv.URL, AppID: "Iv1.abc", PrivateKey: keyPEM}
	info, err := app.GetApp(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if info.ID != 4242 || info.Slug != "acme-review" || info.Owner.Login != "acme" {
		t.Errorf("app = %+v", info)
	}
	if !info.Subscribed("pull_request") || info.Subscribed("pull_request_review_comment") {
		t.Errorf("events = %v", info.Events)
	}
	if got, want := info.SettingsURL(DefaultBaseURL), "https://github.com/organizations/acme/settings/apps/acme-review/permissions"; got != want {
		t.Errorf("settings URL = %q, want %q", got, want)
	}
	info.Owner.Type = "User"
	if got, want := info.SettingsURL(DefaultBaseURL), "https://github.com/settings/apps/acme-review/permissions"; got != want {
		t.Errorf("settings URL for a personal app = %q, want %q", got, want)
	}

	if got, err := app.WebhookURL(context.Background()); err != nil || got != "https://reagent.example.com/webhooks/github" {
		t.Errorf("webhook URL = %q, %v", got, err)
	}
	// An app without a webhook is not an error.
	hookStatus, hook = http.StatusNotFound, `{"message":"Not Found"}`
	if got, err := app.WebhookURL(context.Background()); err != nil || got != "" {
		t.Errorf("webhook URL of an app without one = %q, %v", got, err)
	}
}

func TestCheckPrivateKey(t *testing.T) {
	_, keyPEM := testKey(t)
	if err := (&App{AppID: "1", PrivateKey: keyPEM}).CheckPrivateKey(); err != nil {
		t.Errorf("valid key: %v", err)
	}
	for name, key := range map[string]string{
		"empty":   "",
		"not pem": "ghp_something",
		"garbage": "-----BEGIN RSA PRIVATE KEY-----\nAAAA\n-----END RSA PRIVATE KEY-----\n",
	} {
		if err := (&App{AppID: "1", PrivateKey: []byte(key)}).CheckPrivateKey(); err == nil {
			t.Errorf("%s key was accepted", name)
		}
	}
}

func TestClientSecretRejected(t *testing.T) {
	status := http.StatusNotFound
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id, secret, ok := r.BasicAuth()
		if !ok || id != "Iv1.abc" || secret != "s3cret" || r.URL.Path != "/applications/Iv1.abc/token" {
			t.Errorf("unexpected request: %s %s auth=%v", r.Method, r.URL.Path, ok)
		}
		w.WriteHeader(status)
		fmt.Fprint(w, `{"message":"x"}`)
	}))
	defer srv.Close()
	app := &App{APIURL: srv.URL, ClientID: "Iv1.abc", ClientSecret: "s3cret"}

	// "No such token" means the credentials themselves were accepted.
	if app.ClientSecretRejected(context.Background()) {
		t.Error("good credentials reported as rejected")
	}
	status = http.StatusUnauthorized
	if !app.ClientSecretRejected(context.Background()) {
		t.Error("bad credentials not reported")
	}
	// Anything unexpected must not block connecting an app.
	status = http.StatusInternalServerError
	if app.ClientSecretRejected(context.Background()) {
		t.Error("a server error was taken as a rejection")
	}
}
