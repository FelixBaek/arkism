package memory

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

// oauthPage is one open consent page: the browser's cookie and the request the page waits on.
type oauthOpenPage struct {
	body, id string
	cookie   *http.Cookie
}

func (c *oauthHTTP) open(scope string) oauthOpenPage {
	c.t.Helper()
	w := c.do(httptest.NewRequest("GET", c.authorizeURL(oauthS256(oauthHTTPVerifier), c.o.Resource, scope), nil))
	if w.Code != http.StatusOK || len(w.Result().Cookies()) != 1 {
		c.t.Fatalf("consent page = %d", w.Code)
	}
	p := oauthOpenPage{body: w.Body.String(), cookie: w.Result().Cookies()[0]}
	if _, rest, ok := strings.Cut(p.body, `data-wait="/oauth/authorize?request=`); ok {
		p.id, _, _ = strings.Cut(rest, `"`)
	}
	return p
}

// wait loads the page of an open request with the given browser; poll asks only for the state.
func (c *oauthHTTP) wait(p oauthOpenPage, cookie *http.Cookie, poll string) *httptest.ResponseRecorder {
	req := httptest.NewRequest("GET", "/oauth/authorize?request="+p.id+poll, nil)
	if cookie != nil {
		req.AddCookie(cookie)
	}
	return c.do(req)
}

func (c *oauthHTTP) state(p oauthOpenPage, cookie *http.Cookie) string {
	c.t.Helper()
	var out struct{ State string }
	if w := c.wait(p, cookie, "&poll=1"); w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &out) != nil || strings.Contains(w.Body.String(), "code") {
		c.t.Fatalf("poll = %d %s", w.Code, w.Body)
	}
	return out.State
}

func (c *oauthHTTP) requests(token string, s Scope) (int, []OAuthConnectRequest) {
	c.t.Helper()
	req := httptest.NewRequest("GET", "/v1/oauth/requests?workspace_id="+s.WorkspaceID+"&project_id="+s.ProjectID, nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w := c.do(req)
	var out OAuthConnectRequestList
	if w.Code == 200 && json.Unmarshal(w.Body.Bytes(), &out) != nil {
		c.t.Fatal(w.Body)
	}
	return w.Code, out.Items
}

func (c *oauthHTTP) decide(token, id, decision, access string) int {
	body, _ := json.Marshal(OAuthConnectDecisionInput{Scope: projectScope(scopeA), Decision: decision, Access: access})
	req := httptest.NewRequest("POST", "/v1/oauth/requests/"+id+"/decide", strings.NewReader(string(body)))
	req.Header.Set("Authorization", "Bearer "+token)
	return c.do(req).Code
}

// callback checks that the page sent the browser to the client and returns what it carried.
func (c *oauthHTTP) callback(w *httptest.ResponseRecorder) url.Values {
	c.t.Helper()
	loc, err := url.Parse(w.Header().Get("Location"))
	if err != nil || !strings.HasPrefix(loc.String(), c.redirect+"?") || loc.Query().Get("state") != "st-1" || loc.Query().Get("iss") != c.o.Issuer {
		c.t.Fatalf("callback = %d %q %s", w.Code, w.Header().Get("Location"), w.Body)
	}
	return loc.Query()
}

func TestOAuthRequestRoutesNeedAToken(t *testing.T) {
	f := newFixture(t)
	h := handler(f.svc, 5*time.Second)
	for _, r := range []*http.Request{
		httptest.NewRequest("GET", "/v1/oauth/requests?workspace_id=a&project_id=b", nil),
		httptest.NewRequest("POST", "/v1/oauth/requests/x/decide", strings.NewReader(`{"scope":{"workspace_id":"a","project_id":"b"},"decision":"deny"}`)),
	} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("%s without a token = %d", r.URL.Path, w.Code)
		}
	}
}

// The owner allows a waiting request in the app: the page shows the number the app shows, only its own
// browser gets the code, once, and the grant is what was picked.
// The page loads again when its person reloads it or comes back to a tab the phone had thrown away.
func TestPostgresOAuthPageLoadedAgainWaitsForTheSameAnswer(t *testing.T) {
	c := newOAuthHTTP(t)
	c.register()
	p := c.open("arkism:read")
	_, items := c.requests(c.owner, scopeA)
	again := c.wait(p, p.cookie, "")
	cookies := again.Result().Cookies()
	if len(items) != 1 || again.Code != 200 || len(cookies) != 1 || !strings.Contains(again.Body.String(), items[0].Number) ||
		!strings.Contains(again.Body.String(), `data-wait="/oauth/authorize?request=`+p.id) {
		t.Fatalf("the page loaded again = %d %s", again.Code, again.Body)
	}
	if status := c.decide(c.owner, p.id, "approve", ""); status != 200 {
		t.Fatalf("allow = %d", status)
	}
	if q := c.callback(c.wait(p, cookies[0], "")); q.Get("code") == "" {
		t.Fatalf("the page loaded again got no answer: %v", q)
	}
}

func TestPostgresOAuthAllowedInTheApp(t *testing.T) {
	c := newOAuthHTTP(t)
	c.register()
	p := c.open("arkism:read arkism:write")
	code, items := c.requests(c.owner, scopeA)
	if code != 200 || len(items) != 1 {
		t.Fatalf("requests = %d %+v", code, items)
	}
	got := items[0]
	if got.ID != p.id || len(got.Number) != 7 || !strings.Contains(p.body, `<div class="number">`+got.Number+`</div>`) ||
		got.ClientName != "Claude" || got.RedirectHost != "claude.ai" || got.RedirectURI != c.redirect || got.Loopback || got.Access != "write" ||
		got.WorkspaceID != "" || got.ExpiresAt.Sub(got.CreatedAt) != 10*time.Minute {
		t.Fatalf("request = %+v", got)
	}
	agent := c.o.AuditToken // the fixture's agent holds every action, but it is no person
	if status, _ := c.requests(agent, scopeA); status != http.StatusForbidden {
		t.Fatalf("an agent lists the requests: %d", status)
	}
	if status := c.decide(agent, p.id, "approve", "write"); status != http.StatusForbidden || c.state(p, p.cookie) != "waiting" {
		t.Fatalf("an agent approved: %d", status)
	}
	other := &http.Cookie{Name: oauthCSRFCookie, Value: "another-browser"}
	if status := c.decide(c.owner, p.id, "approve", "write"); status != 200 {
		t.Fatalf("allow = %d", status)
	}
	if again := c.decide(c.owner, p.id, "deny", ""); again != http.StatusNotFound {
		t.Fatalf("a second answer = %d", again)
	}
	if _, left := c.requests(c.owner, scopeA); len(left) != 0 {
		t.Fatalf("an answered request still waits: %+v", left)
	}
	for name, cookie := range map[string]*http.Cookie{"another browser": other, "no cookie": nil} {
		if w := c.wait(p, cookie, ""); w.Code != 400 || w.Header().Get("Location") != "" || c.state(p, cookie) != "ended" {
			t.Fatalf("%s = %d %q", name, w.Code, w.Header().Get("Location"))
		}
	}
	if c.state(p, p.cookie) != "answered" {
		t.Fatal("the page is not told of the answer")
	}
	q := c.callback(c.wait(p, p.cookie, ""))
	if w := c.wait(p, p.cookie, ""); w.Code != 400 || w.Header().Get("Location") != "" {
		t.Fatalf("the code left twice: %d", w.Code)
	}
	if status, out := c.exchange(q.Get("code"), oauthHTTPVerifier, c.redirect, c.o.Resource); status != 200 || out.Scope != "arkism:read arkism:write" {
		t.Fatalf("exchange = %d %+v", status, out)
	}
	if !oauthAudited(t, c, "oauth:approve") {
		t.Fatal("the approval left no audit event")
	}
}

func oauthAudited(t *testing.T, c *oauthHTTP, kind string) bool {
	t.Helper()
	for _, r := range pgCollection(t, c.p, "audit_events") {
		if r.Kind == kind {
			return true
		}
	}
	return false
}

func TestPostgresOAuthRefusedInTheAppAndCancelledOnThePage(t *testing.T) {
	c := newOAuthHTTP(t)
	c.register()
	p := c.open("arkism:read")
	if status := c.decide(c.owner, p.id, "deny", ""); status != 200 {
		t.Fatalf("refuse = %d", status)
	}
	if q := c.callback(c.wait(p, p.cookie, "")); q.Get("error") != "access_denied" || q.Get("code") != "" {
		t.Fatalf("refused = %v", q)
	}
	if !oauthAudited(t, c, "oauth:deny") {
		t.Fatal("the refusal left no audit event")
	}
	// Cancelled on the page: nothing is left for the app to allow.
	p = c.open("arkism:read")
	m := consentRequestField.FindStringSubmatch(p.body)
	w := c.form("/oauth/authorize", url.Values{"request": {strings.ReplaceAll(m[1], "&#43;", "+")}, "decision": {"deny"}}, p.cookie)
	if q := c.callback(w); q.Get("error") != "access_denied" {
		t.Fatalf("cancelled = %v", q)
	}
	if status := c.decide(c.owner, p.id, "approve", ""); status != http.StatusNotFound {
		t.Fatalf("a cancelled request was allowed: %d", status)
	}
}

// A request never gives more than the assistant asked for, ends after ten minutes, belongs to the space
// its address names, and waits again when the approval could not be stored.
func TestPostgresOAuthRequestRules(t *testing.T) {
	c := newOAuthHTTP(t)
	c.register()
	p := c.open("arkism:read")
	if status := c.decide(c.owner, p.id, "approve", "admin"); status != http.StatusBadRequest {
		t.Fatalf("unknown access = %d", status)
	}
	if status := c.decide(c.owner, p.id, "approve", "write"); status != 200 {
		t.Fatalf("allow = %d", status)
	}
	if _, out := c.exchange(c.callback(c.wait(p, p.cookie, "")).Get("code"), oauthHTTPVerifier, c.redirect, c.o.Resource); out.Scope != "arkism:read" {
		t.Fatalf("scope = %q for a read request", out.Scope)
	}

	named := c.authorizeURL(oauthS256(oauthHTTPVerifier), c.o.Resource, "") + "&workspace_id=" + scopeA.WorkspaceID + "&project_id=elsewhere"
	if w := c.do(httptest.NewRequest("GET", named, nil)); !strings.Contains(w.Body.String(), "elsewhere</bdi>") {
		t.Fatal("the page does not name the space")
	}
	if _, items := c.requests(c.owner, scopeA); len(items) != 0 {
		t.Fatalf("a request for another space is shown: %+v", items)
	}
	elsewhere := c.o.waiting.list(Scope{WorkspaceID: scopeA.WorkspaceID, ProjectID: "elsewhere"}, c.o.now())
	if len(elsewhere) != 1 || c.decide(c.owner, elsewhere[0].ID, "approve", "") != http.StatusNotFound {
		t.Fatalf("a request for another space was allowed here: %+v", elsewhere)
	}

	p = c.open("")
	client := c.o.waiting.items[p.id].req.ClientID
	c.o.waiting.items[p.id].req.ClientID = "mcp-" + ID() // gone from the table meanwhile
	if status := c.decide(c.owner, p.id, "approve", ""); status != http.StatusForbidden || c.state(p, p.cookie) != "waiting" {
		t.Fatalf("a failed approval = %d, %s", status, c.state(p, p.cookie))
	}
	c.o.waiting.items[p.id].req.ClientID = client
	real := c.o.now
	c.o.now = func() time.Time { return real().Add(oauthConsentTTL + time.Second) }
	if status := c.decide(c.owner, p.id, "approve", ""); status != http.StatusNotFound || c.state(p, p.cookie) != "ended" {
		t.Fatalf("an ended request = %d", status)
	}
}

// A wrong token on the page leaves the request waiting in the app; the right one ends it there.
func TestPostgresOAuthTokenFormAndAppShareTheRequest(t *testing.T) {
	c := newOAuthHTTP(t)
	c.register()
	p := c.open("arkism:read")
	send := func(page oauthOpenPage, token string) *httptest.ResponseRecorder {
		m := consentRequestField.FindStringSubmatch(page.body)
		return c.form("/oauth/authorize", url.Values{"request": {m[1]}, "owner_token": {token}, "workspace_id": {scopeA.WorkspaceID},
			"project_id": {scopeA.ProjectID}, "access": {"read"}, "decision": {"approve"}}, page.cookie)
	}
	w := send(p, testPrincipalToken("mistyped"))
	if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "request="+p.id) || !strings.Contains(w.Body.String(), "<details open>") {
		t.Fatalf("mistyped = %d", w.Code)
	}
	if c.state(p, p.cookie) != "ended" { // the page was drawn again under a new cookie
		t.Fatal("the used cookie still works")
	}
	p.body, p.cookie = w.Body.String(), w.Result().Cookies()[0]
	if c.state(p, p.cookie) != "waiting" {
		t.Fatal("a mistyped token ended the request")
	}
	if w := send(p, c.owner); c.callback(w).Get("code") == "" {
		t.Fatal("the token form does not work")
	}
	if status := c.decide(c.owner, p.id, "approve", ""); status != http.StatusNotFound {
		t.Fatalf("answered on the page, then in the app: %d", status)
	}
}

// Anyone can open the page: one address holds three requests, and past the total the page falls back to the token form.
func TestPostgresOAuthRequestFlood(t *testing.T) {
	c := newOAuthHTTP(t)
	c.register()
	c.o.open = newOAuthLimit(1000, time.Second)
	first := c.open("")
	for range oauthWaitingEach {
		c.open("")
	}
	if _, items := c.requests(c.owner, scopeA); len(items) != oauthWaitingEach || c.state(first, first.cookie) != "ended" {
		t.Fatalf("%d requests of one address", len(items))
	}
	for n := 0; len(c.o.waiting.items) < oauthWaitingMax; n++ {
		if c.o.waiting.open(OAuthClient{Name: "x"}, oauthRequest{RedirectURI: c.redirect}, Scope{}, "address-"+ID(), c.o.now()) == "" || n > oauthWaitingMax {
			t.Fatal("refused before the limit")
		}
	}
	r := httptest.NewRequest("GET", c.authorizeURL(oauthS256(oauthHTTPVerifier), c.o.Resource, ""), nil)
	r.RemoteAddr = "198.51.100.9:1"
	w := c.do(r)
	if body := w.Body.String(); w.Code != 200 || strings.Contains(body, `id="waiting"`) || strings.Contains(body, "<script") || !strings.Contains(body, consentEnglish.NoApp[:20]) || !strings.Contains(body, `name="owner_token"`) {
		t.Fatalf("past the limit = %d %s", w.Code, body)
	}
	// Opening pages is limited per address too.
	c.o.open = newOAuthLimit(0, time.Hour)
	if p := c.open(""); p.id != "" {
		t.Fatal("no limit on opening requests")
	}
	c.o.poll = newOAuthLimit(0, time.Hour)
	if w := c.wait(first, first.cookie, "&poll=1"); w.Code != http.StatusTooManyRequests {
		t.Fatalf("no limit on asking: %d", w.Code)
	}
}

func TestOAuthPageScriptIsBoundToItsNonce(t *testing.T) {
	w := httptest.NewRecorder()
	oauthPage(w, 200, consentView{Text: consentKorean, ClientName: "<b>x</b>", Host: "a.example", Request: "r", Nonce: "n0nce", Waiting: OAuthConnectRequest{ID: "abc", Number: "012 345"}})
	csp, body := w.Header().Get("Content-Security-Policy"), w.Body.String()
	if !strings.Contains(csp, "default-src 'none'") || !strings.Contains(csp, "script-src 'nonce-n0nce'") || !strings.Contains(body, `<script nonce="n0nce">`) ||
		strings.Contains(body, "<b>x") || !strings.Contains(body, "012 345") || strings.Contains(body, "<details open") {
		t.Fatalf("%s\n%s", csp, body)
	}
	w = httptest.NewRecorder()
	oauthPage(w, 400, consentView{Text: consentKorean, Problem: "x"})
	if strings.Contains(w.Header().Get("Content-Security-Policy"), "script-src") || strings.Contains(w.Body.String(), "<script") {
		t.Fatal("a page that does not wait may run a script")
	}
}

// In public mode the page and its polling work through the proxy; the owner's answer does not, whatever the token.
func TestPostgresOAuthAppAnswerStaysPrivateInPublicMode(t *testing.T) {
	c := newOAuthHTTP(t)
	c.register()
	proxies, err := ParseTrustedProxies("127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	f := newFixture(t)
	auth, err := NewPostgresAuthorizer(c.p)
	if err != nil {
		t.Fatal(err)
	}
	f.svc.Repo, f.svc.Auth, f.svc.OAuth, f.svc.Public = c.p, auth, c.o, &PublicMode{TrustedProxies: proxies}
	local, outside := c.h, handler(f.svc, 10*time.Second)
	c.h = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r = r.WithContext(context.Background())
		r.RemoteAddr = "127.0.0.1:40000"
		r.Header.Set("X-Forwarded-For", "203.0.113.7")
		r.Header.Set("X-Forwarded-Proto", "https")
		outside.ServeHTTP(w, r)
	})
	p := c.open("arkism:read")
	if c.state(p, p.cookie) != "waiting" {
		t.Fatal("the page cannot wait in public mode")
	}
	if status, _ := c.requests(c.owner, scopeA); status != http.StatusForbidden {
		t.Fatalf("the requests are listed to the internet: %d", status)
	}
	if status := c.decide(c.owner, p.id, "approve", ""); status != http.StatusForbidden {
		t.Fatalf("the owner token allowed a request from the internet: %d", status)
	}
	public := c.h
	c.h = local
	if status := c.decide(c.owner, p.id, "approve", ""); status != 200 {
		t.Fatalf("allowed at home = %d", status)
	}
	c.h = public
	if c.callback(c.wait(p, p.cookie, "")).Get("code") == "" {
		t.Fatal("the page did not go on")
	}
}

// A client stored before the rule for return addresses cannot open a page with a look-alike host.
func TestPostgresOAuthStoredClientWithALookAlikeHost(t *testing.T) {
	c := newOAuthHTTP(t)
	c.redirect, c.clientID = "https://\u0441laude.ai/cb", "mcp-"+ID()
	if err := c.p.RegisterOAuthClient(testCtx, OAuthClient{ID: c.clientID, Name: "Claude", RedirectURIs: []string{c.redirect}}, oauthMaxClients); err != nil {
		t.Fatal(err)
	}
	w := c.do(httptest.NewRequest("GET", c.authorizeURL(oauthS256(oauthHTTPVerifier), c.o.Resource, ""), nil))
	if w.Code != http.StatusBadRequest || w.Header().Get("Location") != "" || len(c.o.waiting.items) != 0 || strings.Contains(w.Body.String(), "laude.ai") {
		t.Fatalf("look-alike host = %d %s", w.Code, w.Body)
	}
}
