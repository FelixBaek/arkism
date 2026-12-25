package memory

import (
	"context"
	"slices"
	"time"
)

// RecoveryPrivacyRequest is evidence, not a command or proof of erasure.
// Keep holds visible and never export reasons, actor details or runtime data.
type RecoveryPrivacyRequest struct {
	ID              string    `json:"id"`
	Revision        int64     `json:"revision"`
	TargetType      string    `json:"target_type"`
	TargetIDs       []string  `json:"target_ids"`
	State           string    `json:"state"`
	LegalHoldStatus string    `json:"legal_hold_status"`
	RequestedAt     time.Time `json:"requested_at"`
}

type recoveryDeletionReader interface {
	RecoveryPrivacyRecords(ctx context.Context, scope Scope, after string) ([]Record, error)
}

func (p *Postgres) RecoveryPrivacyRecords(ctx context.Context, scope Scope, after string) ([]Record, error) {
	if checkScope(scope) != nil {
		return nil, ErrInvalid
	}
	return p.selectRecords(ctx, colJobs, scope, "kind=$6 AND id>$7", []any{privacyDeletionKind, after}, "id ASC", deletionLedgerLimit+1)
}

func recoveryPrivacyRequests(ctx context.Context, tx Tx, scope Scope, whole bool, check ledgerReadCheck) ([]RecoveryPrivacyRequest, error) {
	reader, ok := tx.(recoveryDeletionReader)
	if !ok {
		return nil, ErrUnavailable
	}
	out := []RecoveryPrivacyRequest{}
	seen := map[string]bool{}
	err := ledgerPages(whole, func(after string) ([]Record, error) { return reader.RecoveryPrivacyRecords(ctx, scope, after) }, func(row Record) error {
		pd := row.PrivacyDeletion
		if row.Scope != scope || row.Kind != privacyDeletionKind || row.Revision < 1 || pd == nil || seen[row.ID] {
			return ErrUnavailable
		}
		request, ok := recoveryPrivacyRequest(scope, row.ID, pd)
		if !ok {
			return ErrUnavailable
		}
		if err := check("read:privacy_deletion", row.ID); err != nil {
			return err
		}
		seen[row.ID] = true
		out = append(out, RecoveryPrivacyRequest{ID: row.ID, Revision: row.Revision, TargetType: pd.TargetType, TargetIDs: request.TargetIDs, State: pd.State, LegalHoldStatus: pd.LegalHoldStatus, RequestedAt: pd.RequestedAt})
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// recoveryPrivacyRequest rebuilds and validates the request a privacy row
// recorded; false means the row cannot be trusted as evidence.
func recoveryPrivacyRequest(scope Scope, id string, pd *PrivacyDeletion) (PrivacyDeletionRequest, bool) {
	request := PrivacyDeletionRequest{Scope: scope, TargetType: pd.TargetType, TargetIDs: slices.Clone(pd.TargetIDs), IdempotencyKey: pd.IdempotencyKey, Reason: pd.Reason, RetentionPolicyRef: pd.RetentionPolicyRef}
	_, knownState := privacyStateTransitions[pd.State]
	knownState = knownState || pd.State == privacyCompleted || pd.State == privacyCancelled || pd.State == privacyFailed
	if validatePrivacyRequest(&request) != nil || id != privacyJobID(scope, pd.RequesterID, pd.IdempotencyKey) || !slices.Contains([]string{"human", "service"}, pd.RequesterType) || pd.RequesterID == "" || !knownState || !slices.Contains([]string{privacyHoldNone, privacyHoldHeld, privacyHoldReleased}, pd.LegalHoldStatus) || pd.RequestedAt.IsZero() || pd.RequestedAt.After(time.Now()) {
		return request, false
	}
	return request, true
}
