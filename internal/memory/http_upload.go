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
// limits, and so does one with an unknown token; how many large ones are held at once is in http_large_body.go.
const (
	uploadIdle = 15 * time.Second
	uploadRate = 16 << 10 // bytes a second
	uploadDrop = 5 * time.Second

	requestTimeoutBody = `{"code":"request_timeout"}`
)

var errUploadTimeout = reasonError{errors.New("upload_timeout"), fmt.Sprintf("body: it stopped arriving, or came slower than %d KB a second", uploadRate>>10)}

// slowUpload reports whether r's body may need more than the read limit and its sender may take it.
// The request it returns remembers what the look at the token found.
func (s *Service) slowUpload(r *http.Request, limit time.Duration) (*http.Request, bool) {
	if r.ContentLength >= 0 && r.ContentLength <= int64(min(limit, uploadIdle).Seconds()*uploadRate) || bearer(r) == "" {
		return r, false
	}
	err := s.checkToken(r)
	return r.WithContext(context.WithValue(r.Context(), tokenCheckKey{}, tokenCheck{err})), err == nil
}

// uploadLongest is the most time an upload of size bytes (-1 when unknown) can take, with limit for its work.
// No route takes a larger body than a space bundle.
func uploadLongest(size int64, limit time.Duration) time.Duration {
	if size < 0 || size > spaceStreamMaxBytes {
		size = spaceStreamMaxBytes
	}
	return uploadIdle + time.Duration(size/uploadRate)*time.Second + limit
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
	http.TimeoutHandler(work, uploadLongest(r.ContentLength, limit), requestTimeoutBody).ServeHTTP(&uploadAnswer{ResponseWriter: w, body: u}, r)
	if w.Header().Get("Content-Length") != "" { // without it the client would not see the answer end before this does
		u.drop()
	}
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

// resumed starts the clock again after a pause that the server asked for: no byte could come, so it counts for nothing.
func (u *uploadBody) resumed() {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.since, u.until = time.Now(), time.Time{}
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

// drop sends an answer given before the whole body was here, and throws away what still comes of the body for a
// short time. Closing at once would reset the connection of a client that reads no answer before all is sent.
func (u *uploadBody) drop() {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.ended {
		return
	}
	u.ended = true
	if u.conn.SetReadDeadline(time.Now().Add(uploadDrop)) == nil && u.conn.Flush() == nil {
		_, _ = io.Copy(io.Discard, u.ReadCloser)
	}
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
	if failed != nil {
		w.Header().Del("Content-Length") // of the answer that is replaced
	}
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
