package main

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strconv"
	"time"

	"github.com/FelixBaek/arkism/internal/memory"
)

// retentionDays reads a retention env var: def when unset, 0 to keep every row.
func retentionDays(env string, def int) (int, error) {
	raw := os.Getenv(env)
	if raw == "" {
		return def, nil
	}
	days, err := strconv.Atoi(raw)
	if err != nil || days < 0 || days > 3650 {
		return 0, daemonUsageError{env + " must be a number of days from 0 (keep every row) to 3650"}
	}
	return days, nil
}

type auditExpirer interface {
	ExpireAuditEvents(ctx context.Context, cutoff time.Time, execute bool) (int64, error)
	ExpireLLMRequests(ctx context.Context, cutoff time.Time, execute bool) (int64, error)
	ExpireRetrievalTraces(ctx context.Context, cutoff time.Time, execute bool) (int64, error)
}

// runDaemonAuditExpiry counts the audit events and model call traces past retention, logs those
// counts, and with "execute" deletes them. It runs on the schema owner's connection.
func runDaemonAuditExpiry(ctx context.Context, pg *memory.Postgres, cfg daemonOptions, standalone string) error {
	batch, err := retentionBatch()
	if err != nil {
		return err
	}
	if err = pg.SetRetentionBatch(batch); err != nil {
		return err
	}
	return expireAuditEvents(ctx, pg, cfg.AuditExpiry, os.Stdout)
}

// retentionBatch reads MEMORY_AUDIT_EXPIRY_BATCH, the rows one delete
// statement removes (default memory.DefaultRetentionBatch).
func retentionBatch() (int, error) {
	raw := os.Getenv("MEMORY_AUDIT_EXPIRY_BATCH")
	if raw == "" {
		return memory.DefaultRetentionBatch, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 1 || n > memory.MaxRetentionBatch {
		return 0, daemonUsageError{fmt.Sprintf("MEMORY_AUDIT_EXPIRY_BATCH must be 1-%d", memory.MaxRetentionBatch)}
	}
	return n, nil
}

// expireAuditEvents: MEMORY_AUDIT_RETENTION_DAYS (default 30) for audit events, then
// ARKISM_LLM_TRACE_RETENTION_DAYS (default 30) for llm_requests, then
// ARKISM_RETRIEVAL_TRACE_RETENTION_DAYS (default 30) for retrieval_traces.
func expireAuditEvents(ctx context.Context, store auditExpirer, mode string, out io.Writer) error {
	if mode != "preview" && mode != "execute" {
		return daemonUsageError{"-audit-expiry takes preview or execute"}
	}
	if err := expireRows(ctx, "audit events", "MEMORY_AUDIT_RETENTION_DAYS", store.ExpireAuditEvents, mode, out); err != nil {
		return err
	}
	if err := expireRows(ctx, "model call traces", "ARKISM_LLM_TRACE_RETENTION_DAYS", store.ExpireLLMRequests, mode, out); err != nil {
		return err
	}
	return expireRows(ctx, "retrieval traces", "ARKISM_RETRIEVAL_TRACE_RETENTION_DAYS", store.ExpireRetrievalTraces, mode, out)
}

func expireRows(ctx context.Context, label, env string, expire func(context.Context, time.Time, bool) (int64, error), mode string, out io.Writer) error {
	days, err := retentionDays(env, 30)
	if err != nil {
		return err
	}
	if days == 0 {
		_, err = fmt.Fprintf(out, "{\"rows\":%q,\"mode\":\"disabled\",\"count\":0,\"deleted\":0}\n", label)
		return err
	}
	cutoff := time.Now().UTC().Add(-time.Duration(days) * 24 * time.Hour)
	op, cancel := context.WithTimeout(ctx, 10*time.Minute)
	count, err := expire(op, cutoff, false)
	cancel()
	if err != nil {
		return err
	}
	slog.Info(label+" past retention", "mode", mode, "before", cutoff.Format(time.RFC3339), "count", count)
	var deleted int64
	if mode == "execute" {
		// No overall deadline: every batch commits on its own, so a large
		// backlog runs to the end, and an interrupted run resumes where it
		// stopped when started again.
		if deleted, err = expire(ctx, cutoff, true); err != nil {
			return err
		}
	}
	_, err = fmt.Fprintf(out, "{\"rows\":%q,\"mode\":%q,\"before\":%q,\"count\":%d,\"deleted\":%d}\n", label, mode, cutoff.Format(time.RFC3339), count, deleted)
	return err
}
