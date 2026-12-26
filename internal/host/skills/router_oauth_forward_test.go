package skills

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"

	"github.com/FelixBaek/arkism/internal/memory"
)

type forwardStore struct{ *memory.Postgres }

func (forwardStore) CheckRestorePublication(context.Context) error                      { return nil }
func (forwardStore) RegisterOAuthClient(context.Context, memory.OAuthClient, int) error { return nil }

// forwardedRegistrations is the way of a registration: the router, then a real Arkism server.
func forwardedRegistrations(t *testing.T, public *memory.PublicMode) func(peer string, headers map[string]string) int {
	t.Helper()
	server, err := memory.NewOAuthServer("https://arkism.example.com", "")
	if err != nil {
		t.Fatal(err)
	}
	up := httptest.NewServer(memory.Handler(&memory.Service{Repo: forwardStore{}, OAuth: server, Public: public}))
	t.Cleanup(up.Close)
	router, err := newMCPOAuth("on", "https://arkism.example.com", up.URL)
	if err != nil {
		t.Fatal(err)
	}
	return func(peer string, headers map[string]string) int {
		r := httptest.NewRequest("POST", "/oauth/register", strings.NewReader(`{"client_name":"x","redirect_uris":["https://client.example/cb"]}`))
		r.RemoteAddr = peer + ":40000"
		for name, value := range headers {
			r.Header.Set(name, value)
		}
		w := httptest.NewRecorder()
		if !router.serve(w, r) {
			t.Fatal("not forwarded")
		}
		return w.Code
	}
}

func TestForwardedRegistrationsCountByClient(t *testing.T) {
	const proxy = "127.0.0.1" // a TLS proxy or tunnel on the router's machine
	https := func(chain string) map[string]string {
		return map[string]string{"X-Forwarded-For": chain, "X-Forwarded-Proto": "https"}
	}
	docker := []netip.Prefix{netip.MustParsePrefix("172.16.0.0/12")}
	for name, tc := range map[string]struct {
		public *memory.PublicMode
		peer   string
	}{
		"plain":                {nil, proxy},
		"public":               {&memory.PublicMode{TrustedProxies: docker}, proxy},
		"public, docker proxy": {&memory.PublicMode{TrustedProxies: docker}, "172.18.0.5"},
	} {
		t.Run(name, func(t *testing.T) {
			send := forwardedRegistrations(t, tc.public)
			last := 0
			for i := range 12 {
				last = send(tc.peer, https("198.51.100."+string(rune('0'+i%10))+", 203.0.113.7")) // the left part is the client's own claim
			}
			if last != http.StatusTooManyRequests {
				t.Fatalf("the flooding client was not limited: %d", last)
			}
			if code := send(tc.peer, https("203.0.113.8")); code != http.StatusCreated {
				t.Fatalf("another client = %d", code)
			}
		})
	}
}

// A client that reaches the router itself cannot name another address, nor claim https in public mode.
func TestForwardedClientCannotNameItself(t *testing.T) {
	claims := func(i int) map[string]string {
		a := "198.51.100." + string(rune('0'+i%10))
		return map[string]string{"X-Forwarded-For": a, "CF-Connecting-IP": a, "X-Forwarded-Proto": "https"}
	}
	send, last := forwardedRegistrations(t, nil), 0
	for i := range 12 {
		last = send("203.0.113.7", claims(i))
	}
	if last != http.StatusTooManyRequests {
		t.Fatalf("a client chose its own address: %d", last)
	}
	public := &memory.PublicMode{TrustedProxies: []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8")}, ClientIPHeader: "CF-Connecting-IP"}
	if code := forwardedRegistrations(t, public)("203.0.113.7", claims(1)); code != http.StatusForbidden {
		t.Fatalf("plain http from the internet = %d", code)
	}
}
