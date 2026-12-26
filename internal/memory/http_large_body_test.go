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

func largeRequest(token string, length int64, body io.Reader) *http.Request {
	r := httptest.NewRequest("POST", "/v1/files/memories", body)
	r.ContentLength = length
	r.Header.Set("Authorization", "Bearer "+token)
	return r
}

func TestLargeBodiesAreHeldInBoundedNumber(t *testing.T) {
	f := newFixture(t)
	for _, token := range []string{"slow", "owner", "third"} {
		f.auth.actors[token] = actor(token, "agent", false)
	}
	m := newAuthorizationMux(f.svc)
	m.large.wait = 20 * time.Millisecond
	admit := func(token string) (*largeBodyHold, error) {
		return m.admitLargeBody(largeRequest(token, largeBodyBytes+1, nil))
	}
	var holds []*largeBodyHold
	for _, token := range []string{"slow", "owner"} {
		for range largeBodyTokenSlots {
			hold, err := admit(token)
			if err != nil {
				t.Fatal(token, err)
			}
			holds = append(holds, hold)
		}
		if _, err := admit(token); !errors.Is(err, errLargeBodiesBusy) {
			t.Fatalf("%s got more than its share: %v", token, err)
		}
	}
	if _, err := admit("third"); !errors.Is(err, errLargeBodiesBusy) {
		t.Fatalf("one more large body was admitted: %v", err)
	}
	if _, err := m.admitLargeBody(httptest.NewRequest("GET", "/v1/memories", nil)); err != nil {
		t.Fatal("a small request waited behind large ones", err)
	}
	holds[0].done()
	if _, err := admit("third"); err != nil {
		t.Fatal(err)
	}
	for _, hold := range holds[1:] {
		hold.done()
	}
	if m.large.total != 1 || len(m.large.held) != 1 {
		t.Fatal("slots leaked", m.large.total, m.large.held)
	}
}

// Slow uploads of one token, whatever it may do, do not stop another caller, and are told to retry.
func TestSlowUploadsOfOneTokenLeaveRoomForOthers(t *testing.T) {
	f := newFixture(t)
	f.auth.actors["weak"] = actor("weak-1", "agent", false)
	srv := httptest.NewServer(Handler(f.svc))
	defer srv.Close()
	send := func(ctx context.Context, token string, length int64, body io.Reader) (*http.Response, error) {
		r, _ := http.NewRequestWithContext(ctx, "POST", srv.URL+"/v1/files/memories", body)
		r.Header.Set("Authorization", "Bearer "+token)
		r.ContentLength = length
		res, err := http.DefaultClient.Do(r)
		if err == nil {
			res.Body.Close()
		}
		return res, err
	}
	hold, stop := context.WithCancel(testCtx)
	defer stop()
	big := strings.Repeat(" ", largeBodyBytes+2)
	for i := range 2 * largeBodySlots {
		pr, pw := io.Pipe()
		defer pw.Close()
		first := "{"
		if i%2 == 0 {
			first = big // past the limit, so it wants a slot
		}
		go send(hold, "weak", -1, pr)
		go io.WriteString(pw, first)
	}
	time.Sleep(300 * time.Millisecond)
	ctx, cancel := context.WithTimeout(testCtx, 10*time.Second)
	defer cancel()
	for name, body := range map[string]string{"small": "{}", "large": big + "{}"} {
		for _, length := range []int64{-1, int64(len(body))} {
			if res, err := send(ctx, f.human, length, strings.NewReader(body)); err != nil || res.StatusCode == http.StatusServiceUnavailable {
				t.Fatalf("%s body, length %d: %+v %v", name, length, res, err)
			}
		}
	}
	for _, length := range []int64{-1, int64(len(big))} {
		if res, err := send(ctx, "weak", length, strings.NewReader(big)); err != nil || res.StatusCode != http.StatusServiceUnavailable || res.Header.Get("Retry-After") == "" {
			t.Fatalf("one more slow upload, length %d: %+v %v", length, res, err)
		}
	}
}

// Two tokens fill every slot with slow bodies. A third caller's large request still gets one, because a body that
// takes longer than the ordinary read limit goes on in the few slots for slow ones or ends with a word to retry.
func TestSlowUploadsLeaveTheOrdinarySlots(t *testing.T) {
	f := newFixture(t)
	f.auth.actors["weak"], f.auth.actors["other"] = actor("weak-1", "agent", false), actor("other-1", "agent", false)
	srv := httptest.NewServer(handler(f.svc, uploadLimit))
	defer srv.Close()
	client := &http.Client{Transport: &http.Transport{}, Timeout: 30 * time.Second}
	defer client.CloseIdleConnections()
	send := func(token string, body io.Reader) (*http.Response, error) {
		r, _ := http.NewRequestWithContext(testCtx, "POST", srv.URL+"/v1/files/memories", body)
		r.Header.Set("Authorization", "Bearer "+token)
		r.ContentLength = largeBodyBytes + 1
		res, err := client.Do(r)
		if err == nil {
			res.Body.Close()
		}
		return res, err
	}
	const parts = 100 // one every 50 ms: longer than the third caller would wait for a slot
	part := strings.Repeat(" ", (largeBodyBytes+1)/parts)
	type outcome struct {
		token string
		ended bool
	}
	outcomes := make(chan outcome)
	for i := range largeBodySlots {
		token := []string{"weak", "other"}[i%2]
		pr, pw := io.Pipe()
		go func() {
			for range parts {
				if _, err := io.WriteString(pw, part); err != nil {
					return
				}
				time.Sleep(uploadLimit / 20)
			}
			_, _ = io.WriteString(pw, strings.Repeat(" ", (largeBodyBytes+1)%parts))
			pw.Close()
		}()
		go func() {
			res, err := send(token, pr)
			ended := err == nil && res.StatusCode == http.StatusServiceUnavailable && res.Header.Get("Retry-After") != ""
			if !ended && (err != nil || res.StatusCode != http.StatusBadRequest) {
				t.Errorf("a slow upload of %s: %+v %v", token, res, err)
			}
			outcomes <- outcome{token, ended}
		}()
	}
	time.Sleep(uploadLimit / 2)
	if res, err := send(f.human, strings.NewReader(strings.Repeat(" ", largeBodyBytes+1))); err != nil || res.StatusCode != http.StatusBadRequest {
		t.Errorf("an ordinary large request behind slow ones: %+v %v", res, err)
	}
	arrived := map[string]int{}
	for range largeBodySlots {
		if o := <-outcomes; !o.ended {
			arrived[o.token]++
		}
	}
	if arrived["weak"] != slowBodyTokenSlots || arrived["other"] != slowBodyTokenSlots {
		t.Fatal("slow uploads that arrived:", arrived)
	}
}

// A slow body that is all here needs no slot for slow ones any more, whatever its reader asks for next.
func TestSlowBodyThatIsCompleteIsNotCutOff(t *testing.T) {
	f := newFixture(t)
	m := newAuthorizationMux(f.svc)
	m.readLimit = 0
	for range slowBodySlots {
		if _, err := m.slow.acquire(testCtx, ID()); err != nil {
			t.Fatal(err)
		}
	}
	r := largeRequest(f.human, largeBodyBytes+1, strings.NewReader(strings.Repeat(" ", largeBodyBytes+1)))
	hold, err := m.admitLargeBody(r)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadFull(r.Body, make([]byte, largeBodyBytes+1)); err != nil {
		t.Fatal(err)
	}
	if n, err := r.Body.Read(make([]byte, 1)); n != 0 || err != io.EOF || hold.refused() {
		t.Fatal(n, err)
	}
}
