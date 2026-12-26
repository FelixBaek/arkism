package memory

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// uploadLimit is the time a request has in these tests; the connection's own limits are as close to it as the server's.
const uploadLimit = time.Second

type slowBody struct {
	length int // Content-Length; more than the parts hold when the sender stops
	parts  []string
	every  time.Duration
}

// send writes one POST with a body that arrives in parts and returns the status, the body and the time it took.
func (b slowBody) send(t *testing.T, h http.Handler, path, token string) (int, string, time.Duration) {
	t.Helper()
	srv := httptest.NewUnstartedServer(h)
	srv.Config.ReadTimeout, srv.Config.WriteTimeout = uploadLimit, uploadLimit+uploadLimit/10
	srv.Start()
	defer srv.Close()
	conn, err := net.Dial("tcp", srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(20 * uploadLimit))
	start := time.Now()
	fmt.Fprintf(conn, "POST %s HTTP/1.1\r\nHost: localhost\r\nAuthorization: Bearer %s\r\nContent-Type: application/json\r\nContent-Length: %d\r\n\r\n", path, token, b.length)
	go func() {
		for _, part := range b.parts {
			time.Sleep(b.every)
			if _, err := io.WriteString(conn, part); err != nil {
				return // answered before the end
			}
		}
	}()
	resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		t.Fatal("no answer:", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(body), time.Since(start)
}

// padded is text and spaces up to size bytes, cut into equal parts.
func padded(text string, size, parts int, every time.Duration) slowBody {
	text += strings.Repeat(" ", size-len(text))
	b := slowBody{length: size, every: every}
	for i := range parts {
		b.parts = append(b.parts, text[i*size/parts:(i+1)*size/parts])
	}
	return b
}

// A body that takes longer than the read limit arrives when its sender is known; an unknown token keeps the limit.
func TestSlowUploadArrives(t *testing.T) {
	f := newFixture(t)
	in, err := json.Marshal(sourceInput(CreateInput{Scope: scopeA, Text: "The launch notes came over a slow line."}))
	if err != nil {
		t.Fatal(err)
	}
	body := padded(string(in), 96<<10, 20, uploadLimit/10) // 2 s at 48 KB a second
	h := handler(f.svc, uploadLimit)
	if status, answer, _ := body.send(t, h, "/v1/sources", f.human); status != http.StatusCreated {
		t.Fatal("a slow upload was cut off:", status, answer)
	}
	if n := len(f.repo.rows("sources")); n != 1 {
		t.Fatal("stored sources:", n)
	}
	status, _, took := body.send(t, h, "/v1/sources", testPrincipalToken("nobody"))
	if status != http.StatusServiceUnavailable || took > uploadLimit*3/2 {
		t.Fatal("an unknown token held the connection:", status, took)
	}
}

// A body that stops, or that only drips, is given up at the usual limit, and the answer says so.
func TestUploadThatStopsSaysSo(t *testing.T) {
	f := newFixture(t)
	stops := padded("{", 48<<10, 8, uploadLimit/20)
	stops.parts = stops.parts[:4]
	drips := padded("{", 48<<10, 48<<10/200, uploadLimit/10) // 2 KB a second, never silent
	for name, body := range map[string]slowBody{"stops": stops, "drips": drips} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			status, answer, took := body.send(t, handler(f.svc, uploadLimit), "/v1/sources", f.human)
			var out struct{ Code, Detail string }
			_ = json.Unmarshal([]byte(answer), &out)
			if status != http.StatusRequestTimeout || out.Code != "upload_timeout" || !strings.HasPrefix(out.Detail, "body: ") {
				t.Fatalf("status %d, answer %q", status, answer)
			}
			if took > 4*uploadLimit {
				t.Fatal("given up only after", took)
			}
		})
	}
}

// Waiting for the body does not use up the time for the work, and that time stays limited.
func TestUploadWorkKeepsItsTimeLimit(t *testing.T) {
	body := padded("", 96<<10, 15, uploadLimit/10) // 1.5 s
	for name, tc := range map[string]struct {
		work   time.Duration
		status int
		answer string
	}{
		"in time": {uploadLimit / 2, http.StatusOK, "done"},
		"late":    {10 * uploadLimit, http.StatusServiceUnavailable, requestTimeoutBody},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			work := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if n, err := io.Copy(io.Discard, r.Body); n != 96<<10 || err != nil {
					t.Error("body:", n, err)
				}
				select {
				case <-time.After(tc.work):
					_, _ = io.WriteString(w, "done")
				case <-r.Context().Done():
				}
			})
			h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { serveUpload(w, r, work, uploadLimit) })
			if status, answer, took := body.send(t, h, "/", "x"); status != tc.status || answer != tc.answer {
				t.Fatal(status, answer, took)
			}
		})
	}
}

type deadlineRecorder struct {
	*httptest.ResponseRecorder
	set atomic.Int64
}

func (d *deadlineRecorder) SetReadDeadline(time.Time) error { d.set.Add(1); return nil }

// Work that goes on after its answer must not set a deadline: the connection may serve the next request by then.
func TestUploadLetsGoOfTheConnection(t *testing.T) {
	rec := &deadlineRecorder{ResponseRecorder: httptest.NewRecorder()}
	answered, late := make(chan struct{}), make(chan int64)
	work := http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		_, _ = r.Body.Read(make([]byte, 1))
		<-answered
		before := rec.set.Load()
		_, _ = io.Copy(io.Discard, r.Body)
		late <- rec.set.Load() - before
	})
	serveUpload(rec, httptest.NewRequest(http.MethodPost, "/", strings.NewReader("a body that is read in two goes")), work, 10*time.Millisecond)
	close(answered)
	if rec.Code != http.StatusServiceUnavailable || rec.Body.String() != requestTimeoutBody {
		t.Fatal(rec.Code, rec.Body)
	}
	if n := <-late; n != 0 || rec.set.Load() == 0 {
		t.Fatalf("%d deadlines after the answer, %d in all", n, rec.set.Load())
	}
}

// Only a large body, or one of unknown length, of a known caller is an upload; the others cost no look at the token.
func TestSlowUploadNeedsAKnownCaller(t *testing.T) {
	f := newFixture(t)
	small, large := int64(uploadIdle.Seconds()*uploadRate), int64(uploadIdle.Seconds()*uploadRate)+1
	for _, tc := range []struct {
		length int64
		token  string
		want   bool
	}{
		{small, f.human, false}, {large, f.human, true}, {-1, f.agent, true}, {large, testPrincipalToken("nobody"), false}, {large, "", false},
	} {
		r := httptest.NewRequest(http.MethodPost, "/v1/files/memories", nil)
		r.ContentLength = tc.length
		if tc.token != "" {
			r.Header.Set("Authorization", "Bearer "+tc.token)
		}
		if _, got := f.svc.slowUpload(r, 45*time.Second); got != tc.want {
			t.Errorf("length %d: upload %v, want %v", tc.length, got, tc.want)
		}
	}
}

// The whole time an upload may take follows from its size.
func TestUploadLongestFollowsTheSize(t *testing.T) {
	const limit = 45 * time.Second
	for size, want := range map[int64]time.Duration{
		100 * uploadRate:        uploadIdle + 100*time.Second + limit,
		spaceStreamMaxBytes:     uploadIdle + spaceStreamMaxBytes/uploadRate*time.Second + limit,
		spaceStreamMaxBytes + 1: uploadIdle + spaceStreamMaxBytes/uploadRate*time.Second + limit,
		-1:                      uploadIdle + spaceStreamMaxBytes/uploadRate*time.Second + limit,
	} {
		if got := uploadLongest(size, limit); got != want {
			t.Errorf("%d bytes: %s, want %s", size, got, want)
		}
	}
}

// A client that sends all of its body before it reads can do so after an early answer, which is whole at once.
func TestUploadAnsweredEarlyCanBeSentToItsEnd(t *testing.T) {
	busy := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { respondLargeBodiesBusy(w) })
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { serveUpload(w, r, busy, uploadLimit) }))
	defer srv.Close()
	conn, err := net.Dial("tcp", srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(20 * uploadLimit))
	const parts = 20
	fmt.Fprintf(conn, "POST / HTTP/1.1\r\nHost: localhost\r\nContent-Length: %d\r\n\r\n", parts<<20)
	res, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		t.Fatal(err)
	}
	started := time.Now()
	body, err := io.ReadAll(res.Body)
	if err != nil || res.StatusCode != http.StatusServiceUnavailable || !strings.Contains(string(body), "too_many_large_requests") || time.Since(started) > uploadDrop/2 {
		t.Fatal(res.StatusCode, string(body), err, time.Since(started))
	}
	for i := range parts {
		time.Sleep(uploadLimit / 10) // 2 s, longer than net/http keeps a connection it is about to close
		if _, err := conn.Write(make([]byte, 1<<20)); err != nil {
			t.Fatalf("part %d: %v", i, err)
		}
	}
}

// The reason that takes the place of an answer has its own length.
func TestUploadReasonIsNotCutToTheAnswerItReplaces(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		respondLargeBodiesBusy(&uploadAnswer{ResponseWriter: w, body: &uploadBody{conn: http.NewResponseController(w), limit: uploadLimit, overdue: true}})
	}))
	defer srv.Close()
	res, err := http.Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if body, err := io.ReadAll(res.Body); err != nil || string(body) != requestTimeoutBody {
		t.Fatal(string(body), err)
	}
}
