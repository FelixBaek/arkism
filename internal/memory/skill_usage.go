package memory

import (
	"context"
	"maps"
	"net/http"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// SkillUse is how often one skill ran lately, per runtime: the runs agents reported (skill.usage trace
// events) and the ones in the agents' own session logs. Count 0 means it last ran before the window; a
// skill nothing was ever recorded for has no row, so a caller can tell the two apart.
type SkillUse struct {
	SkillID   string         `json:"skill_id"`
	Count     int            `json:"count"`
	Logged    int            `json:"logged"`   // part of Count from session logs, which do not say how a run ended
	Failures  int            `json:"failures"` // status failure or validation_failed
	LastUsed  time.Time      `json:"last_used_at"`
	ByRuntime map[string]int `json:"by_runtime"`
}

type SkillUsagePage struct {
	Days  int        `json:"days"`
	Items []SkillUse `json:"items"`
}

type skillUsageReader interface {
	SkillUsageSince(context.Context, Scope, time.Time) ([]SkillUse, error)
	SkillHistory(context.Context, Scope, time.Time) ([]SkillUse, error)
}

// SkillUsage sums the uses in the workspace, project and user over every agent,
// for the skills table (최근 사용·많이 쓴 순·안 씀·기록 없음).
func (s *Service) SkillUsage(ctx context.Context, token string, scope Scope, days int) (SkillUsagePage, error) {
	if !validScope(scope) || days < 1 || days > 365 {
		return SkillUsagePage{}, ErrInvalid
	}
	d, err := s.authorize(ctx, token, "read:skills", scope, "", "")
	if err != nil {
		return SkillUsagePage{}, err
	}
	out := SkillUsagePage{Days: days, Items: []SkillUse{}}
	reader, ok := s.Repo.(skillUsageReader)
	if !ok {
		return out, nil // only Postgres keeps trace events
	}
	since := time.Now().Add(-time.Duration(days) * 24 * time.Hour)
	recent, err := reader.SkillUsageSince(ctx, scope, since)
	if err != nil {
		return SkillUsagePage{}, err
	}
	history, err := s.skillHistories.get(skillHistoryKey{d.PrincipalID, scope, days}, func() ([]SkillUse, error) {
		return reader.SkillHistory(ctx, scope, since)
	})
	if err != nil {
		return SkillUsagePage{}, err
	}
	out.Items = mergeSkillUses(recent, history)
	return out, nil
}

// skillHistoryHold keeps what SkillHistory read for a few minutes, per caller and space: the app asks for
// skill use every ten seconds, and each read goes through every session log of the space.
type skillHistoryHold struct {
	mu   sync.Mutex
	held map[skillHistoryKey]heldSkillHistory
}

type skillHistoryKey struct {
	principal string
	scope     Scope
	days      int
}

type heldSkillHistory struct {
	at   time.Time
	uses []SkillUse
}

const skillHistoryFor = 5 * time.Minute

func (h *skillHistoryHold) get(key skillHistoryKey, read func() ([]SkillUse, error)) ([]SkillUse, error) {
	h.mu.Lock()
	last, ok := h.held[key]
	h.mu.Unlock()
	if ok && time.Since(last.at) < skillHistoryFor {
		return last.uses, nil
	}
	uses, err := read()
	if err != nil {
		return nil, err
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.held == nil {
		h.held = map[skillHistoryKey]heldSkillHistory{}
	}
	maps.DeleteFunc(h.held, func(_ skillHistoryKey, v heldSkillHistory) bool { return time.Since(v.at) >= skillHistoryFor })
	h.held[key] = heldSkillHistory{time.Now(), uses}
	return uses, nil
}

// mergeSkillUses adds up the rows of each skill, in skill id order.
func mergeSkillUses(lists ...[]SkillUse) []SkillUse {
	by := map[string]*SkillUse{}
	for _, u := range slices.Concat(lists...) {
		sum := by[u.SkillID]
		if sum == nil {
			sum = &SkillUse{SkillID: u.SkillID, ByRuntime: map[string]int{}}
			by[u.SkillID] = sum
		}
		sum.Count += u.Count
		sum.Logged += u.Logged
		sum.Failures += u.Failures
		for runtime, n := range u.ByRuntime {
			if runtime != "" && n > 0 {
				sum.ByRuntime[runtime] += n
			}
		}
		if u.LastUsed.After(sum.LastUsed) {
			sum.LastUsed = u.LastUsed
		}
	}
	out := make([]SkillUse, 0, len(by))
	for _, id := range slices.Sorted(maps.Keys(by)) {
		out = append(out, *by[id])
	}
	return out
}

// skillCallName is the name an agent calls a skill by, without its plugin, a leading slash and case.
func skillCallName(name string) string {
	name = strings.ToLower(strings.TrimPrefix(strings.TrimSpace(name), "/"))
	return name[strings.LastIndex(name, ":")+1:]
}

// loggedSkillUses gives each skill (id → its own name) the logged uses of that name or of its folder's. A
// log holds only the name, so every copy with the name gets them: better one use too many than a skill in
// use that looks unused. In logs, SkillID is the name as the agent wrote it.
func loggedSkillUses(names map[string]string, logs []SkillUse) []SkillUse {
	by := map[string][]SkillUse{}
	for _, l := range logs {
		if name := skillCallName(l.SkillID); name != "" {
			by[name] = append(by[name], l)
		}
	}
	out := []SkillUse{}
	for id, name := range names {
		folder, own := skillCallName(path.Base(id)), skillCallName(name)
		uses := by[folder]
		if own != folder {
			uses = slices.Concat(uses, by[own])
		}
		for _, u := range uses {
			u.SkillID = id
			out = append(out, u)
		}
	}
	return out
}

func (p *Postgres) SkillUsageSince(ctx context.Context, scope Scope, since time.Time) ([]SkillUse, error) {
	return p.skillUseRows(ctx, `SELECT payload->>'skill_id', COALESCE(payload->>'runtime',''), count(*), count(*) FILTER (WHERE payload->>'status' IN ('failure','validation_failed')), max(occurred_at) FROM source_events
WHERE organization_id=$1 AND project_id=$2 AND user_id=$3 AND kind=$4 AND occurred_at>=$5 AND NOT content_erased AND NOT privacy_quarantined
GROUP BY 1, 2`, scope.WorkspaceID, scope.ProjectID, scope.UserID, skillUsageEventKind, since)
}

// SkillHistory is what SkillUsageSince leaves out: when each skill was last reported, however long ago, and
// the uses in the agents' session logs (POST /v1/usage/sessions), which count for the window a session ended in.
func (p *Postgres) SkillHistory(ctx context.Context, scope Scope, since time.Time) ([]SkillUse, error) {
	reported, err := p.skillUseRows(ctx, `SELECT payload->>'skill_id', '', 0, 0, max(occurred_at) FROM source_events
WHERE organization_id=$1 AND project_id=$2 AND user_id=$3 AND kind=$4 AND NOT content_erased AND NOT privacy_quarantined
GROUP BY 1`, scope.WorkspaceID, scope.ProjectID, scope.UserID, skillUsageEventKind)
	if err != nil {
		return nil, err
	}
	// OFFSET 0 reads (and decompresses) each session once; one absurd count cannot overflow the sum.
	logs, err := p.skillUseRows(ctx, `SELECT k.key, COALESCE(u->>'agent',''), COALESCE(sum(LEAST(k.value::numeric,1000000)) FILTER (WHERE ended>=$4),0)::bigint, 0, max(ended)
FROM (SELECT u, CASE WHEN jsonb_typeof(u->'ended_at'->'$date')='string' THEN (u->'ended_at'->>'$date')::timestamptz END AS ended
 FROM (SELECT doc->'usage_session' AS u FROM memory_records WHERE collection='usage_sessions' AND workspace_id=$1 AND project_id=$2 AND user_id=$3 OFFSET 0) r) s
CROSS JOIN LATERAL jsonb_each_text(CASE WHEN jsonb_typeof(u->'skills')='object' THEN u->'skills' END) k
WHERE ended IS NOT NULL GROUP BY 1, 2`, scope.WorkspaceID, scope.ProjectID, scope.UserID, since)
	if err != nil || len(logs) == 0 {
		return reported, err
	}
	for i := range logs {
		logs[i].Logged = logs[i].Count
	}
	names, err := p.skillNames(ctx, scope)
	if err != nil {
		return nil, err
	}
	return append(reported, loggedSkillUses(names, logs)...), nil
}

// skillUseRows reads rows of skill, runtime, count, failures and last use.
func (p *Postgres) skillUseRows(ctx context.Context, query string, args ...any) ([]SkillUse, error) {
	rows, err := p.q().Query(ctx, query, args...)
	if err != nil {
		return nil, pgErr(err)
	}
	defer rows.Close()
	out := []SkillUse{}
	for rows.Next() {
		var u SkillUse
		var runtime string
		if err := rows.Scan(&u.SkillID, &runtime, &u.Count, &u.Failures, &u.LastUsed); err != nil {
			return nil, pgErr(err)
		}
		u.LastUsed, u.ByRuntime = u.LastUsed.UTC(), map[string]int{runtime: u.Count}
		out = append(out, u)
	}
	return out, pgErr(rows.Err())
}

// skillNames maps every skill of the space to the name its active version gives itself ("" when it has none).
func (p *Postgres) skillNames(ctx context.Context, scope Scope) (map[string]string, error) {
	rows, err := p.q().Query(ctx, `SELECT k.id, COALESCE(v.doc->'analysis'->>'name','') FROM memory_records k
LEFT JOIN memory_records v ON v.collection='skill_versions' AND v.id=k.doc->>'active_version' AND v.workspace_id=k.workspace_id AND v.project_id=k.project_id AND v.user_id=k.user_id AND v.agent_id=k.agent_id
WHERE k.collection='skills' AND k.workspace_id=$1 AND k.project_id=$2 AND k.user_id=$3 AND k.agent_id=$4`, scope.WorkspaceID, scope.ProjectID, scope.UserID, scope.AgentID)
	if err != nil {
		return nil, pgErr(err)
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var id, name string
		if err := rows.Scan(&id, &name); err != nil {
			return nil, pgErr(err)
		}
		out[id] = name
	}
	return out, pgErr(rows.Err())
}

func skillUsageRoutes(mux routeRegistrar, s *Service) {
	mux.HandleFunc("GET /v1/skills/usage", func(w http.ResponseWriter, r *http.Request) {
		days := 60
		if v := r.URL.Query().Get("days"); v != "" {
			n, err := strconv.Atoi(v)
			if err != nil {
				respond(w, nil, ErrInvalid)
				return
			}
			days = n
		}
		out, e := s.SkillUsage(r.Context(), bearer(r), scopeQuery(r), days)
		respond(w, out, e)
	})
}
