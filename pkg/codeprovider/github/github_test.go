package github

import (
	"context"
	"crypto"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func sign(secret, body []byte) string {
	mac := hmac.New(sha256.New, secret)
	mac.Write(body)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

func TestVerifySignature(t *testing.T) {
	secret, body := []byte("s3cret"), []byte(`{"action":"opened"}`)
	good := sign(secret, body)

	cases := []struct {
		name   string
		secret []byte
		body   []byte
		header string
		want   bool
	}{
		{"valid", secret, body, good, true},
		{"tampered body", secret, []byte(`{"action":"closed"}`), good, false},
		{"wrong secret", []byte("other"), body, good, false},
		{"missing header", secret, body, "", false},
		{"sha1 header", secret, body, "sha1=" + strings.TrimPrefix(good, "sha256="), false},
		{"not hex", secret, body, "sha256=zzzz", false},
		// An app without a webhook secret must never verify, or anyone could
		// forge deliveries by signing with the empty key.
		{"empty secret", nil, body, sign(nil, body), false},
	}
	for _, c := range cases {
		if got := VerifySignature(c.secret, c.body, c.header); got != c.want {
			t.Errorf("%s: VerifySignature = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestManifestJSON(t *testing.T) {
	base := Manifest{
		Name:         "reagent-acme",
		HomepageURL:  "https://reagent.example.com",
		WebhookURL:   "https://reagent.example.com/webhooks/github",
		RedirectURL:  "https://reagent.example.com/connect/github/manifest",
		CallbackURLs: []string{"https://reagent.example.com/connect/github/installed"},
	}

	decode := func(m Manifest) map[string]any {
		t.Helper()
		raw, err := m.JSON()
		if err != nil {
			t.Fatal(err)
		}
		var doc map[string]any
		if err := json.Unmarshal([]byte(raw), &doc); err != nil {
			t.Fatal(err)
		}
		return doc
	}

	active := base
	active.WebhooksActive = true
	doc := decode(active)
	if doc["request_oauth_on_install"] != true {
		t.Error("request_oauth_on_install must be true: binding an installation depends on it")
	}
	if doc["hook_attributes"].(map[string]any)["active"] != true {
		t.Error("webhook should be active")
	}
	if _, ok := doc["default_events"]; !ok {
		t.Error("an active webhook should subscribe to events")
	}
	perms := doc["default_permissions"].(map[string]any)
	// The app can push, for the pull requests the reviewer is asked to open.
	// What keeps a runner from pushing is that every token minted for one is
	// narrowed to reading; see RepoToken and the server's clonePermissions.
	if perms["contents"] != "write" || perms["actions"] != "read" {
		t.Errorf("contents = %v, actions = %v; want write and read", perms["contents"], perms["actions"])
	}
	if _, ok := perms["workflows"]; ok {
		t.Error("the app must not be able to change workflows")
	}

	doc = decode(base)
	// GitHub rejects an unreachable webhook URL even when inactive.
	if _, ok := doc["hook_attributes"]; ok {
		t.Error("a manifest without a reachable webhook URL must not mention the webhook")
	}
	if _, ok := doc["default_events"]; ok {
		t.Error("an inactive webhook should not subscribe to events")
	}
}

func TestManifestActionURL(t *testing.T) {
	if got, want := ManifestActionURL("https://github.com", "", "a b"), "https://github.com/settings/apps/new?state=a+b"; got != want {
		t.Errorf("personal: got %s, want %s", got, want)
	}
	if got, want := ManifestActionURL("https://github.com", "acme", "s"), "https://github.com/organizations/acme/settings/apps/new?state=s"; got != want {
		t.Errorf("org: got %s, want %s", got, want)
	}
}

func TestAPIURLFor(t *testing.T) {
	if got := APIURLFor("https://github.com"); got != "https://api.github.com" {
		t.Errorf("github.com: got %s", got)
	}
	if got := APIURLFor("https://ghe.example.com"); got != "https://ghe.example.com/api/v3" {
		t.Errorf("enterprise: got %s", got)
	}
}

func testKey(t *testing.T) (*rsa.PrivateKey, []byte) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	return key, pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})
}

// verifyAppJWT checks a bearer token the way GitHub would: RS256 over the
// first two segments, issued by the app.
func verifyAppJWT(t *testing.T, authorization string, pub *rsa.PublicKey, appID string) {
	t.Helper()
	token, ok := strings.CutPrefix(authorization, "Bearer ")
	if !ok {
		t.Fatalf("authorization = %q", authorization)
	}
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		t.Fatalf("JWT has %d segments", len(parts))
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if err := rsa.VerifyPKCS1v15(pub, crypto.SHA256, digest[:], sig); err != nil {
		t.Fatalf("JWT signature does not verify: %v", err)
	}
	payload, _ := base64.RawURLEncoding.DecodeString(parts[1])
	var claims struct {
		Iss string `json:"iss"`
		Iat int64  `json:"iat"`
		Exp int64  `json:"exp"`
	}
	if err := json.Unmarshal(payload, &claims); err != nil {
		t.Fatal(err)
	}
	if claims.Iss != appID {
		t.Errorf("iss = %q, want %q", claims.Iss, appID)
	}
	if life := claims.Exp - claims.Iat; life <= 0 || life > 600 {
		t.Errorf("token lifetime %ds is outside GitHub's 10 minute limit", life)
	}
}

func TestListRepositoriesPaginatesWithNarrowToken(t *testing.T) {
	key, keyPEM := testKey(t)
	const total = 230

	mux := http.NewServeMux()
	mux.HandleFunc("POST /app/installations/77/access_tokens", func(w http.ResponseWriter, r *http.Request) {
		verifyAppJWT(t, r.Header.Get("Authorization"), &key.PublicKey, "4242")
		var body struct {
			Permissions map[string]string `json:"permissions"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		if len(body.Permissions) != 1 || body.Permissions["metadata"] != "read" {
			t.Errorf("listing repositories asked for permissions %v, want only metadata:read", body.Permissions)
		}
		w.WriteHeader(http.StatusCreated)
		fmt.Fprint(w, `{"token":"inst-token","expires_at":"2030-01-01T00:00:00Z"}`)
	})
	mux.HandleFunc("GET /installation/repositories", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer inst-token" {
			t.Errorf("repositories called with %q", r.Header.Get("Authorization"))
		}
		var page int
		fmt.Sscan(r.URL.Query().Get("page"), &page)
		start, end := (page-1)*100, min(page*100, total)
		repos := []Repository{}
		for i := start; i < end; i++ {
			repos = append(repos, Repository{ID: int64(i + 1), FullName: fmt.Sprintf("acme/repo-%d", i+1)})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"total_count": total, "repositories": repos})
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	app := &App{APIURL: srv.URL, AppID: "4242", PrivateKey: keyPEM}
	repos, err := app.ListRepositories(context.Background(), "77")
	if err != nil {
		t.Fatal(err)
	}
	if len(repos) != total {
		t.Fatalf("got %d repositories, want %d", len(repos), total)
	}
	if repos[total-1].FullName != "acme/repo-230" {
		t.Errorf("last repository = %s", repos[total-1].FullName)
	}
}

func TestUserCanAccessInstallation(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /user/installations", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer user-token" {
			w.WriteHeader(http.StatusUnauthorized)
			fmt.Fprint(w, `{"message":"Bad credentials"}`)
			return
		}
		// 100 on the first page, the interesting one on the second.
		type inst struct {
			ID int64 `json:"id"`
		}
		var list []inst
		if r.URL.Query().Get("page") == "1" {
			for i := 1; i <= 100; i++ {
				list = append(list, inst{ID: int64(i)})
			}
		} else {
			list = []inst{{ID: 555}}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"installations": list})
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	app := &App{APIURL: srv.URL}
	ctx := context.Background()

	if ok, err := app.UserCanAccessInstallation(ctx, "user-token", "555"); err != nil || !ok {
		t.Errorf("installation on the second page: ok=%v err=%v, want true", ok, err)
	}
	if ok, err := app.UserCanAccessInstallation(ctx, "user-token", "999"); err != nil || ok {
		t.Errorf("someone else's installation: ok=%v err=%v, want false", ok, err)
	}
	// "5" must not match "555" or "55".
	if ok, _ := app.UserCanAccessInstallation(ctx, "user-token", "5555"); ok {
		t.Error("a different installation ID was accepted")
	}
	if _, err := app.UserCanAccessInstallation(ctx, "bad-token", "555"); err == nil {
		t.Error("a rejected token must be an error, not a false")
	}
}

func TestParseCommentEvents(t *testing.T) {
	// A comment on a pull request's conversation arrives as an issue comment.
	e, err := ParseEvent([]byte(`{"action":"created","issue":{"number":12,"pull_request":{"url":"x"}},
		"comment":{"id":99,"body":"/review again","user":{"login":"octocat","type":"User"}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if e.Issue == nil || e.Issue.Number != 12 || e.Issue.PullRequest == nil {
		t.Errorf("issue = %+v, want pull request #12", e.Issue)
	}
	if e.Comment == nil || e.Comment.ID != 99 || e.Comment.Body != "/review again" || e.Comment.User.Login != "octocat" {
		t.Errorf("comment = %+v", e.Comment)
	}
	// The same event for a plain issue carries no pull_request key.
	e, err = ParseEvent([]byte(`{"action":"created","issue":{"number":3},"comment":{"id":1,"body":"/review"}}`))
	if err != nil {
		t.Fatal(err)
	}
	if e.Issue == nil || e.Issue.PullRequest != nil {
		t.Errorf("a plain issue was read as a pull request: %+v", e.Issue)
	}
}

func TestUserPermissionAndReaction(t *testing.T) {
	var reacted string
	mux := http.NewServeMux()
	mux.HandleFunc("GET /repos/acme/app/collaborators/{login}/permission", func(w http.ResponseWriter, r *http.Request) {
		switch r.PathValue("login") {
		case "writer":
			fmt.Fprint(w, `{"permission":"write"}`)
		default:
			w.WriteHeader(http.StatusNotFound)
			fmt.Fprint(w, `{"message":"Not Found"}`)
		}
	})
	mux.HandleFunc("POST /repos/acme/app/{kind}/comments/{id}/reactions", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Content string `json:"content"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		reacted = r.PathValue("kind") + "/" + r.PathValue("id") + "/" + body.Content
		w.WriteHeader(http.StatusCreated)
		fmt.Fprint(w, `{"id":1}`)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	api := &API{APIURL: srv.URL, Token: "t"}
	ctx := context.Background()

	if p, err := api.UserPermission(ctx, "acme/app", "writer"); err != nil || p != "write" {
		t.Errorf("writer: %q, %v", p, err)
	}
	// Someone GitHub does not know as a collaborator has no access; that is
	// an answer, not an error.
	if p, err := api.UserPermission(ctx, "acme/app", "stranger"); err != nil || p != "none" {
		t.Errorf("stranger: %q, %v", p, err)
	}
	if err := api.ReactToComment(ctx, "acme/app", 42, false, "eyes"); err != nil || reacted != "issues/42/eyes" {
		t.Errorf("conversation comment: %q, %v", reacted, err)
	}
	if err := api.ReactToComment(ctx, "acme/app", 43, true, "eyes"); err != nil || reacted != "pulls/43/eyes" {
		t.Errorf("diff comment: %q, %v", reacted, err)
	}
}
