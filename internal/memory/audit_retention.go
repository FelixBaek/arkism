package memory

import (
	"context"
	"log/slog"
	"time"
)

// ExpireAuditEvents counts the audit events written before cutoff (they are never
// updated, so updated_at is their creation time) and, with
// execute, deletes them. Only a globally visible maintenance role may run it: under row-level
// security any other role would delete just the scopes its token reaches and
// report that as the whole table. cutoff must be at least a day in the past.
func (p *Postgres) ExpireAuditEvents(ctx context.Context, cutoff time.Time, execute bool) (int64, error) {
	return p.expireCollection(ctx, "audit_events", cutoff, execute)
}

// ExpireLLMRequests is ExpireAuditEvents for model call traces (llm_requests rows are never updated either).
func (p *Postgres) ExpireLLMRequests(ctx context.Context, cutoff time.Time, execute bool) (int64, error) {
	return p.expireCollection(ctx, colLLMRequests, cutoff, execute)
}

func (p *Postgres) expireCollection(ctx context.Context, collection string, cutoff time.Time, execute bool) (int64, error) {
	if p == nil || p.pool == nil || p.tx != nil || cutoff.IsZero() || !cutoff.Before(time.Now().Add(-24*time.Hour)) {
		return 0, ErrInvalid
	}
	if _, bound := p.effectiveTokenHash(ctx); bound {
		return 0, ErrDenied
	}
	// Role metadata is safe to inspect before the application gate. A caller
	// without schema USAGE must still receive the explicit owner denial. Every
	// subsequent record read/delete remains behind p.q()'s maintenance gate.
	owner, err := retentionOwner(ctx, p.pool)
	if err != nil {
		return 0, ErrUnavailable
	}
	if !owner {
		return 0, ErrDenied
	}
	if _, ok := retentionBatchSQL[collection]; !ok {
		return 0, ErrInvalid
	}
	if !execute {
		var count int64
		if err := p.q().QueryRow(ctx, `SELECT count(*) FROM memory_records WHERE collection='`+collection+`' AND updated_at < $1`, cutoff).Scan(&count); err != nil {
			return 0, ErrUnavailable
		}
		return count, nil
	}
	// Each statement commits independently. The unchanged cutoff and the rows
	// still present are the resume cursor; interruption cannot skip old rows.
	limit := p.retentionBatchSize()
	var total int64
	for {
		n, err := p.expireCollectionBatch(ctx, collection, cutoff, limit)
		total += n
		if n > 0 {
			slog.Info("retention batch deleted", "rows", collection, "deleted", n, "total", total)
		}
		if err != nil || n == 0 {
			return total, err
		}
	}
}

// DefaultRetentionBatch is how many expired rows one retention statement
// deletes when SetRetentionBatch was not called. Each batch is one transaction.
const DefaultRetentionBatch = 50000

// MaxRetentionBatch bounds one retention transaction's row locks and WAL.
const MaxRetentionBatch = 500000

// SetRetentionBatch sets how many rows each execute-mode retention statement
// deletes (1..MaxRetentionBatch); 0 restores DefaultRetentionBatch.
func (p *Postgres) SetRetentionBatch(n int) error {
	if p == nil || n < 0 || n > MaxRetentionBatch {
		return ErrInvalid
	}
	p.retentionRows = n
	return nil
}

func (p *Postgres) retentionBatchSize() int {
	if p.retentionRows > 0 {
		return p.retentionRows
	}
	return DefaultRetentionBatch
}

// auditRetentionBatchSize caps the public single-batch calls below.
const auditRetentionBatchSize = 1000

// ExpireAuditEventsBatch commits at most limit rows. Reuse the same cutoff after
// interruption and call until zero rows are deleted. No offset or mutable cursor
// is required: deleted rows are the durable progress marker.
func (p *Postgres) ExpireAuditEventsBatch(ctx context.Context, cutoff time.Time, limit int) (int64, error) {
	return p.retentionBatch(ctx, "audit_events", cutoff, limit)
}

func (p *Postgres) ExpireLLMRequestsBatch(ctx context.Context, cutoff time.Time, limit int) (int64, error) {
	return p.retentionBatch(ctx, colLLMRequests, cutoff, limit)
}

func (p *Postgres) retentionBatch(ctx context.Context, collection string, cutoff time.Time, limit int) (int64, error) {
	if p == nil || p.pool == nil || p.tx != nil || limit < 1 || limit > auditRetentionBatchSize || cutoff.IsZero() || !cutoff.Before(time.Now().Add(-24*time.Hour)) {
		return 0, ErrInvalid
	}
	if _, bound := p.effectiveTokenHash(ctx); bound {
		return 0, ErrDenied
	}
	owner, err := retentionOwner(ctx, p.pool)
	if err != nil {
		return 0, ErrUnavailable
	}
	if !owner {
		return 0, ErrDenied
	}
	return p.expireCollectionBatch(ctx, collection, cutoff, limit)
}

func (p *Postgres) expireCollectionBatch(ctx context.Context, collection string, cutoff time.Time, limit int) (int64, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	query, ok := retentionBatchSQL[collection]
	if !ok {
		return 0, ErrInvalid
	}
	// Lock selected rows without SKIP LOCKED: zero must never mean that a
	// concurrent cleanup merely holds the remaining eligible rows.
	tag, err := p.q().Exec(ctx, query, cutoff, limit)
	if err != nil {
		return 0, ErrUnavailable
	}
	return tag.RowsAffected(), nil
}

// The collection is a literal so that even a generic plan can use the partial
// memory_records_retention_order index (migration 0021): each batch reads the
// oldest rows in index order instead of scanning and sorting the collection.
var retentionBatchSQL = map[string]string{
	"audit_events": retentionBatchQuery("audit_events"),
	colLLMRequests: retentionBatchQuery(colLLMRequests),
}

func retentionBatchQuery(collection string) string {
	return `WITH batch AS (
 SELECT ctid FROM memory_records WHERE collection='` + collection + `' AND updated_at < $1
 ORDER BY updated_at LIMIT $2 FOR UPDATE
) DELETE FROM memory_records r USING batch b WHERE r.ctid=b.ctid`
}

// Retention needs global row visibility. Schema/database ownership alone does
// not bypass FORCE RLS and can falsely report a filtered zero as completion.
func retentionOwner(ctx context.Context, q pgQuery) (bool, error) {
	var allowed bool
	err := q.QueryRow(ctx, `SELECT rolsuper OR rolbypassrls OR rolname='arkism_init' FROM pg_roles WHERE rolname=current_user`).Scan(&allowed)
	return allowed, err
}

// requireOwnerConnection stops a command that must see every row when the connected role does not.
func requireOwnerConnection(ctx context.Context, q pgQuery) error {
	owner, err := retentionOwner(ctx, q)
	if err != nil {
		return ErrUnavailable
	}
	if !owner {
		return &StoreProblem{"this command needs the schema owner's connection; set MEMORY_DATABASE_URL to the arkism_init role", ErrDenied}
	}
	return nil
}

// schemaOwner reports whether the connected role may change the schema: a superuser, an RLS-bypassing role, arkism_init, or the owner of the
// arkism schema or of the database.
func schemaOwner(ctx context.Context, q pgQuery) (bool, error) {
	var allowed bool
	err := q.QueryRow(ctx, `SELECT rolsuper OR rolbypassrls OR rolname='arkism_init'
OR EXISTS(SELECT 1 FROM pg_namespace WHERE nspname='arkism' AND nspowner=r.oid)
OR EXISTS(SELECT 1 FROM pg_database WHERE datname=current_database() AND datdba=r.oid)
FROM pg_roles r WHERE rolname=current_user`).Scan(&allowed)
	return allowed, err
}
