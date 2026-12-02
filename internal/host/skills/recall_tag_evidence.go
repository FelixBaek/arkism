package skills

import (
	"strings"

	"github.com/FelixBaek/arkism/internal/host"
	"github.com/FelixBaek/arkism/internal/memory"
)

const recallSingleTagNote = "literal_query_tags lists tag phrases found in the query. A single shared tag can describe a different case. Verify every requested condition together in the same record before using it. Wording can differ. If you know the required tags, retry with tags_match=all_strict. If evidence is insufficient, say so."

// Add evidence only to ordinary searches where the first hit shares a single
// label and no hit visibly covers a combination. Never infer missing labels
// or use text outside the already shaped response.
func addRecallTagEvidence(out *host.Obj, hits []any, query string, search map[string]any, anchored bool) {
	if anchored || query == "" || len(hits) == 0 || search["filters"] != nil || search["budget_tokens"] != nil {
		return
	}
	matches := singleTagMatches(hits, query)
	if len(matches) == 0 {
		return
	}
	for i, label := range matches {
		if label == "" {
			continue
		}
		row := hits[i].(host.Obj)
		row.Set("literal_query_tags", []string{label})
		hits[i] = row
	}
	out.Set("tag_evidence_note", recallSingleTagNote)
}

func singleTagMatches(hits []any, query string) []string {
	matches := make([]string, len(hits))
	for i, h := range hits {
		row := h.(host.Obj)
		tags, _ := objGet(row, "tags").([]string)
		named := memory.LiteralRecallLabels(query, tags)
		if len(named) > 1 || len(named) == 1 && len(tags) == 1 {
			return nil
		}
		if len(named) == 1 {
			matches[i] = named[0]
		}
		if i == 0 && (matches[0] == "" || strings.EqualFold(strings.Trim(query, " ?!,。？！"), matches[0])) {
			return nil
		}
	}
	return matches
}
