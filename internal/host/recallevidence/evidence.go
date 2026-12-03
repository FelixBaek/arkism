// Package recallevidence compares only the records a caller is about to display.
package recallevidence

import (
	"slices"
	"strings"

	"github.com/FelixBaek/arkism/internal/memory"
)

type Row struct {
	Tags []string
	Text string
}

// Labels excludes capture provenance and other non-content tags from raw search hits.
func Labels(value any) []string {
	items, _ := value.([]any)
	var labels []string
	for _, item := range items {
		if tag, ok := item.(string); ok && memory.IsRecallLabel(tag) {
			labels = append(labels, tag)
		}
	}
	return labels
}

// Assess returns per-row single matching labels, or a tie across the visible texts.
func Assess(hits []Row, query string) ([]string, bool) {
	if len(hits) == 0 || query == "" {
		return nil, false
	}
	if labels := singleTagMatches(hits, query); len(labels) > 0 {
		return labels, false
	}
	return nil, indistinctRecallCases(hits, query)
}

// Cross-language queries may name none of the displayed labels. Signal a
// concrete tie only when the visible text also fails to distinguish cases.
func indistinctRecallCases(hits []Row, query string) bool {
	if len(hits) < 2 {
		return false
	}
	a := hits[0].Tags
	b := hits[1].Tags
	if !alternativeLabels(a, b) {
		return false
	}
	texts := make([]string, len(hits))
	for i, h := range hits {
		tags := h.Tags
		if len(memory.LiteralRecallLabels(query, tags)) != 0 {
			return false
		}
		texts[i] = h.Text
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

func singleTagMatches(hits []Row, query string) []string {
	matches := make([]string, len(hits))
	for i, h := range hits {
		tags := h.Tags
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
