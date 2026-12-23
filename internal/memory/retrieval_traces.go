package memory

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"maps"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// A retrieval trace is one row per recall search (Service.Search) and per skill routing
// (Service.RouteSkills): the query, the result ids and scores, the tokens handed back (estimated),
// how long it took and who asked. Migration 0013 keeps them in retrieval_traces; memoryd -audit-expiry
// deletes them after ARKISM_RETRIEVAL_TRACE_RETENTION_DAYS (default 30).
//
// A trace never fails or slows the search: it is built from the finished answer, then written by a
// background goroutine with its own short deadline. When retrievalTraceSlots writers are already busy
// the trace is dropped instead of queued, and a write error is ignored.
const (
	RetrievalTraceRecall     = "recall"
	RetrievalTraceSkillRoute = "skill_route"

	retrievalTraceQueryMax     = 512 // characters, as the table's CHECK
	retrievalTraceResultsMax   = 50
	retrievalTraceListDefault  = 50
	retrievalTraceListMax      = 200
	retrievalTraceWriteTimeout = 2 * time.Second
	retrievalTracePartDigits   = 1e6
	retrievalTraceLanesMax     = 16
)

var (
	retrievalTraceSlots  = make(chan struct{}, 8)
	retrievalTraceWrites sync.WaitGroup // lets tests wait for the background writes
)

type RetrievalTraceResult struct {
	ID    string  `json:"id"`
	Score float64 `json:"score"`
	// Parts break a recall hit's score down (absent for a skill routing and for rows written before it).
	Parts *RetrievalTraceParts `json:"parts,omitempty"`
}

// RetrievalTraceParts is why a recall hit scored as it did, from the same numbers the search used: each
// lane's fusion credit (their sum is the fused reciprocal-rank score), then the reranker's score and the
// recency and outcome factors the score was multiplied by, when they applied. Numbers are rounded to
// retrievalTracePartDigits places and lanes are the fixed recall lane names, so a row stays small.
type RetrievalTraceParts struct {
	Lanes   map[string]float64 `json:"lanes,omitempty"`
	Fused   float64            `json:"fused"`
	Rerank  *float64           `json:"rerank,omitempty"`
	Recency *float64           `json:"recency,omitempty"`
	Outcome *float64           `json:"outcome,omitempty"`
}

type RetrievalTrace struct {
	ID    string `json:"id"`
	Scope Scope  `json:"scope"`
	Kind  string `json:"kind"`
	Query string `json:"query"`
	// QueryWithheld: the query carried a secret, or its space is encrypted, so it was not kept.
	QueryWithheld   bool                   `json:"query_withheld,omitempty"`
	Results         []RetrievalTraceResult `json:"results"`
	EstimatedTokens int                    `json:"estimated_tokens"`
	LatencyMS       int64                  `json:"latency_ms"`
	Actor           string                 `json:"actor"`
	CreatedAt       time.Time              `json:"created_at"`
}

// RetrievalTraceQuery pages a space's traces newest first. User and agent narrow the scope when set.
type RetrievalTraceQuery struct {
	Scope  Scope
	Kind   string
	Limit  int
	Cursor string
}

type RetrievalTracePage struct {
	Authority  string           `json:"authority"`
	Items      []RetrievalTrace `json:"items"`
	NextCursor string           `json:"next_cursor,omitempty"`
}

// retrievalTraceCursor is the last row of a page: the next page starts strictly after it.
type retrievalTraceCursor struct {
	CreatedAt time.Time `json:"t"`
	ID        string    `json:"id"`
}

type retrievalTraceStore interface {
	InsertRetrievalTrace(context.Context, RetrievalTrace) error
	ListRetrievalTraces(ctx context.Context, scope Scope, kind string, after *retrievalTraceCursor, limit int) ([]RetrievalTrace, error)
}

// newRetrievalTrace bounds what is kept: the query to retrievalTraceQueryMax characters (none when
// it carries a secret) and the results to the first retrievalTraceResultsMax.
func newRetrievalTrace(kind string, scope Scope, actor Decision, query string, results []RetrievalTraceResult, tokens int, start time.Time) RetrievalTrace {
	t := RetrievalTrace{ID: ID(), Scope: scope, Kind: kind, Results: results[:min(len(results), retrievalTraceResultsMax)],
		EstimatedTokens: max(tokens, 0), LatencyMS: max(time.Since(start).Milliseconds(), 0), Actor: actor.PrincipalID,
		CreatedAt: time.Now().UTC().Truncate(time.Microsecond)}
	query = strings.ToValidUTF8(strings.TrimSpace(query), "")
	if containsSecret(query) {
		t.QueryWithheld = true
		return t
	}
	if utf8.RuneCountInString(query) > retrievalTraceQueryMax {
		query = string([]rune(query)[:retrievalTraceQueryMax])
	}
	t.Query = query
	return t
}

// estimateTokens is approxTokens without the one token it gives empty text.
func estimateTokens(text string) int {
	if text == "" {
		return 0
	}
	return approxTokens(text)
}

// recallTraceResults lists a recall's hits and the tokens they hand back: the budget's own count
// when the search kept one, else an estimate from the returned text.
func recallTraceResults(out ContextBundle) ([]RetrievalTraceResult, int) {
	results := make([]RetrievalTraceResult, 0, min(len(out.Items), retrievalTraceResultsMax))
	tokens := estimateTokens(out.ContextData)
	for _, h := range out.Items {
		if len(results) < retrievalTraceResultsMax {
			results = append(results, RetrievalTraceResult{ID: h.ID, Score: h.Score, Parts: retrievalTraceParts(h)})
		}
		tokens += estimateTokens(h.Text) + estimateTokens(h.Summary)
	}
	if out.TokensUsed > 0 {
		tokens = out.TokensUsed
	}
	return results, tokens
}

func roundTracePart(v float64) float64 {
	return math.Round(v*retrievalTracePartDigits) / retrievalTracePartDigits
}

// roundTracePartIf is the rounded v when set, else nil.
func roundTracePartIf(v float64, set bool) *float64 {
	if !set {
		return nil
	}
	r := roundTracePart(v)
	return &r
}

// retrievalTraceParts is the hit's score breakdown, or nil when fusion left none (a hit that did not
// come through recall fusion).
func retrievalTraceParts(h Hit) *RetrievalTraceParts {
	if len(h.laneCredits) == 0 {
		return nil
	}
	p := &RetrievalTraceParts{Lanes: make(map[string]float64, min(len(h.laneCredits), retrievalTraceLanesMax)), Rerank: roundTracePartIf(h.rerankScore, h.reranked)}
	for _, lane := range slices.Sorted(maps.Keys(h.laneCredits)) {
		p.Fused += h.laneCredits[lane]
		if len(p.Lanes) < retrievalTraceLanesMax {
			p.Lanes[lane] = roundTracePart(h.laneCredits[lane])
		}
	}
	p.Fused = roundTracePart(p.Fused)
	p.Recency, p.Outcome = roundTracePartIf(h.boosts[0], h.boosted), roundTracePartIf(h.boosts[1], h.boosted)
	return p
}

// skillRouteTraceResults lists each judged candidate with suitability × confidence; the tokens are
// the routing answer the caller reads.
func skillRouteTraceResults(out RouteResult) ([]RetrievalTraceResult, int) {
	results := make([]RetrievalTraceResult, 0, min(len(out.Judgments), retrievalTraceResultsMax))
	for _, j := range out.Judgments[:min(len(out.Judgments), retrievalTraceResultsMax)] {
		results = append(results, RetrievalTraceResult{ID: j.ID, Score: j.Suitability * j.Confidence})
	}
	body, _ := json.Marshal(out)
	return results, estimateTokens(string(body))
}

func (s *Service) traceRecall(ctx context.Context, in SearchInput, actor Decision, out ContextBundle, start time.Time) {
	results, tokens := recallTraceResults(out)
	s.writeRetrievalTrace(ctx, newRetrievalTrace(RetrievalTraceRecall, in.Scope, actor, in.Query, results, tokens, start))
}

func (s *Service) traceSkillRoute(ctx context.Context, in SearchInput, actor Decision, out RouteResult, err error, start time.Time) {
	if err != nil {
		return
	}
	results, tokens := skillRouteTraceResults(out)
	s.writeRetrievalTrace(ctx, newRetrievalTrace(RetrievalTraceSkillRoute, in.Scope, actor, in.Query, results, tokens, start))
}

// writeRetrievalTrace stores t in the background, or drops it when no store or writer slot is free.
func (s *Service) writeRetrievalTrace(ctx context.Context, t RetrievalTrace) {
	store, ok := s.Repo.(retrievalTraceStore)
	if !ok || !validScope(t.Scope) {
		return
	}
	select {
	case retrievalTraceSlots <- struct{}{}:
	default:
		return
	}
	// Decided before the goroutine, which must not read the service's fields while a caller may
	// still change them.
	s.withholdEncryptedQuery(ctx, &t)
	retrievalTraceWrites.Add(1)
	go func() {
		defer retrievalTraceWrites.Done()
		defer func() { <-retrievalTraceSlots }()
		defer func() { _ = recover() }() // a broken store must not take the process down
		op, cancel := context.WithTimeout(context.WithoutCancel(ctx), retrievalTraceWriteTimeout)
		defer cancel()
		_ = store.InsertRetrievalTrace(op, t)
	}()
}

func encodeRetrievalTraceCursor(t RetrievalTrace) string {
	body, _ := json.Marshal(retrievalTraceCursor{CreatedAt: t.CreatedAt, ID: t.ID})
	return base64.RawURLEncoding.EncodeToString(body)
}

func decodeRetrievalTraceCursor(raw string) (*retrievalTraceCursor, error) {
	if raw == "" {
		return nil, nil
	}
	body, err := base64.RawURLEncoding.Strict().DecodeString(raw)
	var c retrievalTraceCursor
	if err != nil || len(body) > 512 || json.Unmarshal(body, &c) != nil || c.ID == "" || c.CreatedAt.IsZero() {
		return nil, invalidf("cursor: not a cursor this endpoint returned")
	}
	return &c, nil
}

func retrievalTraceQueryError(q *RetrievalTraceQuery) error {
	if q.Limit == 0 {
		q.Limit = retrievalTraceListDefault
	}
	return checkFields(scopeRule(q.Scope), oneOfRule("kind", q.Kind, "", RetrievalTraceRecall, RetrievalTraceSkillRoute), rangeRule("limit", q.Limit, 1, retrievalTraceListMax))
}

// ListRetrievalTraces pages the space's retrieval traces, newest first. Only a person reads them:
// the queries are what people and their agents asked.
func (s *Service) ListRetrievalTraces(ctx context.Context, token string, q RetrievalTraceQuery) (RetrievalTracePage, error) {
	out := RetrievalTracePage{Authority: AuthorityDataOnly, Items: []RetrievalTrace{}}
	if err := retrievalTraceQueryError(&q); err != nil {
		return out, err
	}
	after, err := decodeRetrievalTraceCursor(q.Cursor)
	if err != nil {
		return out, err
	}
	d, err := s.authorize(ctx, token, "read:routing", q.Scope, "", "")
	if err != nil {
		return out, err
	}
	if d.Role != roleHuman {
		return out, ErrDenied
	}
	// An empty user_id lists every user's traces of the space: only an administrator may.
	if q.Scope.UserID == "" {
		if err = s.authorizeAllUsers(ctx, token, "read:routing", q.Scope); err != nil {
			return out, err
		}
	}
	store, ok := s.Repo.(retrievalTraceStore)
	if !ok {
		return out, ErrUnavailable
	}
	rows, err := store.ListRetrievalTraces(ctx, q.Scope, q.Kind, after, q.Limit+1)
	if err != nil {
		return out, err
	}
	if len(rows) > q.Limit {
		rows = rows[:q.Limit]
		out.NextCursor = encodeRetrievalTraceCursor(rows[len(rows)-1])
	}
	out.Items = append(out.Items, rows...)
	return out, nil
}

func retrievalTraceRoutes(mux routeRegistrar, s *Service) {
	mux.HandleFunc("GET /v1/retrieval-traces", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		in := RetrievalTraceQuery{Scope: scopeQuery(r), Kind: q.Get("kind"), Cursor: q.Get("cursor")}
		if v := q.Get("limit"); v != "" {
			n, err := strconv.Atoi(v)
			if err != nil {
				respond(w, nil, checkFields(rangeRule("limit", 0, 1, retrievalTraceListMax)))
				return
			}
			in.Limit = n
		}
		v, e := s.ListRetrievalTraces(r.Context(), bearer(r), in)
		respond(w, v, e)
	})
}

// InsertRetrievalTrace writes one trace under the store's row-level security (db:write on the space).
func (p *Postgres) InsertRetrievalTrace(ctx context.Context, t RetrievalTrace) error {
	if !validScope(t.Scope) || t.ID == "" {
		return ErrInvalid
	}
	results, err := json.Marshal(t.Results)
	if err != nil || t.Results == nil {
		results = []byte("[]")
	}
	_, err = p.q().Exec(ctx, `INSERT INTO retrieval_traces
(id,workspace_id,project_id,user_id,agent_id,kind,query,query_withheld,results,estimated_tokens,latency_ms,actor,created_at)
VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9::jsonb,$10,$11,$12,$13)`,
		t.ID, t.Scope.WorkspaceID, t.Scope.ProjectID, t.Scope.UserID, t.Scope.AgentID, t.Kind, t.Query, t.QueryWithheld,
		string(results), min(t.EstimatedTokens, 1<<30), min(t.LatencyMS, 1<<30), t.Actor, t.CreatedAt)
	return pgErr(err)
}

// ListRetrievalTraces reads up to limit traces of the space strictly after the cursor, newest first,
// under the caller's row-level security (db:read).
func (p *Postgres) ListRetrievalTraces(ctx context.Context, scope Scope, kind string, after *retrievalTraceCursor, limit int) ([]RetrievalTrace, error) {
	if !validScope(scope) || limit < 1 || limit > retrievalTraceListMax+1 {
		return nil, ErrInvalid
	}
	var at *time.Time
	afterID := ""
	if after != nil {
		at, afterID = &after.CreatedAt, after.ID
	}
	rows, err := p.q().Query(ctx, `SELECT id,workspace_id,project_id,user_id,agent_id,kind,query,query_withheld,results,estimated_tokens,latency_ms,actor,created_at
FROM retrieval_traces WHERE workspace_id=$1 AND project_id=$2 AND ($3::text='' OR user_id=$3) AND ($4::text='' OR agent_id=$4)
 AND ($5::text='' OR kind=$5) AND ($6::timestamptz IS NULL OR (created_at,id) < ($6::timestamptz,$7::text))
ORDER BY created_at DESC, id DESC LIMIT $8`, scope.WorkspaceID, scope.ProjectID, scope.UserID, scope.AgentID, kind, at, afterID, limit)
	if err != nil {
		return nil, pgErr(err)
	}
	defer rows.Close()
	out := []RetrievalTrace{}
	for rows.Next() {
		var t RetrievalTrace
		var results []byte
		if err := rows.Scan(&t.ID, &t.Scope.WorkspaceID, &t.Scope.ProjectID, &t.Scope.UserID, &t.Scope.AgentID, &t.Kind, &t.Query, &t.QueryWithheld,
			&results, &t.EstimatedTokens, &t.LatencyMS, &t.Actor, &t.CreatedAt); err != nil {
			return nil, ErrUnavailable
		}
		if json.Unmarshal(results, &t.Results) != nil || t.Results == nil {
			t.Results = []RetrievalTraceResult{}
		}
		t.CreatedAt = t.CreatedAt.UTC()
		out = append(out, t)
	}
	return out, pgErr(rows.Err())
}

// ExpireRetrievalTraces counts the traces written before cutoff and, with execute, deletes them in
// batches. Like ExpireAuditEvents it runs only on a globally visible maintenance role.
func (p *Postgres) ExpireRetrievalTraces(ctx context.Context, cutoff time.Time, execute bool) (int64, error) {
	if p == nil || p.pool == nil || p.tx != nil || cutoff.IsZero() || !cutoff.Before(time.Now().Add(-24*time.Hour)) {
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
	if !execute {
		var count int64
		if err := p.q().QueryRow(ctx, `SELECT count(*) FROM retrieval_traces WHERE created_at < $1`, cutoff).Scan(&count); err != nil {
			return 0, ErrUnavailable
		}
		return count, nil
	}
	var total int64
	for {
		if err := ctx.Err(); err != nil {
			return total, err
		}
		tag, err := p.q().Exec(ctx, `WITH batch AS (
 SELECT ctid FROM retrieval_traces WHERE created_at < $1 ORDER BY created_at LIMIT $2 FOR UPDATE
) DELETE FROM retrieval_traces r USING batch b WHERE r.ctid=b.ctid`, cutoff, p.retentionBatchSize())
		if err != nil {
			return total, ErrUnavailable
		}
		total += tag.RowsAffected()
		if tag.RowsAffected() == 0 {
			return total, nil
		}
	}
}
