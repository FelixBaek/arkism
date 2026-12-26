package memory

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strconv"
	"sync"
	"time"
)

const (
	// A body up to largeBodyBytes is read before its token is checked, since the scope is in it.
	largeBodyBytes = 1 << 20
	largeBodySlots = 16
	// largeBodyTokenSlots keeps half the slots out of one token's reach, so its slow uploads stop only itself.
	largeBodyTokenSlots = largeBodySlots / 2
	// A body still arriving after the ordinary read limit goes on in one of these slots, so that slow uploads
	// never keep the others from the requests that arrive in time.
	slowBodySlots      = 4
	slowBodyTokenSlots = slowBodySlots / 2
	// Without one it pauses: nothing more of it is read until one is free. All the bodies a token may start at
	// once fit, two tokens can do so together, and a body beyond that ends.
	pausedBodySlots      = 2 * pausedBodyTokenSlots
	pausedBodyTokenSlots = largeBodyTokenSlots - slowBodyTokenSlots
	// Longer than the slow uploads in front usually need; a fetch of Node.js ends 5 minutes after it began anyway.
	pausedBodyLongest   = 4 * time.Minute
	largeBodyWait       = 3 * time.Second
	largeBodyRetryAfter = "5" // seconds
)

var errLargeBodiesBusy = reasonError{errors.New("too_many_large_requests"), "body: too many large requests at once; send what is missing again, one file after another"}

// largeBodies counts the requests whose large body is in memory, in all and per token.
type largeBodies struct {
	slots, tokenSlots int

	mu    sync.Mutex
	held  map[string]int
	total int
	freed chan struct{} // closed and replaced when a slot is freed
}

func newLargeBodies(slots, tokenSlots int) *largeBodies {
	return &largeBodies{slots: slots, tokenSlots: tokenSlots, held: map[string]int{}, freed: make(chan struct{})}
}

// acquire waits for a slot, at most as long as wait; release gives it back.
func (l *largeBodies) acquire(ctx context.Context, token string, wait time.Duration) (release func(), err error) {
	timer := time.NewTimer(wait)
	defer timer.Stop()
	for {
		l.mu.Lock()
		if l.total < l.slots && l.held[token] < l.tokenSlots {
			l.total++
			l.held[token]++
			l.mu.Unlock()
			return func() { l.release(token) }, nil
		}
		freed := l.freed
		l.mu.Unlock()
		select {
		case <-freed:
		case <-timer.C:
			return nil, errLargeBodiesBusy
		case <-ctx.Done():
			return nil, errLargeBodiesBusy
		}
	}
}

func (l *largeBodies) release(token string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.total--
	if l.held[token]--; l.held[token] == 0 {
		delete(l.held, token)
	}
	close(l.freed)
	l.freed = make(chan struct{})
}

// largeBody is a body that is announced as large, or whose length is unknown. It holds a slot from its first
// byte in the one case, and once it grows past largeBodyBytes in the other.
type largeBody struct {
	io.ReadCloser
	mux     *authorizationMux
	ctx     context.Context
	token   string
	length  int64 // Content-Length; -1 when unknown
	read    int64
	waited  time.Duration // for its bytes, in all
	in      *largeBodies  // where release gives its slot back; nil without one
	release func()
	busy    bool
}

// hold takes the slot the body needs by now, or pauses the body until there is one.
func (b *largeBody) hold() error {
	if b.waited <= b.mux.readLimit {
		return b.take(b.mux.large, b.mux.largeWait)
	}
	if b.take(b.mux.slow, 0) == nil {
		return nil
	}
	if err := b.take(b.mux.paused, 0); err != nil {
		return err
	}
	if u, ok := b.ReadCloser.(*uploadBody); ok && u.wait() {
		if b.length > 0 {
			defer u.resumed()
		} else {
			defer u.arrived(0, nil)
		}
	}
	return b.take(b.mux.slow, b.pause())
}

// pause is how long the body may wait for a slow slot. Of the time that its announced size gives the whole upload
// (uploadLongest) it leaves what the rest needs at the speed seen so far. The size of the others is not known, so
// their pause counts as waiting for bytes (http_upload.go) and lasts as long as the bytes that came allow.
func (b *largeBody) pause() time.Duration {
	spare := time.Duration(b.read/uploadRate)*time.Second - b.waited
	if b.length > 0 && b.read > 0 {
		rest := time.Duration(float64(b.waited) * float64(b.length-b.read) / float64(b.read))
		spare = uploadIdle + time.Duration(b.length/uploadRate)*time.Second - b.waited - rest
	}
	return min(pausedBodyLongest, spare)
}

// take moves the body to a slot of l, and leaves it where it is when none gets free in time.
func (b *largeBody) take(l *largeBodies, wait time.Duration) error {
	if b.in == l {
		return nil
	}
	release, err := l.acquire(b.ctx, b.token, wait)
	if err != nil {
		return err
	}
	if b.release != nil {
		b.release()
	}
	b.in, b.release = l, release
	return nil
}

func (b *largeBody) Read(p []byte) (int, error) {
	if b.busy {
		return 0, errLargeBodiesBusy
	}
	switch {
	case b.length < 0 && b.read <= largeBodyBytes:
		p = p[:min(int64(len(p)), largeBodyBytes+1-b.read)]
	case b.read != b.length: // nothing is left to wait for once all of it is here
		if err := b.hold(); err != nil {
			b.busy = true
			return 0, err
		}
	}
	started := time.Now()
	n, err := b.ReadCloser.Read(p)
	b.waited += time.Since(started)
	b.read += int64(n)
	return n, err
}

// largeBodyHold is a request's share of the slots; done ends it.
type largeBodyHold struct{ body *largeBody }

func (h *largeBodyHold) done() {
	if h.body != nil && h.body.release != nil {
		h.body.release()
	}
}

// refused: the body was cut off for lack of a slot.
func (h *largeBodyHold) refused() bool { return h.body != nil && h.body.busy }

// tokenChecker tells an unknown or revoked token (ErrDenied) from one that names a principal, without a scope.
type tokenChecker interface {
	CheckToken(ctx context.Context, token string) error
}

// tokenCheck is what a look at a request's token found. It is kept with the request, so a large body costs one look.
type tokenCheck struct{ err error }

type tokenCheckKey struct{}

// checkToken refuses a token no principal of this server holds, whatever that one may do. An authorizer
// that cannot tell leaves it to the check of the route.
func (s *Service) checkToken(r *http.Request) error {
	if seen, ok := r.Context().Value(tokenCheckKey{}).(tokenCheck); ok {
		return seen.err
	}
	auth, ok := s.Auth.(tokenChecker)
	if !ok {
		return nil
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	return auth.CheckToken(ctx, bearer(r))
}

// admitLargeBody checks the token of a request with a large or unannounced body before a byte of it is
// read, and bounds how many large bodies are held at once.
func (m *authorizationMux) admitLargeBody(r *http.Request) (*largeBodyHold, error) {
	if r.ContentLength >= 0 && r.ContentLength <= largeBodyBytes {
		return &largeBodyHold{}, nil
	}
	if err := m.service.checkToken(r); err != nil {
		return nil, err
	}
	body := &largeBody{ReadCloser: r.Body, mux: m, ctx: r.Context(), token: bearer(r), length: r.ContentLength}
	if r.ContentLength >= 0 {
		if err := body.hold(); err != nil {
			return nil, err
		}
	}
	r.Body = body
	return &largeBodyHold{body: body}, nil
}

func respondLargeBodiesBusy(w http.ResponseWriter) {
	const answer = `{"code":"too_many_large_requests"}`
	w.Header().Set("Retry-After", largeBodyRetryAfter)
	w.Header().Set(headerContentType, "application/json")
	w.Header().Set("Content-Length", strconv.Itoa(len(answer))) // see uploadBody.drop
	w.WriteHeader(http.StatusServiceUnavailable)
	_, _ = io.WriteString(w, answer)
}
