package memory

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
)

const recoverySnapshotScopeLimit = 4096
const recoverySnapshotByteLimit = 128 * 1024 * 1024

// RecoverySnapshot is one database snapshot, not a publication authorization or
// a fence against deletions committed after that snapshot.
type RecoverySnapshot struct {
	Version        int                     `json:"version"`
	SourceIdentity string                  `json:"source_identity"`
	CapturedAt     time.Time               `json:"captured_at"`
	Coverage       string                  `json:"coverage"`
	Ledgers        []DeletionLedger        `json:"ledgers"`
	ReceiptCauses  *[]RecoveryReceiptScope `json:"receipt_causes,omitempty"`
	NativeDynamics *NativeRecoverySnapshot `json:"native_dynamics,omitempty"`
}

// ExportRecoverySnapshot is for the offline backup operator only. No HTTP/MCP
// route calls it. A scoped application connection is explicitly insufficient.
func (p *Postgres) ExportRecoverySnapshot(ctx context.Context) ([]byte, error) {
	return p.exportRecoverySnapshot(ctx, false, "", false)
}

func (p *Postgres) InspectRestoredRecovery(ctx context.Context) ([]byte, error) {
	return p.exportRecoverySnapshot(ctx, true, "", false)
}

// RecoverySnapshotAtWriteGate holds the paused generation while reading. The
// unchanged v3/v4 artifact alone is not proof the gate stayed paused afterward.
func (p *Postgres) RecoverySnapshotAtWriteGate(ctx context.Context, restored bool, generation string) ([]byte, error) {
	if !sourceHashPattern.MatchString(generation) {
		return nil, ErrInvalid
	}
	return p.exportRecoverySnapshot(ctx, restored, generation, false)
}

type RestoredRecoverySnapshot struct {
	Version          int                     `json:"version"`
	RestoredIdentity string                  `json:"restored_identity"`
	RestoreManifest  string                  `json:"restore_manifest"`
	CapturedAt       time.Time               `json:"captured_at"`
	Coverage         string                  `json:"coverage"`
	Ledgers          []DeletionLedger        `json:"ledgers"`
	ReplayKeys       map[string]string       `json:"replay_keys"`
	ReceiptCauses    *[]RecoveryReceiptScope `json:"receipt_causes,omitempty"`
	NativeDynamics   *NativeRecoverySnapshot `json:"native_dynamics,omitempty"`
}

var restoreReplayKeyPattern = regexp.MustCompile(`^restore-(request|work|source)-[0-9a-f]{64}$`)

// RecoveryReviewSnapshot adds verified or explicitly unresolved receipt origins.
func (p *Postgres) RecoveryReviewSnapshot(ctx context.Context, restored bool, generation string) ([]byte, error) {
	if generation != "" && !sourceHashPattern.MatchString(generation) {
		return nil, ErrInvalid
	}
	return p.exportRecoverySnapshot(ctx, restored, generation, true)
}

func (p *Postgres) exportRecoverySnapshot(ctx context.Context, restored bool, generation string, causes bool) ([]byte, error) {
	return p.exportRecoverySnapshotMode(ctx, restored, generation, causes, false)
}

func (p *Postgres) exportRecoverySnapshotMode(ctx context.Context, restored bool, generation string, causes, native bool) ([]byte, error) {
	if p == nil || p.pool == nil || p.tx != nil {
		return nil, ErrInvalid
	}
	mode := pgx.ReadOnly
	if generation != "" {
		mode = pgx.ReadWrite // Row locks are forbidden in PostgreSQL ReadOnly.
	}
	maintenanceConnection, releaseMaintenance, leaseErr := p.maintenanceReadLease(ctx)
	if leaseErr != nil {
		return nil, leaseErr
	}
	defer releaseMaintenance()
	tx, err := maintenanceConnection.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.Serializable, AccessMode: mode})
	if err != nil {
		return nil, pgErr(err)
	}
	defer func() { _ = tx.Rollback(ctx) }() // a no-op after Commit
	if err = disableSnapshotRowSecurity(ctx, tx); err != nil {
		return nil, err
	}
	view := &Postgres{pool: p.pool, tx: tx}
	if generation != "" {
		if err := view.checkPausedRecoveryGate(ctx, generation); err != nil {
			return nil, err
		}
	}
	manifest, err := view.recoverySnapshotManifest(ctx, restored)
	if err != nil {
		return nil, err
	}
	replayKeys := map[string]string{}
	var identity []byte
	var captured time.Time
	if err = tx.QueryRow(ctx, `SELECT value,transaction_timestamp() FROM memory_storage_metadata WHERE key='storage_identity'`).Scan(&identity, &captured); err != nil || len(identity) != 32 {
		return nil, ErrUnavailable
	}
	scopes, err := recoverySnapshotScopes(ctx, view)
	if err != nil {
		return nil, err
	}
	out := RecoverySnapshot{Version: 3, SourceIdentity: hex.EncodeToString(identity), CapturedAt: captured.UTC(), Coverage: "arkism_canonical_tables_v1", Ledgers: make([]DeletionLedger, 0, len(scopes))}
	if causes {
		items := []RecoveryReceiptScope{}
		out.ReceiptCauses = &items
		out.Version = 5
	}
	if err = view.snapshotRecoveryScopesAndNative(ctx, scopes, restored, causes, native, &out, replayKeys); err != nil {
		return nil, err
	}
	var artifact any = out
	if restored {
		artifact = restoredRecoverySnapshot(out, causes, manifest, replayKeys)
	}
	encoded, err := json.Marshal(artifact)
	if err != nil || len(encoded) > recoverySnapshotByteLimit {
		return nil, ErrUnavailable
	}
	if err = tx.Commit(ctx); err != nil {
		return nil, pgErr(err)
	}
	return encoded, nil
}

// maintenanceSnapshot opens a serializable maintenance transaction on p that reads every scope.
// The caller defers rollback; only an explicit view.tx.Commit makes anything durable.
func (p *Postgres) maintenanceSnapshot(ctx context.Context) (view *Postgres, rollback func(), err error) {
	tx, err := p.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.Serializable, AccessMode: pgx.ReadWrite})
	if err != nil {
		return nil, nil, pgErr(err)
	}
	rollback = func() { _ = tx.Rollback(ctx) }
	if _, err = tx.Exec(ctx, `SELECT arkism.check_maintenance_access()`); err != nil {
		rollback()
		return nil, nil, pgErr(err)
	}
	if err = disableSnapshotRowSecurity(ctx, tx); err != nil {
		rollback()
		return nil, nil, err
	}
	return &Postgres{pool: p.pool, tx: tx}, rollback, nil
}

// disableSnapshotRowSecurity lets the snapshot transaction read every scope, and refuses a role
// that would get a partial copy. The row policies admit every row for arkism_init, which may not
// switch them off; a superuser or bypassing role skips them.
func disableSnapshotRowSecurity(ctx context.Context, tx pgx.Tx) error {
	if err := requireOwnerConnection(ctx, tx); err != nil {
		return err
	}
	var bypasses bool
	if err := tx.QueryRow(ctx, `SELECT rolsuper OR rolbypassrls FROM pg_roles WHERE rolname=current_user`).Scan(&bypasses); err != nil {
		return pgErr(err)
	}
	if !bypasses {
		return nil
	}
	_, err := tx.Exec(ctx, `SET LOCAL row_security=off`)
	return pgErr(err)
}

func restoredRecoverySnapshot(out RecoverySnapshot, causes bool, manifest []byte, replayKeys map[string]string) RestoredRecoverySnapshot {
	version := 4
	if causes {
		version = 6
	}
	if out.NativeDynamics != nil {
		version = 8
	}
	return RestoredRecoverySnapshot{Version: version, RestoredIdentity: out.SourceIdentity, RestoreManifest: string(manifest), CapturedAt: out.CapturedAt, Coverage: out.Coverage, Ledgers: out.Ledgers, ReplayKeys: replayKeys, ReceiptCauses: out.ReceiptCauses, NativeDynamics: out.NativeDynamics}
}

func (p *Postgres) checkPausedRecoveryGate(ctx context.Context, generation string) error {
	if err := p.checkRecoveryWriteGateSchema(ctx); err != nil {
		return err
	}
	gate, err := p.recoveryWriteGate(ctx, " FOR SHARE OF g")
	if err != nil {
		return err
	}
	if gate.Gate.State != "paused" || gate.Gate.Generation != generation {
		return ErrConflict
	}
	return nil
}

// recoverySnapshotManifest reads the pending restore manifest of a restored
// store, or checks that a source store carries no restore publication marker.
func (p *Postgres) recoverySnapshotManifest(ctx context.Context, restored bool) ([]byte, error) {
	var manifest []byte
	if restored {
		err := p.tx.QueryRow(ctx, `SELECT value FROM memory_storage_metadata WHERE key='restore_review_pending'`).Scan(&manifest)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, &StoreProblem{"no restore review is pending in the database at MEMORY_DATABASE_URL: this works only between --adopt-restored-blobs and --release-restore-review", ErrUnavailable}
		}
		if err != nil || !sourceHashPattern.Match(manifest) {
			return nil, ErrUnavailable
		}
	} else if err := p.checkRestorePublicationMarker(ctx); err != nil {
		return nil, err
	}
	return manifest, nil
}

// snapshotRecoveryScope appends one scope's ledger and privacy evidence to out
// and returns the byte budget spent so far.
func (p *Postgres) snapshotRecoveryScope(ctx context.Context, scope Scope, restored, causes bool, out *RecoverySnapshot, replayKeys map[string]string, budget int) (int, error) {
	// The review of receipt causes compares single rows and stays with one page.
	ledger, err := buildDeletionLedger(ctx, p, scope, 2, !causes, func(string, string) error { return nil })
	if err != nil {
		return budget, err
	}
	encoded, err := json.Marshal(ledger)
	if err != nil {
		return budget, ErrUnavailable
	}
	budget += len(encoded) + 1
	if budget > recoverySnapshotByteLimit {
		return budget, ErrUnavailable
	}
	if restored || causes {
		if budget, err = p.snapshotPrivacyEvidence(ctx, scope, ledger, restored, causes, out, replayKeys, budget); err != nil {
			return budget, err
		}
	}
	out.Ledgers = append(out.Ledgers, ledger)
	return budget, nil
}

func (p *Postgres) snapshotPrivacyEvidence(ctx context.Context, scope Scope, ledger DeletionLedger, restored, causes bool, out *RecoverySnapshot, replayKeys map[string]string, budget int) (int, error) {
	read := func(after string) ([]Record, error) { return p.RecoveryPrivacyRecords(ctx, scope, after) }
	if causes {
		rows, err := read("")
		if err != nil {
			return budget, err
		}
		item, err := recoveryReceiptCauses(ctx, p, scope, ledger, rows)
		if err != nil {
			return budget, err
		}
		encoded, err := json.Marshal(item)
		if err != nil {
			return budget, ErrUnavailable
		}
		budget += len(encoded) + 1
		if budget > recoverySnapshotByteLimit {
			return budget, ErrUnavailable
		}
		*out.ReceiptCauses = append(*out.ReceiptCauses, item)
	}
	if restored {
		if err := ledgerPages(!causes, read, func(row Record) error {
			pd := row.PrivacyDeletion
			if pd != nil && pd.RequesterType == "human" && pd.RetentionPolicyRef == "external_backup_default_v1" && restoreReplayKeyPattern.MatchString(pd.IdempotencyKey) {
				replayKeys[row.ID] = ContentHash(pd.IdempotencyKey)
				budget += len(row.ID) + 70
			}
			return nil
		}); err != nil {
			return budget, err
		}
	}
	if budget > recoverySnapshotByteLimit {
		return budget, ErrUnavailable
	}
	return budget, nil
}

func recoverySnapshotScopes(ctx context.Context, p *Postgres) ([]Scope, error) {
	rows, err := p.q().Query(ctx, `SELECT workspace_id,project_id,user_id,agent_id FROM (
 SELECT workspace_id,project_id,user_id,agent_id FROM memory_records
 UNION SELECT organization_id,project_id,user_id,agent_id FROM execution_traces
 UNION SELECT organization_id,project_id,user_id,agent_id FROM source_events
 UNION SELECT organization_id,project_id,user_id,agent_id FROM entities
 UNION SELECT organization_id,project_id,user_id,agent_id FROM relations
 ) scopes ORDER BY workspace_id COLLATE "C",project_id COLLATE "C",user_id COLLATE "C",agent_id COLLATE "C" LIMIT $1`, recoverySnapshotScopeLimit+1)
	if err != nil {
		return nil, pgErr(err)
	}
	defer rows.Close()
	out := []Scope{}
	for rows.Next() {
		var scope Scope
		if err = rows.Scan(&scope.WorkspaceID, &scope.ProjectID, &scope.UserID, &scope.AgentID); err != nil {
			return nil, pgErr(err)
		}
		if !validScope(scope) {
			return nil, ErrUnavailable
		}
		for _, value := range []string{scope.WorkspaceID, scope.ProjectID, scope.UserID, scope.AgentID} {
			if !utf8.ValidString(value) || strings.IndexFunc(value, unicode.IsControl) >= 0 {
				return nil, ErrUnavailable
			}
		}
		out = append(out, scope)
		if len(out) > recoverySnapshotScopeLimit {
			return nil, ErrUnavailable
		}
	}
	return out, pgErr(rows.Err())
}

func (p *Postgres) snapshotRecoveryScopesAndNative(ctx context.Context, scopes []Scope, restored, causes, native bool, out *RecoverySnapshot, replayKeys map[string]string) error {
	var err error
	budget := 0
	for _, scope := range scopes {
		if budget, err = p.snapshotRecoveryScope(ctx, scope, restored, causes, out, replayKeys, budget); err != nil {
			return err
		}
	}
	if native {
		projection, err := p.nativeRecoverySnapshotTx(ctx)
		if err != nil {
			return err
		}
		out.NativeDynamics = &projection
		out.Version = 7
	}
	return nil
}
