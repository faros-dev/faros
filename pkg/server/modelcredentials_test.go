package server

import (
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	reagentv1 "github.com/railgrid/reagent/api/gen/reagent/v1"
	"github.com/railgrid/reagent/pkg/store"
)

// A subscription token signs in to Anthropic itself, so it is refused together
// with a base URL: a gateway would be handed someone's Claude login.
func TestAuthSchemeFromPB(t *testing.T) {
	const gateway = "https://gateway.example.com"
	cases := []struct {
		scheme  reagentv1.ModelCredential_AuthScheme
		baseURL string
		want    string
	}{
		{reagentv1.ModelCredential_AUTH_SCHEME_UNSPECIFIED, "", store.AuthAPIKey},
		{reagentv1.ModelCredential_AUTH_SCHEME_API_KEY, gateway, store.AuthAPIKey},
		{reagentv1.ModelCredential_AUTH_SCHEME_BEARER, gateway, store.AuthBearer},
		{reagentv1.ModelCredential_AUTH_SCHEME_OAUTH_TOKEN, "", store.AuthOAuthToken},
		{reagentv1.ModelCredential_AUTH_SCHEME_OAUTH_TOKEN, gateway, ""},
		{reagentv1.ModelCredential_AuthScheme(99), "", ""},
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
		if c.want != "" && c.scheme != reagentv1.ModelCredential_AUTH_SCHEME_UNSPECIFIED && authSchemePB[got] != c.scheme {
			t.Errorf("%q is read back as %v, want %v", got, authSchemePB[got], c.scheme)
		}
	}
}
