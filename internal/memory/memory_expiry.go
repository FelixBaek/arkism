package memory

import (
	"context"
	"time"
)

// MemoryExpiryInput sets or clears (ExpiresAt == nil) the optional end date of
// an active memory. Once that time passes every read path that uses live()
// or the Postgres expires_at filter treats the memory as expired: it is no
// longer recalled, searched or listed as active. A past time is accepted only as
// the memory's valid_to_proposal time: accepting it ends the memory then. Any change
// here, a clear included, settles the proposal.
type MemoryExpiryInput struct {
	Scope            Scope      `json:"scope"`
	ExpectedRevision int64      `json:"expected_revision"`
	ExpiresAt        *time.Time `json:"expires_at"`
}

func (s *Service) SetMemoryExpiry(ctx context.Context, token, id string, in MemoryExpiryInput) (Record, error) {
	if err := checkFields(scopeRule(in.Scope), noSecretRule("scope", structuredText(in.Scope)), revisionRule(in.ExpectedRevision), idRule(id), noSecretRule("id", id)); err != nil {
		return Record{}, err
	}
	now := time.Now().UTC()
	if in.ExpiresAt != nil {
		at := in.ExpiresAt.UTC().Truncate(time.Millisecond)
		if at.Year() > 9999 {
			return Record{}, invalidf("expires_at: must be before the year 10000")
		}
		in.ExpiresAt = &at
	}
	actor, e := s.authorize(ctx, token, "transition:memories", in.Scope, id, "")
	if e != nil {
		return Record{}, e
	}
	if actor.Role != "human" {
		return Record{}, ErrDenied
	}
	if s.Repo == nil {
		return Record{}, ErrUnavailable
	}
	var out Record
	e = s.Repo.Transaction(ctx, func(ctx context.Context, tx Tx) error {
		out = Record{}
		r, e := tx.Get(ctx, "memories", in.Scope, id)
		if e != nil {
			return e
		}
		if r.PrivacyQuarantined || r.ContentErased {
			return ErrNotFound
		}
		if r.ConflictID != "" || r.Revision != in.ExpectedRevision || !live(r) {
			return ErrConflict
		}
		if in.ExpiresAt != nil && !in.ExpiresAt.After(now) && (r.ValidToProposal == nil || !r.ValidToProposal.At.Equal(*in.ExpiresAt)) {
			return invalidf("expires_at: must be later than now")
		}
		r.ExpiresAt, r.ValidToProposal = in.ExpiresAt, nil
		r.Revision++
		r.UpdatedAt = time.Now().UTC()
		if e = tx.Replace(ctx, "memories", r, in.ExpectedRevision); e != nil {
			return e
		}
		action := "set_expiry:memories"
		if in.ExpiresAt == nil {
			action = "clear_expiry:memories"
		}
		if e = audit(ctx, tx, in.Scope, actor.PrincipalID, action, id); e != nil {
			return e
		}
		out = r
		return nil
	})
	if e != nil {
		return Record{}, e
	}
	return out, nil
}
