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
	largeBodyWait       = 3 * time.Second
	largeBodyRetryAfter = "5" // seconds
)

var errLargeBodiesBusy = errors.New("too many large requests at once")

// largeBodies counts the requests whose large body is in memory, in all and per token.
type largeBodies struct {
	mu    sync.Mutex
	held  map[string]int
	total int
	freed chan struct{} // closed and replaced when a slot is freed
	wait  time.Duration
}

func newLargeBodies() *largeBodies {
	return &largeBodies{held: map[string]int{}, freed: make(chan struct{}), wait: largeBodyWait}
}

// acquire waits shortly for a slot; release gives it back.
func (l *largeBodies) acquire(ctx context.Context, token string) (release func(), err error) {
	timer := time.NewTimer(l.wait)
	defer timer.Stop()
	for {
		l.mu.Lock()
		if l.total < largeBodySlots && l.held[token] < largeBodyTokenSlots {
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

// unannouncedBody is a body of unknown length. It takes a slot once it grows past largeBodyBytes.
type unannouncedBody struct {
	io.ReadCloser
	bodies  *largeBodies
	ctx     context.Context
	token   string
	read    int64
	release func()
	busy    bool
}

func (b *unannouncedBody) Read(p []byte) (int, error) {
	if b.busy {
		return 0, errLargeBodiesBusy
	}
	if b.release == nil {
		if b.read > largeBodyBytes {
			release, err := b.bodies.acquire(b.ctx, b.token)
			if err != nil {
				b.busy = true
				return 0, err
			}
			b.release = release
		} else {
			p = p[:min(int64(len(p)), largeBodyBytes+1-b.read)]
		}
	}
	n, err := b.ReadCloser.Read(p)
	b.read += int64(n)
	return n, err
}

// largeBodyHold is a request's share of the slots; done ends it.
type largeBodyHold struct {
	release func()
	body    *unannouncedBody
}

func (h *largeBodyHold) done() {
	if h.release != nil {
		h.release()
	}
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
	token := bearer(r)
	if r.ContentLength < 0 {
		body := &unannouncedBody{ReadCloser: r.Body, bodies: m.large, ctx: r.Context(), token: token}
		r.Body = body
		return &largeBodyHold{body: body}, nil
	}
	release, err := m.large.acquire(r.Context(), token)
	return &largeBodyHold{release: release}, err
}

func respondLargeBodiesBusy(w http.ResponseWriter) {
	w.Header().Set("Retry-After", largeBodyRetryAfter)
	writeJSON(w, http.StatusServiceUnavailable, map[string]string{"code": "too_many_large_requests"})
}
