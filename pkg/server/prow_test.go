package server

import (
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	gh "github.com/railgrid/reagent/pkg/codeprovider/github"
)

func TestProwLogURLs(t *testing.T) {
	const view = "https://prow.example.com/view/s3/prow-logs/pr-logs/pull/"
	const deckLog = "https://prow.example.com/log?job=pull-app-verify&id=77"
	for link, want := range map[string]string{
		view + "acme_app/20/pull-app-verify/77": deckLog,
		// A bucket on Google Cloud Storage has the log too.
		"https://prow.example.com/view/gs/bucket/pr-logs/pull/acme_app/20/pull-app-verify/77": deckLog +
			" https://storage.googleapis.com/bucket/pr-logs/pull/acme_app/20/pull-app-verify/77/build-log.txt",
		"https://prow.example.com/view/gs/bucket/pr-logs/pull/20/pull-app-verify/77": deckLog +
			" https://storage.googleapis.com/bucket/pr-logs/pull/20/pull-app-verify/77/build-log.txt",
		view + "acme_app/21/pull-app-verify/77":                                  "", // another pull request
		view + "acme_other/20/pull-app-verify/77":                                "", // another repository
		view + "acme_app/20/pull-app-verify/latest":                              "", // not a build
		"http://prow.example.com/view/s3/b/pr-logs/pull/acme_app/20/job/77":      "", // not https
		"https://u:p@prow.example.com/view/s3/b/pr-logs/pull/acme_app/20/job/77": "", // credentials
		"https://prow.example.com/log?job=pull-app-verify&id=77":                 "",
		"https://prow.example.com/pr-history?org=acme&repo=app&pr=20":            "",
		"https://ci.example.com/build/77":                                        "",
		"":                                                                       "",
	} {
		if got := strings.Join(prowLogURLs(link, "acme/app", 20), " "); got != want {
			t.Errorf("prowLogURLs(%q) = %q, want %q", link, got, want)
		}
	}
}

func TestPublicAddress(t *testing.T) {
	for address, public := range map[string]bool{
		"140.82.112.3:443":      true,
		"[2606:4700::1111]:443": true,
		"127.0.0.1:443":         false,
		"10.1.2.3:443":          false,
		"172.16.0.1:443":        false,
		"192.168.1.1:80":        false,
		"169.254.169.254:80":    false, // cloud metadata
		"100.64.0.1:443":        false,
		"0.0.0.0:443":           false,
		"[::1]:443":             false,
		"[fd00::1]:443":         false,
		"[fe80::1]:443":         false,
		"[::ffff:10.0.0.1]:443": false,
		"deck.prow.svc:80":      false, // only resolved addresses are dialled
	} {
		if err := publicAddress("tcp", address, nil); (err == nil) != public {
			t.Errorf("publicAddress(%s) = %v, want public %v", address, err, public)
		}
	}
	// The client in use is the guarded one: a link to this machine reads
	// nothing, whatever answers there.
	local := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "internal") }))
	defer local.Close()
	s := &Server{log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	link := local.URL + "/view/s3/b/pr-logs/pull/acme_app/20/pull-app-verify/77"
	if text, ok := s.prowLog(context.Background(), gh.Check{URL: link}, "acme/app", 20, 200); ok {
		t.Errorf("a log was read from this machine: %q", text)
	}
}

func TestProwLog(t *testing.T) {
	var asked []string
	deck := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = append(asked, r.URL.String())
		switch r.URL.Query().Get("id") {
		case "77":
			fmt.Fprint(w, strings.Repeat("ok  pkg/a\n", 500)+"--- FAIL: TestLoad\nFAIL pkg/load\n")
		case "78":
			// What a login in front of Deck answers.
			http.Redirect(w, r, "/oauth2/start", http.StatusFound)
		default:
			http.Error(w, "no such job", http.StatusNotFound)
		}
	}))
	defer deck.Close()
	// Stands in for the public internet: every name leads to the test Deck.
	guarded := prowClient
	prowClient = &http.Client{
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(ctx, network, deck.Listener.Addr().String())
			},
			TLSClientConfig: &tls.Config{InsecureSkipVerify: true},
		},
		CheckRedirect: guarded.CheckRedirect,
	}
	defer func() { prowClient = guarded }()

	s := &Server{log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	const view = "https://prow.example.com/view/s3/prow-logs/pr-logs/pull/acme_app/20/pull-app-verify/"
	ctx := context.Background()
	text, ok := s.prowLog(ctx, gh.Check{Name: "pull-app-verify", URL: view + "77"}, "acme/app", 20, 200)
	if !ok || !strings.HasSuffix(text, "--- FAIL: TestLoad\nFAIL pkg/load\n") || len(text) > 200 || !strings.HasPrefix(text, "ok  pkg/a\n") {
		t.Errorf("log = %q, %v", text, ok)
	}
	if len(asked) != 1 || asked[0] != "/log?job=pull-app-verify&id=77" {
		t.Errorf("Deck was asked %q", asked)
	}
	// A login page and a job Deck no longer has are "no log"; a link that is
	// not a Prow job's is not fetched at all.
	for _, link := range []string{view + "78", view + "79", "https://prow.example.com/somewhere/else"} {
		if text, ok := s.prowLog(ctx, gh.Check{URL: link}, "acme/app", 20, 200); ok {
			t.Errorf("%s: served %q", link, text)
		}
	}
	if len(asked) != 3 {
		t.Errorf("Deck was asked %q", asked)
	}
}
