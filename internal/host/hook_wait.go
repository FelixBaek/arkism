package host

import (
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sync/atomic"
	"time"
)

// A person waits for a hook, so its requests share one time limit (HookWait). A request the server
// leaves open for hookPatience is checked with /readyz: a busy server answers that and the hook waits
// on, a server that hangs does not and every request of the hook ends at once.
const (
	hookPatience = 2 * time.Second
	hookProbe    = time.Second
	hookMemory   = time.Minute
)

type hookWait struct {
	ctx      context.Context
	stop     context.CancelFunc
	patience time.Duration
	mark     string
}

var hookWaiting atomic.Pointer[hookWait]

// HookWait limits all requests of this process to limit until end is called. mark is a file that
// remembers a server that hangs: for a minute, hooks check /readyz without waiting first.
func HookWait(limit time.Duration, mark string) (end func()) {
	h := &hookWait{patience: hookPatience, mark: mark}
	if st, err := os.Stat(mark); err == nil && time.Since(st.ModTime()).Abs() < hookMemory {
		h.patience = 0
	}
	h.ctx, h.stop = context.WithTimeout(context.Background(), limit)
	hookWaiting.Store(h)
	return func() { hookWaiting.CompareAndSwap(h, nil); h.stop() }
}

// request is the context of one request, and the func to call when it is over.
func (h *hookWait) request(timeout time.Duration) (context.Context, context.CancelFunc) {
	if h == nil {
		return context.WithTimeout(context.Background(), timeout)
	}
	ctx, cancel := context.WithTimeout(h.ctx, timeout)
	answered := func() bool { return ctx.Err() == context.Canceled } // over, and not because its time ran out
	watch := time.AfterFunc(h.patience, func() {
		if answered() || serverAnswers() || answered() {
			return
		}
		if h.patience > 0 { // else the mark is there; it must age, so that a slow server gets the full wait again
			_ = os.MkdirAll(filepath.Dir(h.mark), 0o700)
			_ = os.WriteFile(h.mark, nil, 0o600)
		}
		h.stop()
	})
	return ctx, func() { watch.Stop(); cancel() }
}

// serverAnswers reports whether the API answers anything at all in time.
func serverAnswers() bool {
	ctx, cancel := context.WithTimeout(context.Background(), hookProbe)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, BaseURL+"/readyz", nil)
	if err != nil {
		return false
	}
	resp, err := direct.Do(req)
	if err != nil {
		return false
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
	resp.Body.Close()
	return true
}
