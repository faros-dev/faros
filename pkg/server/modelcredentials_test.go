package server

import (
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	farosv1 "github.com/faros-dev/faros/api/gen/faros/v1"
	"github.com/faros-dev/faros/pkg/store"
)

// A subscription token signs in to Anthropic itself, so it is refused together
// with a base URL: a gateway would be handed someone's Claude login.
func TestAuthSchemeFromPB(t *testing.T) {
	const gateway = "https://gateway.example.com"
	cases := []struct {
		scheme  farosv1.ModelCredential_AuthScheme
		baseURL string
		want    string
	}{
		{farosv1.ModelCredential_AUTH_SCHEME_UNSPECIFIED, "", store.AuthAPIKey},
		{farosv1.ModelCredential_AUTH_SCHEME_API_KEY, gateway, store.AuthAPIKey},
		{farosv1.ModelCredential_AUTH_SCHEME_BEARER, gateway, store.AuthBearer},
		{farosv1.ModelCredential_AUTH_SCHEME_OAUTH_TOKEN, "", store.AuthOAuthToken},
		{farosv1.ModelCredential_AUTH_SCHEME_OAUTH_TOKEN, gateway, ""},
		{farosv1.ModelCredential_AuthScheme(99), "", ""},
	}
	for _, c := range cases {
		got, err := authSchemeFromPB(c.scheme, c.baseURL)
		if got != c.want {
			t.Errorf("%v with base URL %q: got %q, want %q", c.scheme, c.baseURL, got, c.want)
		}
		if c.want == "" && status.Code(err) != codes.InvalidArgument {
			t.Errorf("%v with base URL %q: got %v, want InvalidArgument", c.scheme, c.baseURL, err)
		}
		// What is stored has to come back as what was asked for.
		if c.want != "" && c.scheme != farosv1.ModelCredential_AUTH_SCHEME_UNSPECIFIED && authSchemePB[got] != c.scheme {
			t.Errorf("%q is read back as %v, want %v", got, authSchemePB[got], c.scheme)
		}
	}
}
