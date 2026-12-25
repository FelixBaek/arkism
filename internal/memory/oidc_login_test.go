package memory

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeIDP is an OpenID provider: discovery, a JWKS with one RSA and one EC
// key, and a token endpoint answering with an ID token signed as the test says.
type fakeIDP struct {
	srv    *httptest.Server
	rsa    *rsa.PrivateKey
	ec     *ecdsa.PrivateKey
	other  *rsa.PrivateKey // not in the JWKS: a forged signature
	mu     sync.Mutex
	claims map[string]any
	sign   func(header, payload string) (alg, kid, sig string)
	form   url.Values
	issuer string // issuer the discovery document names; "" is the server URL
}

func b64(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

func newFakeIDP(t *testing.T) *fakeIDP {
	t.Helper()
	f := &fakeIDP{}
	var err error
	if f.rsa, err = rsa.GenerateKey(rand.Reader, 2048); err != nil {
		t.Fatal(err)
	}
	if f.other, err = rsa.GenerateKey(rand.Reader, 2048); err != nil {
		t.Fatal(err)
	}
	if f.ec, err = ecdsa.GenerateKey(elliptic.P256(), rand.Reader); err != nil {
		t.Fatal(err)
	}
	f.sign = f.signRSA(f.rsa, "rsa-1")
	mux := http.NewServeMux()
	mux.HandleFunc("GET /.well-known/openid-configuration", func(w http.ResponseWriter, r *http.Request) {
		iss := f.issuer
		if iss == "" {
			iss = f.srv.URL
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"issuer": iss, "authorization_endpoint": f.srv.URL + "/authorize",
			"token_endpoint": f.srv.URL + "/token", "jwks_uri": f.srv.URL + "/jwks"})
	})
	mux.HandleFunc("GET /jwks", func(w http.ResponseWriter, r *http.Request) {
		pt, _ := f.ec.PublicKey.Bytes()
		_ = json.NewEncoder(w).Encode(map[string]any{"keys": []map[string]string{
			{"kty": "RSA", "kid": "rsa-1", "use": "sig", "n": b64(f.rsa.N.Bytes()), "e": b64(big.NewInt(int64(f.rsa.E)).Bytes())},
			{"kty": "EC", "kid": "ec-1", "crv": "P-256", "x": b64(pt[1:33]), "y": b64(pt[33:])},
		}})
	})
	mux.HandleFunc("POST /token", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		f.mu.Lock()
		f.form = r.PostForm
		f.mu.Unlock()
		if r.PostForm.Get("code") == "used" {
			http.Error(w, `{"error":"invalid_grant"}`, http.StatusBadRequest)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"id_token": f.idToken()})
	})
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeIDP) signRSA(key *rsa.PrivateKey, kid string) func(string, string) (string, string, string) {
	return func(header, payload string) (string, string, string) {
		sum := sha256.Sum256([]byte(header + "." + payload))
		sig, _ := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, sum[:])
		return "RS256", kid, b64(sig)
	}
}

func (f *fakeIDP) signEC(header, payload string) (string, string, string) {
	sum := sha256.Sum256([]byte(header + "." + payload))
	r, s, _ := ecdsa.Sign(rand.Reader, f.ec, sum[:])
	return "ES256", "ec-1", b64(append(r.FillBytes(make([]byte, 32)), s.FillBytes(make([]byte, 32))...))
}

// idToken builds the token: the header is signed over with the alg and kid the signer names.
func (f *fakeIDP) idToken() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	payload, _ := json.Marshal(f.claims)
	p := b64(payload)
	alg, kid, _ := f.sign("", "")
	head, _ := json.Marshal(map[string]string{"alg": alg, "kid": kid, "typ": "JWT"})
	h := b64(head)
	_, _, sig := f.sign(h, p)
	return h + "." + p + "." + sig
}

func (f *fakeIDP) set(claims map[string]any) {
	f.mu.Lock()
	f.claims = claims
	f.mu.Unlock()
}

const (
	ownerTok  = "owner-token-0123456789abcdef0123456789"
	memberTok = "member-token-0123456789abcdef012345678"
	readTok   = "readonly-token-0123456789abcdef0123456"
)

func oidcFixture(t *testing.T) (*OIDCLogin, *fakeIDP) {
	f := newFakeIDP(t)
	o := &OIDCLogin{Name: "okta", Issuer: f.srv.URL, ClientID: "arkism", ClientSecret: "s3cret",
		AllowedEmails: map[string]bool{"me@example.com": true}, AllowedDomains: map[string]bool{"corp.example": true},
		GroupRoles:  map[string]string{"arkism-admins": RoleOwner, "auditors": RoleReadOnly, "staff": RoleMember},
		DefaultRole: RoleMember, RequireVerifiedEmail: true,
		RoleTokens: map[string]string{RoleOwner: ownerTok, RoleMember: memberTok, RoleReadOnly: readTok}}
	return o, f
}

func (f *fakeIDP) claimsFor(nonce string, change map[string]any) map[string]any {
	c := map[string]any{"iss": f.srv.URL, "sub": "user-1", "aud": "arkism", "exp": time.Now().Add(time.Hour).Unix(),
		"iat": time.Now().Unix(), "nonce": nonce, "email": "Me@Example.com", "email_verified": true}
	for k, v := range change {
		if v == nil {
			delete(c, k)
			continue
		}
		c[k] = v
	}
	return c
}

var testVerifier = strings.Repeat("v", 43)

const testRedirect = "http://127.0.0.1:53111/callback"

// begin starts a sign-in and returns its state and the nonce the provider would put in the ID token.
func begin(t *testing.T, o *OIDCLogin) (state, nonce string, auth url.Values) {
	t.Helper()
	out, err := o.Start(testCtx, OIDCStartInput{RedirectURI: testRedirect, CodeChallenge: s256(testVerifier)})
	if err != nil {
		t.Fatal("start", err)
	}
	u, err := url.Parse(out.AuthorizationURL)
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	if q.Get("state") != out.State {
		t.Fatal("state not in the authorization URL", out)
	}
	return out.State, q.Get("nonce"), q
}

func finish(o *OIDCLogin, state string) (OIDCSignIn, error) {
	return o.Finish(testCtx, OIDCFinishInput{Code: "code-1", CodeVerifier: testVerifier, State: state, RedirectURI: testRedirect})
}

func reasonOf(err error) string {
	var f signInFailure
	if errors.As(err, &f) {
		return f.reason
	}
	return ""
}

func TestOIDCSignInFullFlowMapsTheRoleAndUsesPKCE(t *testing.T) {
	o, f := oidcFixture(t)
	state, nonce, q := begin(t, o)
	if q.Get("code_challenge_method") != "S256" || q.Get("code_challenge") != s256(testVerifier) || q.Get("client_id") != "arkism" ||
		q.Get("scope") != "openid email profile" || q.Get("redirect_uri") != testRedirect || len(nonce) < 40 {
		t.Fatal("authorization request", q)
	}
	f.set(f.claimsFor(nonce, map[string]any{"groups": []string{"staff", "arkism-admins"}}))
	out, err := finish(o, state)
	if err != nil || out.Role != RoleOwner || out.Token != ownerTok || out.Email != "me@example.com" {
		t.Fatal("owner sign-in", out, err)
	}
	if f.form.Get("code_verifier") != testVerifier || f.form.Get("client_secret") != "s3cret" || f.form.Get("redirect_uri") != testRedirect {
		t.Fatal("code redeemed without PKCE or secret", f.form)
	}
	if _, err := finish(o, state); reasonOf(err) != "unknown_state" {
		t.Fatal("a state worked twice", err)
	}
}

func TestOIDCSignInAcceptsAnECSignedToken(t *testing.T) {
	o, f := oidcFixture(t)
	f.sign = f.signEC
	state, nonce, _ := begin(t, o)
	f.set(f.claimsFor(nonce, nil))
	if out, err := finish(o, state); err != nil || out.Role != RoleMember {
		t.Fatal("ES256 token refused", out, err)
	}
}

func TestOIDCSignInRefusesBadTokens(t *testing.T) {
	cases := map[string]struct {
		change map[string]any
		forge  bool
		reason string
	}{
		"bad signature":  {forge: true, reason: "bad_signature"},
		"wrong audience": {change: map[string]any{"aud": "someone-else"}, reason: "wrong_audience"},
		"azp mismatch":   {change: map[string]any{"aud": []string{"arkism", "x"}, "azp": "x"}, reason: "wrong_audience"},
		"wrong issuer":   {change: map[string]any{"iss": "https://evil.example"}, reason: "wrong_issuer"},
		"expired":        {change: map[string]any{"exp": time.Now().Add(-2 * time.Minute).Unix()}, reason: "expired"},
		"no expiry":      {change: map[string]any{"exp": nil}, reason: "expired"},
		"future iat":     {change: map[string]any{"iat": time.Now().Add(time.Hour).Unix()}, reason: "issued_in_future"},
		"wrong nonce":    {change: map[string]any{"nonce": "other"}, reason: "wrong_nonce"},
		"no nonce":       {change: map[string]any{"nonce": nil}, reason: "wrong_nonce"},
		"not allowed":    {change: map[string]any{"email": "x@elsewhere.example"}, reason: "not_allowed"},
		"unverified":     {change: map[string]any{"email_verified": false}, reason: "email_unverified"},
	}
	for name, c := range cases {
		o, f := oidcFixture(t)
		if c.forge {
			f.sign = f.signRSA(f.other, "rsa-1")
		}
		state, nonce, _ := begin(t, o)
		f.set(f.claimsFor(nonce, c.change))
		out, err := finish(o, state)
		if !errors.Is(err, ErrDenied) || out.Token != "" || reasonOf(err) != c.reason {
			t.Errorf("%s: got %v (%q) %+v", name, err, reasonOf(err), out)
		}
	}
}

func TestOIDCSignInRefusesUnsignedAndUnknownKeys(t *testing.T) {
	o, f := oidcFixture(t)
	f.sign = func(h, p string) (string, string, string) { return "none", "rsa-1", "" }
	state, nonce, _ := begin(t, o)
	f.set(f.claimsFor(nonce, nil))
	if _, err := finish(o, state); reasonOf(err) != "bad_signature" {
		t.Fatal("alg none accepted", err)
	}
	f.sign = f.signRSA(f.rsa, "rotated-away")
	state, nonce, _ = begin(t, o)
	f.set(f.claimsFor(nonce, nil))
	if _, err := finish(o, state); reasonOf(err) != "bad_signature" {
		t.Fatal("unknown kid accepted", err)
	}
}

func TestOIDCSignInRefusesANonceReplay(t *testing.T) {
	o, f := oidcFixture(t)
	state, nonce, _ := begin(t, o)
	f.set(f.claimsFor(nonce, nil))
	if _, err := finish(o, state); err != nil {
		t.Fatal(err)
	}
	// The same ID token comes back for a new sign-in: its nonce is not the new one.
	state2, _, _ := begin(t, o)
	if _, err := finish(o, state2); reasonOf(err) != "wrong_nonce" {
		t.Fatal("replayed token accepted in a new sign-in", err)
	}
	// The legacy route expects no nonce, but a nonce already spent still fails.
	if _, err := o.Login(testCtx, GoogleLoginInput{Code: "c", CodeVerifier: testVerifier, RedirectURI: testRedirect}); reasonOf(err) != "nonce_replayed" {
		t.Fatal("replayed nonce accepted on the legacy route", err)
	}
}

func TestOIDCSignInChecksPKCEAndRedirect(t *testing.T) {
	o, f := oidcFixture(t)
	state, nonce, _ := begin(t, o)
	f.set(f.claimsFor(nonce, nil))
	if _, err := o.Finish(testCtx, OIDCFinishInput{Code: "c", CodeVerifier: strings.Repeat("w", 43), State: state, RedirectURI: testRedirect}); reasonOf(err) != "pkce_mismatch" {
		t.Fatal("wrong verifier accepted", err)
	}
	state, _, _ = begin(t, o)
	if _, err := o.Finish(testCtx, OIDCFinishInput{Code: "c", CodeVerifier: testVerifier, State: state, RedirectURI: "http://127.0.0.1:1/x"}); reasonOf(err) != "pkce_mismatch" {
		t.Fatal("other redirect accepted", err)
	}
	for _, redirect := range []string{"https://evil.example/cb", "http://example.com:80/cb", "http://127.0.0.1/cb"} {
		if _, err := o.Start(testCtx, OIDCStartInput{RedirectURI: redirect, CodeChallenge: s256(testVerifier)}); !errors.Is(err, ErrInvalid) {
			t.Fatal("redirect accepted", redirect, err)
		}
	}
	o.RedirectURIs = map[string]bool{"https://arkism.example/app/callback": true}
	if _, err := o.Start(testCtx, OIDCStartInput{RedirectURI: "https://arkism.example/app/callback", CodeChallenge: s256(testVerifier)}); err != nil {
		t.Fatal("configured redirect refused", err)
	}
	state, _, _ = begin(t, o)
	if _, err := o.Finish(testCtx, OIDCFinishInput{Code: "used", CodeVerifier: testVerifier, State: state, RedirectURI: testRedirect}); reasonOf(err) != "code_refused" {
		t.Fatal("refused code is not a denial", err)
	}
}

func TestOIDCSignInRoleMapping(t *testing.T) {
	cases := []struct {
		name   string
		change map[string]any
		role   string
		reason string
	}{
		{"domain gets the default role", map[string]any{"email": "a@corp.example"}, RoleMember, ""},
		{"group alone admits", map[string]any{"email": "x@other.example", "groups": []string{"auditors"}}, RoleReadOnly, ""},
		{"a single-string group claim", map[string]any{"email": nil, "groups": "auditors"}, RoleReadOnly, ""},
		{"highest group wins", map[string]any{"groups": []string{"auditors", "staff"}}, RoleMember, ""},
		{"unmapped group and unknown mail", map[string]any{"email": "x@other.example", "groups": []string{"guests"}}, "", "not_allowed"},
		{"a group bypasses the verified check", map[string]any{"email_verified": false, "groups": []string{"staff"}}, RoleMember, ""},
	}
	for _, c := range cases {
		o, f := oidcFixture(t)
		state, nonce, _ := begin(t, o)
		f.set(f.claimsFor(nonce, c.change))
		out, err := finish(o, state)
		if out.Role != c.role || reasonOf(err) != c.reason {
			t.Errorf("%s: %+v %v", c.name, out, err)
		}
	}
	o, f := oidcFixture(t)
	delete(o.RoleTokens, RoleMember)
	state, nonce, _ := begin(t, o)
	f.set(f.claimsFor(nonce, nil))
	if _, err := finish(o, state); reasonOf(err) != "no_principal_for_role" {
		t.Fatal("role without a principal signed in", err)
	}
}

func TestOIDCDiscoveryMustNameTheIssuer(t *testing.T) {
	o, f := oidcFixture(t)
	f.issuer = "https://someone-else.example"
	if _, err := o.Start(testCtx, OIDCStartInput{RedirectURI: testRedirect, CodeChallenge: s256(testVerifier)}); !errors.Is(err, ErrUnavailable) {
		t.Fatal("discovery for another issuer accepted", err)
	}
	if secureEndpoint("http://idp.example/token") || !secureEndpoint("https://idp.example/token") || !secureEndpoint("http://127.0.0.1:9/x") {
		t.Fatal("endpoint scheme rule")
	}
}

func TestOIDCPendingSignInsAreBounded(t *testing.T) {
	o, _ := oidcFixture(t)
	for i := 0; i < oidcPendingMax; i++ {
		begin(t, o)
	}
	if _, err := o.Start(testCtx, OIDCStartInput{RedirectURI: testRedirect, CodeChallenge: s256(testVerifier)}); !errors.Is(err, ErrUnavailable) {
		t.Fatal("pending table grew past its cap", err)
	}
	later := time.Now().Add(oidcPendingTTL + time.Second)
	o.Now = func() time.Time { return later }
	o.metaAt = later
	if _, err := o.Start(testCtx, OIDCStartInput{RedirectURI: testRedirect, CodeChallenge: s256(testVerifier)}); err != nil {
		t.Fatal("expired sign-ins were not dropped", err)
	}
}

func signInHTTP(t *testing.T, h http.Handler, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(method, path, strings.NewReader(body)))
	return w
}

func TestOIDCSignInRoutesAuditEverySignIn(t *testing.T) {
	o, f := oidcFixture(t)
	fx := newFixture(t)
	fx.svc.OIDCLogin = o
	fx.svc.SignInAuditScope = Scope{WorkspaceID: "default", ProjectID: "default"}
	fx.auth.actors[memberTok] = actor("role:member", roleHuman, true, "read")
	h := Handler(fx.svc)
	if w := signInHTTP(t, h, "GET", "/v1/auth/oidc", ""); w.Code != 200 || !strings.Contains(w.Body.String(), `"authorization_endpoint"`) || strings.Contains(w.Body.String(), "s3cret") {
		t.Fatal("config", w.Code, w.Body.String())
	}
	run := func(change map[string]any) *httptest.ResponseRecorder {
		w := signInHTTP(t, h, "POST", "/v1/auth/oidc/start", `{"redirect_uri":"`+testRedirect+`","code_challenge":"`+s256(testVerifier)+`"}`)
		var started OIDCStartResult
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &started) != nil {
			t.Fatal("start", w.Code, w.Body.String())
		}
		u, _ := url.Parse(started.AuthorizationURL)
		f.set(f.claimsFor(u.Query().Get("nonce"), change))
		return signInHTTP(t, h, "POST", "/v1/auth/oidc", `{"code":"c","code_verifier":"`+testVerifier+`","state":"`+started.State+`","redirect_uri":"`+testRedirect+`"}`)
	}
	if w := run(nil); w.Code != 200 || !strings.Contains(w.Body.String(), memberTok) || !strings.Contains(w.Body.String(), `"role":"member","principal_id":"role:member","workspace_id":"default","project_id":"default"`) {
		t.Fatal("sign-in", w.Code, w.Body.String())
	}
	if w := run(map[string]any{"aud": "x"}); w.Code != http.StatusForbidden || strings.Contains(w.Body.String(), "token\"") || strings.Contains(w.Body.String(), "workspace_id") {
		t.Fatal("denied sign-in", w.Code, w.Body.String())
	}
	if w := signInHTTP(t, h, "POST", "/v1/auth/oidc", `{"code":"c"}`); w.Code != http.StatusBadRequest {
		t.Fatal("malformed finish", w.Code)
	}
	kinds := map[string]Record{}
	for _, r := range fx.repo.store["audit_events"] {
		kinds[r.Kind] = r
	}
	ok, denied := kinds[auditSignIn], kinds[auditSignInDenied]
	if len(kinds) != 2 || ok.CreatedBy != "sso:okta:me@example.com" || ok.Target.ID != RoleMember || ok.Audit.Decision != "allow" {
		t.Fatalf("sign-in audit: %+v", kinds)
	}
	if denied.Audit.Decision != "deny" || denied.Audit.ReasonCode != "wrong_audience" || strings.Contains(denied.CreatedBy, memberTok) {
		t.Fatalf("denied audit: %+v", denied)
	}
}

func TestOIDCRoutesServeTheGooglePresetAndAreOffOtherwise(t *testing.T) {
	h := Handler(&Service{})
	for _, req := range [][2]string{{"GET", "/v1/auth/oidc"}, {"POST", "/v1/auth/oidc/start"}, {"POST", "/v1/auth/oidc"}} {
		if w := signInHTTP(t, h, req[0], req[1], `{}`); w.Code != http.StatusNotFound {
			t.Fatal("sign-in answered while off", req, w.Code)
		}
	}
	g := NewGoogleLogin("client-1", "secret-1", map[string]bool{"me@example.com": true}, "desktop-token")
	if (&Service{GoogleLogin: g}).personSignIn() != g {
		t.Fatal("the Google preset does not serve /v1/auth/oidc")
	}
}
