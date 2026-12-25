package memory

import (
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"
)

type publicHarness struct {
	t   *testing.T
	h   http.Handler
	p   *PublicMode
	now time.Time
}

func newPublicHarness(t *testing.T, p *PublicMode) *publicHarness {
	t.Helper()
	if p.TrustedProxies == nil {
		p.TrustedProxies = []netip.Prefix{netip.MustParsePrefix("10.0.0.2/32")}
	}
	ph := &publicHarness{t: t, p: p, now: time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC)}
	p.now = func() time.Time { return ph.now }
	svc := &Service{Repo: newFakeRepo(), Public: p, Auth: &fakeAuth{actors: map[string]fakeActor{
		"owner-token": actor("management:owner", roleHuman, true, allVerbs...),
		"key-token":   actor("app:9f8e7d6c5b4a39281706f5e4d3c2b1a0", roleAgent, true, allVerbs...),
		"oauth-token": actor("oauth:9f8e7d6c5b4a39281706f5e4d3c2b1a0", roleAgent, true, allVerbs...),
	}}}
	ph.h = handler(svc, 5*time.Second)
	return ph
}

// do sends a request through the proxy at 10.0.0.2 for client, or straight from peer when client is "".
func (ph *publicHarness) do(method, target, peer, client, token, body string) *httptest.ResponseRecorder {
	var req *http.Request
	if body != "" {
		req = httptest.NewRequest(method, target, strings.NewReader(body))
	} else {
		req = httptest.NewRequest(method, target, nil)
	}
	req.RemoteAddr = peer + ":40000"
	req.Host = "localhost:8091"
	if client != "" {
		req.Header.Set("X-Forwarded-For", client)
		req.Header.Set("X-Forwarded-Proto", "https")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	ph.h.ServeHTTP(w, req)
	return w
}

const publicList = "/v1/memories?workspace_id=w&project_id=p"

func TestPublicModeAcceptsOnlyAppPrincipalsFromTheInternet(t *testing.T) {
	ph := newPublicHarness(t, &PublicMode{})
	if w := ph.do("GET", publicList, "10.0.0.2", "203.0.113.7", "owner-token", ""); w.Code != http.StatusForbidden {
		t.Fatalf("owner token from a public address: %d %s", w.Code, w.Body)
	}
	for _, token := range []string{"key-token", "oauth-token"} {
		w := ph.do("GET", publicList, "10.0.0.2", "203.0.113.8", token, "")
		if w.Code != http.StatusOK || w.Header().Get("Strict-Transport-Security") == "" || w.Header().Get("Content-Security-Policy") == "" {
			t.Fatalf("%s from a public address: %d %s", token, w.Code, w.Body)
		}
	}
	// The owner keeps working from loopback. Through the proxy every client is public,
	// even one whose forwarded address is private.
	if w := ph.do("GET", publicList, "127.0.0.1", "", "owner-token", ""); w.Code != http.StatusOK || w.Header().Get("Strict-Transport-Security") != "" {
		t.Fatalf("owner on loopback: %d", w.Code)
	}
	if w := ph.do("GET", publicList, "10.0.0.2", "192.168.1.20", "owner-token", ""); w.Code != http.StatusForbidden {
		t.Fatalf("owner forwarded from a private address: %d", w.Code)
	}
	// AllowOwner is the explicit opt-in.
	open := newPublicHarness(t, &PublicMode{AllowOwner: true})
	if w := open.do("GET", publicList, "10.0.0.2", "203.0.113.9", "owner-token", ""); w.Code != http.StatusOK {
		t.Fatalf("allowed owner: %d", w.Code)
	}
}

func TestPublicModeTrustsForwardingHeadersOnlyFromProxies(t *testing.T) {
	ph := newPublicHarness(t, &PublicMode{})
	// A public peer that claims to be local is still public, and has no TLS.
	req := httptest.NewRequest("GET", publicList, nil)
	req.RemoteAddr = "198.51.100.4:5000"
	req.Header.Set("X-Forwarded-For", "127.0.0.1")
	req.Header.Set("X-Forwarded-Proto", "https")
	req.Header.Set("Authorization", "Bearer owner-token")
	w := httptest.NewRecorder()
	ph.h.ServeHTTP(w, req)
	if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "tls_required") {
		t.Fatalf("spoofed headers: %d %s", w.Code, w.Body)
	}
	// Through the proxy a client cannot hide behind a left-most private address.
	if w := ph.do("GET", publicList, "10.0.0.2", "127.0.0.1, 203.0.113.7", "owner-token", ""); w.Code != http.StatusForbidden {
		t.Fatalf("left-most spoof: %d", w.Code)
	}
	// Plain HTTP through the proxy is refused for a public client.
	req = httptest.NewRequest("GET", publicList, nil)
	req.RemoteAddr = "10.0.0.2:5000"
	req.Header.Set("X-Forwarded-For", "203.0.113.7")
	req.Header.Set("Authorization", "Bearer key-token")
	w = httptest.NewRecorder()
	ph.h.ServeHTTP(w, req)
	if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "tls_required") {
		t.Fatalf("plain http: %d %s", w.Code, w.Body)
	}
	// A client address header counts only from a trusted peer.
	hdr := newPublicHarness(t, &PublicMode{ClientIPHeader: "CF-Connecting-IP"})
	req = httptest.NewRequest("GET", publicList, nil)
	req.RemoteAddr = "10.0.0.2:5000"
	req.Header.Set("CF-Connecting-IP", "203.0.113.50")
	req.Header.Set("X-Forwarded-Proto", "https")
	req.Header.Set("Authorization", "Bearer owner-token")
	w = httptest.NewRecorder()
	hdr.h.ServeHTTP(w, req)
	if w.Code != http.StatusForbidden {
		t.Fatalf("client header: %d", w.Code)
	}
}

// sendRaw sends a request straight from peer with the given headers.
func (ph *publicHarness) sendRaw(peer string, headers map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest("GET", publicList, nil)
	req.RemoteAddr = peer + ":40000"
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	ph.h.ServeHTTP(w, req)
	return w
}

// A reverse proxy in Docker reaches memoryd from the bridge gateway, a private address.
func TestPublicModeTreatsAnUntrustedPrivateProxyAsPublic(t *testing.T) {
	loopbackOnly := []netip.Prefix{netip.MustParsePrefix("127.0.0.1/32")}
	ph := newPublicHarness(t, &PublicMode{TrustedProxies: loopbackOnly})
	owner := map[string]string{"Authorization": "Bearer owner-token"}
	forwarded := map[string]string{"Authorization": "Bearer owner-token", "X-Forwarded-For": "203.0.113.7", "X-Forwarded-Proto": "https"}
	for name, headers := range map[string]map[string]string{"forwarded": forwarded, "bare": owner} {
		if w := ph.sendRaw("172.18.0.1", headers); w.Code != http.StatusForbidden {
			t.Fatalf("%s request from the docker gateway: %d %s", name, w.Code, w.Body)
		}
	}
	// A loopback proxy that is not trusted is still a proxy.
	if w := ph.sendRaw("127.0.0.1", forwarded); w.Code != http.StatusForbidden {
		t.Fatalf("forwarded request on loopback: %d", w.Code)
	}
	// A private network counts as local only when named, and only for direct requests.
	lan := newPublicHarness(t, &PublicMode{TrustedProxies: loopbackOnly, LocalNetworks: []netip.Prefix{netip.MustParsePrefix("172.18.0.0/16")}})
	if w := lan.sendRaw("172.18.0.5", owner); w.Code != http.StatusOK {
		t.Fatalf("named local network: %d", w.Code)
	}
	if w := lan.sendRaw("172.18.0.1", forwarded); w.Code != http.StatusForbidden {
		t.Fatalf("forwarded from a named local network: %d", w.Code)
	}
	// With the gateway trusted, the forwarded client is public and the app key works over HTTPS.
	gw := newPublicHarness(t, &PublicMode{TrustedProxies: []netip.Prefix{netip.MustParsePrefix("172.18.0.1/32")}})
	key := map[string]string{"Authorization": "Bearer key-token", "X-Forwarded-For": "203.0.113.7", "X-Forwarded-Proto": "https"}
	if w := gw.sendRaw("172.18.0.1", key); w.Code != http.StatusOK {
		t.Fatalf("app key through the trusted gateway: %d %s", w.Code, w.Body)
	}
	if w := gw.sendRaw("172.18.0.1", forwarded); w.Code != http.StatusForbidden {
		t.Fatalf("owner through the trusted gateway: %d", w.Code)
	}
}

// A client that goes around Cloudflare cannot claim loopback with CF-Connecting-IP.
func TestPublicModeClientIPHeaderNeverMakesALocalClient(t *testing.T) {
	ph := newPublicHarness(t, &PublicMode{ClientIPHeader: "CF-Connecting-IP"})
	for _, claimed := range []string{"127.0.0.1", "::1", "192.168.1.20"} {
		spoof := map[string]string{"Authorization": "Bearer owner-token", "CF-Connecting-IP": claimed}
		// Straight to memoryd from the internet.
		if w := ph.sendRaw("198.51.100.4", spoof); w.Code != http.StatusForbidden {
			t.Fatalf("direct %s: %d", claimed, w.Code)
		}
		// Through the trusted proxy, which passes the header on.
		spoof["X-Forwarded-Proto"] = "https"
		if w := ph.sendRaw("10.0.0.2", spoof); w.Code != http.StatusForbidden {
			t.Fatalf("proxied %s: %d %s", claimed, w.Code, w.Body)
		}
	}
	// From an untrusted peer the header is not even the rate-limit address.
	req := httptest.NewRequest("GET", publicList, nil)
	req.RemoteAddr = "198.51.100.4:5000"
	req.Header.Set("CF-Connecting-IP", "203.0.113.50")
	if c := ph.p.classify(req); !c.public || c.addr.String() != "198.51.100.4" {
		t.Fatalf("untrusted header used: %+v", c)
	}
}

// The MCP router on this machine forwards the OAuth routes; loopback vouches for nothing else.
func TestPublicModeReadsTheRoutersClientOnlyOnOAuthRoutes(t *testing.T) {
	ph := newPublicHarness(t, &PublicMode{})
	for path, want := range map[string]publicClient{
		"/oauth/token": {addr: netip.MustParseAddr("203.0.113.7"), public: true, secure: true},
		"/v1/memories": {addr: netip.MustParseAddr("127.0.0.1"), public: true},
	} {
		req := httptest.NewRequest("POST", path, nil)
		req.RemoteAddr = "127.0.0.1:5000"
		req.Header.Set("X-Forwarded-For", "198.51.100.1, 203.0.113.7, 127.0.0.1")
		req.Header.Set("X-Forwarded-Proto", "https")
		if c := ph.p.classify(req); *c != want {
			t.Fatalf("%s: %+v", path, *c)
		}
	}
}

func TestPublicModeTokenFreeRoutes(t *testing.T) {
	ph := newPublicHarness(t, &PublicMode{})
	if w := ph.do("GET", "/healthz", "10.0.0.2", "203.0.113.7", "", ""); w.Code != http.StatusOK {
		t.Fatalf("healthz: %d", w.Code)
	}
	// The connector callback is reached without a token; an unknown state still fails at its own check.
	if w := ph.do("GET", "/v1/connectors/oauth/callback?state=unknown&code=x", "10.0.0.2", "203.0.113.7", "", ""); w.Code != http.StatusBadRequest || !strings.HasPrefix(w.Header().Get("Content-Type"), "text/html") {
		t.Fatalf("connector callback from the internet: %d", w.Code)
	}
	if w := ph.do("GET", "/v1/connectors", "10.0.0.2", "203.0.113.7", "", ""); w.Code == http.StatusOK {
		t.Fatalf("connector list without a token: %d", w.Code)
	}
	for _, path := range []string{"/metrics", "/metrics/health", "/metrics/prometheus", "/app/", "/readyz", "/v1/auth/google"} {
		if w := ph.do("GET", path, "10.0.0.2", "203.0.113.7", "", ""); w.Code != http.StatusNotFound {
			t.Fatalf("%s from the internet: %d", path, w.Code)
		}
	}
	if w := ph.do("OPTIONS", publicList, "10.0.0.2", "203.0.113.7", "", ""); w.Code != http.StatusForbidden || w.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatalf("preflight: %d", w.Code)
	}
}

func TestPublicModeRateLimitsAndLocksOut(t *testing.T) {
	ph := newPublicHarness(t, &PublicMode{IPPerMinute: 4, KeyPerMinute: 1000})
	codes := []int{}
	for range 3 {
		codes = append(codes, ph.do("GET", publicList, "10.0.0.2", "203.0.113.7", "key-token", "").Code)
	}
	if codes[0] != 200 || codes[1] != 200 || codes[2] != http.StatusTooManyRequests {
		t.Fatalf("per address: %v", codes)
	}
	// Another address is not affected, and the bucket refills with time.
	if w := ph.do("GET", publicList, "10.0.0.2", "203.0.113.8", "key-token", ""); w.Code != 200 {
		t.Fatal("other address limited", w.Code)
	}
	ph.now = ph.now.Add(time.Minute)
	if w := ph.do("GET", publicList, "10.0.0.2", "203.0.113.7", "key-token", ""); w.Code != 200 {
		t.Fatal("no refill", w.Code)
	}
	// Per key, across addresses.
	keyed := newPublicHarness(t, &PublicMode{IPPerMinute: 1000, KeyPerMinute: 2})
	if a, b := keyed.do("GET", publicList, "10.0.0.2", "203.0.113.1", "key-token", ""), keyed.do("GET", publicList, "10.0.0.2", "203.0.113.2", "key-token", ""); a.Code != 200 || b.Code != http.StatusTooManyRequests {
		t.Fatalf("per key: %d %d", a.Code, b.Code)
	}
	// Failed authentication: a growing pause, then a lockout.
	lock := newPublicHarness(t, &PublicMode{IPPerMinute: 1000, FailBackoff: 2, FailLockout: 4, Lockout: 15 * time.Minute})
	for i := range 4 {
		w := lock.do("GET", publicList, "10.0.0.2", "203.0.113.7", "wrong-token", "")
		if w.Code != http.StatusForbidden && w.Code != http.StatusTooManyRequests {
			t.Fatalf("failure %d: %d", i, w.Code)
		}
		lock.now = lock.now.Add(5 * time.Second) // let the short pause pass
	}
	w := lock.do("GET", publicList, "10.0.0.2", "203.0.113.7", "key-token", "")
	if w.Code != http.StatusTooManyRequests || !strings.Contains(w.Body.String(), "too_many_failures") || w.Header().Get("Retry-After") == "" {
		t.Fatalf("not locked out: %d %s", w.Code, w.Body)
	}
	lock.now = lock.now.Add(16 * time.Minute)
	if w := lock.do("GET", publicList, "10.0.0.2", "203.0.113.7", "key-token", ""); w.Code != http.StatusOK {
		t.Fatalf("lockout never ends: %d", w.Code)
	}
}

func TestPublicModeBoundsBodiesAndHidesServerErrors(t *testing.T) {
	ph := newPublicHarness(t, &PublicMode{MaxBody: 64})
	big := `{"scope":{"workspace_id":"w","project_id":"p"},"text":"` + strings.Repeat("a", 200) + `"}`
	if w := ph.do("POST", "/v1/context/tokens", "10.0.0.2", "203.0.113.7", "key-token", big); w.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("large body: %d", w.Code)
	}
	pw := &publicWriter{ResponseWriter: httptest.NewRecorder()}
	pw.WriteHeader(http.StatusInternalServerError)
	_, _ = pw.Write([]byte(`{"code":"x","detail":"pq: relation secret_table"}`))
	pw.finish()
	body := pw.ResponseWriter.(*httptest.ResponseRecorder).Body.String()
	if strings.Contains(body, "secret_table") || !strings.Contains(body, "unavailable") {
		t.Fatal(body)
	}
}

func TestPublicModeConfiguration(t *testing.T) {
	if err := (&PublicMode{}).Validate(); err == nil {
		t.Fatal("public mode without TLS accepted")
	}
	if err := (&PublicMode{CertFile: "c"}).Validate(); err == nil {
		t.Fatal("half a certificate accepted")
	}
	if err := (&PublicMode{CertFile: "c", KeyFile: "k"}).Validate(); err != nil {
		t.Fatal(err)
	}
	got, err := ParseTrustedProxies(" 127.0.0.1, 172.16.0.0/12 ,::1")
	if err != nil || len(got) != 3 || got[1].String() != "172.16.0.0/12" {
		t.Fatal(got, err)
	}
	if _, err := ParseTrustedProxies("proxy.example"); err == nil {
		t.Fatal("host name accepted")
	}
}
