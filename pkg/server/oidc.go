package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"

	"github.com/railgrid/reagent/pkg/store"
)

const (
	// providerOIDC is the identity provider ID of generic OpenID Connect
	// sign-in (Dex, Keycloak, Okta, Entra ID, ...).
	providerOIDC    = "oidc"
	oidcFlowCookie  = "reagent_oidc_flow"
	oidcCallback    = "/auth/" + providerOIDC + "/callback"
	oidcFlowMaxAge  = 600
	oidcHTTPTimeout = 15 * time.Second
)

// oidcClient talks to the configured OpenID Connect issuer. Discovery happens
// on first use, not at startup, so the server can start before its issuer is
// reachable and a failed attempt is retried on the next sign-in.
type oidcClient struct {
	issuer, clientID, clientSecret, redirectURL string

	mu       sync.Mutex
	oauth    *oauth2.Config
	verifier *oidc.IDTokenVerifier
}

func (c *oidcClient) ready(ctx context.Context) (*oauth2.Config, *oidc.IDTokenVerifier, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.oauth != nil {
		return c.oauth, c.verifier, nil
	}
	ctx, cancel := context.WithTimeout(ctx, oidcHTTPTimeout)
	defer cancel()
	provider, err := oidc.NewProvider(ctx, c.issuer)
	if err != nil {
		return nil, nil, fmt.Errorf("discover OIDC issuer %s: %w", c.issuer, err)
	}
	c.oauth = &oauth2.Config{
		ClientID:     c.clientID,
		ClientSecret: c.clientSecret,
		Endpoint:     provider.Endpoint(),
		RedirectURL:  c.redirectURL,
		Scopes:       []string{oidc.ScopeOpenID, "profile", "email"},
	}
	// The verifier keeps the provider's context to fetch signing keys later,
	// so it must not be the short-lived one used for discovery.
	keyCtx := context.WithoutCancel(ctx)
	c.verifier = provider.VerifierContext(keyCtx, &oidc.Config{ClientID: c.clientID})
	return c.oauth, c.verifier, nil
}

func (s *Server) handleOIDCLogin(w http.ResponseWriter, r *http.Request) {
	if s.oidc == nil {
		http.NotFound(w, r)
		return
	}
	oauthCfg, _, err := s.oidc.ready(r.Context())
	if err != nil {
		s.log.Error("OIDC sign-in unavailable", "error", err)
		http.Error(w, "single sign-on is temporarily unavailable", http.StatusBadGateway)
		return
	}
	state, nonce, verifier := store.NewToken(""), store.NewToken(""), oauth2.GenerateVerifier()
	http.SetCookie(w, &http.Cookie{
		Name: oidcFlowCookie,
		Value: strings.Join([]string{
			state, nonce, verifier, url.QueryEscape(safeRedirect(r.URL.Query().Get("redirect"))),
		}, "|"),
		Path:     "/auth/" + providerOIDC,
		MaxAge:   oidcFlowMaxAge,
		HttpOnly: true,
		Secure:   s.secureCookies(),
		SameSite: http.SameSiteLaxMode,
	})
	http.Redirect(w, r, oauthCfg.AuthCodeURL(state, oidc.Nonce(nonce), oauth2.S256ChallengeOption(verifier)), http.StatusFound)
}

func (s *Server) handleOIDCCallback(w http.ResponseWriter, r *http.Request) {
	if s.oidc == nil {
		http.NotFound(w, r)
		return
	}
	cookie, err := r.Cookie(oidcFlowCookie)
	if err != nil {
		http.Error(w, "sign-in expired, start again", http.StatusBadRequest)
		return
	}
	http.SetCookie(w, &http.Cookie{Name: oidcFlowCookie, Path: "/auth/" + providerOIDC, MaxAge: -1})
	parts := strings.Split(cookie.Value, "|")
	if len(parts) != 4 || parts[0] == "" || r.URL.Query().Get("state") != parts[0] {
		http.Error(w, "sign-in state mismatch, start again", http.StatusBadRequest)
		return
	}
	nonce, verifier := parts[1], parts[2]
	redirect, _ := url.QueryUnescape(parts[3])

	if msg := r.URL.Query().Get("error"); msg != "" {
		s.log.Warn("OIDC issuer returned an error", "error", msg, "description", r.URL.Query().Get("error_description"))
		http.Error(w, "sign-in was not completed", http.StatusBadRequest)
		return
	}

	params, err := s.oidcIdentity(r.Context(), r.URL.Query().Get("code"), nonce, verifier)
	if err != nil {
		s.log.Error("OIDC sign-in failed", "error", err)
		http.Error(w, "sign-in failed", http.StatusBadGateway)
		return
	}
	s.startSession(w, r, *params, redirect)
}

// oidcIdentity exchanges the code and turns the verified ID token into sign-in
// parameters.
func (s *Server) oidcIdentity(ctx context.Context, code, nonce, verifier string) (*store.SignInParams, error) {
	if code == "" {
		return nil, errors.New("no code in callback")
	}
	oauthCfg, idVerifier, err := s.oidc.ready(ctx)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, oidcHTTPTimeout)
	defer cancel()

	token, err := oauthCfg.Exchange(ctx, code, oauth2.VerifierOption(verifier))
	if err != nil {
		return nil, fmt.Errorf("exchange code: %w", err)
	}
	raw, ok := token.Extra("id_token").(string)
	if !ok || raw == "" {
		return nil, errors.New("token response has no id_token")
	}
	idToken, err := idVerifier.Verify(ctx, raw)
	if err != nil {
		return nil, fmt.Errorf("verify id_token: %w", err)
	}
	if idToken.Nonce != nonce {
		return nil, errors.New("id_token nonce mismatch")
	}
	var claims struct {
		PreferredUsername string `json:"preferred_username"`
		Name              string `json:"name"`
		Email             string `json:"email"`
		Picture           string `json:"picture"`
	}
	if err := idToken.Claims(&claims); err != nil {
		return nil, fmt.Errorf("read claims: %w", err)
	}
	return &store.SignInParams{
		Provider: providerOIDC,
		// The subject is only unique per issuer. Including the issuer means
		// pointing the instance at a different one cannot hand an existing
		// account to whoever holds the same subject there.
		Subject:   idToken.Issuer + " " + idToken.Subject,
		Login:     loginFromClaims(claims.PreferredUsername, claims.Email, claims.Name, idToken.Subject),
		Name:      claims.Name,
		Email:     claims.Email,
		AvatarURL: claims.Picture,
	}, nil
}

var loginUnsafeRE = regexp.MustCompile(`[^a-zA-Z0-9-]+`)

// loginFromClaims picks a readable login: the preferred username, else the
// local part of the email, else the display name, else the subject.
func loginFromClaims(username, email, name, subject string) string {
	local, _, _ := strings.Cut(email, "@")
	for _, candidate := range []string{username, local, name, subject} {
		login := strings.Trim(loginUnsafeRE.ReplaceAllString(candidate, "-"), "-")
		if len(login) > 39 {
			login = strings.Trim(login[:39], "-")
		}
		if login != "" {
			return login
		}
	}
	return "user"
}
