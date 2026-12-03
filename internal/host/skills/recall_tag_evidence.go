package skills

import (
	"slices"
	"strings"

	"github.com/FelixBaek/arkism/internal/host"
	"github.com/FelixBaek/arkism/internal/memory"
)

const recallSingleTagNote = "literal_query_tags lists tag phrases found in the query. A single shared tag can describe a different case. Verify every requested condition together in the same record before using it. Wording can differ. If you know the required tags, retry with tags_match=all_strict. If evidence is insufficient, say so."

// Limit advice to visible labels and text from ordinary, unfiltered searches.
func addRecallTagEvidence(out *host.Obj, hits []any, query string, search map[string]any, anchored bool) {
	if anchored || query == "" || len(hits) == 0 || search["filters"] != nil || search["budget_tokens"] != nil {
		return
	}
	query = runeCut(query, 1000)
	matches := singleTagMatches(hits, query)
	if len(matches) == 0 {
		if indistinctRecallCases(hits, query) {
			out.Set("tag_evidence_note", recallTiedTagNote)
		}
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

const recallTiedTagNote = "The first two records share a tag but also have different tags. Their displayed text matches the same subset of normalized query words. Check which single record supports every requested condition. Wording or language may differ. If you know the labels, use browse_memory with kind=memories and tags_all. Labels alone do not prove the answer."

// Cross-language queries may name none of the displayed labels. Signal a
// concrete tie only when the visible text also fails to distinguish cases.
func indistinctRecallCases(hits []any, query string) bool {
	if len(hits) < 2 {
		return false
	}
	a, _ := objGet(hits[0].(host.Obj), "tags").([]string)
	b, _ := objGet(hits[1].(host.Obj), "tags").([]string)
	if !alternativeLabels(a, b) {
		return false
	}
	texts := make([]string, len(hits))
	for i, h := range hits {
		row := h.(host.Obj)
		tags, _ := objGet(row, "tags").([]string)
		if len(memory.LiteralRecallLabels(query, tags)) != 0 {
			return false
		}
		texts[i], _ = objGet(row, "text").(string)
	}
	return texts[0] != texts[1] && memory.TiedPartialRecallWords(query, texts)
}

func alternativeLabels(a, b []string) bool {
	if len(a) < 2 || len(b) < 2 {
		return false
	}
	exclusive := func(x, y []string) bool {
		return slices.ContainsFunc(x, func(tag string) bool { return !slices.Contains(y, tag) })
	}
	return exclusive(a, b) && exclusive(b, a) && slices.ContainsFunc(a, func(tag string) bool { return slices.Contains(b, tag) })
}

// Offer a distinct, caller-initiated lookup. Never promote a tag-only match
// into ranked search, relax other filters or perform an extra request.
func suggestExactBrowse(out *host.Obj, search map[string]any) {
	filters, _ := search["filters"].(map[string]any)
	tags, _ := filters["tags"].([]any)
	if len(search) != 1 || len(filters) != 2 || filters["tags_match"] != "all_strict" || len(tags) == 0 {
		return
	}
	for _, value := range tags {
		tag, ok := value.(string)
		if !ok || !memory.IsRecallLabel(tag) || strings.TrimSpace(tag) != tag {
			return
		}
	}
	out.Set("tag_lookup", host.Obj{
		{Key: "tool", Value: "browse_memory"},
		{Key: "arguments", Value: host.Obj{{Key: "kind", Value: "memories"}, {Key: "tags_all", Value: tags}, {Key: "limit", Value: 6}}},
		{Key: "note", Value: "No ranked result. This optional lookup lists active records with every supplied label, without matching the query text. Verify all conditions in the original record before using it."},
	})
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
		if i == 0 && (matches[0] == "" || strings.EqualFold(strings.Trim(query, " ?!,。？！\"“”‘’'「」『』«»"), matches[0])) {
			return nil
		}
	}
	return matches
}
