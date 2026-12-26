package memory

import (
	"context"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	// WebhookLanes is how many webhook deliveries one worker sends at the same time.
	WebhookLanes = 4
	// webhookLease is longer than webhookRunLimit, so a delivery ends before its lease does.
	webhookLease    = 2 * time.Minute
	webhookRunLimit = 90 * time.Second
	// webhookIdleWait: after one lane found nothing due, the others do not look for this long.
	webhookIdleWait = time.Second
)

// webhookDeliveryClaimer leases the next due delivery whose receiver is not in busy.
type webhookDeliveryClaimer interface {
	ClaimWebhookDelivery(ctx context.Context, now time.Time, lease time.Duration, busy []string) (Record, error)
}

// WebhookSender sends the queued webhook deliveries beside the worker's rounds: a receiver
// may take half a minute to answer, and indexing must not wait for it. WebhookLanes loops
// call SendNext on one sender. Each receiver gets one delivery at a time, in order, so a slow
// or dead one holds up only its own.
type WebhookSender struct {
	service *Service
	token   string

	mu        sync.Mutex
	busy      map[string]bool
	idleUntil time.Time
}

// NewWebhookSender returns the sender of one worker; token is the worker's.
func (s *Service) NewWebhookSender(token string) *WebhookSender {
	return &WebhookSender{service: s, token: token, busy: map[string]bool{}}
}

// SendNext sends one due delivery and settles it: done, retried later or failed. ErrNotFound
// means that nothing is due that no other lane is taking care of.
func (w *WebhookSender) SendNext(ctx context.Context) (result error) {
	defer func() {
		if recover() != nil {
			result = ErrUnavailable // the attempt counts, and the other lanes go on
		}
	}()
	ctx, cancel := context.WithTimeout(ctx, webhookRunLimit)
	defer cancel()
	job, receiver, err := w.claim(ctx)
	if err != nil {
		return err
	}
	defer w.release(receiver)
	return w.service.workClaimed(ctx, w.token, job)
}

// claim leases a delivery and marks its receiver in one step, so two lanes never pick the same receiver.
func (w *WebhookSender) claim(ctx context.Context) (Record, string, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	store, ok := w.service.Repo.(webhookDeliveryClaimer)
	if !ok || time.Now().Before(w.idleUntil) {
		return Record{}, "", ErrNotFound
	}
	if err := w.service.CheckRestorePublication(ctx); err != nil {
		return Record{}, "", err
	}
	job, err := store.ClaimWebhookDelivery(ctx, time.Now().UTC(), webhookLease, slices.Collect(maps.Keys(w.busy)))
	if err != nil {
		w.idleUntil = time.Now().Add(webhookIdleWait)
		return Record{}, "", err
	}
	receiver := ""
	if job.WebhookDelivery != nil {
		if hook, err := w.service.Repo.Get(ctx, colWebhooks, job.Scope, job.WebhookDelivery.WebhookID); err == nil && hook.Webhook != nil {
			receiver = webhookReceiver(hook.Webhook.URL)
		}
	}
	w.busy[receiver] = true
	return job, receiver, nil
}

func (w *WebhookSender) release(receiver string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	delete(w.busy, receiver)
	w.idleUntil = time.Time{} // its next delivery may go now
}

// webhookReceiver is the host and port of a webhook's address; ClaimWebhookDelivery splits it the same way.
func webhookReceiver(url string) string {
	if parts := strings.SplitN(url, "/", 4); len(parts) > 2 {
		return parts[2]
	}
	return ""
}

// ClaimWebhookDelivery leases the oldest due delivery to a receiver that is not in busy.
func (p *Postgres) ClaimWebhookDelivery(ctx context.Context, now time.Time, lease time.Duration, busy []string) (Record, error) {
	if p.erasureOnly {
		return Record{}, ErrNotFound
	}
	const free = ` AND NOT EXISTS (
SELECT 1 FROM memory_records AS hook
WHERE hook.collection='webhooks' AND hook.id=job.doc->'webhook_delivery'->>'webhook_id'
AND split_part(hook.doc->'webhook'->>'url','/',3)=ANY($3::text[]))`
	return p.claimJob(ctx, now, lease, claimJobSelectSQL(1, free), []string{webhookDeliveryKind}, now.UTC(), busy)
}
