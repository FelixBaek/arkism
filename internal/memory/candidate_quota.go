package memory

import (
	"context"
	"errors"
	"slices"
	"time"
)

var candidateQuotaScope = Scope{WorkspaceID: "101-internal", ProjectID: "candidate-quota"}

// personGenerators name a person instead of a model as the author of a captured text: the app's own
// add and fix form, and the ark:remember command.
var personGenerators = []string{appGenerator, "user-command"}

const appGenerator = "user"

// aiWritten reports whether the daily limit counts a new candidate. The credential's role decides
// first: what an agent, a service or a pipeline writes counts whatever its request says. Only a
// person's credential, which may add candidates without a generator anyway, can name the person as
// the author; hooks that run on that credential name their model and are counted.
// A space bundle that a person imports or clones holds memories that person kept, not new writing.
func aiWritten(role string, in CreateInput) bool {
	return requiresGenerator(role, "memory_candidates") || in.Generator != nil && !slices.Contains(personGenerators, in.Generator.Model) && *in.Generator != spaceGenerator
}

// candidateLimit is the day's limit that applies to a new candidate. What the user ordered to be
// remembered may use as much again: a day in which the AI noticed a lot must not refuse the user's own
// words, and an agent that calls everything an order is still stopped.
func candidateLimit(limit int, r Record) int {
	if orderedClaim(r) {
		return min(2*limit, 100000)
	}
	return limit
}

// orderedClaim: the candidate is what the user ordered to be remembered (userOrder), read from its tags.
func orderedClaim(r Record) bool {
	return slices.Contains(r.Tags, "event:explicit_remember") && claimBasis(r) == "explicit_user"
}

func reserveCandidate(ctx context.Context, tx Tx, scope Scope, accepted time.Time, limit int) error {
	if limit < 1 || limit > 100000 {
		return ErrUnavailable
	}
	if local, ok := tx.(interface {
		ReserveCandidateQuota(context.Context, Scope, time.Time, int) error
	}); ok {
		return local.ReserveCandidateQuota(ctx, scope, accepted, limit)
	}
	id := "candidate-quota-" + accepted.UTC().Format("2006-01-02")
	r, e := tx.Get(ctx, "jobs", candidateQuotaScope, id)
	if errors.Is(e, ErrNotFound) {
		return tx.Insert(ctx, "jobs", Record{ID: id, Scope: candidateQuotaScope, Kind: "candidate_quota", Status: "done", Revision: 1, QuotaUsed: 1, CreatedAt: accepted, UpdatedAt: accepted})
	}
	if e != nil {
		return e
	}
	if r.Kind != "candidate_quota" || r.Status != "done" || r.QuotaUsed < 1 || r.Revision < 1 {
		return ErrUnavailable
	}
	if r.QuotaUsed >= limit {
		return ErrCandidateQuota
	}
	previous := r.Revision
	r.QuotaUsed++
	r.Revision++
	r.UpdatedAt = accepted
	return tx.Replace(ctx, "jobs", r, previous)
}
