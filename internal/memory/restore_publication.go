package memory

import (
	"context"
	"encoding/hex"
)

type RestoredRecoveryIdentity struct {
	RestoredIdentity string `json:"restored_identity"`
	RestoreManifest  string `json:"restore_manifest"` // empty: no restore review is pending, as in a copy of the whole server
}

// Read both values in one statement. This identifies the inspected metadata;
// it does not distinguish clones or fence writes after this read.
func (p *Postgres) RecoveryIdentity(ctx context.Context) (RestoredRecoveryIdentity, error) {
	var identity, manifest []byte
	err := p.q().QueryRow(ctx, `SELECT i.value,m.value FROM memory_storage_metadata i
LEFT JOIN memory_storage_metadata m ON m.key='restore_review_pending'
WHERE i.key='storage_identity'`).Scan(&identity, &manifest)
	if err != nil || len(identity) != 32 || manifest != nil && !sourceHashPattern.Match(manifest) {
		return RestoredRecoveryIdentity{}, ErrUnavailable
	}
	return RestoredRecoveryIdentity{hex.EncodeToString(identity), string(manifest)}, nil
}

// RecoverySpaces names the spaces that the bound token may read and that hold a row, whoever wrote it. A name
// that only has grants is not among them.
func (p *Postgres) RecoverySpaces(ctx context.Context) ([]Scope, error) {
	rows, err := p.q().Query(ctx, `SELECT s.org,s.project FROM arkism.permitted_scopes('db:read') s
WHERE EXISTS (SELECT 1 FROM memory_records r WHERE r.collection=ANY($1) AND r.workspace_id=s.org AND r.project_id=s.project) ORDER BY 1,2`, Collections)
	if err != nil {
		return nil, pgErr(err)
	}
	defer rows.Close()
	out := []Scope{}
	for rows.Next() {
		var space Scope
		if err = rows.Scan(&space.WorkspaceID, &space.ProjectID); err != nil {
			return nil, ErrUnavailable
		}
		out = append(out, space)
	}
	return out, pgErr(rows.Err())
}

// A verified blob inventory is not evidence that later deletions were replayed.
// The canonical Postgres store persists this gate independently of file config.
type restoreReviewStore interface {
	RequireRestoreReview(context.Context, string) error
	CheckRestorePublication(context.Context) error
}

func (s *Service) CheckRestorePublication(ctx context.Context) error {
	if store, ok := s.Repo.(restoreReviewStore); ok {
		return store.CheckRestorePublication(ctx)
	}
	// Noncanonical test repositories do not have a restored database. Adoption
	// explicitly requires the capability and cannot silently skip persistence.
	return nil
}

func (p *Postgres) RequireRestoreReview(ctx context.Context, digest string) error {
	if !sourceHashPattern.MatchString(digest) || p == nil || p.pool == nil {
		return ErrInvalid
	}
	return p.Transaction(ctx, func(ctx context.Context, tx Tx) error {
		view, ok := tx.(*Postgres)
		if !ok {
			return ErrUnavailable
		}
		tag, err := view.q().Exec(ctx, `INSERT INTO memory_storage_metadata(key,value) VALUES('restore_review_pending',$1) ON CONFLICT(key) DO UPDATE SET value=EXCLUDED.value WHERE memory_storage_metadata.value=EXCLUDED.value`, []byte(digest))
		if err != nil {
			return pgErr(err)
		}
		if tag.RowsAffected() != 1 {
			return ErrConflict
		}
		return view.requireNativeRestoreReviewTx(ctx, digest)
	})
}

func (p *Postgres) CheckRestorePublication(ctx context.Context) error {
	gate, err := p.recoveryWriteGate(ctx, "")
	if err != nil {
		return ErrUnavailable
	}
	if gate.Gate.State != "open" {
		return ErrRecoveryWritesPaused
	}
	if err := p.checkRestorePublicationMarker(ctx); err != nil {
		return err
	}
	return p.checkNativeRestorePublication(ctx)
}

func (p *Postgres) checkRestorePublicationMarker(ctx context.Context) error {
	var pending bool
	err := p.q().QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM memory_storage_metadata WHERE key='restore_review_pending')`).Scan(&pending)
	if err != nil {
		return pgErr(err)
	}
	if pending {
		return ErrRestoreReviewPending
	}
	return nil
}

// ReleaseRestoreReview removes the restore review marker once the operator has
// replayed the deletions made after the backup. Only a globally visible
// maintenance role (superuser, RLS bypass or arkism_init) may run it, the same
// role the marker could be removed with by hand. A native recovery marker goes
// with it only when the database holds no native dynamics records: then nothing
// is left to reconcile, the marker came from a role that could not see that.
// It reports ErrNotFound when no review is pending, and leaves the marker of a
// database with such records and the write gate as they are.
func (p *Postgres) ReleaseRestoreReview(ctx context.Context) error {
	if p == nil || p.pool == nil || p.tx != nil {
		return ErrInvalid
	}
	if _, bound := p.effectiveTokenHash(ctx); bound {
		return ErrDenied
	}
	if err := requireOwnerConnection(ctx, p.pool); err != nil {
		return err
	}
	return p.Transaction(ctx, func(ctx context.Context, tx Tx) error {
		view, ok := tx.(*Postgres)
		if !ok {
			return ErrUnavailable
		}
		done := []string{"restore_review_pending"}
		native, err := view.nativeRestoreReviewRequiredTx(ctx)
		if err != nil {
			return err
		}
		if !native {
			done = append(done, nativeRecoveryPendingKey)
		}
		tag, err := view.q().Exec(ctx, `DELETE FROM memory_storage_metadata WHERE key=ANY($1)`, done)
		if err != nil {
			return pgErr(err)
		}
		if tag.RowsAffected() == 0 {
			return &StoreProblem{"no restore review is pending in the database at MEMORY_DATABASE_URL, so there is nothing to release", ErrNotFound}
		}
		return nil
	})
}
