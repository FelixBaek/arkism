package memory

// OAuth authorization server for the remote MCP endpoint (MCP Authorization,
// revision 2026-07-28). Off unless ARKISM_MCP_OAUTH=on and ARKISM_PUBLIC_URL
// name the public HTTPS origin; every route below then answers 404.
//
//   - Discovery: RFC 8414 metadata at /.well-known/oauth-authorization-server.
//     The MCP endpoint (the skill router) serves the RFC 9728 resource metadata
//     and forwards these paths here, so one public origin carries both.
//   - Clients register dynamically (RFC 7591) as public clients: no secret,
//     redirect URIs https or loopback http only. Registration is rate limited by
//     client address and capped; a client nobody approved is dropped after a day,
//     or earlier, oldest first, when the cap is reached.
//   - Authorization code with PKCE (S256 only). The code, and every token, is
//     bound to the client, the redirect URI and the resource (RFC 8707).
//   - The consent page shows the client's name and redirect host and a short
//     number, and waits for the owner's answer in the app (oauth_requests.go).
//     Without the app the owner can still paste the owner token there, once.
//     Either way the owner picks read or read-write; nothing is approved
//     automatically.
//   - An approval becomes its own principal (migration 0018). The access token
//     lives one hour; the refresh token rotates on every use, and reuse of an
//     old one revokes the grant.

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/FelixBaek/arkism/internal/httpguard"
)

const (
	oauthAccessTTL   = time.Hour
	oauthRefreshTTL  = 30 * 24 * time.Hour
	oauthCodeTTL     = 5 * time.Minute
	oauthConsentTTL  = 10 * time.Minute
	oauthMaxClients  = 500
	oauthScopeRead   = "arkism:read"
	oauthScopeWrite  = "arkism:write"
	oauthCSRFCookie  = "arkism_oauth_csrf" // see oauthCookie
	oauthFormMax     = 16 << 10
	oauthRedirectMax = 2048
)

var (
	oauthVerifier  = regexp.MustCompile(`^[A-Za-z0-9._~-]{43,128}$`)
	oauthChallenge = regexp.MustCompile(`^[A-Za-z0-9_-]{43}$`)
	oauthHostName  = regexp.MustCompile(`^[A-Za-z0-9.-]+$`)
	oauthClientID  = regexp.MustCompile(`^[A-Za-z0-9_-]{22,64}$`)
)

// OAuthServer holds the configuration and the in-process limits. The consent
// form key is random per process: a restart only invalidates open consent pages.
type OAuthServer struct {
	Issuer     string // the public origin, e.g. https://arkism.example.com
	Resource   string // Issuer + "/mcp", the only audience tokens are issued for
	AuditToken string // a service token for events no owner or grant token covers
	key        [32]byte
	register   *oauthLimit
	consent    *oauthLimit
	token      *oauthLimit
	open       *oauthLimit
	poll       *oauthLimit
	waiting    oauthWaitingRoom
	now        func() time.Time
}

// oauthLimit gives every client address its own allowance, so that one of them cannot use up the
// others' requests, under a ceiling for the whole process oauthGlobalFactor times as high.
type oauthLimit struct {
	each *rateBuckets
	all  *httpguard.Limiter
}

const oauthGlobalFactor = 20

func newOAuthLimit(burst int, interval time.Duration) *oauthLimit {
	return &oauthLimit{each: &rateBuckets{perMin: time.Minute.Seconds() / interval.Seconds(), burst: float64(burst), buckets: map[string]*rateBucket{}},
		all: httpguard.NewLimiter(burst*oauthGlobalFactor, interval/oauthGlobalFactor)}
}

func (l *oauthLimit) allow(r *http.Request, now time.Time) bool {
	return l.each.allow(oauthClientAddress(r), now) && l.all.Allow()
}

// oauthClientAddress is the address a request is counted against. Public mode already knows the client.
// Without it the MCP endpoint forwards these requests from loopback and names the peer in
// X-Forwarded-For. The right-most hop that is not this machine or a private network counts: a proxy on
// the host reaches a container from the container network's gateway, and counting that would make one
// client of the whole internet. A client on the private network counts by its own address when no hop
// is public. An IPv6 client counts by its /64.
func oauthClientAddress(r *http.Request) string {
	addr := remoteAddr(r)
	if c := publicClientFrom(r.Context()); c != nil {
		addr = c.addr
	} else if addr.IsLoopback() {
		hops := strings.Split(strings.Join(r.Header.Values("X-Forwarded-For"), ","), ",")
		for _, hop := range slices.Backward(hops) {
			a, err := netip.ParseAddr(strings.TrimSpace(hop))
			if err != nil {
				break
			}
			if a = a.Unmap(); a.IsLoopback() {
				continue
			}
			if addr.IsLoopback() || !a.IsPrivate() {
				addr = a
			}
			if !a.IsPrivate() {
				break
			}
		}
	}
	if addr.Is6() {
		prefix, _ := addr.WithZone("").Prefix(64)
		return prefix.String()
	}
	return addr.String()
}

// NewOAuthServer validates the public URL: https, or http on a loopback host
// (local tests only), with no path, query, fragment or user info.
func NewOAuthServer(publicURL, auditToken string) (*OAuthServer, error) {
	u, err := url.Parse(strings.TrimRight(strings.TrimSpace(publicURL), "/"))
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Path != "" {
		return nil, invalidf("ARKISM_PUBLIC_URL: give the public origin only, like https://arkism.example.com")
	}
	if u.Scheme != "https" && (u.Scheme != "http" || !httpguard.LoopbackHost(u.Host)) {
		return nil, invalidf("ARKISM_PUBLIC_URL must use https (plain http is accepted only for a loopback host)")
	}
	issuer := strings.ToLower(u.Scheme) + "://" + strings.ToLower(u.Host)
	s := &OAuthServer{Issuer: issuer, Resource: issuer + "/mcp", AuditToken: auditToken,
		register: newOAuthLimit(10, time.Minute), consent: newOAuthLimit(10, 6*time.Second),
		token: newOAuthLimit(60, time.Second), open: newOAuthLimit(10, 30*time.Second), poll: newOAuthLimit(60, time.Second),
		waiting: oauthWaitingRoom{items: map[string]*oauthWaiting{}}, now: time.Now}
	if _, err := rand.Read(s.key[:]); err != nil {
		return nil, ErrUnavailable
	}
	return s, nil
}

// Metadata is the RFC 8414 document.
func (o *OAuthServer) Metadata() map[string]any {
	return map[string]any{
		"issuer":                                         o.Issuer,
		"authorization_endpoint":                         o.Issuer + "/oauth/authorize",
		"token_endpoint":                                 o.Issuer + "/oauth/token",
		"registration_endpoint":                          o.Issuer + "/oauth/register",
		"revocation_endpoint":                            o.Issuer + "/oauth/revoke",
		"response_types_supported":                       []string{"code"},
		"response_modes_supported":                       []string{"query"},
		"grant_types_supported":                          []string{"authorization_code", "refresh_token"},
		"code_challenge_methods_supported":               []string{"S256"},
		"token_endpoint_auth_methods_supported":          []string{"none"},
		"revocation_endpoint_auth_methods_supported":     []string{"none"},
		"scopes_supported":                               []string{oauthScopeRead, oauthScopeWrite},
		"authorization_response_iss_parameter_supported": true,
		"client_id_metadata_document_supported":          false,
	}
}

// oauthRedirectURI accepts an absolute https URI, or http on a loopback host
// (a local client), without fragment or user info. The host is what the owner goes by when allowing a
// connection, so the whole URI is plain ASCII and the host a plain name or an IP address: a letter that
// only looks like another, or like the slash that ends the host, is refused. An international name is
// registered in its xn-- form.
func oauthRedirectURI(raw string) bool {
	if raw == "" || len(raw) > oauthRedirectMax || strings.IndexFunc(raw, func(r rune) bool { return r <= ' ' || r > '~' }) >= 0 {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.Fragment != "" || !oauthHostName.MatchString(u.Hostname()) && net.ParseIP(u.Hostname()) == nil {
		return false
	}
	switch u.Scheme {
	case "https":
		return true
	case "http":
		host := u.Hostname()
		ip := net.ParseIP(host)
		return strings.EqualFold(host, "localhost") || ip != nil && ip.IsLoopback()
	}
	return false
}

func loopbackRedirectHost(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.Scheme == "http"
}

// oauthScopeAccess reads a requested scope. Write implies read; an empty scope
// asks for read. ok is false for any other scope value.
func oauthScopeAccess(scope string) (string, bool) {
	access := "read"
	for _, s := range strings.Fields(scope) {
		switch s {
		case oauthScopeRead:
		case oauthScopeWrite:
			access = "write"
		default:
			return "", false
		}
	}
	return access, true
}

func oauthScopeOf(access string) string {
	if access == "write" {
		return oauthScopeRead + " " + oauthScopeWrite
	}
	return oauthScopeRead
}

func oauthS256(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func oauthDigest(secret string) [32]byte { return sha256.Sum256([]byte(secret)) }

func oauthRandom() (string, error) {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", ErrUnavailable
	}
	return base64.RawURLEncoding.EncodeToString(b[:]), nil
}

// oauthError answers the token, registration and revocation endpoints in the
// RFC 6749 5.2 shape. The description never carries a secret.
func oauthError(w http.ResponseWriter, status int, code, description string) {
	w.Header().Set("Cache-Control", "no-store")
	body := map[string]string{"error": code}
	if description != "" {
		body["error_description"] = description
	}
	writeJSON(w, status, body)
}

// oauthAudit writes one audit event under the given token. OAuth events are
// mandatory; a failed write is logged without any token.
func (s *Service) oauthAudit(ctx context.Context, token string, g OAuthGrant, actor, action string) {
	if token == "" || s.Repo == nil {
		slog.Warn("oauth audit event not stored: no credential", "action", action, "grant", g.ID)
		return
	}
	scope := Scope{WorkspaceID: g.WorkspaceID, ProjectID: g.ProjectID}
	ctx = ContextWithPostgresToken(ctx, token)
	err := s.Repo.Transaction(ctx, func(ctx context.Context, tx Tx) error { return audit(ctx, tx, scope, actor, action, g.ID) })
	if err != nil {
		slog.Warn("oauth audit event not stored", "action", action, "grant", g.ID, "error", captureErrorCode(err))
	}
}

func (s *Service) oauthStore() (OAuthStore, bool) {
	store, ok := s.Repo.(OAuthStore)
	return store, ok && s.OAuth != nil
}

// oauthOn wraps a route that exists only while OAuth is on.
func (s *Service) oauthOn(next func(http.ResponseWriter, *http.Request, *OAuthServer, OAuthStore)) func(http.ResponseWriter, *http.Request) {
	return func(w http.ResponseWriter, r *http.Request) {
		store, ok := s.oauthStore()
		if !ok {
			http.NotFound(w, r)
			return
		}
		next(w, r, s.OAuth, store)
	}
}

func oauthRoutes(mux routeRegistrar, s *Service) {
	mux.HandleFunc("GET /.well-known/oauth-authorization-server", s.oauthOn(func(w http.ResponseWriter, _ *http.Request, o *OAuthServer, _ OAuthStore) {
		w.Header().Set("Cache-Control", "max-age=300")
		writeJSON(w, http.StatusOK, o.Metadata())
	}))
	mux.HandleFunc("POST /oauth/register", s.oauthOn(s.oauthRegister))
	mux.HandleFunc("GET /oauth/authorize", s.oauthOn(s.oauthAuthorizePage))
	mux.HandleFunc("POST /oauth/authorize", s.oauthOn(s.oauthConsent))
	mux.HandleFunc("POST /oauth/token", s.oauthOn(s.oauthToken))
	mux.HandleFunc("POST /oauth/revoke", s.oauthOn(s.oauthRevokeToken))
	mux.HandleFunc("GET /v1/oauth/session", s.oauthOn(s.oauthSession))
	mux.HandleFunc("GET /v1/oauth/grants", s.oauthOn(s.oauthListGrants))
	mux.HandleFunc("POST /v1/oauth/grants/{id}/revoke", s.oauthOwnerRevoke)
	mux.HandleFunc("GET /v1/oauth/requests", s.oauthOn(s.oauthListRequests))
	mux.HandleFunc("POST /v1/oauth/requests/{id}/decide", s.oauthDecideRequest)
}

type oauthRegistration struct {
	RedirectURIs            []string `json:"redirect_uris"`
	ClientName              string   `json:"client_name"`
	TokenEndpointAuthMethod string   `json:"token_endpoint_auth_method"`
	GrantTypes              []string `json:"grant_types"`
	ResponseTypes           []string `json:"response_types"`
}

// validate checks the registration and returns the RFC 7591 error code with the field at fault.
// Every client is public: one that asks for a client secret is registered with
// token_endpoint_auth_method none instead (RFC 7591 3.2.1 lets the server replace a value and answer
// what it registered), so it is given no secret and PKCE guards its codes as for any other client.
func (in *oauthRegistration) validate() (code, problem string) {
	if len(in.RedirectURIs) == 0 || len(in.RedirectURIs) > 8 || slices.ContainsFunc(in.RedirectURIs, func(u string) bool { return !oauthRedirectURI(u) }) {
		return "invalid_redirect_uri", "redirect_uris needs 1 to 8 addresses, each https, or http on a loopback host, in plain ASCII (an international host as xn--) and without a fragment"
	}
	in.ClientName = strings.TrimSpace(in.ClientName)
	if in.ClientName == "" {
		in.ClientName = "Unnamed client"
	}
	if len([]rune(in.ClientName)) > 120 || containsSecret(in.ClientName) || strings.IndexFunc(in.ClientName, func(r rune) bool { return r < 0x20 }) >= 0 {
		return "invalid_client_metadata", "client_name must be at most 120 plain characters and hold no secret"
	}
	if !slices.Contains([]string{"", "none", "client_secret_post", "client_secret_basic"}, in.TokenEndpointAuthMethod) {
		return "invalid_client_metadata", "token_endpoint_auth_method must be none: every client here is public and uses PKCE"
	}
	if slices.ContainsFunc(in.GrantTypes, func(g string) bool { return g != "authorization_code" && g != "refresh_token" }) {
		return "invalid_client_metadata", "grant_types may hold only authorization_code and refresh_token"
	}
	if slices.ContainsFunc(in.ResponseTypes, func(t string) bool { return t != "code" }) {
		return "invalid_client_metadata", "response_types may hold only code"
	}
	return "", ""
}

func (s *Service) oauthRegister(w http.ResponseWriter, r *http.Request, o *OAuthServer, store OAuthStore) {
	var in oauthRegistration
	r.Body = http.MaxBytesReader(w, r.Body, oauthFormMax)
	if json.NewDecoder(r.Body).Decode(&in) != nil {
		oauthError(w, http.StatusBadRequest, "invalid_client_metadata", "the body must be a JSON object")
		return
	}
	if code, problem := in.validate(); code != "" {
		oauthError(w, http.StatusBadRequest, code, problem)
		return
	}
	if !o.register.allow(r, o.now()) {
		w.Header().Set("Retry-After", "60")
		oauthError(w, http.StatusTooManyRequests, "temporarily_unavailable", "too many registrations; retry later")
		return
	}
	// A client id is public. It is plain hex so audit events may name it (a
	// random base64 string would read as a secret and be refused).
	id := "mcp-" + ID()
	err := store.RegisterOAuthClient(r.Context(), OAuthClient{ID: id, Name: in.ClientName, RedirectURIs: in.RedirectURIs}, oauthMaxClients)
	if errors.Is(err, errOAuthClientLimit) {
		oauthError(w, http.StatusTooManyRequests, "temporarily_unavailable", "too many registered clients")
		return
	}
	if err != nil {
		oauthError(w, http.StatusServiceUnavailable, "temporarily_unavailable", "")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusCreated, map[string]any{
		"client_id": id, "client_id_issued_at": o.now().Unix(), "client_name": in.ClientName, "redirect_uris": in.RedirectURIs,
		"token_endpoint_auth_method": "none", "grant_types": []string{"authorization_code", "refresh_token"}, "response_types": []string{"code"},
	})
}

// oauthRequest is one validated authorization request. It travels through
// the consent form signed, so the POST never trusts a re-sent parameter.
type oauthRequest struct {
	ClientID    string `json:"c"`
	RedirectURI string `json:"r"`
	State       string `json:"s"`
	Challenge   string `json:"p"`
	Resource    string `json:"a"`
	Access      string `json:"x"` // the most the client asked for
	Nonce       string `json:"n"` // matches the CSRF cookie
	Waiting     string `json:"w"` // the request the app can answer (oauth_requests.go), "" when there is none
	Expires     int64  `json:"e"`
}

func (o *OAuthServer) sign(req oauthRequest) string {
	raw, _ := json.Marshal(req)
	mac := hmac.New(sha256.New, o.key[:])
	mac.Write(raw)
	return base64.RawURLEncoding.EncodeToString(raw) + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func (o *OAuthServer) verify(signed string) (oauthRequest, bool) {
	var req oauthRequest
	body, sig, ok := strings.Cut(signed, ".")
	raw, err1 := base64.RawURLEncoding.DecodeString(body)
	got, err2 := base64.RawURLEncoding.DecodeString(sig)
	if !ok || err1 != nil || err2 != nil {
		return req, false
	}
	mac := hmac.New(sha256.New, o.key[:])
	mac.Write(raw)
	if !hmac.Equal(got, mac.Sum(nil)) || json.Unmarshal(raw, &req) != nil || o.now().Unix() > req.Expires {
		return oauthRequest{}, false
	}
	return req, true
}

// redirectError sends an error back to the client's validated redirect URI.
func (o *OAuthServer) redirectError(w http.ResponseWriter, r *http.Request, redirect, state, code string) {
	http.Redirect(w, r, oauthCallback(redirect, url.Values{"error": {code}, "state": {state}, "iss": {o.Issuer}}), http.StatusFound)
}

// oauthCallback appends the answer to a registered redirect URI, keeping its own query.
func oauthCallback(redirect string, values url.Values) string {
	u, _ := url.Parse(redirect) // registered and validated
	q := u.Query()
	for k, v := range values {
		if len(v) > 0 && v[0] != "" {
			q.Set(k, v[0])
		}
	}
	u.RawQuery = q.Encode()
	return u.String()
}

// redirectCode sends an approved code back to the client.
func (o *OAuthServer) redirectCode(w http.ResponseWriter, r *http.Request, req oauthRequest, code string) {
	http.Redirect(w, r, oauthCallback(req.RedirectURI, url.Values{"code": {code}, "state": {req.State}, "iss": {o.Issuer}}), http.StatusSeeOther)
}

// parseAuthorize validates the client and redirect URI first: until both are
// known good, an error is shown on the page and never redirected (no open redirect).
func (o *OAuthServer) parseAuthorize(ctx context.Context, q url.Values, store OAuthStore, t consentText) (oauthRequest, OAuthClient, string, string) {
	req := oauthRequest{ClientID: q.Get("client_id"), RedirectURI: q.Get("redirect_uri"), State: q.Get("state"), Challenge: q.Get("code_challenge"), Resource: q.Get("resource")}
	if !oauthClientID.MatchString(req.ClientID) {
		return req, OAuthClient{}, "", t.UnknownClient
	}
	client, err := store.OAuthClientByID(ctx, req.ClientID)
	if err != nil {
		return req, client, "", t.UnknownClient
	}
	if !slices.Contains(client.RedirectURIs, req.RedirectURI) || !oauthRedirectURI(req.RedirectURI) { // the rules may be newer than the client
		return req, client, "", t.BadRedirect
	}
	return req, client, o.checkAuthorize(&req, q), ""
}

// checkAuthorize returns the OAuth error code for a bad request from a known client.
func (o *OAuthServer) checkAuthorize(req *oauthRequest, q url.Values) string {
	if q.Get("response_type") != "code" {
		return "unsupported_response_type"
	}
	if q.Get("code_challenge_method") != "S256" || !oauthChallenge.MatchString(req.Challenge) {
		return "invalid_request"
	}
	if req.Resource == "" {
		req.Resource = o.Resource
	}
	if strings.TrimRight(req.Resource, "/") != o.Resource {
		return "invalid_target"
	}
	req.Resource = o.Resource
	access, ok := oauthScopeAccess(q.Get("scope"))
	if !ok {
		return "invalid_scope"
	}
	req.Access = access
	if len(req.State) > 1024 {
		return "invalid_request"
	}
	return ""
}

func (s *Service) oauthAuthorizePage(w http.ResponseWriter, r *http.Request, o *OAuthServer, store OAuthStore) {
	if id := r.URL.Query().Get("request"); id != "" {
		s.oauthWaitPage(w, r, o, store, id)
		return
	}
	t := consentLanguage(r)
	req, client, code, problem := o.parseAuthorize(r.Context(), r.URL.Query(), store, t)
	if problem != "" {
		oauthPage(w, http.StatusBadRequest, consentView{Text: t, Problem: problem})
		return
	}
	if code != "" {
		o.redirectError(w, r, req.RedirectURI, req.State, code)
		return
	}
	named := Scope{WorkspaceID: r.URL.Query().Get("workspace_id"), ProjectID: r.URL.Query().Get("project_id")}
	if named != (Scope{}) {
		if named = oauthDefaultSpace(named); containsSecret(structuredText(named)) {
			named = Scope{}
		}
	}
	// Each address has its allowance, without a ceiling for all of them: the room is bounded itself, and a
	// ceiling is what a few addresses could use up to keep everybody else's requests out of the app.
	if address, now := oauthClientAddress(r), o.now(); o.open.each.allow(address, now) {
		req.Waiting = o.waiting.open(client, req, named, address, now)
	}
	o.consentForm(w, http.StatusOK, t, client, req, consentInput{scope: oauthDefaultSpace(named)}, "")
}

// oauthDefaultSpace is the space an address named, with default for a part it left out or got wrong.
func oauthDefaultSpace(s Scope) Scope {
	if !scopeName(s.WorkspaceID) {
		s.WorkspaceID = "default"
	}
	if !scopeName(s.ProjectID) {
		s.ProjectID = "default"
	}
	return s
}

// consentForm answers with the approval form under a fresh single-use nonce, filled with what in
// chose. After a problem it is the way to try again; the token has to be typed again.
func (o *OAuthServer) consentForm(w http.ResponseWriter, status int, t consentText, client OAuthClient, req oauthRequest, in consentInput, problem string) {
	nonce, err := oauthRandom()
	if err != nil {
		oauthPage(w, http.StatusServiceUnavailable, consentView{Text: t, Problem: t.NotStarted})
		return
	}
	req.Nonce, req.Expires = nonce, o.now().Add(oauthConsentTTL).Unix()
	waiting, ok := o.waiting.bind(req.Waiting, nonce, o.now())
	if !ok {
		req.Waiting = ""
	}
	http.SetCookie(w, oauthCookie(req.Waiting, nonce, int(oauthConsentTTL/time.Second)))
	view := newConsentView(t, client, req, o.sign(req))
	view.Waiting = waiting
	if view.Nonce, err = oauthRandom(); err != nil {
		view.Waiting = OAuthConnectRequest{} // no script, so no waiting: the token form still works
	}
	view.Problem, view.Access = problem, in.access
	if !containsSecret(structuredText(in.scope)) { // a token pasted into the wrong field is not shown
		view.Workspace, view.Project = in.scope.WorkspaceID, in.scope.ProjectID
	}
	oauthPage(w, status, view)
}

// consentInput is the owner's answer on the consent page.
type consentInput struct {
	req     oauthRequest
	token   string
	scope   Scope
	access  string
	approve bool
}

func (o *OAuthServer) readConsent(r *http.Request, t consentText) (consentInput, string) {
	var in consentInput
	if err := r.ParseForm(); err != nil {
		return in, t.Unreadable
	}
	req, ok := o.verify(r.PostForm.Get("request"))
	cookie, err := r.Cookie(oauthCookie(req.Waiting, "", 0).Name)
	if !ok || err != nil || req.Nonce == "" || !hmac.Equal([]byte(cookie.Value), []byte(req.Nonce)) {
		return in, t.Expired
	}
	in.req, in.approve = req, r.PostForm.Get("decision") == "approve"
	in.token = strings.TrimSpace(r.PostForm.Get("owner_token"))
	in.scope = Scope{WorkspaceID: strings.TrimSpace(r.PostForm.Get("workspace_id")), ProjectID: strings.TrimSpace(r.PostForm.Get("project_id"))}
	in.access = r.PostForm.Get("access")
	if in.access != "read" && (in.access != "write" || req.Access != "write") {
		in.access = "read"
	}
	return in, ""
}

func (s *Service) oauthConsent(w http.ResponseWriter, r *http.Request, o *OAuthServer, store OAuthStore) {
	t := consentLanguage(r)
	r.Body = http.MaxBytesReader(w, r.Body, oauthFormMax)
	in, problem := o.readConsent(r, t)
	if problem != "" {
		oauthPage(w, http.StatusBadRequest, consentView{Text: t, Problem: problem})
		return
	}
	if !in.approve {
		o.waiting.drop(in.req.Waiting)
		o.spendConsent(w, in.req.Waiting)
		o.redirectError(w, r, in.req.RedirectURI, in.req.State, "access_denied")
		return
	}
	code, status, problem := "", http.StatusTooManyRequests, t.TooMany
	if o.consent.allow(r, o.now()) {
		var err error
		if code, err = s.issueOAuthCode(r.Context(), store, in); err == nil {
			o.waiting.drop(in.req.Waiting)
			o.spendConsent(w, in.req.Waiting)
			o.redirectCode(w, r, in.req, code)
			return
		}
		status, problem = consentProblem(err, in, t)
	} else {
		w.Header().Set("Retry-After", "6")
	}
	client, err := store.OAuthClientByID(r.Context(), in.req.ClientID)
	if err != nil {
		o.spendConsent(w, in.req.Waiting)
		oauthPage(w, status, consentView{Text: t, Problem: problem})
		return
	}
	o.consentForm(w, status, t, client, in.req, in, problem)
}

// oauthCookie holds the nonce of one page. A page that waits for the app has a cookie of its own, named
// after its request, so two pages open in one browser do not end each other. Browsers keep Secure cookies
// on loopback http too.
func oauthCookie(waiting, nonce string, maxAge int) *http.Cookie {
	name := oauthCSRFCookie
	if waiting != "" {
		name += "_" + waiting
	}
	return &http.Cookie{Name: name, Value: nonce, Path: "/oauth/authorize", MaxAge: maxAge, HttpOnly: true, Secure: true, SameSite: http.SameSiteStrictMode}
}

// spendConsent drops the page's nonce: it is single use, so a second submit of the same page starts
// over. A form shown again carries a new one.
func (o *OAuthServer) spendConsent(w http.ResponseWriter, waiting string) {
	http.SetCookie(w, oauthCookie(waiting, "", -1))
}

func consentProblem(err error, in consentInput, t consentText) (int, string) {
	switch {
	case errors.Is(err, ErrInvalid) && in.token == "":
		return http.StatusBadRequest, t.Missing
	case errors.Is(err, ErrInvalid):
		return http.StatusBadRequest, t.BadScope
	case errors.Is(err, ErrDenied):
		return http.StatusForbidden, t.Refused
	}
	return http.StatusServiceUnavailable, t.NotRecorded
}

func (s *Service) issueOAuthCode(ctx context.Context, store OAuthStore, in consentInput) (string, error) {
	if len(in.token) > 4096 {
		return "", ErrDenied
	}
	if in.token == "" || !validScope(in.scope) || containsSecret(structuredText(in.scope)) {
		return "", ErrInvalid
	}
	code, err := oauthRandom()
	if err != nil {
		return "", err
	}
	ownerCtx := ContextWithPostgresToken(ctx, in.token)
	owner, err := store.IssueOAuthCode(ownerCtx, OAuthCode{CodeSHA256: oauthDigest(code), ClientID: in.req.ClientID, RedirectURI: in.req.RedirectURI,
		CodeChallenge: in.req.Challenge, Resource: in.req.Resource, Scope: in.scope, Access: in.access, TTL: oauthCodeTTL})
	if err != nil {
		return "", err
	}
	s.oauthAudit(ctx, in.token, OAuthGrant{ID: "client:" + in.req.ClientID, WorkspaceID: in.scope.WorkspaceID, ProjectID: in.scope.ProjectID}, owner, "oauth:approve")
	return code, nil
}

type oauthTokenAnswer struct {
	AccessToken  string `json:"access_token"`
	TokenType    string `json:"token_type"`
	ExpiresIn    int    `json:"expires_in"`
	RefreshToken string `json:"refresh_token"`
	Scope        string `json:"scope"`
}

func (s *Service) oauthToken(w http.ResponseWriter, r *http.Request, o *OAuthServer, store OAuthStore) {
	r.Body = http.MaxBytesReader(w, r.Body, oauthFormMax)
	if r.ParseForm() != nil {
		oauthError(w, http.StatusBadRequest, "invalid_request", "send application/x-www-form-urlencoded")
		return
	}
	f := r.PostForm
	if f.Get("resource") != "" && strings.TrimRight(f.Get("resource"), "/") != o.Resource {
		oauthError(w, http.StatusBadRequest, "invalid_target", "")
		return
	}
	if !o.token.allow(r, o.now()) {
		w.Header().Set("Retry-After", "1")
		oauthError(w, http.StatusTooManyRequests, "temporarily_unavailable", "")
		return
	}
	access, refresh, err := oauthRandomPair()
	if err != nil {
		oauthError(w, http.StatusServiceUnavailable, "temporarily_unavailable", "")
		return
	}
	var g OAuthGrant
	switch f.Get("grant_type") {
	case "authorization_code":
		g, err = s.redeemOAuthCode(r.Context(), o, store, f, access, refresh)
	case "refresh_token":
		g, err = s.refreshOAuth(r.Context(), o, store, f, access, refresh)
	default:
		oauthError(w, http.StatusBadRequest, "unsupported_grant_type", "")
		return
	}
	if err != nil {
		oauthTokenFailure(w, err)
		return
	}
	w.Header().Set("Pragma", "no-cache")
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, oauthTokenAnswer{AccessToken: access, TokenType: "Bearer", ExpiresIn: int(time.Until(g.AccessExpiresAt) / time.Second),
		RefreshToken: refresh, Scope: oauthScopeOf(g.Access)})
}

func oauthRandomPair() (string, string, error) {
	access, err := NewPrincipalToken()
	if err != nil {
		return "", "", err
	}
	refresh, err := oauthRandom()
	return access, refresh, err
}

func oauthTokenFailure(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrInvalid):
		oauthError(w, http.StatusBadRequest, "invalid_request", "")
	case errors.Is(err, ErrDenied), errors.Is(err, errOAuthReused):
		oauthError(w, http.StatusBadRequest, "invalid_grant", "")
	default:
		oauthError(w, http.StatusServiceUnavailable, "temporarily_unavailable", "")
	}
}

func (s *Service) redeemOAuthCode(ctx context.Context, o *OAuthServer, store OAuthStore, f url.Values, access, refresh string) (OAuthGrant, error) {
	code, verifier := f.Get("code"), f.Get("code_verifier")
	if code == "" || len(code) > 128 || !oauthVerifier.MatchString(verifier) || !oauthClientID.MatchString(f.Get("client_id")) || f.Get("redirect_uri") == "" {
		return OAuthGrant{}, ErrInvalid
	}
	g, err := store.RedeemOAuthCode(ctx, OAuthRedemption{CodeSHA256: oauthDigest(code), ClientID: f.Get("client_id"), RedirectURI: f.Get("redirect_uri"),
		CodeChallenge: oauthS256(verifier), Resource: o.Resource, GrantID: ID(), AccessSHA256: oauthDigest(access), AccessTTL: oauthAccessTTL,
		RefreshSHA256: oauthDigest(refresh), RefreshTTL: oauthRefreshTTL})
	if err != nil {
		return g, err
	}
	s.oauthAudit(ctx, access, g, "oauth:"+g.ID, "oauth:issue")
	return g, nil
}

func (s *Service) refreshOAuth(ctx context.Context, o *OAuthServer, store OAuthStore, f url.Values, access, refresh string) (OAuthGrant, error) {
	old := f.Get("refresh_token")
	if old == "" || len(old) > 128 || !oauthClientID.MatchString(f.Get("client_id")) {
		return OAuthGrant{}, ErrInvalid
	}
	if _, ok := oauthScopeAccess(f.Get("scope")); !ok {
		return OAuthGrant{}, ErrInvalid
	}
	resource := ""
	if f.Get("resource") != "" {
		resource = o.Resource
	}
	g, err := store.RefreshOAuthToken(ctx, OAuthRefresh{OldSHA256: oauthDigest(old), ClientID: f.Get("client_id"), Resource: resource,
		AccessSHA256: oauthDigest(access), AccessTTL: oauthAccessTTL, RefreshSHA256: oauthDigest(refresh), RefreshTTL: oauthRefreshTTL})
	if errors.Is(err, errOAuthReused) {
		s.oauthAudit(ctx, o.AuditToken, g, "oauth:"+g.ID, "oauth:revoke_reuse")
		return g, err
	}
	if err != nil {
		return g, err
	}
	s.oauthAudit(ctx, access, g, "oauth:"+g.ID, "oauth:refresh")
	return g, nil
}

// oauthRevokeToken is RFC 7009: it answers 200 whether or not the token was live.
func (s *Service) oauthRevokeToken(w http.ResponseWriter, r *http.Request, o *OAuthServer, store OAuthStore) {
	r.Body = http.MaxBytesReader(w, r.Body, oauthFormMax)
	if r.ParseForm() != nil || r.PostForm.Get("token") == "" || len(r.PostForm.Get("token")) > 128 || !oauthClientID.MatchString(r.PostForm.Get("client_id")) {
		oauthError(w, http.StatusBadRequest, "invalid_request", "")
		return
	}
	g, revoked, err := store.RevokeOAuthToken(r.Context(), oauthDigest(r.PostForm.Get("token")), r.PostForm.Get("client_id"))
	if err != nil {
		oauthError(w, http.StatusServiceUnavailable, "temporarily_unavailable", "")
		return
	}
	if revoked {
		s.oauthAudit(r.Context(), o.AuditToken, g, "oauth-client:"+r.PostForm.Get("client_id"), "oauth:revoke")
	}
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
}

// oauthSession tells the MCP endpoint which grant an access token belongs to,
// so it can check the audience and fix the space.
func (s *Service) oauthSession(w http.ResponseWriter, r *http.Request, o *OAuthServer, store OAuthStore) {
	token := bearer(r)
	if token == "" {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"code": "authentication_required"})
		return
	}
	g, err := store.OAuthTokenSession(ContextWithPostgresToken(r.Context(), token))
	if errors.Is(err, ErrDenied) {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"code": "invalid_token"})
		return
	}
	if err != nil {
		respond(w, nil, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{"grant_id": g.ID, "client_id": g.ClientID, "client_name": g.ClientName,
		"workspace_id": g.WorkspaceID, "project_id": g.ProjectID, "access": g.Access, "scope": oauthScopeOf(g.Access),
		"resource": g.Resource, "audience_ok": g.Resource == o.Resource, "expires_at": g.AccessExpiresAt.UTC()})
}

// OAuthGrantList is the owner's list of connected assistants in one space.
type OAuthGrantList struct {
	Items     []OAuthGrant `json:"items"`
	Authority string       `json:"authority"`
}

func (s *Service) oauthListGrants(w http.ResponseWriter, r *http.Request, _ *OAuthServer, store OAuthStore) {
	scope := projectScope(scopeQuery(r))
	items, err := store.ListOAuthGrants(ContextWithPostgresToken(r.Context(), bearer(r)), scope)
	if err != nil {
		respond(w, nil, err)
		return
	}
	respond(w, OAuthGrantList{Items: items, Authority: AuthorityDataOnly}, nil)
}

// OAuthGrantRevokeInput names the space of the grant to revoke.
type OAuthGrantRevokeInput struct {
	Scope Scope `json:"scope"`
}

// OAuthGrantRevokeResult says whether the grant was live until now.
type OAuthGrantRevokeResult struct {
	ID      string `json:"id"`
	Revoked bool   `json:"revoked"`
}

// oauthOwnerRevoke decodes before it looks for the OAuth server, like every
// JSON route: a malformed body is a 400 whether or not OAuth is on.
func (s *Service) oauthOwnerRevoke(w http.ResponseWriter, r *http.Request) {
	var in OAuthGrantRevokeInput
	if !decodeLimit(w, r, &in, 4<<10) {
		return
	}
	store, ok := s.oauthStore()
	if !ok {
		http.NotFound(w, r)
		return
	}
	id := r.PathValue("id")
	scope := projectScope(in.Scope)
	if len(id) != 32 || !validScope(scope) {
		respond(w, nil, ErrInvalid)
		return
	}
	token := bearer(r)
	changed, err := store.RevokeOAuthGrant(ContextWithPostgresToken(r.Context(), token), scope, id)
	if err != nil {
		respond(w, nil, err)
		return
	}
	if changed {
		actor := ""
		if a, ok := r.Context().Value(httpActorKey{}).(*httpActor); ok {
			actor = a.principal
		}
		s.oauthAudit(r.Context(), token, OAuthGrant{ID: id, WorkspaceID: scope.WorkspaceID, ProjectID: scope.ProjectID}, actor, "oauth:revoke")
	}
	respond(w, OAuthGrantRevokeResult{ID: id, Revoked: changed}, nil)
}
