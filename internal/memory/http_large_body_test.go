package memory

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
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
	m.largeWait = 20 * time.Millisecond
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
// takes longer than the ordinary read limit goes on in the few slots for slow ones, or pauses until one is free:
// every upload arrives, though some pause for longer than a request may take.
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
	var uploads sync.WaitGroup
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
		uploads.Go(func() {
			if res, err := send(token, pr); err != nil || res.StatusCode != http.StatusBadRequest {
				t.Errorf("a slow upload of %s: %+v %v", token, res, err)
			}
		})
	}
	time.Sleep(uploadLimit / 2)
	if res, err := send(f.human, strings.NewReader(strings.Repeat(" ", largeBodyBytes+1))); err != nil || res.StatusCode != http.StatusBadRequest {
		t.Errorf("an ordinary large request behind slow ones: %+v %v", res, err)
	}
	uploads.Wait()
}

// fillSlots takes every slot of l and returns what frees them.
func fillSlots(t *testing.T, l *largeBodies) func() {
	t.Helper()
	var held []func()
	for range l.slots {
		release, err := l.acquire(testCtx, ID(), 0)
		if err != nil {
			t.Fatal(err)
		}
		held = append(held, release)
	}
	return func() {
		for _, release := range held {
			release()
		}
	}
}

// slowPart is a part of a body that takes a while to come.
type slowPart struct {
	io.Reader
	wait time.Duration
}

func (p *slowPart) Read(b []byte) (int, error) {
	time.Sleep(p.wait)
	p.wait = 0
	return p.Reader.Read(b)
}

// A batch whose first file is stored waits for a slot. When it gets none, the answer still tells of that file, and
// what was not read is named with the reason; a batch cut off at its first file is turned away as a whole.
func TestSlowBatchKeepsWhatItStored(t *testing.T) {
	const second = `name="file"; filename="b.txt"`
	files := map[string]string{"a.md": "첫 파일 본문", "b.txt": strings.Repeat("둘째 ", 150<<10)}
	meta := `{"scope":` + string(mustJSON(t, scopeA)) + `}`
	send := func(t *testing.T, order []string, free time.Duration) (*httptest.ResponseRecorder, *fakeWikiLLM) {
		t.Helper()
		f, llm := mediaFixture(t, extractAnswer(), extractAnswer())
		m := newAuthorizationMux(f.svc)
		registerFilesCoreHTTP(m, f.svc, nil)
		m.readLimit = 20 * time.Millisecond
		release := fillSlots(t, m.slow)
		if free > 0 {
			time.AfterFunc(free, release)
		} else {
			fillSlots(t, m.paused)
		}
		r := batchRequest(t, meta, files, order, f.human)
		raw, _ := io.ReadAll(r.Body)
		cut := bytes.Index(raw, []byte(second)) + 900<<10 // in the middle of b.txt
		r.Body = io.NopCloser(io.MultiReader(bytes.NewReader(raw[:cut]), &slowPart{bytes.NewReader(raw[cut:]), 50 * time.Millisecond}))
		w := httptest.NewRecorder()
		m.ServeHTTP(w, r)
		return w, llm
	}
	for name, free := range map[string]time.Duration{"waits": 300 * time.Millisecond, "gets no slot": 0} {
		t.Run(name, func(t *testing.T) {
			w, _ := send(t, []string{"a.md", "b.txt"}, free)
			var out FileBatchOutput
			if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &out) != nil || len(out.Files) < 2 || out.Files[0].Result == nil {
				t.Fatalf("%d %.300s", w.Code, w.Body)
			}
			got := out.Files[1]
			if free > 0 && got.Error == "too_many_large_requests" || free == 0 && (got.Error != "too_many_large_requests" || got.Filename != "b.txt" || got.Detail == "" || w.Header().Get("Content-Length") != strconv.Itoa(w.Body.Len())) {
				t.Fatalf("%+v", got)
			}
		})
	}
	w, llm := send(t, []string{"b.txt"}, 0)
	if w.Code != http.StatusServiceUnavailable || w.Header().Get("Retry-After") == "" || len(llm.prompts) != 0 {
		t.Fatalf("%d %.300s, model calls %d", w.Code, w.Body, len(llm.prompts))
	}
}

// A pause ends when the bytes that came no longer allow it.
func TestSlowBodyPausesForAsLongAsItsBytesAllow(t *testing.T) {
	m := newAuthorizationMux(newFixture(t).svc)
	fillSlots(t, m.slow)
	b := &largeBody{mux: m, ctx: testCtx, token: "slow", waited: uploadIdle + time.Second, read: 16 * uploadRate}
	started := time.Now()
	if err := b.hold(); !errors.Is(err, errLargeBodiesBusy) || time.Since(started) > time.Second {
		t.Fatal(err, time.Since(started))
	}
	b.read += uploadRate / 2 // rounded down
	b.waited -= 500 * time.Millisecond
	started = time.Now()
	if err := b.hold(); !errors.Is(err, errLargeBodiesBusy) || time.Since(started) < 400*time.Millisecond {
		t.Fatal(err, time.Since(started))
	}
	b.release()
	if m.paused.total != 0 {
		t.Fatal("slots leaked", m.paused.total)
	}
}

// A body of known size pauses until the ones in front are done, as long as the rest can still come in the time that
// its size gives it: three files of 8 MB that share a line of 125 KB a second all arrive.
func TestSlowBodyOfKnownSizePausesForTheOnesInFront(t *testing.T) {
	const size, speed = 8 << 20, 125 << 10 / 3
	b := &largeBody{length: size, waited: uploadIdle, read: int64(uploadIdle.Seconds()) * speed}
	if inFront := time.Duration((size-b.read)*2/(125<<10)) * time.Second; b.pause() < inFront {
		t.Fatal("it pauses for", b.pause(), "and the two in front need", inFront)
	}
	b.read = int64(uploadIdle.Seconds()) * uploadRate // as slow as it may be: nothing to spare but the first wait
	if got := b.pause(); got > uploadIdle {
		t.Fatal(got)
	}
	b.length, b.read = 200<<20, 100<<20
	if got := b.pause(); got != pausedBodyLongest {
		t.Fatal(got)
	}
	u := &uploadBody{ReadCloser: io.NopCloser(strings.NewReader("")), conn: http.NewResponseController(httptest.NewRecorder()), limit: time.Minute, left: time.Minute, clock: time.NewTimer(time.Minute), since: time.Now()}
	m := newAuthorizationMux(newFixture(t).svc)
	time.AfterFunc(200*time.Millisecond, fillSlots(t, m.slow))
	b = &largeBody{ReadCloser: u, mux: m, ctx: testCtx, token: "slow", length: size, waited: uploadIdle + time.Second, read: size / 2}
	if err := b.hold(); err != nil || u.waited != 0 || u.failed() != nil {
		t.Fatal(err, u.waited, u.failed())
	}
	b.release()
}

// A slow body that is all here needs no slot for slow ones any more, whatever its reader asks for next.
func TestSlowBodyThatIsCompleteIsNotCutOff(t *testing.T) {
	f := newFixture(t)
	m := newAuthorizationMux(f.svc)
	m.readLimit = 0
	fillSlots(t, m.slow)
	fillSlots(t, m.paused)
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
