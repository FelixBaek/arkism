package memory

import (
	"encoding/json"
	"fmt"
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"
)

func TestOAuthOffByDefault(t *testing.T) {
	f := newFixture(t)
	h := handler(f.svc, 5*time.Second)
	for _, c := range []struct{ method, path string }{
		{"GET", "/.well-known/oauth-authorization-server"}, {"POST", "/oauth/register"}, {"GET", "/oauth/authorize"},
		{"POST", "/oauth/token"}, {"POST", "/oauth/revoke"}, {"GET", "/v1/oauth/session"},
	} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(c.method, c.path, strings.NewReader("{}")))
		if w.Code != http.StatusNotFound {
			t.Fatalf("%s %s = %d without OAuth", c.method, c.path, w.Code)
		}
	}
}

func TestNewOAuthServerPublicURL(t *testing.T) {
	for raw, ok := range map[string]bool{
		"https://arkism.example.com": true, "https://Arkism.Example.com/": true, "http://127.0.0.1:8443": true, "http://localhost:9000": true,
		"http://arkism.example.com": false, "https://arkism.example.com/base": false, "https://u:p@arkism.example.com": false,
		"https://arkism.example.com?x=1": false, "": false, "ftp://arkism.example.com": false,
	} {
		o, err := NewOAuthServer(raw, "")
		if (err == nil) != ok {
			t.Fatalf("%q accepted=%v", raw, err == nil)
		}
		if ok && (o.Resource != o.Issuer+"/mcp" || strings.ToLower(o.Issuer) != o.Issuer) {
			t.Fatalf("%q -> %q %q", raw, o.Issuer, o.Resource)
		}
	}
}

func TestOAuthRegistrationRules(t *testing.T) {
	good := oauthRegistration{RedirectURIs: []string{"https://claude.ai/api/mcp/auth_callback", "http://127.0.0.1:33418/callback", "http://localhost/cb", "http://[::1]:9/cb",
		"https://xn--laude-0ye.example:8443/cb?x=%EA%B0%80", "https://192.0.2.7/cb"}, ClientName: "Claude"}
	if code, _ := good.validate(); code != "" {
		t.Fatal(code)
	}
	for _, uri := range []string{"http://claude.ai/cb", "https://claude.ai/cb#frag", "javascript:alert(1)", "myapp://cb", "https://user@claude.ai/cb", "/relative", "https://", "https://:443/cb",
		// hosts that look like another one, raw or percent-encoded, and an address that reads backwards
		"https://\u0441laude.ai/api/mcp/auth_callback", "https://%D1%81laude.ai/cb", "https://claude.ai\u2215api\u2215mcp.evil.example/cb",
		"https://claude.ai%E2%88%95api.evil.example/cb", "https://\u202eia.edualc.example/cb", "https://evil.example/\u202eia.edualc", "https://claude.ai\\.evil.example/cb", "https://claude_ai/cb"} {
		in := oauthRegistration{RedirectURIs: []string{uri}}
		if code, problem := in.validate(); code != "invalid_redirect_uri" || !strings.Contains(problem, "redirect_uris") {
			t.Fatal("accepted", uri, problem)
		}
	}
	// Each refusal names the field at fault.
	for field, in := range map[string]oauthRegistration{
		"token_endpoint_auth_method": {RedirectURIs: good.RedirectURIs, TokenEndpointAuthMethod: "private_key_jwt"},
		"grant_types":                {RedirectURIs: good.RedirectURIs, GrantTypes: []string{"client_credentials"}},
		"response_types":             {RedirectURIs: good.RedirectURIs, ResponseTypes: []string{"token"}},
		"client_name":                {RedirectURIs: good.RedirectURIs, ClientName: strings.Repeat("a", 121)},
	} {
		if code, problem := in.validate(); code != "invalid_client_metadata" || !strings.HasPrefix(problem, field+" ") {
			t.Fatal(field, code, problem)
		}
	}
}

// oauthHTTP drives memoryd's OAuth routes with a real database.
type oauthHTTP struct {
	t        *testing.T
	p        *Postgres
	h        http.Handler
	o        *OAuthServer
	owner    string
	clientID string
	redirect string
}

func newOAuthHTTP(t *testing.T) *oauthHTTP {
	t.Helper()
	pg := newOAuthPGFixture(t)
	f := newFixture(t)
	auth, err := NewPostgresAuthorizer(pg.p)
	if err != nil {
		t.Fatal(err)
	}
	o, err := NewOAuthServer("https://arkism.example.com", pg.agent)
	if err != nil {
		t.Fatal(err)
	}
	f.svc.Repo, f.svc.Auth, f.svc.OAuth = pg.p, auth, o
	return &oauthHTTP{t: t, p: pg.p, h: handler(f.svc, 10*time.Second), o: o, owner: pg.owner, redirect: "https://claude.ai/api/mcp/auth_callback"}
}

func (c *oauthHTTP) do(req *http.Request) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	c.h.ServeHTTP(w, req)
	return w
}

func (c *oauthHTTP) form(path string, v url.Values, cookie *http.Cookie) *httptest.ResponseRecorder {
	req := httptest.NewRequest("POST", path, strings.NewReader(v.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if cookie != nil {
		req.AddCookie(cookie)
	}
	return c.do(req)
}

func (c *oauthHTTP) register() {
	c.t.Helper()
	body := `{"client_name":"Claude","redirect_uris":["` + c.redirect + `"],"token_endpoint_auth_method":"none","grant_types":["authorization_code","refresh_token"]}`
	w := c.do(httptest.NewRequest("POST", "/oauth/register", strings.NewReader(body)))
	var out struct {
		ClientID string `json:"client_id"`
	}
	if w.Code != http.StatusCreated || json.Unmarshal(w.Body.Bytes(), &out) != nil || !oauthClientID.MatchString(out.ClientID) {
		c.t.Fatalf("register = %d %s", w.Code, w.Body)
	}
	c.clientID = out.ClientID
}

// A client that asks for a secret is registered as the public client it can only be here.
func TestPostgresOAuthRegistersSecretClientsAsPublic(t *testing.T) {
	c := newOAuthHTTP(t)
	for _, method := range []string{"client_secret_post", "client_secret_basic"} {
		w := c.do(httptest.NewRequest("POST", "/oauth/register", strings.NewReader(`{"redirect_uris":["`+c.redirect+`"],"token_endpoint_auth_method":"`+method+`"}`)))
		var out map[string]any
		if w.Code != http.StatusCreated || json.Unmarshal(w.Body.Bytes(), &out) != nil || out["token_endpoint_auth_method"] != "none" {
			t.Fatalf("%s = %d %s", method, w.Code, w.Body)
		}
		if _, secret := out["client_secret"]; secret {
			t.Fatal("a public client got a secret")
		}
	}
}

// A mistyped owner token, a bad space name and too many attempts show the form again with the reason,
// what was chosen and a fresh nonce; the page then works, and the used one does not.
func TestPostgresOAuthConsentCanBeTriedAgain(t *testing.T) {
	c := newOAuthHTTP(t)
	c.register()
	open := httptest.NewRequest("GET", c.authorizeURL(oauthS256(oauthHTTPVerifier), c.o.Resource, "arkism:read arkism:write"), nil)
	open.Header.Set("Accept-Language", "ko-KR,ko;q=0.9,en;q=0.8")
	page := c.do(open)
	if !strings.Contains(page.Body.String(), `<html lang="ko">`) || !strings.Contains(page.Body.String(), "주인 토큰") || strings.Contains(page.Body.String(), `role="alert"`) {
		t.Fatal(page.Body)
	}
	answer := func(token, project string) *httptest.ResponseRecorder {
		t.Helper()
		m := consentRequestField.FindStringSubmatch(page.Body.String())
		if m == nil || len(page.Result().Cookies()) != 1 {
			t.Fatalf("no form to answer: %s", page.Body)
		}
		old := page
		page = c.form("/oauth/authorize", url.Values{"request": {html.UnescapeString(m[1])}, "owner_token": {token}, "workspace_id": {scopeA.WorkspaceID},
			"project_id": {project}, "access": {"write"}, "decision": {"approve"}}, page.Result().Cookies()[0])
		if page.Code >= 400 && page.Result().Cookies()[0].Value == old.Result().Cookies()[0].Value {
			t.Fatal("the nonce was used twice")
		}
		return page
	}
	wrong := testPrincipalToken("mistyped")
	for _, try := range []struct {
		token, project, want string
		status               int
	}{
		{wrong, scopeA.ProjectID, consentEnglish.Refused, http.StatusForbidden},
		{"", scopeA.ProjectID, consentEnglish.Missing, http.StatusBadRequest},
		{c.owner, "bad/name", consentEnglish.BadScope, http.StatusBadRequest},
	} {
		w := answer(try.token, try.project)
		body := html.UnescapeString(w.Body.String())
		if w.Code != try.status || !strings.Contains(body, try.want) || !strings.Contains(body, `name="project_id" value="`+try.project+`"`) ||
			!strings.Contains(body, `value="write" checked`) || strings.Contains(body, `value="read" checked`) {
			t.Fatalf("%s = %d %s", try.want, w.Code, body)
		}
		if try.token != "" && strings.Contains(body, try.token) {
			t.Fatal("the page repeats the token")
		}
	}
	c.o.consent = newOAuthLimit(0, time.Hour)
	if w := answer(c.owner, scopeA.ProjectID); w.Code != http.StatusTooManyRequests || !strings.Contains(w.Body.String(), consentEnglish.TooMany) {
		t.Fatalf("limited = %d", w.Code)
	}
	c.o.consent = newOAuthLimit(10, time.Second)
	pasted, _ := oauthRandom() // the shape of a real token
	if w := answer(c.owner, pasted); w.Code != http.StatusBadRequest || strings.Contains(w.Body.String(), pasted) {
		t.Fatalf("a token typed as the space = %d, or shown", w.Code)
	}
	w := answer(c.owner, scopeA.ProjectID)
	loc, err := url.Parse(w.Header().Get("Location"))
	if w.Code != http.StatusSeeOther || err != nil || loc.Query().Get("state") != "st-1" {
		t.Fatalf("approve after the mistakes = %d %s", w.Code, w.Body)
	}
	if status, got := c.exchange(loc.Query().Get("code"), oauthHTTPVerifier, c.redirect, c.o.Resource); status != http.StatusOK || got.Scope != "arkism:read arkism:write" {
		t.Fatalf("exchange = %d %+v", status, got)
	}
}

func (c *oauthHTTP) authorizeURL(challenge, resource, scope string) string {
	q := url.Values{"response_type": {"code"}, "client_id": {c.clientID}, "redirect_uri": {c.redirect}, "state": {"st-1"},
		"code_challenge": {challenge}, "code_challenge_method": {"S256"}, "resource": {resource}, "scope": {scope}}
	return "/oauth/authorize?" + q.Encode()
}

var consentRequestField = regexp.MustCompile(`name="request" value="([^"]+)"`)

// consent opens the page and submits it; it returns the answer to the submit.
func (c *oauthHTTP) consent(verifier, token, access string) *httptest.ResponseRecorder {
	c.t.Helper()
	page := c.do(httptest.NewRequest("GET", c.authorizeURL(oauthS256(verifier), c.o.Resource, "arkism:read arkism:write"), nil))
	m := consentRequestField.FindStringSubmatch(page.Body.String())
	cookies := page.Result().Cookies()
	if page.Code != http.StatusOK || m == nil || len(cookies) != 1 || !cookies[0].HttpOnly || !cookies[0].Secure || cookies[0].SameSite != http.SameSiteStrictMode {
		c.t.Fatalf("consent page = %d %v", page.Code, cookies)
	}
	if csp := page.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "frame-ancestors 'none'") || page.Header().Get("X-Frame-Options") != "DENY" {
		c.t.Fatalf("consent page can be framed: %q", csp)
	}
	return c.form("/oauth/authorize", url.Values{"request": {html.UnescapeString(m[1])}, "owner_token": {token}, "workspace_id": {scopeA.WorkspaceID},
		"project_id": {scopeA.ProjectID}, "access": {access}, "decision": {"approve"}}, cookies[0])
}

func (c *oauthHTTP) approve(verifier, access string) string {
	c.t.Helper()
	w := c.consent(verifier, c.owner, access)
	loc, err := url.Parse(w.Header().Get("Location"))
	if w.Code != http.StatusSeeOther || err != nil || !strings.HasPrefix(loc.String(), c.redirect+"?") ||
		loc.Query().Get("state") != "st-1" || loc.Query().Get("iss") != c.o.Issuer || loc.Query().Get("code") == "" {
		c.t.Fatalf("approve = %d %q %s", w.Code, w.Header().Get("Location"), w.Body)
	}
	return loc.Query().Get("code")
}

type oauthTokens struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	ExpiresIn    int    `json:"expires_in"`
	Scope        string `json:"scope"`
	Error        string `json:"error"`
}

func (c *oauthHTTP) token(v url.Values) (int, oauthTokens) {
	c.t.Helper()
	w := c.form("/oauth/token", v, nil)
	var out oauthTokens
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		c.t.Fatal(w.Body)
	}
	if w.Code == http.StatusOK && w.Header().Get("Cache-Control") != "no-store" {
		c.t.Fatal("token answer may be cached")
	}
	return w.Code, out
}

func (c *oauthHTTP) exchange(code, verifier, redirect, resource string) (int, oauthTokens) {
	return c.token(url.Values{"grant_type": {"authorization_code"}, "code": {code}, "code_verifier": {verifier}, "client_id": {c.clientID},
		"redirect_uri": {redirect}, "resource": {resource}})
}

func (c *oauthHTTP) refresh(refresh string) (int, oauthTokens) {
	return c.token(url.Values{"grant_type": {"refresh_token"}, "refresh_token": {refresh}, "client_id": {c.clientID}, "resource": {c.o.Resource}})
}

func (c *oauthHTTP) session(access string) int {
	req := httptest.NewRequest("GET", "/v1/oauth/session", nil)
	req.Header.Set("Authorization", "Bearer "+access)
	return c.do(req).Code
}

// One address that floods registration and the token endpoint leaves the others working.
func TestPostgresOAuthLimitsCountByAddress(t *testing.T) {
	c := newOAuthHTTP(t)
	send := func(path, body, client string) int {
		req := httptest.NewRequest("POST", path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.RemoteAddr = "127.0.0.1:40000" // the MCP endpoint forwards from loopback
		req.Header.Set("X-Forwarded-For", client)
		return c.do(req).Code
	}
	registration := `{"client_name":"x","redirect_uris":["https://client.example/cb"]}`
	refresh := url.Values{"grant_type": {"refresh_token"}, "refresh_token": {"nobody"}, "client_id": {"mcp-" + strings.Repeat("0", 32)}}.Encode()
	flood := func(path, body string, n int) {
		t.Helper()
		last := 0
		for i := range n {
			last = send(path, body, fmt.Sprintf("10.9.9.%d, 203.0.113.7", i)) // a client may write anything to the left
		}
		if last != http.StatusTooManyRequests {
			t.Fatalf("%s: the flooding address was not limited: %d", path, last)
		}
	}
	flood("/oauth/register", registration, 12)
	flood("/oauth/token", refresh, 70)
	if code := send("/oauth/register", registration, "203.0.113.8"); code != http.StatusCreated {
		t.Fatalf("registration from another address = %d", code)
	}
	if code := send("/oauth/token", refresh, "203.0.113.8"); code != http.StatusBadRequest {
		t.Fatalf("refresh from another address = %d", code)
	}
	for range 12 { // refused before it costs anything
		if code := send("/oauth/register", `{"redirect_uris":["http://evil.example/cb"]}`, "203.0.113.9"); code != http.StatusBadRequest {
			t.Fatalf("malformed registration = %d", code)
		}
	}
	if code := send("/oauth/register", registration, "203.0.113.9"); code != http.StatusCreated {
		t.Fatalf("a malformed request used the allowance: %d", code)
	}
	a, b := httptest.NewRequest("POST", "/", nil), httptest.NewRequest("POST", "/", nil)
	a.RemoteAddr, b.RemoteAddr = "[2001:db8:1:2::1]:1", "[2001:db8:1:2:ffff::9]:1"
	if oauthClientAddress(a) != oauthClientAddress(b) {
		t.Fatal("one IPv6 network counts as many clients")
	}
}

func TestOAuthClientBehindAProxyIsNotItsProxy(t *testing.T) {
	for _, tc := range []struct{ peer, hops, want string }{
		{"127.0.0.1:1", "203.0.113.7", "203.0.113.7"},
		{"127.0.0.1:1", "198.51.100.1, 203.0.113.7, 172.18.0.1", "203.0.113.7"}, // the proxy on the host, seen from the container network's gateway
		{"127.0.0.1:1", "203.0.113.7, 172.18.0.1, 127.0.0.1", "203.0.113.7"},
		{"127.0.0.1:1", "192.168.0.9, 172.18.0.1", "172.18.0.1"},
		{"127.0.0.1:1", "", "127.0.0.1"},
		{"198.51.100.2:1", "203.0.113.7", "198.51.100.2"}, // straight from the internet: the header is its own word
	} {
		r := httptest.NewRequest("POST", "/", nil)
		r.RemoteAddr = tc.peer
		r.Header.Set("X-Forwarded-For", tc.hops)
		if got := oauthClientAddress(r); got != tc.want {
			t.Errorf("peer %s, hops %q: counted as %s, want %s", tc.peer, tc.hops, got, tc.want)
		}
	}
}

func TestOAuthLimitHasACeilingForAllAddresses(t *testing.T) {
	l, now, allowed := newOAuthLimit(2, time.Hour), time.Now(), 0
	for i := range 100 {
		r := httptest.NewRequest("POST", "/", nil)
		r.RemoteAddr = fmt.Sprintf("198.51.100.%d:1", i)
		if l.allow(r, now) {
			allowed++
		}
	}
	if allowed != 2*oauthGlobalFactor {
		t.Fatalf("%d requests passed the ceiling of %d", allowed, 2*oauthGlobalFactor)
	}
}

const oauthHTTPVerifier = "http-verifier-0123456789-0123456789-0123456789"

// Discovery, registration, consent with PKCE, the token, its session, refresh
// with rotation, reuse revoking the family, and the owner's list and revoke.
func TestPostgresOAuthHTTPFlow(t *testing.T) {
	c := newOAuthHTTP(t)
	meta := c.do(httptest.NewRequest("GET", "/.well-known/oauth-authorization-server", nil))
	var m map[string]any
	if meta.Code != 200 || json.Unmarshal(meta.Body.Bytes(), &m) != nil || m["issuer"] != c.o.Issuer || m["registration_endpoint"] != c.o.Issuer+"/oauth/register" ||
		!strings.Contains(meta.Body.String(), `"code_challenge_methods_supported":["S256"]`) {
		t.Fatalf("metadata = %d %s", meta.Code, meta.Body)
	}
	c.register()
	code := c.approve(oauthHTTPVerifier, "read")
	if status, out := c.exchange(code, oauthHTTPVerifier+"-wrong", c.redirect, c.o.Resource); status != 400 || out.Error != "invalid_grant" {
		t.Fatalf("bad verifier = %d %+v", status, out)
	}
	code = c.approve(oauthHTTPVerifier, "read")
	if status, out := c.exchange(code, oauthHTTPVerifier, "https://claude.ai/other", c.o.Resource); status != 400 || out.Error != "invalid_grant" {
		t.Fatalf("wrong redirect = %d %+v", status, out)
	}
	code = c.approve(oauthHTTPVerifier, "read")
	if status, out := c.exchange(code, oauthHTTPVerifier, c.redirect, "https://other.example.com/mcp"); status != 400 || out.Error != "invalid_target" {
		t.Fatalf("wrong resource = %d %+v", status, out)
	}
	status, first := c.exchange(code, oauthHTTPVerifier, c.redirect, c.o.Resource)
	if status != 200 || first.AccessToken == "" || first.RefreshToken == "" || first.Scope != "arkism:read" || first.ExpiresIn < 3500 || first.ExpiresIn > 3600 {
		t.Fatalf("exchange = %d %+v", status, first)
	}
	if c.session(first.AccessToken) != 200 || c.session(c.owner) != 401 {
		t.Fatal("session does not tell an OAuth token from the owner token")
	}
	status, second := c.refresh(first.RefreshToken)
	if status != 200 || second.AccessToken == first.AccessToken || second.RefreshToken == first.RefreshToken || c.session(first.AccessToken) != 401 || c.session(second.AccessToken) != 200 {
		t.Fatalf("refresh = %d %+v", status, second)
	}
	if status, out := c.refresh(first.RefreshToken); status != 400 || out.Error != "invalid_grant" || c.session(second.AccessToken) != 401 {
		t.Fatalf("reuse = %d %+v", status, out)
	}
	oauthOwnerAndClientRevoke(t, c)
	kinds := map[string]bool{}
	for _, r := range pgCollection(t, c.p, "audit_events") {
		kinds[r.Kind] = true
	}
	for _, k := range []string{"oauth:approve", "oauth:issue", "oauth:refresh", "oauth:revoke_reuse", "oauth:revoke"} {
		if !kinds[k] {
			t.Fatal("no audit event", k, kinds)
		}
	}
}

// oauthOwnerAndClientRevoke: the owner lists and revokes a grant through the
// API, and a client revokes its own token (RFC 7009).
func oauthOwnerAndClientRevoke(t *testing.T, c *oauthHTTP) {
	_, third := c.exchange(c.approve(oauthHTTPVerifier, "write"), oauthHTTPVerifier, c.redirect, c.o.Resource)
	if third.Scope != "arkism:read arkism:write" {
		t.Fatalf("write scope = %+v", third)
	}
	list := httptest.NewRequest("GET", "/v1/oauth/grants?workspace_id="+scopeA.WorkspaceID+"&project_id="+scopeA.ProjectID, nil)
	list.Header.Set("Authorization", "Bearer "+c.owner)
	var grants OAuthGrantList
	if w := c.do(list); w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &grants) != nil || len(grants.Items) != 2 {
		t.Fatalf("list = %d %s", w.Code, w.Body)
	}
	live := grants.Items[0]
	revoke := httptest.NewRequest("POST", "/v1/oauth/grants/"+live.ID+"/revoke", strings.NewReader(`{"scope":{"workspace_id":"`+scopeA.WorkspaceID+`","project_id":"`+scopeA.ProjectID+`"}}`))
	revoke.Header.Set("Authorization", "Bearer "+c.owner)
	if w := c.do(revoke); w.Code != 200 || !strings.Contains(w.Body.String(), `"revoked":true`) || c.session(third.AccessToken) != 401 {
		t.Fatalf("owner revoke = %d %s", w.Code, w.Body)
	}
	// RFC 7009 on a fresh grant.
	_, fourth := c.exchange(c.approve(oauthHTTPVerifier, "read"), oauthHTTPVerifier, c.redirect, c.o.Resource)
	if w := c.form("/oauth/revoke", url.Values{"token": {fourth.RefreshToken}, "client_id": {c.clientID}}, nil); w.Code != 200 || c.session(fourth.AccessToken) != 401 {
		t.Fatalf("client revoke = %d", w.Code)
	}
}

// Before the client and redirect URI are known good, errors stay on the page.
func TestPostgresOAuthAuthorizeErrors(t *testing.T) {
	c := newOAuthHTTP(t)
	c.register()
	challenge := oauthS256(oauthHTTPVerifier)
	unknown := strings.Replace(c.authorizeURL(challenge, c.o.Resource, ""), c.clientID, "client_unknown_abcdefghijkl", 1)
	if w := c.do(httptest.NewRequest("GET", unknown, nil)); w.Code != 400 || w.Header().Get("Location") != "" {
		t.Fatalf("unknown client = %d %q", w.Code, w.Header().Get("Location"))
	}
	evil := strings.Replace(c.authorizeURL(challenge, c.o.Resource, ""), url.QueryEscape(c.redirect), url.QueryEscape("https://evil.example/cb"), 1)
	if w := c.do(httptest.NewRequest("GET", evil, nil)); w.Code != 400 || w.Header().Get("Location") != "" {
		t.Fatalf("open redirect = %d %q", w.Code, w.Header().Get("Location"))
	}
	for target, want := range map[string]string{
		c.authorizeURL(challenge, "https://other.example.com/mcp", ""):                   "invalid_target",
		c.authorizeURL(challenge, c.o.Resource, "admin"):                                 "invalid_scope",
		c.authorizeURL("short", c.o.Resource, ""):                                        "invalid_request",
		strings.Replace(c.authorizeURL(challenge, c.o.Resource, ""), "S256", "plain", 1): "invalid_request",
	} {
		w := c.do(httptest.NewRequest("GET", target, nil))
		loc, _ := url.Parse(w.Header().Get("Location"))
		if w.Code != http.StatusFound || loc == nil || loc.Query().Get("error") != want || loc.Query().Get("state") != "st-1" {
			t.Fatalf("%s = %d %q", want, w.Code, w.Header().Get("Location"))
		}
	}
	// The wrong token, a missing CSRF cookie and a deny.
	if w := c.consent(oauthHTTPVerifier, testPrincipalToken("not-the-owner"), "read"); w.Code != http.StatusForbidden {
		t.Fatalf("wrong owner token = %d", w.Code)
	}
	page := c.do(httptest.NewRequest("GET", c.authorizeURL(challenge, c.o.Resource, ""), nil))
	m := consentRequestField.FindStringSubmatch(page.Body.String())
	v := url.Values{"request": {html.UnescapeString(m[1])}, "owner_token": {c.owner}, "workspace_id": {scopeA.WorkspaceID}, "project_id": {scopeA.ProjectID}, "decision": {"approve"}}
	if w := c.form("/oauth/authorize", v, nil); w.Code != 400 || w.Header().Get("Location") != "" {
		t.Fatalf("missing CSRF cookie = %d", w.Code)
	}
	v.Set("decision", "deny")
	if w := c.form("/oauth/authorize", v, page.Result().Cookies()[0]); w.Code != http.StatusFound || !strings.Contains(w.Header().Get("Location"), "error=access_denied") {
		t.Fatalf("deny = %d %q", w.Code, w.Header().Get("Location"))
	}
}
