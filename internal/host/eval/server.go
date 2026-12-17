package eval

import (
	"encoding/json"
	"fmt"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/FelixBaek/arkism/internal/host"
)

// serverBackend asks the Arkism API with the host client's address, token and scope
// (ARKISM_URL, ARKISM_TOKEN_FILE, ARKISM_WORKSPACE, ...), the same requests the hook and
// route_skills make.
type serverBackend struct {
	timeout time.Duration
	skills  map[string]string
}

func newServerBackend(timeout time.Duration) *serverBackend {
	return &serverBackend{timeout: timeout, skills: map[string]string{}}
}

// Recall is the hook's recall (host.SearchTo): the ids of the returned memories and their text.
func (b *serverBackend) Recall(query string, k int) ([]string, string, error) {
	items, err := host.SearchTo(query, k, b.timeout, "internal")
	if err != nil {
		return nil, "", err
	}
	ids := make([]string, 0, len(items))
	texts := make([]string, 0, len(items))
	for _, raw := range items {
		item, _ := raw.(map[string]any)
		ids = append(ids, str(item["id"]))
		texts = append(texts, str(item["text"]))
	}
	return ids, strings.Join(texts, "\n"), nil
}

// Route is route_skills: the judged skill versions by suitability, and the answer an agent reads.
func (b *serverBackend) Route(query string, k int) ([]string, string, error) {
	payload := map[string]any{"scope": host.Scope(), "query": query, "limit": k, "max_chars": 64000,
		"modes": []any{"exact", "fts", "vector"}, "purpose": "skills"}
	out, err := host.Post("/v1/skills/route", payload, b.timeout)
	if err != nil {
		return nil, "", err
	}
	raw, err := json.Marshal(out)
	if err != nil {
		return nil, "", err
	}
	return judgedIDs(out), string(raw), nil
}

// judgedIDs orders the route's judgments by suitability, highest first; ties keep the server's order.
func judgedIDs(out map[string]any) []string {
	judgments, _ := out["judgments"].([]any)
	type judged struct {
		id    string
		score float64
	}
	list := make([]judged, 0, len(judgments))
	for _, raw := range judgments {
		j, _ := raw.(map[string]any)
		if id := str(j["id"]); id != "" {
			list = append(list, judged{id, number(j["suitability"])})
		}
	}
	sort.SliceStable(list, func(a, b int) bool { return list[a].score > list[b].score })
	ids := make([]string, len(list))
	for i, j := range list {
		ids[i] = j.id
	}
	return ids
}

// SkillOf reads a skill version once and remembers its skill id ("" when it cannot be read).
func (b *serverBackend) SkillOf(versionID string) string {
	if skill, ok := b.skills[versionID]; ok {
		return skill
	}
	res, err := host.Get("/v1/skill_versions/"+url.PathEscape(versionID)+"?"+scopeQuery(), b.timeout)
	skill := ""
	if err == nil {
		skill = str(res["skill_id"])
	}
	b.skills[versionID] = skill
	return skill
}

func scopeQuery() string {
	q := url.Values{}
	for key, v := range host.Scope() {
		if s := str(v); s != "" {
			q.Set(key, s)
		}
	}
	return q.Encode()
}

func str(v any) string {
	if v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return s
	}
	return fmt.Sprint(v)
}

func number(v any) float64 {
	switch n := v.(type) {
	case json.Number:
		f, _ := n.Float64()
		return f
	case float64:
		return n
	}
	return 0
}
