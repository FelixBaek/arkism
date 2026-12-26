package memory

import (
	"context"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// A decision is one choice a person or the AI made that later questions count: a skill sent to the
// trash, a merge proposal dismissed, a candidate approved after an edit. Each is one audit_events row
// with kind "decision:<kind>", a structured reason code and, when someone gave one, their own words.
// The kinds memory_deleted, memory_edited, memory_restored and memory_erased are what a person did to a saved
// memory. One act is one decision: what follows from it is not counted again (ConflictInput.within, countedProposal).
// A trigger keeps a per-day count of these rows in decision_daily_counts, so audit retention can still delete the
// rows (and the free-text reasons in them) without losing the counts. The counts are the space's, over everybody in it.
const (
	decisionKindPrefix = "decision:"
	decisionReasonMax  = 500
	decisionSummaryMax = 3660
	// decisionCountingMigration names the migration whose day is the first with complete counts (DecisionsDetailedSince).
	decisionCountingMigration = "decision_counting"
)

// Reason codes that say how a decision came about; no code is a person's own choice.
const (
	countedAutomatic = "automatic" // a dream run or a service made it
	countedOrdered   = "ordered"   // the user told an agent to remember it
	countedByHand    = "by_hand"   // the person wrote it in the app
	countedImported  = "imported"  // a person approved a whole import
	countedProposal  = "proposal"  // the answer to a merge proposal, counted as merge_<decision>
)

// A kind and a reason code are short lowercase tokens; anything else in a code is counted as "other"
// so a stray value never blocks the person's action.
var decisionTokenRe = regexp.MustCompile(`^[a-z0-9_]{1,64}$`)

// recordDecision writes one counted decision in the caller's transaction.
func recordDecision(ctx context.Context, tx Tx, scope Scope, actor, kind, id, code, reason string) error {
	return recordDecisions(ctx, tx, scope, actor, kind, id, code, reason, 1)
}

// recordDecisions writes one row that counts as n decisions of the same kind and code; none for n = 0.
func recordDecisions(ctx context.Context, tx Tx, scope Scope, actor, kind, id, code, reason string, n int64) error {
	if n == 0 {
		return nil
	}
	if !decisionTokenRe.MatchString(kind) {
		return ErrInvalid
	}
	if code != "" && !decisionTokenRe.MatchString(code) {
		code = "other"
	}
	reason = strings.TrimSpace(reason)
	if r := []rune(reason); len(r) > decisionReasonMax {
		reason = string(r[:decisionReasonMax])
	}
	if containsSecret(reason) { // the decision still counts; words carrying a secret are not kept
		reason = ""
	}
	if containsSecret(structuredText(scope)) || containsSecret(actor) || containsSecret(id) || len(id) > 512 {
		return ErrSecretDetected
	}
	meta := AuditMetadata{RequestID: auditRequestID(ctx), Decision: "allow", ReasonCode: code, Reason: reason}
	if n > 1 {
		meta.Count = n
	}
	now := time.Now().UTC()
	return tx.Insert(ctx, "audit_events", Record{Audit: auditMeta(ctx, "", meta),
		ID: ID(), Scope: scope, Kind: decisionKindPrefix + kind, Status: "active", Revision: 1, CreatedAt: now, UpdatedAt: now, CreatedBy: actor, CreatedByType: auditActorType(ctx, actor), Target: &Ref{ID: id}})
}

// runInTx runs each step in the caller's transaction, stopping at the first error.
func runInTx(ctx context.Context, tx Tx, steps []func(context.Context, Tx) error) error {
	for _, f := range steps {
		if err := f(ctx, tx); err != nil {
			return err
		}
	}
	return nil
}

// decidedBy is the reason code for a decision a service made on its own rather than a person.
func decidedBy(d Decision) string {
	if d.Role != roleHuman {
		return countedAutomatic
	}
	return ""
}

// recordTransitionDecision counts a candidate review, a skill version approved or rejected (an AI-drafted
// improvement apart from the rest), and a person's status change of a memory or candidate.
func recordTransitionDecision(ctx context.Context, tx Tx, col string, in ChangeInput, r Record, review *CandidateReviewInput, d Decision) error {
	if review != nil {
		kind, code := reviewDecision(r, *review, d)
		return recordDecision(ctx, tx, r.Scope, d.PrincipalID, kind, r.ID, code, review.Reason)
	}
	kind, code := "", decidedBy(d)
	switch col + ":" + in.Status {
	case colSkillVersions + ":approved", colSkillVersions + ":rejected":
		kind = "skill_version_" + in.Status
		if r.Kind == proposedSkillKind || r.Generator != nil {
			kind = "skill_improvement_" + in.Status
		}
	case "memory_candidates:rejected":
		kind = "candidate_reject"
	case "memory_candidates:expired":
		kind = "candidate_expired"
	case colMemories + ":" + statusActive: // the second step of an approval without a review
		kind = "candidate_approve"
	case colMemories + ":rejected":
		kind, code = "memory_deleted", in.ReasonCode
	case colMemories + ":expired":
		kind, code = "memory_deleted", "expired"
	default:
		return nil
	}
	return recordDecision(ctx, tx, r.Scope, d.PrincipalID, kind, r.ID, code, "")
}

// reviewDecision is the kind and reason code a candidate review counts as. The app saves a person's edit of
// a memory as their own correction and approves it in place of the old one: that is an edit, not an approval.
func reviewDecision(r Record, review CandidateReviewInput, d Decision) (string, string) {
	kind := "candidate_" + review.Action
	switch {
	case review.counted != "":
		return kind, review.counted
	case review.Automated || d.Role != roleHuman:
		return kind, countedAutomatic
	case review.Conflict != nil && review.Conflict.Resolution == "replace_old" && r.CreatedByType == roleHuman &&
		slices.Contains(r.Tags, "event:user_corrected_fact") && r.Generator != nil && slices.Contains(personGenerators, r.Generator.Model):
		return "memory_edited", "text"
	case review.Action == "approve" && handWritten(r): // it waited for this review, as on a server that saves nothing by itself
		return kind, countedByHand
	}
	return kind, review.ReasonCode
}

// handWritten reports whether a person wrote this candidate in the app for the server to remember.
func handWritten(c Record) bool {
	return c.CreatedByType == roleHuman && c.Generator != nil && c.Generator.Model == appGenerator && orderedByUser(c)
}

// dreamDecision is the reason code of a review a dream run makes: what the user ordered to be remembered is
// their decision, although the run saves it (capture_instant.go, capture_reconcile.go).
func dreamDecision(atCapture bool, c Record, action string) string {
	switch {
	case !atCapture || action == "reject" || !orderedByUser(c):
		return countedAutomatic
	case handWritten(c):
		return countedByHand
	}
	return countedOrdered
}

// editDecision counts one change a person made to a memory in use; code names what changed.
func editDecision(ctx context.Context, tx Tx, scope Scope, actor, id, code string) error {
	return recordDecision(ctx, tx, scope, actor, "memory_edited", id, code, "")
}

// DecisionCount is one day's count for one decision kind and reason code.
type DecisionCount struct {
	Day        time.Time
	Kind       string
	ReasonCode string
	Count      int64
}

type decisionCounter interface {
	DecisionDailyCounts(ctx context.Context, scope Scope, from time.Time) ([]DecisionCount, error)
	// DecisionsDetailedSince is the first day from which the space's counts are complete: the day this server began
	// to count every change to a saved memory, or the space's first count when that is later.
	DecisionsDetailedSince(ctx context.Context, scope Scope) (time.Time, error)
}

type DecisionSummaryRow struct {
	Period     string `json:"period"` // first day of the period, YYYY-MM-DD (UTC)
	Kind       string `json:"kind"`
	ReasonCode string `json:"reason_code"`
	Count      int64  `json:"count"`
}

type DecisionSummary struct {
	Authority string `json:"authority"`
	Period    string `json:"period"`
	From      string `json:"from"`
	// DetailedSince is the first day (YYYY-MM-DD, UTC) from which changes to saved memories and skill approvals are
	// counted and what happened by itself is told apart. Earlier days hold neither. Older servers do not send it.
	DetailedSince string `json:"detailed_since"`
	// FirstDay is the first day (YYYY-MM-DD, UTC) in the range that holds a count; absent while there is none.
	// The first day of a week or month row can come before it.
	FirstDay string               `json:"first_day,omitempty"`
	Rows     []DecisionSummaryRow `json:"rows"`
}

// periodStart is the first day of the day, ISO week (Monday) or month that holds d.
func periodStart(d time.Time, period string) time.Time {
	d = time.Date(d.Year(), d.Month(), d.Day(), 0, 0, 0, 0, time.UTC)
	switch period {
	case "week":
		return d.AddDate(0, 0, -((int(d.Weekday()) + 6) % 7))
	case "month":
		return d.AddDate(0, 0, 1-d.Day())
	}
	return d
}

// DecisionSummary counts the scope's decisions of the last days days by kind, reason code and period.
// Only a person reads it: the counts describe what people decided.
func (s *Service) DecisionSummary(ctx context.Context, token string, scope Scope, period string, days int) (DecisionSummary, error) {
	out := DecisionSummary{Authority: AuthorityDataOnly, Period: period, Rows: []DecisionSummaryRow{}}
	if out.Period == "" {
		out.Period = "week"
	}
	if days == 0 {
		days = 30
	}
	if !validScope(scope) || (out.Period != "day" && out.Period != "week" && out.Period != "month") || days < 1 || days > decisionSummaryMax {
		return out, ErrInvalid
	}
	d, err := s.authorize(ctx, token, "read:routing", scope, "", "")
	if err != nil {
		return out, err
	}
	if d.Role != roleHuman {
		return out, ErrDenied
	}
	counter, ok := s.Repo.(decisionCounter)
	if !ok {
		return out, ErrUnavailable
	}
	now := time.Now().UTC()
	from := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC).AddDate(0, 0, 1-days)
	out.From = from.Format(time.DateOnly)
	counts, err := counter.DecisionDailyCounts(ctx, Scope{WorkspaceID: scope.WorkspaceID, ProjectID: scope.ProjectID}, from)
	if err != nil {
		return out, err
	}
	since, err := counter.DecisionsDetailedSince(ctx, Scope{WorkspaceID: scope.WorkspaceID, ProjectID: scope.ProjectID})
	if err != nil {
		return out, err
	}
	out.DetailedSince = since.Format(time.DateOnly)
	at := map[[3]string]int{}
	for _, c := range counts {
		if day := c.Day.Format(time.DateOnly); out.FirstDay == "" || day < out.FirstDay {
			out.FirstDay = day
		}
		key := [3]string{periodStart(c.Day, out.Period).Format(time.DateOnly), strings.TrimPrefix(c.Kind, decisionKindPrefix), c.ReasonCode}
		if i, seen := at[key]; seen {
			out.Rows[i].Count += c.Count
			continue
		}
		at[key] = len(out.Rows)
		out.Rows = append(out.Rows, DecisionSummaryRow{Period: key[0], Kind: key[1], ReasonCode: key[2], Count: c.Count})
	}
	return out, nil
}

// Decisions only the desktop sees: whether the person followed the AI's advice.
var clientDecisionKinds = map[string]bool{"ai_help_accepted": true, "ai_help_discarded": true}

type DecisionReport struct {
	Scope    Scope  `json:"scope"`
	Kind     string `json:"kind"`
	TargetID string `json:"target_id"`
}

// ReportDecision records a decision the server cannot see, under the permission that asked for the AI help.
func (s *Service) ReportDecision(ctx context.Context, token string, in DecisionReport) error {
	if !validScope(in.Scope) || !clientDecisionKinds[in.Kind] || !validRunLabel(in.TargetID, 256) {
		return ErrInvalid
	}
	d, err := s.authorize(ctx, token, "write:crew", in.Scope, in.TargetID, "")
	if err != nil {
		return err
	}
	if d.Role != roleHuman {
		return ErrDenied
	}
	return s.Repo.Transaction(ctx, func(ctx context.Context, tx Tx) error {
		return recordDecision(ctx, tx, in.Scope, d.PrincipalID, in.Kind, in.TargetID, "", "")
	})
}

func decisionRoutes(mux routeRegistrar, s *Service) {
	mux.HandleFunc("GET /v1/decisions/summary", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		days := 0
		if v := q.Get("days"); v != "" {
			n, err := strconv.Atoi(v)
			if err != nil {
				respond(w, nil, ErrInvalid)
				return
			}
			days = n
		}
		v, e := s.DecisionSummary(r.Context(), bearer(r), scopeQuery(r), q.Get("period"), days)
		respond(w, v, e)
	})
	mux.HandleFunc("POST /v1/decisions", func(w http.ResponseWriter, r *http.Request) {
		var in DecisionReport
		if !decode(w, r, &in) {
			return
		}
		respond(w, map[string]bool{"recorded": true}, s.ReportDecision(r.Context(), bearer(r), in))
	})
}

// DecisionDailyCounts reads the per-day counts under the caller's row-level security.
func (p *Postgres) DecisionDailyCounts(ctx context.Context, scope Scope, from time.Time) ([]DecisionCount, error) {
	if !validScope(scope) {
		return nil, ErrInvalid
	}
	rows, err := p.q().Query(ctx, `SELECT day,kind,reason_code,count FROM decision_daily_counts
WHERE workspace_id=$1 AND project_id=$2 AND day>=$3::date ORDER BY day,kind,reason_code`, scope.WorkspaceID, scope.ProjectID, from.Format(time.DateOnly))
	if err != nil {
		return nil, ErrUnavailable
	}
	defer rows.Close()
	out := []DecisionCount{}
	for rows.Next() {
		var c DecisionCount
		if err := rows.Scan(&c.Day, &c.Kind, &c.ReasonCode, &c.Count); err != nil {
			return nil, ErrUnavailable
		}
		out = append(out, c)
	}
	if rows.Err() != nil {
		return nil, ErrUnavailable
	}
	return out, nil
}

// DecisionsDetailedSince reads the day the counting migration was applied, or the space's first count when later.
func (p *Postgres) DecisionsDetailedSince(ctx context.Context, scope Scope) (time.Time, error) {
	if !validScope(scope) {
		return time.Time{}, ErrInvalid
	}
	var day time.Time
	if err := p.q().QueryRow(ctx, `SELECT GREATEST((applied_at AT TIME ZONE 'UTC')::date,
 (SELECT min(day) FROM decision_daily_counts WHERE workspace_id=$1 AND project_id=$2))
FROM schema_migrations WHERE name=$3`, scope.WorkspaceID, scope.ProjectID, decisionCountingMigration).Scan(&day); err != nil {
		return time.Time{}, ErrUnavailable
	}
	return day, nil
}
