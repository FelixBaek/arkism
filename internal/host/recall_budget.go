package host

import (
	"encoding/json"
	"math"
	"os"
	"strconv"
	"strings"
	"unicode/utf8"
)

// NoRelatedMemory is what recall reports when nothing passes the score floor and kind budget (ST-815).
const NoRelatedMemory = "관련 기억 없음"

// KindBudget caps how many memories of one kind a recall keeps and their total text length (runes).
type KindBudget struct {
	Count int
	Chars int
}

// RecallBudget is the one recall filter the hooks and the MCP recall tool share (ST-815).
type RecallBudget struct {
	MinScore float64               // fused search score (ST-811); a hit below it is not injected; 0 turns the floor off
	Kinds    map[string]KindBudget // a kind not listed here is judged by the floor only
}

// Legacy fallback values from the ST-810 self-query baseline (2026-10-17): labeled relevant hits scored ≥ 0.032787 (2/61) and
// every unrelated-query hit ≤ 0.016393 (1/61). The floor sits mid-gap: a hit only one lane found
// (≤ 1/61) stays out, one two lanes agree on (two ranks ≤ ~20) or an exact keyword match goes in. The four kind caps add up to the search's 6000 chars and
// the largest baseline recall was 2,056 chars, so the caps only trim one-kind floods. A person approves
// the values; later tuning is a dreaming proposal (ST-821), not automatic.
const (
	defaultRecallMinScore = 0.025
	defaultRecallBudget   = "user=2:1500,procedural=3:1500,lesson=2:1500,decision=2:1500"
)

// LoadRecallBudget reads ARKISM_RECALL_MIN_SCORE and ARKISM_RECALL_BUDGET ("kind=count:chars,...");
// a malformed value keeps the default for that part.
func LoadRecallBudget() RecallBudget {
	b := parseRecallBudget(defaultRecallBudget)
	b.MinScore = defaultRecallMinScore
	if v, ok := os.LookupEnv("ARKISM_RECALL_MIN_SCORE"); ok {
		if f, err := strconv.ParseFloat(strings.TrimSpace(v), 64); err == nil && f >= 0 && !math.IsInf(f, 0) {
			b.MinScore = f
		}
	}
	if v, ok := os.LookupEnv("ARKISM_RECALL_BUDGET"); ok {
		override := parseRecallBudget(v)
		for k, kb := range override.Kinds {
			b.Kinds[k] = kb
		}
	}
	return b
}

func parseRecallBudget(spec string) RecallBudget {
	b := RecallBudget{Kinds: map[string]KindBudget{}}
	for _, part := range strings.Split(spec, ",") {
		kind, caps, ok := strings.Cut(strings.TrimSpace(part), "=")
		count, chars, ok2 := strings.Cut(caps, ":")
		n, err1 := strconv.Atoi(strings.TrimSpace(count))
		c, err2 := strconv.Atoi(strings.TrimSpace(chars))
		kind = strings.TrimSpace(kind)
		if !ok || !ok2 || err1 != nil || err2 != nil || n < 0 || c < 0 || kind == "" {
			continue
		}
		b.Kinds[kind] = KindBudget{n, c}
	}
	return b
}

// Apply is Floor then Cap, for a caller that injects the search hits as they come.
func (b RecallBudget) Apply(items []any, vectorRan bool) (kept []any, droppedScore, droppedBudget int) {
	kept, droppedScore = b.Floor(items, vectorRan)
	kept, droppedBudget = b.Cap(kept)
	return kept, droppedScore, droppedBudget
}

// VectorRan reports whether a /v1/search response came from all three lanes; the floor was
// measured that way (ST-810), so a lexical-only search (embedder off or down) is not judged by it.
// No modes means the server's default lanes, which include vector.
func VectorRan(modes []any, res map[string]any) bool {
	degraded, _ := res["degraded"].([]any)
	has := func(list []any, s string) bool {
		for _, v := range list {
			if v == s {
				return true
			}
		}
		return false
	}
	return (len(modes) == 0 || has(modes, "vector")) && !has(degraded, "memory_vector_unavailable") && !has(degraded, "memory_vector_disabled")
}

// Floor preserves a server-verified vector match without treating its RRF rank
// as semantic relevance. The server's existing distance policy is authoritative
// for that space; this host neither selects nor loosens its cutoff. Servers
// without that evidence retain the legacy fallback. Text lanes, absent scores,
// disabled floors and degraded searches retain their compatibility behavior.
func (b RecallBudget) Floor(items []any, vectorRan bool) (kept []any, dropped int) {
	if !vectorRan {
		return items, 0
	}
	kept = []any{}
	for _, raw := range items {
		if m, _ := raw.(map[string]any); m != nil {
			if s, has := score(m["score"]); has && b.MinScore > 0 && s < b.MinScore && !textLane(m["lanes"]) && !verifiedVectorMatch(m) {
				dropped++
				continue
			}
		}
		kept = append(kept, raw)
	}
	return kept, dropped
}

func verifiedVectorMatch(item map[string]any) bool {
	lanes, _ := item["lanes"].([]any)
	vector := false
	for _, lane := range lanes {
		vector = vector || lane == "vector"
	}
	match, _ := item["vector_match"].(map[string]any)
	space, _ := match["space"].(string)
	distance, hasDistance := score(match["distance"])
	limit, hasLimit := score(match["max_distance"])
	return vector && space != "" && strings.TrimSpace(space) == space && hasDistance && hasLimit &&
		!math.IsNaN(distance) && !math.IsInf(distance, 0) && !math.IsNaN(limit) && !math.IsInf(limit, 0) &&
		distance >= 0 && distance <= limit && limit > 0 && limit < 2
}

// Cap keeps hits in rank order that fit their kind's budget. Run it on the list that is actually
// injected, after other filters, so a hit dropped later does not use up a slot.
func (b RecallBudget) Cap(items []any) (kept []any, dropped int) {
	kept = []any{}
	used := map[string]KindBudget{}
	for _, raw := range items {
		m, _ := raw.(map[string]any)
		if m == nil { // not judged here; callers keep their own shape checks
			kept = append(kept, raw)
			continue
		}
		kind, _ := m["kind"].(string)
		limit, listed := b.Kinds[kind]
		if !listed {
			kept = append(kept, raw)
			continue
		}
		text, _ := m["text"].(string)
		u := used[kind]
		u.Count++
		u.Chars += utf8.RuneCountInString(text)
		// The kind's best hit goes in however long it is (the search's max_chars bounds it); the char cap trims the rest.
		if u.Count > limit.Count || u.Count > 1 && u.Chars > limit.Chars {
			dropped++
			continue
		}
		used[kind] = u
		kept = append(kept, raw)
	}
	return kept, dropped
}

// score reads a decoded JSON number (Decode keeps json.Number).
func score(v any) (float64, bool) {
	switch x := v.(type) {
	case float64:
		return x, true
	case json.Number:
		f, err := x.Float64()
		return f, err == nil
	}
	return 0, false
}

// textLane: a lane that matched the query itself. A temporal hit lies inside the date window the
// query named ("yesterday"), so it is as direct a match as an exact keyword; one-lane RRF would floor it out.
// A causal hit runs only when the caller asked for expand_causal and follows a person-approved link;
// an entity_graph hit only when the caller asked for include_graph.
func textLane(v any) bool {
	lanes, _ := v.([]any)
	for _, l := range lanes {
		if l == "exact" || l == "keyword" || l == "temporal" || l == "causal" || l == "entity_graph" {
			return true
		}
	}
	return false
}
