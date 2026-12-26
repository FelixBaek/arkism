package memory

import (
	"context"
	"time"
)

// MemoryExpiryInput sets or clears (ExpiresAt == nil) the optional end date of
// an active memory. Once that time passes every read path that uses live()
// or the Postgres expires_at filter treats the memory as expired: it is no
// longer recalled, searched or listed as active. A later date, or none, brings an
// expired memory back. A past time is accepted only as the valid_to_proposal time of
// a memory still in use: accepting it ends the memory then. Any change here, a clear
// included, settles the proposal.
type MemoryExpiryInput struct {
	Scope            Scope      `json:"scope"`
	ExpectedRevision int64      `json:"expected_revision"`
	ExpiresAt        *time.Time `json:"expires_at"`
}

// memoryEndPassed reports a memory whose end date has passed.
func memoryEndPassed(r Record) bool { return r.ExpiresAt != nil && !r.ExpiresAt.After(time.Now()) }

// memoryExpired reports a memory out of use because its end date passed. The dream writes the status
// expired later (dream.go expireOne), so until then such a memory is still stored as active.
func memoryExpired(r Record) bool {
	return r.Status == "expired" || r.Status == statusActive && memoryEndPassed(r)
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
	revived := false
	e = s.Repo.Transaction(s.digestCtx(ctx), func(ctx context.Context, tx Tx) error {
		out = Record{}
		r, e := tx.Get(ctx, "memories", in.Scope, id)
		if e != nil {
			return e
		}
		if r.PrivacyQuarantined || r.ContentErased {
			return ErrNotFound
		}
		if e = unchangedMemory(r, in.ExpectedRevision); e != nil {
			return e
		}
		revived = memoryExpired(r) && r.ApprovedBy != ""
		if !live(r) && !revived {
			return errMemoryNotInUse
		}
		if in.ExpiresAt != nil && !in.ExpiresAt.After(now) && (revived || r.ValidToProposal == nil || !r.ValidToProposal.At.Equal(*in.ExpiresAt)) {
			return invalidf("expires_at: must be later than now")
		}
		r.Status, r.ExpiresAt, r.ValidToProposal = statusActive, in.ExpiresAt, nil
		r.Revision++
		r.UpdatedAt = time.Now().UTC()
		if e = replaceMemoryExpiry(ctx, tx, r, in.ExpectedRevision, revived, actor); e != nil {
			return e
		}
		kind := "memory_edited"
		if revived {
			kind = "memory_restored"
		}
		if e = recordDecision(ctx, tx, in.Scope, actor.PrincipalID, kind, id, "expiry", ""); e != nil {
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
	if revived {
		s.afterMemoryApproval(ctx, actor.PrincipalID, &out)
	}
	return out, nil
}

// replaceMemoryExpiry stores the new end date; a memory that had expired is put back in use the way
// a restore does it (memory_restore.go).
func replaceMemoryExpiry(ctx context.Context, tx Tx, r Record, prev int64, revived bool, actor Decision) error {
	if !revived {
		return tx.Replace(ctx, colMemories, r, prev)
	}
	if err := checkSources(ctx, tx, r); err != nil {
		return err
	}
	if err := checkRelations(ctx, tx, r); err != nil {
		return err
	}
	if _, err := writeTransition(ctx, tx, colMemories, r, prev, nil, nil, actor); err != nil {
		return err
	}
	return reinstateRule(ctx, tx, r, actor)
}
