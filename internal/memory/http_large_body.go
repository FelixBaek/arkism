package memory

import (
	"context"
	"errors"
	"io"
	"net/http"
	"sync"
	"time"
)

const (
	// A body up to largeBodyBytes is read before its token is checked, since the scope is in it.
	largeBodyBytes = 1 << 20
	largeBodySlots = 16
	// largeBodyTokenSlots keeps half the slots out of one token's reach, so its slow uploads stop only itself.
	largeBodyTokenSlots = largeBodySlots / 2
	// A body still arriving after the ordinary read limit goes on in one of these slots, or ends when there is
	// none, so that slow uploads never keep the others from the requests that arrive in time.
	slowBodySlots       = 4
	slowBodyTokenSlots  = slowBodySlots / 2
	largeBodyWait       = 3 * time.Second
	largeBodyRetryAfter = "5" // seconds
)

var errLargeBodiesBusy = errors.New("too many large requests at once")

// largeBodies counts the requests whose large body is in memory, in all and per token.
type largeBodies struct {
	slots, tokenSlots int

	mu    sync.Mutex
	held  map[string]int
	total int
	freed chan struct{} // closed and replaced when a slot is freed
	wait  time.Duration
}

func newLargeBodies(slots, tokenSlots int, wait time.Duration) *largeBodies {
	return &largeBodies{slots: slots, tokenSlots: tokenSlots, held: map[string]int{}, freed: make(chan struct{}), wait: wait}
}

// acquire waits shortly for a slot; release gives it back.
func (l *largeBodies) acquire(ctx context.Context, token string) (release func(), err error) {
	timer := time.NewTimer(l.wait)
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

// hold takes the slot the body needs by now, and gives up the one it had.
func (b *largeBody) hold() error {
	need := b.mux.large
	if b.waited > b.mux.readLimit {
		need = b.mux.slow
	}
	if b.in == need {
		return nil
	}
	release, err := need.acquire(b.ctx, b.token)
	if err != nil {
		b.busy = true
		return err
	}
	if b.release != nil {
		b.release()
	}
	b.in, b.release = need, release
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

// refused: the body was cut off for lack of a slot, so whatever the handler made of the rest is void.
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
	w.Header().Set("Retry-After", largeBodyRetryAfter)
	writeJSON(w, http.StatusServiceUnavailable, map[string]string{"code": "too_many_large_requests"})
}
