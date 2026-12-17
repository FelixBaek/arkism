package memory

import (
	"context"
	"net/url"
)

// Google sign-in is the generic OIDC sign-in with Google's issuer, the e-mail
// allow-list and one role, "member", whose principal is the desktop token. The
// old route POST /v1/auth/google keeps its contract (no state, no nonce); the
// app may also use /v1/auth/oidc, which this preset serves when no other
// provider is configured.

type GoogleLoginInput struct {
	Code         string `json:"code"`
	CodeVerifier string `json:"code_verifier"`
	RedirectURI  string `json:"redirect_uri"`
}

type GoogleLoginResult struct {
	Token string `json:"token"`
	Email string `json:"email"`
}

const googleIssuer = "https://accounts.google.com"

// NewGoogleLogin is the Google preset: verified e-mails in allowed get the
// desktop principal's token, which is separate from the owner token the
// agent hooks use, so it can be revoked on its own.
func NewGoogleLogin(clientID, clientSecret string, allowed map[string]bool, desktopToken string) *OIDCLogin {
	return &OIDCLogin{Name: "google", Issuer: googleIssuer, ClientID: clientID, ClientSecret: clientSecret,
		IssuerAliases: map[string]bool{"accounts.google.com": true}, AllowedEmails: allowed,
		DefaultRole: RoleMember, RoleTokens: map[string]string{RoleMember: desktopToken}, RequireVerifiedEmail: true}
}

// loopbackRedirect accepts only http://127.0.0.1:port/... or http://localhost:port/...,
// the redirect an installed-app client may use; anything else could leak the code.
func loopbackRedirect(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "http" || u.Port() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return false
	}
	return u.Hostname() == "127.0.0.1" || u.Hostname() == "localhost"
}

// Login is the legacy desktop exchange: a loopback redirect, PKCE, no state.
// The ID token's signature, issuer, audience and expiry are still checked.
func (o *OIDCLogin) Login(ctx context.Context, in GoogleLoginInput) (GoogleLoginResult, error) {
	if !validCode(in.Code, in.CodeVerifier) || !loopbackRedirect(in.RedirectURI) {
		return GoogleLoginResult{}, ErrInvalid
	}
	out, err := o.redeem(ctx, in.Code, in.CodeVerifier, in.RedirectURI, "")
	if err != nil {
		return GoogleLoginResult{}, err
	}
	return GoogleLoginResult{Token: out.Token, Email: out.Email}, nil
}
