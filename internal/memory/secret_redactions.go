package memory

import (
	"context"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"
)

// Secret redaction statistics. The arkism_secret_redactions_total counter lives in one process and
// is lost on restart, so a write that masked a secret also leaves one audit event per masked kind,
// inspection:redacted:<KIND>, in the same transaction as the record. The event holds the kind and
// the record id only, never a value or a count of characters. GET /v1/secret-redactions/stats reads
// those events back per day and per kind, with the audit trail's own retention and row security.
const secretRedactionAction = "inspection:redacted:"

// auditRedactions records the kinds of secret the inspection masked in the written record.
func auditRedactions(ctx context.Context, tx Tx, scope Scope, actor string, inspection Inspection, id string) error {
	if inspection.redactions == nil {
		return nil
	}
	for _, kind := range slices.Sorted(maps.Keys(*inspection.redactions)) {
		if (*inspection.redactions)[kind] <= 0 {
			continue
		}
		if err := audit(ctx, tx, scope, actor, secretRedactionAction+metricLabel(kind), id); err != nil {
			return err
		}
	}
	return nil
}

// SecretRedactionStats counts stored writes that had a secret masked, over [From, To). One write counts
// once per kind it masked.
type SecretRedactionStats struct {
	Authority string     `json:"authority"`
	From      time.Time  `json:"from"`
	To        time.Time  `json:"to"`
	Total     int64      `json:"total"`
	ByKind    []OpsCount `json:"by_kind"`
	ByDay     []OpsCount `json:"by_day"`
	// Process is what this server process masked since it started, by kind and in values (the
	// in-memory counter behind arkism_secret_redactions_total), across every space it serves.
	Process []OpsCount `json:"process"`
}

// SecretRedactionStats reads the redaction audit events of a space. Only a person reads it.
func (s *Service) SecretRedactionStats(ctx context.Context, token string, scope Scope, from, to time.Time) (SecretRedactionStats, error) {
	out := SecretRedactionStats{Authority: AuthorityDataOnly, From: from, To: to, ByKind: []OpsCount{}, ByDay: []OpsCount{}, Process: []OpsCount{}}
	if _, err := s.opsAuthorize(ctx, token, "read:audit_events", scope, "", roleHuman); err != nil {
		return out, err
	}
	st, err := s.opsStore()
	if err != nil {
		return out, err
	}
	rows, err := st.OpsCounts(ctx, opsCountQuery{Scope: scope, Collection: "audit_events", By: "kind", Bucket: "day", From: from, To: to})
	if err != nil {
		return out, err
	}
	byKind, byDay := map[string]int64{}, map[string]int64{}
	for _, r := range rows {
		kind, ok := strings.CutPrefix(r.Key, secretRedactionAction)
		if !ok {
			continue
		}
		byKind[opsText(kind)] += r.Count
		byDay[r.Bucket] += r.Count
		out.Total += r.Count
	}
	out.ByKind, out.ByDay = sortedOpsCounts(byKind, false), sortedOpsCounts(byDay, true)
	out.Process = processRedactionCounts()
	return out, nil
}

// sortedOpsCounts lists counts by key, or as day buckets in date order.
func sortedOpsCounts(counts map[string]int64, buckets bool) []OpsCount {
	out := make([]OpsCount, 0, len(counts))
	for _, k := range slices.Sorted(maps.Keys(counts)) {
		if buckets {
			out = append(out, OpsCount{Bucket: k, Key: "", Count: counts[k]})
			continue
		}
		out = append(out, OpsCount{Key: k, Count: counts[k]})
	}
	return out
}

func processRedactionCounts() []OpsCount {
	secretRedactions.Lock()
	defer secretRedactions.Unlock()
	out := make([]OpsCount, 0, len(secretRedactions.byKind))
	for _, kind := range slices.Sorted(maps.Keys(secretRedactions.byKind)) {
		out = append(out, OpsCount{Key: kind, Count: int64(min(secretRedactions.byKind[kind], 1<<62))})
	}
	return out
}

func secretRedactionRoutes(mux routeRegistrar, s *Service) {
	mux.HandleFunc("GET /v1/secret-redactions/stats", func(w http.ResponseWriter, r *http.Request) {
		from, to, e := parseOpsRange(r.URL.Query(), true)
		if e != nil {
			respond(w, nil, e)
			return
		}
		v, e := s.SecretRedactionStats(r.Context(), bearer(r), scopeQuery(r), from, to)
		respond(w, v, e)
	})
}
