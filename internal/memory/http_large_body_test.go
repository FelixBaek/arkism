package memory

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

type countingBody struct {
	io.Reader
	read int
}

func (b *countingBody) Read(p []byte) (int, error) {
	n, err := b.Reader.Read(p)
	b.read += n
	return n, err
}
func (b *countingBody) Close() error { return nil }

// A large body is not read for a token nobody holds, and small ones keep their old path.
func TestPostgresLargeBodyNeedsAKnownToken(t *testing.T) {
	p := isolatedPostgres(t)
	f := newFixture(t)
	if err := p.ProvisionPrincipal(testCtx, PrincipalGrant{PrincipalID: "owner", Role: roleHuman, Token: f.human,
		OrganizationID: scopeA.WorkspaceID, ProjectID: scopeA.ProjectID, Actions: []string{"*"}}); err != nil {
		t.Fatal(err)
	}
	auth, err := NewPostgresAuthorizer(p)
	if err != nil {
		t.Fatal(err)
	}
	f.svc.Repo, f.svc.Auth = p, auth
	h := Handler(f.svc)
	send := func(token string, length int64) (int, int) {
		body := &countingBody{Reader: strings.NewReader(`{"scope":{"workspace_id":"ws-a","project_id":"proj-a"},"text":"` + strings.Repeat("a", 3<<20) + `"}`)}
		req := httptest.NewRequest("POST", "/v1/files/memories", body)
		req.ContentLength = length
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w.Code, body.read
	}
	for _, length := range []int64{3 << 20, -1} {
		if code, read := send(testPrincipalToken("nobody"), length); code != http.StatusForbidden || read != 0 {
			t.Fatalf("unknown token, length %d: %d after %d bytes", length, code, read)
		}
		if code, read := send(f.human, length); code == http.StatusForbidden || read < 3<<20 {
			t.Fatalf("known token, length %d: %d after %d bytes", length, code, read)
		}
	}
	if err := auth.CheckToken(testCtx, ""); !errors.Is(err, ErrDenied) {
		t.Fatal(err)
	}
}

func TestLargeBodiesAreHeldInBoundedNumber(t *testing.T) {
	m := newAuthorizationMux(newFixture(t).svc)
	req := httptest.NewRequest("POST", "/v1/files", nil)
	req.ContentLength = largeBodyBytes + 1
	var releases []func()
	for range largeBodySlots {
		release, err := m.admitLargeBody(req)
		if err != nil {
			t.Fatal(err)
		}
		releases = append(releases, release)
	}
	ctx, cancel := context.WithTimeout(testCtx, 20*time.Millisecond)
	defer cancel()
	if _, err := m.admitLargeBody(req.WithContext(ctx)); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("one more large body was admitted: %v", err)
	}
	small := httptest.NewRequest("GET", "/v1/memories", nil)
	if _, err := m.admitLargeBody(small); err != nil {
		t.Fatal("a small request waited behind large ones", err)
	}
	releases[0]()
	if _, err := m.admitLargeBody(req); err != nil {
		t.Fatal(err)
	}
}
