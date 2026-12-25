package memory

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"math"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"time"
)

// PublicMode hardens memoryd for a listener the internet can reach (ARKISM_PUBLIC=on,
// guide/public-mode.md). It changes nothing for a local client: the desktop app,
// local agents and the worker keep working as before.
//
// A client is local only when it connects straight to memoryd, sends no forwarding
// header, and connects from loopback or from a LocalNetworks range. Everything else
// is public, and that fails safe:
//   - a request through a reverse proxy (any forwarding header) is public, whatever
//     address the headers name, so a spoofed X-Forwarded-For or CF-Connecting-IP
//     can never make a client local;
//   - a private-network peer is public unless LocalNetworks names it, since a reverse
//     proxy in Docker connects from the bridge gateway, not from loopback.
//
// A public client
//   - must arrive over TLS (memoryd's own certificate, or X-Forwarded-Proto: https
//     set by a trusted proxy);
//   - is rate limited per address and per bearer token, and an address that keeps
//     failing authentication is slowed down and then locked out;
//   - may send a bounded body only, gets no CORS preflight and no 5xx detail;
//   - reaches only the allowlisted token-free routes (health and the published
//     assistant API description), never the web UI, metrics or recovery pages;
//   - is served only for API-key and OAuth principals ("app:" for API keys, "oauth:"):
//     the owner, worker and other local tokens are refused from the internet
//     unless AllowOwner is set.
type PublicMode struct {
	// TrustedProxies are the reverse proxies whose forwarding headers count.
	TrustedProxies []netip.Prefix
	// ClientIPHeader, when set (e.g. CF-Connecting-IP), names the client address
	// header a trusted proxy sets. It is read only from a trusted peer, and only to
	// tell public clients apart: an address from a header is never local.
	ClientIPHeader string
	// LocalNetworks are private-network ranges whose direct connections count as
	// local. Loopback always does; any other private address is public unless named.
	LocalNetworks []netip.Prefix
	// CertFile and KeyFile make memoryd terminate TLS itself.
	CertFile, KeyFile string
	// AllowOwner lets every principal in from a public address (not recommended).
	AllowOwner bool
	// MaxBody is the largest request body a public client may send.
	MaxBody int64
	// IPPerMinute and KeyPerMinute are the sustained request rates; a burst of
	// half a minute's worth is allowed.
	IPPerMinute, KeyPerMinute int
	// FailBackoff failures start a growing pause; FailLockout failures lock the
	// address out for Lockout. Failures halve every ten minutes.
	FailBackoff, FailLockout int
	Lockout                  time.Duration
	// PublicRoutes are extra token-free route patterns a public client may reach.
	PublicRoutes []string

	once      sync.Once
	ipLimit   *rateBuckets
	keyLimit  *rateBuckets
	failures  *failureBook
	now       func() time.Time
	allowlist map[string]bool
}

// publicTokenFreeRoutes are reachable without a token from a public address.
var publicTokenFreeRoutes = []string{
	"GET /healthz", "GET /livez", "GET /v1/assistant/openapi.json",
	"GET /.well-known/oauth-authorization-server", "GET /.well-known/oauth-protected-resource",
	"POST /oauth/register", "GET /oauth/authorize", "POST /oauth/authorize", "POST /oauth/token", "POST /oauth/revoke",
	"GET /v1/oauth/session", // checks its own OAuth access token (oauth_server.go)
	// A provider sends the owner's browser back here with no token; the one-time state binds it (connector_oauth.go).
	"GET /v1/connectors/oauth/callback",
}

// Public principals are the ones an owner hands to a remote app.
var publicPrincipalPrefixes = []string{"app:", "oauth:"}

const (
	publicDefaultMaxBody = 1 << 20
	publicDefaultRate    = 120
	publicBucketCap      = 20000
)

// Validate refuses a configuration that would serve the internet in plain text.
func (p *PublicMode) Validate() error {
	if p == nil {
		return nil
	}
	if (p.CertFile == "") != (p.KeyFile == "") {
		return errors.New("public mode: set both the TLS certificate and key, or neither")
	}
	if p.CertFile == "" && len(p.TrustedProxies) == 0 {
		return errors.New("public mode needs TLS: set ARKISM_PUBLIC_TLS_CERT and ARKISM_PUBLIC_TLS_KEY, or ARKISM_TRUSTED_PROXIES for a TLS-terminating reverse proxy")
	}
	if p.MaxBody < 0 || p.IPPerMinute < 0 || p.KeyPerMinute < 0 || p.FailBackoff < 0 || p.FailLockout < 0 || p.Lockout < 0 {
		return errors.New("public mode: limits must not be negative")
	}
	return nil
}

func (p *PublicMode) init() {
	p.once.Do(func() {
		if p.now == nil {
			p.now = time.Now
		}
		p.MaxBody = cmpPositive(p.MaxBody, publicDefaultMaxBody)
		p.IPPerMinute = int(cmpPositive(int64(p.IPPerMinute), publicDefaultRate))
		p.KeyPerMinute = int(cmpPositive(int64(p.KeyPerMinute), publicDefaultRate))
		p.FailBackoff = int(cmpPositive(int64(p.FailBackoff), 5))
		p.FailLockout = int(cmpPositive(int64(p.FailLockout), 20))
		p.Lockout = time.Duration(cmpPositive(int64(p.Lockout), int64(15*time.Minute)))
		p.ipLimit = newRateBuckets(p.IPPerMinute)
		p.keyLimit = newRateBuckets(p.KeyPerMinute)
		p.failures = &failureBook{entries: map[string]*failureEntry{}}
		p.allowlist = map[string]bool{}
		for _, route := range append(append([]string{}, publicTokenFreeRoutes...), p.PublicRoutes...) {
			p.allowlist[route] = true
		}
	})
}

func cmpPositive(v, def int64) int64 {
	if v > 0 {
		return v
	}
	return def
}

type publicClientKey struct{}

// publicClient is where a request came from, once proxies are peeled off.
type publicClient struct {
	addr   netip.Addr
	public bool
	secure bool
}

func publicClientFrom(ctx context.Context) *publicClient {
	c, _ := ctx.Value(publicClientKey{}).(*publicClient)
	return c
}

// PublicPrincipal reports whether a principal may act from a public address.
func (p *PublicMode) PublicPrincipal(id string) bool {
	if p.AllowOwner {
		return true
	}
	for _, prefix := range publicPrincipalPrefixes {
		if strings.HasPrefix(id, prefix) && len(id) > len(prefix) {
			return true
		}
	}
	return false
}

func (p *PublicMode) trusted(a netip.Addr) bool {
	for _, prefix := range p.TrustedProxies {
		if prefix.Contains(a) {
			return true
		}
	}
	return false
}

func remoteAddr(r *http.Request) netip.Addr {
	if ap, err := netip.ParseAddrPort(r.RemoteAddr); err == nil {
		return ap.Addr().Unmap()
	}
	if a, err := netip.ParseAddr(r.RemoteAddr); err == nil {
		return a.Unmap()
	}
	return netip.Addr{}
}

// forwardingHeaders mark a request that passed through a reverse proxy.
var forwardingHeaders = []string{"Forwarded", "X-Forwarded-For", "X-Forwarded-Proto", "X-Forwarded-Host", "X-Real-IP", "CF-Connecting-IP", "True-Client-IP"}

func (p *PublicMode) forwarded(r *http.Request) bool {
	if p.ClientIPHeader != "" && r.Header.Get(p.ClientIPHeader) != "" {
		return true
	}
	for _, name := range forwardingHeaders {
		if len(r.Header.Values(name)) > 0 {
			return true
		}
	}
	return false
}

// localPeer reports whether a direct connection from a counts as local.
func (p *PublicMode) localPeer(a netip.Addr) bool {
	if !a.IsValid() {
		return false
	}
	if a.IsLoopback() {
		return true
	}
	for _, prefix := range p.LocalNetworks {
		if prefix.Contains(a) {
			return true
		}
	}
	return false
}

// classify finds the client address. Forwarding headers count only from a
// trusted peer; the right-most address that is not itself a trusted proxy is
// the client, since a client may put anything to the left. A forwarded request
// is always public: a header can name a client, never vouch for it.
func (p *PublicMode) classify(r *http.Request) *publicClient {
	peer := remoteAddr(r)
	c := &publicClient{addr: peer, secure: r.TLS != nil}
	if !p.forwarded(r) {
		c.public = !p.localPeer(peer)
		return c
	}
	c.public = true
	// The MCP router on this machine forwards the OAuth routes and names their client itself.
	if peer.IsValid() && (p.trusted(peer) || peer.IsLoopback() && oauthForwardedRoute(r.URL.Path)) {
		c.addr = p.forwardedClient(r, peer)
		c.secure = c.secure || lastHeaderValue(r.Header.Values("X-Forwarded-Proto")) == "https"
	}
	return c
}

func oauthForwardedRoute(path string) bool {
	return path == "/.well-known/oauth-authorization-server" || strings.HasPrefix(path, "/oauth/")
}

func (p *PublicMode) forwardedClient(r *http.Request, peer netip.Addr) netip.Addr {
	if p.ClientIPHeader != "" {
		if a, err := netip.ParseAddr(strings.TrimSpace(r.Header.Get(p.ClientIPHeader))); err == nil {
			return a.Unmap()
		}
	}
	hops := strings.Split(strings.Join(r.Header.Values("X-Forwarded-For"), ","), ",")
	client := peer
	for i := len(hops) - 1; i >= 0; i-- {
		hop := strings.TrimSpace(hops[i])
		if hop == "" {
			continue
		}
		a, err := netip.ParseAddr(hop)
		if err != nil {
			return netip.Addr{} // an unreadable hop is treated as public
		}
		client = a.Unmap()
		if !p.trusted(client) && !(client.IsLoopback() && peer.IsLoopback()) {
			return client
		}
	}
	return client
}

func lastHeaderValue(values []string) string {
	if len(values) == 0 {
		return ""
	}
	parts := strings.Split(values[len(values)-1], ",")
	return strings.ToLower(strings.TrimSpace(parts[len(parts)-1]))
}

func setPublicSecurityHeaders(h http.Header) {
	h.Set("Strict-Transport-Security", "max-age=31536000")
	h.Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Cross-Origin-Resource-Policy", "same-origin")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Cache-Control", "no-store")
}

func publicRefuse(w http.ResponseWriter, status int, code string) {
	writeJSON(w, status, map[string]string{"code": code})
}

// Wrap guards next. route names the matched pattern ("" when none matched) and
// tokenFree reports whether that pattern needs no token.
func (p *PublicMode) Wrap(next http.Handler, route func(*http.Request) (string, bool)) http.Handler {
	p.init()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c := p.classify(r)
		r = r.WithContext(context.WithValue(r.Context(), publicClientKey{}, c))
		if !c.public {
			next.ServeHTTP(w, r)
			return
		}
		setPublicSecurityHeaders(w.Header())
		if status, code, retry := p.admit(r, c, route); status != 0 {
			if retry > 0 {
				w.Header().Set("Retry-After", strconv.Itoa(int(math.Ceil(retry.Seconds()))))
			}
			publicRefuse(w, status, code)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, p.MaxBody)
		pw := &publicWriter{ResponseWriter: w}
		next.ServeHTTP(pw, r)
		pw.finish()
		if pw.status == http.StatusUnauthorized || pw.status == http.StatusForbidden {
			p.failures.fail(c.addr.String(), p.now(), p.FailBackoff, p.FailLockout, p.Lockout)
		}
	})
}

// admit returns a refusal (status, code, retry-after) or zero to go on.
func (p *PublicMode) admit(r *http.Request, c *publicClient, route func(*http.Request) (string, bool)) (int, string, time.Duration) {
	now := p.now()
	if !c.secure {
		return http.StatusForbidden, "tls_required", 0
	}
	if r.Method == http.MethodOptions {
		return http.StatusForbidden, "cors_disabled", 0
	}
	ip := c.addr.String()
	if wait := p.failures.blocked(ip, now); wait > 0 {
		return http.StatusTooManyRequests, "too_many_failures", wait
	}
	if !p.ipLimit.allow(ip, now) {
		return http.StatusTooManyRequests, "rate_limited", time.Minute / time.Duration(p.IPPerMinute)
	}
	if token := bearer(r); token != "" {
		sum := sha256.Sum256([]byte(token))
		if !p.keyLimit.allow(hex.EncodeToString(sum[:8]), now) {
			return http.StatusTooManyRequests, "rate_limited", time.Minute / time.Duration(p.KeyPerMinute)
		}
	}
	if pattern, tokenFree := route(r); (tokenFree || publicHiddenRoute(pattern)) && !p.allowlist[pattern] {
		return http.StatusNotFound, "not_found", 0
	}
	if r.ContentLength > p.MaxBody {
		return http.StatusRequestEntityTooLarge, "payload_too_large", 0
	}
	return 0, "", 0
}

// publicHiddenRoute reports an operator route that answers 404, not 401, to a
// public client, so the internet cannot tell it exists.
func publicHiddenRoute(pattern string) bool {
	_, path, _ := strings.Cut(pattern, " ")
	return path == "/metrics" || strings.HasPrefix(path, "/metrics/")
}

// publicWriter hides server error detail from a public client.
type publicWriter struct {
	http.ResponseWriter
	status int
	hidden bool
}

func (w *publicWriter) WriteHeader(status int) {
	if w.status != 0 {
		return
	}
	w.status = status
	if status >= 500 {
		w.hidden = true
		w.Header().Del("Content-Length")
		w.Header().Set(headerContentType, "application/json")
	}
	w.ResponseWriter.WriteHeader(status)
}

func (w *publicWriter) Write(b []byte) (int, error) {
	if w.status == 0 {
		w.WriteHeader(http.StatusOK)
	}
	if w.hidden {
		return len(b), nil
	}
	return w.ResponseWriter.Write(b)
}

func (w *publicWriter) finish() {
	if w.hidden {
		code := "unavailable"
		if w.status == http.StatusServiceUnavailable {
			code = "dependency_unavailable"
		}
		var body bytes.Buffer
		body.WriteString(`{"code":"` + code + `"}` + "\n")
		_, _ = w.ResponseWriter.Write(body.Bytes())
	}
}

func (w *publicWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// rateBuckets is a bounded set of token buckets keyed by address or token digest.
type rateBuckets struct {
	mu      sync.Mutex
	perMin  float64
	burst   float64
	buckets map[string]*rateBucket
}

type rateBucket struct {
	tokens float64
	last   time.Time
}

func newRateBuckets(perMinute int) *rateBuckets {
	return &rateBuckets{perMin: float64(perMinute), burst: math.Max(1, float64(perMinute)/2), buckets: map[string]*rateBucket{}}
}

func (b *rateBuckets) allow(key string, now time.Time) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	k, ok := b.buckets[key]
	if !ok {
		if len(b.buckets) >= publicBucketCap {
			b.prune(now)
		}
		k = &rateBucket{tokens: b.burst, last: now}
		b.buckets[key] = k
	}
	k.tokens = math.Min(b.burst, k.tokens+now.Sub(k.last).Minutes()*b.perMin)
	k.last = now
	if k.tokens < 1 {
		return false
	}
	k.tokens--
	return true
}

// prune drops full buckets; when none are full it starts over, which only ever
// gives clients more allowance, never less, and keeps memory bounded.
func (b *rateBuckets) prune(now time.Time) {
	for key, k := range b.buckets {
		if k.tokens+now.Sub(k.last).Minutes()*b.perMin >= b.burst {
			delete(b.buckets, key)
		}
	}
	if len(b.buckets) >= publicBucketCap {
		b.buckets = map[string]*rateBucket{}
	}
}

// failureBook counts failed authentications per address with a ten-minute half-life.
type failureBook struct {
	mu      sync.Mutex
	entries map[string]*failureEntry
}

type failureEntry struct {
	count float64
	last  time.Time
	until time.Time
}

const failureHalfLife = 10 * time.Minute

func (e *failureEntry) decayed(now time.Time) float64 {
	return e.count * math.Pow(0.5, now.Sub(e.last).Minutes()/failureHalfLife.Minutes())
}

func (f *failureBook) blocked(key string, now time.Time) time.Duration {
	f.mu.Lock()
	defer f.mu.Unlock()
	if e, ok := f.entries[key]; ok && e.until.After(now) {
		return e.until.Sub(now)
	}
	return 0
}

// fail records one failure: from backoff failures on, each one pauses the
// address for a doubling number of seconds; at lockout it is locked out.
func (f *failureBook) fail(key string, now time.Time, backoff, lockout int, lockFor time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	e, ok := f.entries[key]
	if !ok {
		if len(f.entries) >= publicBucketCap {
			f.prune(now)
		}
		e = &failureEntry{}
		f.entries[key] = e
	}
	e.count = e.decayed(now) + 1
	e.last = now
	switch n := int(math.Round(e.count)); {
	case n >= lockout:
		e.until = now.Add(lockFor)
	case n >= backoff:
		pause := time.Duration(1<<min(n-backoff, 10)) * time.Second
		e.until = now.Add(min(pause, lockFor))
	}
}

func (f *failureBook) prune(now time.Time) {
	for key, e := range f.entries {
		if !e.until.After(now) && e.decayed(now) < 1 {
			delete(f.entries, key)
		}
	}
	if len(f.entries) >= publicBucketCap {
		for key, e := range f.entries {
			if !e.until.After(now) {
				delete(f.entries, key)
			}
		}
	}
}

// ParseTrustedProxies reads a comma-separated list of addresses and CIDR prefixes.
func ParseTrustedProxies(list string) ([]netip.Prefix, error) {
	return parsePrefixes("ARKISM_TRUSTED_PROXIES", list)
}

// ParseLocalNetworks reads ARKISM_PUBLIC_LOCAL_NETWORKS, a list like ParseTrustedProxies.
func ParseLocalNetworks(list string) ([]netip.Prefix, error) {
	return parsePrefixes("ARKISM_PUBLIC_LOCAL_NETWORKS", list)
}

func parsePrefixes(name, list string) ([]netip.Prefix, error) {
	var out []netip.Prefix
	for _, item := range strings.Split(list, ",") {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		if prefix, err := netip.ParsePrefix(item); err == nil {
			out = append(out, prefix.Masked())
			continue
		}
		a, err := netip.ParseAddr(item)
		if err != nil {
			return nil, errors.New(name + ": not an address or CIDR: " + item)
		}
		out = append(out, netip.PrefixFrom(a.Unmap(), a.Unmap().BitLen()))
	}
	return out, nil
}
