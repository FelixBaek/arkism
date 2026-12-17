package memory

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// googleLoginFixture is the Google preset pointed at a fake provider that
// plays Google, including the scheme-less issuer Google sometimes sends.
func googleLoginFixture(t *testing.T) (*OIDCLogin, GoogleLoginInput, *fakeIDP) {
	f := newFakeIDP(t)
	g := NewGoogleLogin("client-1", "secret-1", map[string]bool{"me@example.com": true}, "desktop-token")
	g.Issuer = f.srv.URL
	in := GoogleLoginInput{Code: "code-1", CodeVerifier: strings.Repeat("v", 43), RedirectURI: "http://127.0.0.1:53111/callback"}
	return g, in, f
}

func googleClaims(f *fakeIDP, change map[string]any) map[string]any {
	c := map[string]any{"iss": f.srv.URL, "sub": "1", "aud": "client-1", "exp": time.Now().Add(time.Hour).Unix(), "email": "Me@Example.com", "email_verified": true}
	for k, v := range change {
		c[k] = v
	}
	return c
}

func TestGoogleLoginHandsTheDesktopTokenToAnAllowedVerifiedAccount(t *testing.T) {
	g, in, f := googleLoginFixture(t)
	f.set(googleClaims(f, nil))
	out, err := g.Login(testCtx, in)
	if err != nil || out.Token != "desktop-token" || out.Email != "me@example.com" {
		t.Fatal("allowed account refused", out, err)
	}
	if f.form.Get("client_secret") != "secret-1" || f.form.Get("code_verifier") != in.CodeVerifier || f.form.Get("redirect_uri") != in.RedirectURI {
		t.Fatal("code redeemed without PKCE or secret", f.form)
	}
	g.IssuerAliases = map[string]bool{"accounts.google.com": true}
	f.set(googleClaims(f, map[string]any{"iss": "accounts.google.com"}))
	if _, err := g.Login(testCtx, in); err != nil {
		t.Fatal("Google's scheme-less issuer refused", err)
	}
}

func TestGoogleLoginRefusesEveryOtherToken(t *testing.T) {
	g, in, f := googleLoginFixture(t)
	for name, change := range map[string]map[string]any{
		"other app":     {"aud": "client-2"},
		"other issuer":  {"iss": "https://evil.example"},
		"expired":       {"exp": time.Now().Add(-2 * time.Minute).Unix()},
		"unverified":    {"email_verified": false},
		"other account": {"email": "someone@example.com"},
	} {
		f.set(googleClaims(f, change))
		if out, err := g.Login(testCtx, in); !errors.Is(err, ErrDenied) || out.Token != "" {
			t.Fatal(name, "was let in", out, err)
		}
	}
	f.set(googleClaims(f, nil))
	f.sign = f.signRSA(f.other, "rsa-1")
	if _, err := g.Login(testCtx, in); !errors.Is(err, ErrDenied) {
		t.Fatal("a forged signature was let in", err)
	}
	in.Code = "used"
	if _, err := g.Login(testCtx, in); !errors.Is(err, ErrDenied) {
		t.Fatal("rejected code is not a denial", err)
	}
}

func TestGoogleLoginTakesOnlyLoopbackRedirects(t *testing.T) {
	g, in, _ := googleLoginFixture(t)
	for _, redirect := range []string{"https://127.0.0.1:1/cb", "http://example.com:80/cb", "http://127.0.0.1/cb", "http://127.0.0.1:1/cb?x=1"} {
		in.RedirectURI = redirect
		if _, err := g.Login(testCtx, in); !errors.Is(err, ErrInvalid) {
			t.Fatal("non-loopback redirect accepted", redirect, err)
		}
	}
}

func TestGoogleLoginRoutesWithoutConfigurationAreNotFound(t *testing.T) {
	h := Handler(&Service{})
	for _, req := range []*http.Request{httptest.NewRequest("GET", "/v1/auth/google", nil), httptest.NewRequest("POST", "/v1/auth/google", strings.NewReader(`{}`))} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != http.StatusNotFound {
			t.Fatal("google login answered while off", req.Method, w.Code)
		}
	}
	w := httptest.NewRecorder()
	Handler(&Service{GoogleLogin: NewGoogleLogin("client-1", "secret-1", nil, "t")}).ServeHTTP(w, httptest.NewRequest("GET", "/v1/auth/google", nil))
	if w.Code != 200 || !strings.Contains(w.Body.String(), "client-1") || strings.Contains(w.Body.String(), "secret") {
		t.Fatal("config route", w.Code, w.Body.String())
	}
}
