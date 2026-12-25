package memory

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// A receiver that does not answer holds up only its own deliveries: the ones to other
// receivers go out and memories are indexed meanwhile, and it never gets two at once.
func TestSlowWebhookHoldsUpOnlyItsOwnReceiver(t *testing.T) {
	f := webhookFixture(t)
	release, arrived := make(chan struct{}), make(chan string, 4)
	free := sync.OnceFunc(func() { close(release) })
	slow := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { arrived <- r.URL.Path; <-release }))
	t.Cleanup(slow.Close)
	quick := newHookServer(t, http.StatusOK)
	first := f.hook(slow.URL+"/one", false, EventMemoryApproved)
	second := f.hook(slow.URL+"/two", false, EventMemoryApproved)
	other := f.hook(quick.URL, false, EventMemoryApproved)
	approveCandidate(t, f, "the staging rehearsal starts at noon")

	sender := f.svc.NewWebhookSender(f.work)
	ctx, stop := context.WithCancel(testCtx)
	var lanes sync.WaitGroup
	for range WebhookLanes {
		lanes.Go(func() {
			for ctx.Err() == nil {
				if sender.SendNext(ctx) != nil {
					time.Sleep(time.Millisecond)
				}
			}
		})
	}
	t.Cleanup(func() { free(); stop(); lanes.Wait() })
	finished := func(ids ...string) func() bool {
		return func() bool {
			return !slices.ContainsFunc(ids, func(id string) bool { return f.deliveries(id)[0].Status != JobStatusDone })
		}
	}

	path := <-arrived
	eventually(t, "the other receiver waits for the slow one", finished(other.ID))
	if err := f.svc.WorkOnce(testCtx, f.work); err != nil {
		t.Fatal(err)
	}
	if slices.ContainsFunc(f.repo.rows(colJobs), func(j Record) bool { return j.Kind == "embedding" && j.Status != JobStatusDone }) {
		t.Fatal("the memory was not indexed while a webhook waited")
	}
	time.Sleep(20 * time.Millisecond) // the lanes look at the queue meanwhile
	if len(arrived) != 0 {
		t.Fatal("a second delivery went to a receiver that had not answered the first")
	}
	free()
	if next := <-arrived; next == path {
		t.Fatal("the same delivery was sent twice", next)
	}
	eventually(t, "the slow receiver's deliveries did not end", finished(first.ID, second.ID))
	for _, id := range []string{first.ID, second.ID, other.ID} {
		if d := f.deliveries(id)[0]; d.Attempts != 1 {
			t.Fatalf("delivery %+v", d)
		}
	}
}

// eventually polls until ok or fails after five seconds.
func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); !ok(); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal(what)
		}
	}
}

// Four lanes share one look at an empty queue, and a panic in one delivery costs only its attempt.
func TestWebhookSenderIdlesAndContainsAPanic(t *testing.T) {
	f := webhookFixture(t)
	srv := newHookServer(t, http.StatusOK)
	hook := f.hook(srv.URL, false, EventMemoryApproved)
	sender := f.svc.NewWebhookSender(f.work)
	if err := sender.SendNext(testCtx); !errors.Is(err, ErrNotFound) {
		t.Fatal("empty queue", err)
	}
	approveCandidate(t, f, "one look for all lanes")
	if err := sender.SendNext(testCtx); !errors.Is(err, ErrNotFound) || srv.hits() != 0 {
		t.Fatal("looked again at once", err)
	}
	sender.idleUntil = time.Time{}
	f.svc.Extensions.JobHook = panicJobHook{}
	if err := sender.SendNext(testCtx); err == nil {
		t.Fatal("a panicking hook passed")
	}
	f.svc.Extensions.JobHook = nil
	if err := sender.SendNext(testCtx); err != nil || len(sender.busy) != 0 {
		t.Fatal("the lane did not go on after a panic", err, sender.busy)
	}
	if d := f.deliveries(hook.ID)[0]; d.Status != JobStatusDone || d.Attempts != 2 || srv.hits() != 1 {
		t.Fatalf("delivery %+v after %d hits", d, srv.hits())
	}
}

type panicJobHook struct{}

func (panicJobHook) BeforeJob(context.Context, Record) error { panic("hook") }

func TestWebhookReceiverIsTheHostAndPort(t *testing.T) {
	for url, want := range map[string]string{"https://hooks.example.com/a/b": "hooks.example.com", "http://127.0.0.1:81/x": "127.0.0.1:81", "https://hooks.example.com": "hooks.example.com", "": ""} {
		if got := webhookReceiver(url); got != want {
			t.Errorf("%q: %q", url, got)
		}
	}
}

// The claim of the worker's rounds leaves deliveries alone, and the claim of deliveries leaves
// out the receivers that are being sent to, however many wait for them.
func TestPostgresWebhookClaimSkipsBusyReceivers(t *testing.T) {
	p := isolatedPostgres(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Millisecond)
	for id, url := range map[string]string{"slow-1": "https://slow.example.com/a", "slow-2": "https://slow.example.com/b", "quick": "https://quick.example.com:8443/in"} {
		if err := p.Insert(ctx, colWebhooks, Record{ID: id, Scope: scopeA, Kind: webhookKind, Status: "active", Revision: 1, CreatedAt: now, UpdatedAt: now,
			Webhook: &Webhook{URL: url, Events: []string{EventMemoryApproved}, Active: true}}); err != nil {
			t.Fatal(err)
		}
	}
	queue := func(id, hook string, waited time.Duration) {
		at := now.Add(-waited)
		if err := p.Insert(ctx, colJobs, Record{ID: id, Scope: scopeA, Kind: webhookDeliveryKind, Status: JobStatusPending, Revision: 1, CreatedAt: now, UpdatedAt: now, RunAt: &at,
			WebhookDelivery: &WebhookDelivery{WebhookID: hook, Event: EventMemoryApproved, OccurredAt: now}}); err != nil {
			t.Fatal(err)
		}
	}
	queue("a", "slow-1", 5*time.Hour)
	queue("b", "slow-2", 4*time.Hour)
	queue("c", "slow-1", 3*time.Hour)
	queue("d", "quick", 2*time.Hour)
	queue("e", "deleted", time.Hour)
	if _, err := p.ClaimJob(ctx, now, time.Minute); !errors.Is(err, ErrNotFound) {
		t.Fatal("the worker's rounds took a delivery", err)
	}
	for _, step := range []struct {
		busy []string
		want string
	}{{nil, "a"}, {[]string{"slow.example.com"}, "d"}, {[]string{"slow.example.com", "quick.example.com:8443"}, "e"}, {[]string{"slow.example.com"}, ""}, {[]string{"example.com"}, "b"}, {nil, "c"}, {nil, ""}} {
		got, err := p.ClaimWebhookDelivery(ctx, now, time.Minute, step.busy)
		if step.want == "" {
			if !errors.Is(err, ErrNotFound) {
				t.Fatalf("busy %v: claimed %s, %v", step.busy, got.ID, err)
			}
			continue
		}
		if err != nil || got.ID != step.want || got.Status != JobStatusRunning || got.LeaseToken == "" || got.WebhookDelivery == nil {
			t.Fatalf("busy %v: want %s, got %s (%s): %v", step.busy, step.want, got.ID, got.Status, err)
		}
	}
	// A delivery whose worker died is taken again, and still not beside another one to its receiver.
	later := now.Add(2 * time.Minute)
	if got, err := p.ClaimWebhookDelivery(ctx, later, time.Minute, []string{"slow.example.com"}); err != nil || !strings.Contains("de", got.ID) || got.Attempts != 2 {
		t.Fatalf("reclaimed %+v: %v", got, err)
	}
	restricted := *p
	restricted.erasureOnly = true
	if got, err := restricted.ClaimWebhookDelivery(ctx, later, time.Minute, nil); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a recovery store gave a delivery: %s %v", got.ID, err)
	}
}
