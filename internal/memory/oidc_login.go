package memory

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// OIDCLogin signs a person in with any OpenID Connect provider (Okta, Entra ID,
// Keycloak, Google...) found by discovery, and hands back the token of the
// Arkism principal their role maps to. The app runs the browser half (PKCE,
// redirect); this server keeps the state and nonce, redeems the code, checks
// the ID token signature against the provider's JWKS and its iss, aud, exp and
// nonce, then admits the person by e-mail, domain or group.
//
// Each role is an ordinary principal registered with memory-principal; sign-in
// never creates principals or widens one. The MCP OAuth consent page (or any
// other page that needs an owner) can call Start and Finish and require
// Role == RoleOwner instead of asking for a pasted owner token.
type OIDCLogin struct {
	// Name is the provider label shown by the app ("google", "okta"...).
	Name         string
	Issuer       string
	ClientID     string
	ClientSecret string // empty for a public client (PKCE only)
	Scopes       []string
	// IssuerAliases are other spellings of Issuer an ID token may carry
	// (Google sends "accounts.google.com" without the scheme).
	IssuerAliases map[string]bool
	// AllowedEmails and AllowedDomains are lower-cased; GroupRoles maps a
	// group claim value to RoleOwner, RoleMember or RoleReadOnly.
	AllowedEmails  map[string]bool
	AllowedDomains map[string]bool
	GroupsClaim    string
	GroupRoles     map[string]string
	// DefaultRole is the role of an allowed person no group maps.
	DefaultRole string
	// RoleTokens are the principal tokens handed out per role.
	RoleTokens map[string]string
	// RequireVerifiedEmail refuses e-mail admission without email_verified.
	RequireVerifiedEmail bool
	// RedirectURIs are the non-loopback redirects allowed (exact match).
	RedirectURIs map[string]bool
	HTTP         *http.Client
	Now          func() time.Time

	mu      sync.Mutex
	meta    oidcMetadata
	metaAt  time.Time
	keys    map[string]crypto.PublicKey
	keysAt  time.Time
	pending map[string]oidcPending
	nonces  map[string]time.Time
}

// Roles a person can be mapped to, lowest first.
const (
	RoleReadOnly = "read-only"
	RoleMember   = "member"
	RoleOwner    = "owner"
)

var oidcRoleRank = map[string]int{RoleReadOnly: 1, RoleMember: 2, RoleOwner: 3}

// ValidOIDCRole reports whether role is one of the three sign-in roles.
func ValidOIDCRole(role string) bool { return oidcRoleRank[role] > 0 }

type oidcPending struct {
	nonce, challenge, redirect string
	expires                    time.Time
}

const (
	oidcPendingTTL = 10 * time.Minute
	oidcPendingMax = 512
)

type OIDCStartInput struct {
	RedirectURI   string `json:"redirect_uri"`
	CodeChallenge string `json:"code_challenge"`
}

type OIDCStartResult struct {
	AuthorizationURL string `json:"authorization_url"`
	State            string `json:"state"`
}

type OIDCFinishInput struct {
	Code         string `json:"code"`
	CodeVerifier string `json:"code_verifier"`
	State        string `json:"state"`
	RedirectURI  string `json:"redirect_uri"`
}

type OIDCSignIn struct {
	Token string `json:"token"`
	Email string `json:"email"`
	Role  string `json:"role"`
	// PrincipalID is the principal Token belongs to: the only user_id it may name without a wider grant.
	PrincipalID string `json:"principal_id,omitempty"`
	// WorkspaceID and ProjectID name the space to open (MEMORY_SIGNIN_AUDIT_SCOPE), so a browser need not ask.
	WorkspaceID string `json:"workspace_id,omitempty"`
	ProjectID   string `json:"project_id,omitempty"`
}

// signInFailure carries the reason a sign-in was refused, for the audit row.
type signInFailure struct {
	err    error
	reason string
	email  string
}

func (f signInFailure) Error() string { return f.reason }
func (f signInFailure) Unwrap() error { return f.err }

func deny(reason string) error { return signInFailure{err: ErrDenied, reason: reason} }

func (o *OIDCLogin) now() time.Time {
	if o.Now != nil {
		return o.Now()
	}
	return time.Now()
}

func oidcRandom() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

func s256(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func (o *OIDCLogin) redirectAllowed(raw string) bool {
	return loopbackRedirect(raw) || o.RedirectURIs[raw]
}

func (o *OIDCLogin) scopes() string {
	if len(o.Scopes) == 0 {
		return "openid email profile"
	}
	return strings.Join(o.Scopes, " ")
}

// Start records a fresh state and nonce for one sign-in and returns the
// provider's authorization URL with them and the app's S256 code challenge.
func (o *OIDCLogin) Start(ctx context.Context, in OIDCStartInput) (OIDCStartResult, error) {
	if len(in.CodeChallenge) != 43 || !o.redirectAllowed(in.RedirectURI) {
		return OIDCStartResult{}, ErrInvalid
	}
	meta, err := o.discover(ctx)
	if err != nil {
		return OIDCStartResult{}, err
	}
	state, nonce := oidcRandom(), oidcRandom()
	if !o.remember(state, oidcPending{nonce: nonce, challenge: in.CodeChallenge, redirect: in.RedirectURI, expires: o.now().Add(oidcPendingTTL)}) {
		return OIDCStartResult{}, ErrUnavailable
	}
	q := url.Values{
		"response_type": {"code"}, "client_id": {o.ClientID}, "redirect_uri": {in.RedirectURI}, "scope": {o.scopes()},
		"state": {state}, "nonce": {nonce}, "code_challenge": {in.CodeChallenge}, "code_challenge_method": {"S256"},
	}
	sep := "?"
	if strings.Contains(meta.AuthorizationEndpoint, "?") {
		sep = "&"
	}
	return OIDCStartResult{AuthorizationURL: meta.AuthorizationEndpoint + sep + q.Encode(), State: state}, nil
}

// remember stores a pending sign-in, dropping expired ones; it refuses when
// too many are open so an anonymous caller cannot grow the table.
func (o *OIDCLogin) remember(state string, p oidcPending) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.pending == nil {
		o.pending = map[string]oidcPending{}
	}
	now := o.now()
	for k, v := range o.pending {
		if now.After(v.expires) {
			delete(o.pending, k)
		}
	}
	if len(o.pending) >= oidcPendingMax {
		return false
	}
	o.pending[state] = p
	return true
}

// take removes and returns the pending sign-in for state: each state works once.
func (o *OIDCLogin) take(state string) (oidcPending, bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	p, ok := o.pending[state]
	delete(o.pending, state)
	if !ok || o.now().After(p.expires) {
		return oidcPending{}, false
	}
	return p, true
}

// spendNonce accepts a nonce once; an ID token replayed into a later sign-in is refused.
func (o *OIDCLogin) spendNonce(nonce string, until time.Time) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.nonces == nil {
		o.nonces = map[string]time.Time{}
	}
	now := o.now()
	for k, exp := range o.nonces {
		if now.After(exp) {
			delete(o.nonces, k)
		}
	}
	if _, used := o.nonces[nonce]; used {
		return false
	}
	o.nonces[nonce] = until
	return true
}

func validCode(code, verifier string) bool {
	return len(code) > 0 && len(code) <= 2048 && len(verifier) >= 43 && len(verifier) <= 128
}

// Finish redeems the code of a sign-in Start began and returns the mapped
// principal's token.
func (o *OIDCLogin) Finish(ctx context.Context, in OIDCFinishInput) (OIDCSignIn, error) {
	if !validCode(in.Code, in.CodeVerifier) || in.State == "" {
		return OIDCSignIn{}, ErrInvalid
	}
	p, ok := o.take(in.State)
	if !ok {
		return OIDCSignIn{}, deny("unknown_state")
	}
	if in.RedirectURI != p.redirect || subtle.ConstantTimeCompare([]byte(s256(in.CodeVerifier)), []byte(p.challenge)) != 1 {
		return OIDCSignIn{}, deny("pkce_mismatch")
	}
	return o.redeem(ctx, in.Code, in.CodeVerifier, in.RedirectURI, p.nonce)
}

// redeem trades the code at the token endpoint and admits the person the
// verified ID token names. nonce is empty only for the legacy Google route,
// whose app does not send one.
func (o *OIDCLogin) redeem(ctx context.Context, code, verifier, redirect, nonce string) (OIDCSignIn, error) {
	meta, err := o.discover(ctx)
	if err != nil {
		return OIDCSignIn{}, err
	}
	idToken, err := o.exchange(ctx, meta.TokenEndpoint, code, verifier, redirect)
	if err != nil {
		return OIDCSignIn{}, err
	}
	claims, err := o.verifyIDToken(ctx, meta.JWKSURI, idToken)
	if errors.Is(err, ErrDenied) {
		return OIDCSignIn{}, deny("bad_signature")
	} else if err != nil {
		return OIDCSignIn{}, err
	}
	if reason := o.checkClaims(claims, nonce); reason != "" {
		return OIDCSignIn{}, deny(reason)
	}
	if claims.Nonce != "" && !o.spendNonce(claims.Nonce, time.Unix(claims.Exp, 0).Add(oidcClockSkew)) {
		return OIDCSignIn{}, deny("nonce_replayed")
	}
	return o.admit(claims)
}

// exchange posts the authorization code with the PKCE verifier and returns the ID token.
func (o *OIDCLogin) exchange(ctx context.Context, endpoint, code, verifier, redirect string) (string, error) {
	form := url.Values{"grant_type": {"authorization_code"}, "code": {code}, "code_verifier": {verifier}, "redirect_uri": {redirect}, "client_id": {o.ClientID}}
	if o.ClientSecret != "" {
		form.Set("client_secret", o.ClientSecret)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return "", ErrUnavailable
	}
	req.Header.Set(headerContentType, "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	resp, err := o.client().Do(req)
	if err != nil {
		return "", ErrUnavailable
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if err != nil || resp.StatusCode >= 500 {
		return "", ErrUnavailable
	}
	var tok struct {
		IDToken string `json:"id_token"`
	}
	// A wrong, reused or expired code is the caller's problem, not an outage.
	if resp.StatusCode != http.StatusOK || json.Unmarshal(body, &tok) != nil || tok.IDToken == "" {
		return "", deny("code_refused")
	}
	return tok.IDToken, nil
}

// admit decides the person's role: the highest role any of their groups maps
// to, else DefaultRole when their e-mail or its domain is allowed.
func (o *OIDCLogin) admit(c idTokenClaims) (OIDCSignIn, error) {
	email := strings.ToLower(strings.TrimSpace(c.Email))
	role := o.groupRole(c.groups(o.groupsClaim()))
	if role == "" && o.emailAllowed(email) {
		if o.RequireVerifiedEmail && !c.emailVerified() {
			return OIDCSignIn{}, signInFailure{err: ErrDenied, reason: "email_unverified", email: email}
		}
		role = o.DefaultRole
	}
	if role == "" {
		return OIDCSignIn{}, signInFailure{err: ErrDenied, reason: "not_allowed", email: email}
	}
	token := o.RoleTokens[role]
	if token == "" {
		return OIDCSignIn{}, signInFailure{err: ErrDenied, reason: "no_principal_for_role", email: email}
	}
	if email == "" {
		email = c.Sub
	}
	return OIDCSignIn{Token: token, Email: email, Role: role}, nil
}

func (o *OIDCLogin) groupsClaim() string {
	if o.GroupsClaim == "" {
		return "groups"
	}
	return o.GroupsClaim
}

func (o *OIDCLogin) groupRole(groups []string) string {
	best := ""
	for _, g := range groups {
		if r := o.GroupRoles[g]; oidcRoleRank[r] > oidcRoleRank[best] {
			best = r
		}
	}
	return best
}

func (o *OIDCLogin) emailAllowed(email string) bool {
	at := strings.LastIndexByte(email, '@')
	if at <= 0 || at == len(email)-1 {
		return false
	}
	return o.AllowedEmails[email] || o.AllowedDomains[email[at+1:]]
}

// Config is the public part of the configuration the app needs to start.
func (o *OIDCLogin) Config(ctx context.Context) (map[string]any, error) {
	meta, err := o.discover(ctx)
	if err != nil {
		return nil, err
	}
	return map[string]any{"provider": o.Name, "issuer": o.Issuer, "client_id": o.ClientID,
		"authorization_endpoint": meta.AuthorizationEndpoint, "scopes": strings.Fields(o.scopes())}, nil
}
