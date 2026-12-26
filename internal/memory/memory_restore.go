package memory

import (
	"context"
	"net/http"
	"time"
)

type MemoryRestoreInput struct {
	Scope            Scope `json:"scope"`
	ExpectedRevision int64 `json:"expected_revision"`
}

// RestoreMemory brings back a memory a person deleted (only a human can move a memory to rejected),
// one the dream archived (dream_archive.go) or one whose end date passed. An end date that has passed
// is cleared: kept, it would hide the memory again at once.
// Only a human can do it, the same permission as the delete; it never revives an erased,
// quarantined or superseded memory, or one nobody approved.
func (s *Service) RestoreMemory(ctx context.Context, token, id string, in MemoryRestoreInput) (Record, error) {
	if !validScope(in.Scope) || !validRunLabel(id, 256) || in.ExpectedRevision < 1 || containsSecret(structuredText(in.Scope)) {
		return Record{}, ErrInvalid
	}
	actor, err := s.authorize(ctx, token, "transition:memories", in.Scope, id, "")
	if err != nil {
		return Record{}, err
	}
	if actor.Role != roleHuman {
		return Record{}, ErrDenied
	}
	if s.Repo == nil {
		return Record{}, ErrUnavailable
	}
	ctx = bindRequestActor(ctx, actor)
	var out Record
	err = s.Repo.Transaction(s.digestCtx(ctx), func(ctx context.Context, tx Tx) error {
		r, err := tx.Get(ctx, colMemories, in.Scope, id)
		if err != nil {
			return err
		}
		if err = memoryRestorable(r, in.ExpectedRevision); err != nil {
			return err
		}
		if err = checkSources(ctx, tx, r); err != nil {
			return err
		}
		if err = checkRelations(ctx, tx, r); err != nil {
			return err
		}
		r.Status = statusActive
		r.Removal = nil
		if memoryEndPassed(r) {
			r.ExpiresAt, r.ValidToProposal = nil, nil
		}
		r.Revision++
		r.UpdatedAt = time.Now().UTC()
		if _, err = writeTransition(ctx, tx, colMemories, r, in.ExpectedRevision, nil, nil, actor); err != nil {
			return err
		}
		if err = reinstateRule(ctx, tx, r, actor); err != nil {
			return err
		}
		if err = recordDecision(ctx, tx, in.Scope, actor.PrincipalID, "memory_restored", id, "", ""); err != nil {
			return err
		}
		if err = audit(ctx, tx, in.Scope, actor.PrincipalID, "transition:memories:restored", id); err != nil {
			return err
		}
		out = r
		return nil
	})
	if err != nil {
		return Record{}, err
	}
	s.afterMemoryApproval(ctx, actor.PrincipalID, &out)
	return out, nil
}

// memoryRestorable rejects an erased or quarantined memory, a stale or conflicted
// revision, and one that is not a deleted, archived or expired memory a person approved.
func memoryRestorable(r Record, expectedRevision int64) error {
	if r.ContentErased || r.PrivacyQuarantined {
		return ErrNotFound
	}
	if err := unchangedMemory(r, expectedRevision); err != nil {
		return err
	}
	if r.Status != "rejected" && r.Status != memoryArchived && !memoryExpired(r) {
		return invalidf("status: the memory is %s; only a deleted, archived or expired one can be restored", r.Status)
	}
	if r.ApprovedBy == "" {
		return invalidf("approved_by: nobody approved this memory, so there is nothing to restore")
	}
	return nil
}

func memoryRestoreRoutes(mux routeRegistrar, s *Service) {
	mux.HandleFunc("POST /v1/memories/{id}/restore", func(w http.ResponseWriter, r *http.Request) {
		var in MemoryRestoreInput
		if !decode(w, r, &in) {
			return
		}
		out, err := s.RestoreMemory(r.Context(), bearer(r), r.PathValue("id"), in)
		respond(w, out, err)
	})
}
