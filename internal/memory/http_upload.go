package memory

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"sync"
	"time"
)

// A body too large to arrive within the server's read limit over a slow connection (a file, a space
// bundle) may take longer when a caller this server knows sends it: waiting for its bytes does not
// count against the request's time limit. The bytes must keep coming, though. uploadIdle without any,
// or fewer than uploadRate a second on average, ends the upload. Every other body keeps the ordinary
// limits, and so does one with an unknown token: it is held in memory before the token is checked.
const (
	uploadIdle = 15 * time.Second
	uploadRate = 16 << 10 // bytes a second
	// uploadLongest is not the limit of an upload; uploadBody.clock ends one whose work takes too long.
	uploadLongest = 24 * time.Hour

	requestTimeoutBody = `{"code":"request_timeout"}`
)

var errUploadTimeout = reasonError{errors.New("upload_timeout"), fmt.Sprintf("body: it stopped arriving, or came slower than %d KB a second", uploadRate>>10)}

// slowUpload reports whether r's body may need more than the read limit and its sender may take it.
func (s *Service) slowUpload(r *http.Request, limit time.Duration) bool {
	if r.ContentLength >= 0 && r.ContentLength <= int64(min(limit, uploadIdle).Seconds()*uploadRate) {
		return false
	}
	return s.knownCaller(r.Context(), bearer(r))
}

// knownCaller reports whether token belongs to a principal of this server, whatever that one may do.
func (s *Service) knownCaller(ctx context.Context, token string) bool {
	if s.Auth == nil || token == "" {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	const action = "write:sources"
	scope := Scope{WorkspaceID: "default", ProjectID: "default"}
	d, err := s.Auth.Authorize(ctx, token, Authorization{Action: action, Scope: scope, Context: NewContextScope(scope, action, "internal")})
	return err == nil && d.PrincipalID != ""
}

// serveUpload answers r with work, which has limit for everything but waiting for the body.
func serveUpload(w http.ResponseWriter, r *http.Request, work http.Handler, limit time.Duration) {
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	u := &uploadBody{ReadCloser: r.Body, conn: http.NewResponseController(w), limit: limit, left: limit, since: time.Now()}
	u.clock = time.AfterFunc(limit, func() {
		u.mu.Lock()
		u.overdue = true
		u.mu.Unlock()
		cancel()
	})
	defer u.finish()
	_ = u.conn.SetWriteDeadline(time.Time{}) // uploadAnswer sets it when there is something to write
	r = r.WithContext(ctx)
	r.Body = u
	http.TimeoutHandler(work, uploadLongest, requestTimeoutBody).ServeHTTP(&uploadAnswer{ResponseWriter: w, body: u}, r)
}

// uploadBody is the body of a request that serveUpload answers.
type uploadBody struct {
	io.ReadCloser
	conn  *http.ResponseController
	limit time.Duration
	clock *time.Timer // ends the request; it stands still while the server waits for bytes

	mu      sync.Mutex
	left    time.Duration // what is left of limit
	since   time.Time     // when the server last began to wait or to work
	waited  time.Duration
	got     int64
	until   time.Time // when the read under way is given up
	ended   bool      // no read may set a deadline any more
	overdue bool      // the work took longer than limit
	closed  bool
}

func (u *uploadBody) Read(p []byte) (int, error) {
	if !u.wait() {
		return u.ReadCloser.Read(p)
	}
	n, err := u.ReadCloser.Read(p)
	u.arrived(n, err)
	return n, err
}

// wait stops the clock and gives the next read its deadline; false once the body has ended, since the
// connection may belong to the next request then.
func (u *uploadBody) wait() bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.ended {
		return false
	}
	now := time.Now()
	u.clock.Stop()
	u.left -= now.Sub(u.since)
	u.since = now
	idle := min(u.limit, uploadIdle)
	u.until = now.Add(min(idle, idle+time.Duration(u.got/uploadRate)*time.Second-u.waited))
	_ = u.conn.SetReadDeadline(u.until)
	return true
}

func (u *uploadBody) arrived(n int, err error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	now := time.Now()
	u.waited += now.Sub(u.since)
	u.since = now
	u.got += int64(n)
	u.ended = u.ended || err != nil
	if !errors.Is(err, os.ErrDeadlineExceeded) {
		u.until = time.Time{}
	}
	if !u.closed {
		u.clock.Reset(u.left)
	}
}

// finish ends the upload with its request: work that goes on after a time limit must not touch the connection.
func (u *uploadBody) finish() {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.clock.Stop()
	u.ended, u.closed = true, true
}

// failed is why the request ended early, or nil. net/http cancels a request whose read reaches its deadline
// before that read returns, so this looks at the time and not at the read's error.
func (u *uploadBody) failed() error {
	u.mu.Lock()
	defer u.mu.Unlock()
	switch {
	case !u.until.IsZero() && !time.Now().Before(u.until):
		return errUploadTimeout
	case u.overdue:
		return context.DeadlineExceeded
	}
	return nil
}

// uploadAnswer writes the reason in place of the error, or the empty 503, that a request ended early leaves.
type uploadAnswer struct {
	http.ResponseWriter
	body     *uploadBody
	answered bool
}

func (w *uploadAnswer) WriteHeader(status int) {
	_ = w.body.conn.SetWriteDeadline(time.Now().Add(w.body.limit + 5*time.Second))
	failed := w.body.failed()
	switch {
	case errors.Is(failed, errUploadTimeout) && status >= http.StatusBadRequest:
		respond(w.ResponseWriter, nil, failed)
	case failed != nil && status == http.StatusServiceUnavailable:
		w.Header().Set(headerContentType, "application/json")
		w.ResponseWriter.WriteHeader(status)
		_, _ = io.WriteString(w.ResponseWriter, requestTimeoutBody)
	default:
		w.ResponseWriter.WriteHeader(status)
		return
	}
	w.answered = true
}

func (w *uploadAnswer) Write(b []byte) (int, error) {
	if w.answered {
		return len(b), nil
	}
	return w.ResponseWriter.Write(b)
}
