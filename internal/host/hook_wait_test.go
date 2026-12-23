package host

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

// hookServer answers /readyz when ready, and everything else after delay (never when delay is negative).
func hookServer(t *testing.T, ready bool, delay time.Duration) (asked *atomic.Int32) {
	t.Helper()
	asked, over := &atomic.Int32{}, make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/readyz" {
			if !ready {
				<-over
			}
			w.WriteHeader(http.StatusServiceUnavailable) // it is alive all the same
			return
		}
		asked.Add(1)
		wait := time.After(delay)
		if delay < 0 {
			wait = nil
		}
		select {
		case <-wait:
			_, _ = w.Write([]byte(`{"items":[]}`))
		case <-over:
		}
	}))
	t.Cleanup(func() { close(over); srv.Close() })
	token := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(token, []byte("t"), 0o600); err != nil {
		t.Fatal(err)
	}
	base, file := BaseURL, TokenFile
	t.Cleanup(func() { BaseURL, TokenFile = base, file })
	BaseURL, TokenFile = srv.URL, token
	return asked
}

func hookGet(t *testing.T, timeout, least, most time.Duration) error {
	t.Helper()
	start := time.Now()
	_, err := Get("/v1/x", timeout)
	if took := time.Since(start); took < least || took > most {
		t.Errorf("took %v, want %v to %v", took, least, most)
	}
	return err
}

func TestHookWaitGivesUpOnAHangingServer(t *testing.T) {
	asked := hookServer(t, false, -1)
	mark := filepath.Join(t.TempDir(), "state", "server-silent")
	end := HookWait(20*time.Second, mark)
	const full, slack = hookPatience + hookProbe, 700 * time.Millisecond
	if err := hookGet(t, 8*time.Second, full-slack, full+slack); err == nil {
		t.Fatal("no error")
	}
	if err := hookGet(t, 8*time.Second, 0, slack); err == nil || asked.Load() != 1 {
		t.Fatal("the next request of this hook went out", err, asked.Load())
	}
	end()
	end = HookWait(20*time.Second, mark) // the next hook checks at once
	if err := hookGet(t, 8*time.Second, hookProbe-slack, hookProbe+slack); err == nil {
		t.Fatal("no error")
	}
	end()
	old := time.Now().Add(-2 * hookMemory) // later the server gets the full wait again
	if err := os.Chtimes(mark, old, old); err != nil {
		t.Fatal(err)
	}
	defer HookWait(20*time.Second, mark)()
	if err := hookGet(t, hookPatience+hookProbe/2, hookPatience, full); err == nil { // it ran out of its own time first
		t.Fatal("no error")
	}
	time.Sleep(hookProbe)
	if err := hookGet(t, 8*time.Second, 0, slack); err == nil || asked.Load() != 3 {
		t.Fatal("a request went out after the check failed", err, asked.Load())
	}
}

func TestHookWaitLetsABusyServerAnswer(t *testing.T) {
	hookServer(t, true, hookPatience+hookProbe+200*time.Millisecond)
	mark := filepath.Join(t.TempDir(), "server-silent")
	end := HookWait(8*time.Second, mark)
	if err := hookGet(t, 8*time.Second, 0, 8*time.Second); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(mark); err == nil {
		t.Fatal("a busy server was remembered as hanging")
	}
	end()
	end = HookWait(300*time.Millisecond, mark) // all requests share the limit
	if err := hookGet(t, 8*time.Second, 0, time.Second); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	end()
	if err := hookGet(t, 8*time.Second, 0, 8*time.Second); err != nil { // no hook, no limit
		t.Fatal(err)
	}
}
