package memory

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
)

// leaseRepo is the fake repository with the in-memory lease store beside it.
type leaseRepo struct {
	*fakeRepo
	*MemoryTaskLeases
}

type leaseClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *leaseClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *leaseClock) add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

func newLeaseFixture(t *testing.T) (*fixture, *leaseClock) {
	f := newFixture(t)
	clock := &leaseClock{now: time.Date(2026, 12, 17, 9, 0, 0, 0, time.UTC)}
	f.svc.Repo = leaseRepo{f.repo, &MemoryTaskLeases{Now: clock.Now}}
	return f, clock
}

func acquireLease(f *fixture, token, key, session string, ttl int) (TaskLeaseAcquireOutput, error) {
	return f.svc.AcquireTaskLease(testCtx, token, TaskLeaseInput{Scope: scopeA, ResourceKey: key, TTLSeconds: ttl, SessionID: session})
}

// N callers race for one key; exactly one holds it afterwards.
func TestTaskLeaseConcurrentAcquireHasOneWinner(t *testing.T) {
	f, _ := newLeaseFixture(t)
	const n = 32
	var wg sync.WaitGroup
	results := make([]TaskLeaseAcquireOutput, n)
	errs := make([]error, n)
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			results[i], errs[i] = acquireLease(f, f.agent, "file:internal/mcp/server.go", fmt.Sprintf("session-%d", i), 0)
		}()
	}
	wg.Wait()
	winners, holder := 0, ""
	for i := range n {
		if errs[i] != nil {
			t.Fatal(errs[i])
		}
		if results[i].Acquired {
			winners++
			holder = results[i].Lease.Holder
		}
	}
	if winners != 1 {
		t.Fatalf("winners = %d", winners)
	}
	for i := range n {
		if results[i].Lease.Holder != holder {
			t.Fatalf("loser %d saw holder %q, want %q", i, results[i].Lease.Holder, holder)
		}
	}
}

func TestTaskLeaseRenewExpireAndRelease(t *testing.T) {
	f, clock := newLeaseFixture(t)
	key := "task:migration-0014"
	first, err := acquireLease(f, f.agent, key, "s1", 0)
	if err != nil || !first.Acquired || first.Lease.ExpiresAt.Sub(first.Lease.AcquiredAt) != 300*time.Second || first.Authority != AuthorityDataOnly {
		t.Fatalf("first = %+v %v", first, err)
	}
	if !strings.HasPrefix(first.Lease.Holder, "agent-1|") {
		t.Fatalf("holder = %q", first.Lease.Holder)
	}
	// Another session of the same principal is a different holder.
	other, err := acquireLease(f, f.agent, key, "s2", 0)
	if err != nil || other.Acquired || other.Lease.Holder != first.Lease.Holder || !other.Lease.ExpiresAt.Equal(first.Lease.ExpiresAt) {
		t.Fatalf("other = %+v %v", other, err)
	}
	// The holder renews: the end moves, the start stays.
	clock.add(time.Minute)
	renewed, err := acquireLease(f, f.agent, key, "s1", 600)
	if err != nil || !renewed.Acquired || !renewed.Lease.AcquiredAt.Equal(first.Lease.AcquiredAt) || !renewed.Lease.ExpiresAt.Equal(clock.Now().Add(600*time.Second)) {
		t.Fatalf("renewed = %+v %v", renewed, err)
	}
	// A non-holder may not release it, even with the same session label.
	if _, err := f.svc.ReleaseTaskLease(testCtx, f.human, TaskLeaseInput{Scope: scopeA, ResourceKey: key, SessionID: "s1"}); !errors.Is(err, ErrConflict) || !strings.Contains(err.Error(), "lease held by") {
		t.Fatalf("foreign release = %v", err)
	}
	clock.add(601 * time.Second)
	checkLeaseTakeoverAndRelease(t, f, clock, key)
}

// checkLeaseTakeoverAndRelease: after expiry another caller takes the lease
// over, then releases it once.
func checkLeaseTakeoverAndRelease(t *testing.T, f *fixture, clock *leaseClock, key string) {
	t.Helper()
	if listed, err := f.svc.ListTaskLeases(testCtx, f.human, scopeA, 0); err != nil || len(listed.Items) != 0 {
		t.Fatalf("expired lease listed = %+v %v", listed, err)
	}
	taken, err := acquireLease(f, f.human, key, "s1", 60)
	if err != nil || !taken.Acquired || !strings.HasPrefix(taken.Lease.Holder, "human-1|") || !taken.Lease.AcquiredAt.Equal(clock.Now()) {
		t.Fatalf("takeover = %+v %v", taken, err)
	}
	if listed, err := f.svc.ListTaskLeases(testCtx, f.agent, scopeA, 0); err != nil || len(listed.Items) != 1 || listed.Items[0].ResourceKey != key {
		t.Fatalf("listed = %+v %v", listed, err)
	}
	if listed, err := f.svc.ListTaskLeases(testCtx, f.agent, scopeB, 0); err != nil || len(listed.Items) != 0 {
		t.Fatalf("other space listed = %+v %v", listed, err)
	}
	// The holder releases; a second release finds nothing.
	for _, want := range []bool{true, false} {
		out, err := f.svc.ReleaseTaskLease(testCtx, f.human, TaskLeaseInput{Scope: scopeA, ResourceKey: key, SessionID: "s1"})
		if err != nil || out.Released != want {
			t.Fatalf("release = %+v %v, want %v", out, err, want)
		}
	}
	if again, err := acquireLease(f, f.agent, key, "s9", 0); err != nil || !again.Acquired {
		t.Fatalf("after release = %+v %v", again, err)
	}
}

func TestTaskLeaseInputChecks(t *testing.T) {
	f, _ := newLeaseFixture(t)
	for name, c := range map[string]struct {
		token, key, session string
		ttl                 int
		want                error
	}{
		"ttl too short":  {f.agent, "file:a", "", 9, ErrInvalid},
		"ttl too long":   {f.agent, "file:a", "", 3601, ErrInvalid},
		"empty key":      {f.agent, "", "", 0, ErrInvalid},
		"long key":       {f.agent, strings.Repeat("k", 513), "", 0, ErrInvalid},
		"padded key":     {f.agent, " file:a", "", 0, ErrInvalid},
		"bad session":    {f.agent, "file:a", "a\nb", 0, ErrInvalid},
		"secret key":     {f.agent, "password: hunter2secret", "", 0, ErrSecretDetected},
		"read-only role": {f.work, "file:a", "", 0, ErrDenied},
	} {
		if _, err := acquireLease(f, c.token, c.key, c.session, c.ttl); !errors.Is(err, c.want) {
			t.Errorf("%s: %v, want %v", name, err, c.want)
		}
	}
	for _, ttl := range []int{10, 3600} {
		if out, err := acquireLease(f, f.agent, fmt.Sprintf("file:%d", ttl), "", ttl); err != nil || !out.Acquired {
			t.Fatalf("ttl %d = %+v %v", ttl, out, err)
		}
	}
	// A store without leases is unavailable, not a silent success.
	plain := newFixture(t)
	if _, err := acquireLease(plain, plain.agent, "file:a", "", 0); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("no store = %v", err)
	}
}

// Labels cannot be shifted across the holder's parts.
func TestTaskLeaseHolderIsUnambiguous(t *testing.T) {
	a := taskLeaseHolder("p|x", "", "s")
	b := taskLeaseHolder("p", "x", "s")
	if a == b {
		t.Fatalf("holders collide: %q", a)
	}
	raw, _ := json.Marshal(TaskLeaseAcquireOutput{})
	if !strings.Contains(string(raw), `"acquired":false`) {
		t.Fatalf("acquire output = %s", raw)
	}
}
