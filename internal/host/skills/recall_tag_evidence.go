package skills

import (
	"strings"

	"github.com/FelixBaek/arkism/internal/host"
	"github.com/FelixBaek/arkism/internal/memory"
	"github.com/FelixBaek/arkism/internal/recalltext"
)

const recallSingleTagNote = "literal_query_tags lists tag phrases found in the query. A single shared tag can describe a different case. Verify every requested condition together in the same record before using it. Wording can differ. If you know the required tags, retry with tags_match=all_strict. If evidence is insufficient, say so."

// Limit advice to visible labels and text from ordinary, unfiltered searches.
func addRecallTagEvidence(out *host.Obj, hits []any, query string, search map[string]any, anchored bool) {
	if anchored || query == "" || len(hits) == 0 || search["filters"] != nil || search["budget_tokens"] != nil {
		return
	}
	query = runeCut(query, 1000)
	rows := make([]recalltext.Row, len(hits))
	for i, hit := range hits {
		row := hit.(host.Obj)
		rows[i].Tags, _ = objGet(row, "tags").([]string)
		rows[i].Text, _ = objGet(row, "text").(string)
	}
	if recalltext.MissingQuotedText(rows, query) {
		out.Set("quoted_text_note", "No single displayed memory text contains every quoted phrase verbatim. Open the original before citing exact wording.")
	}
	matches, tied := recalltext.Assess(rows, query)
	if len(matches) == 0 {
		if tied {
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
