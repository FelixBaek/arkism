package memory

import (
	"github.com/FelixBaek/arkism/internal/recalltext"
	"slices"
	"strings"
)

// preferLabelPair breaks a vector ambiguity when the query names two labels
// and the vector leader has only one. Keep every admitted candidate and its
// distance. Ambiguous labels and unlabelled leaders retain their original rank.
func preferLabelPair(query string, hits []Hit) []Hit {
	if len(hits) < 2 || len(hits[0].Tags) == 0 || !slices.Contains(hits[0].Reasons, reasonVector) {
		return hits
	}
	query = recalltext.LabelQuery(query)
	matches := map[string]int{}
	best := -1
	for i, h := range hits {
		if !slices.Contains(h.Reasons, reasonVector) {
			return hits
		}
		n := matchingPairLabels(query, h.Tags, matches)
		if n < 0 || i == 0 && n != 1 {
			return hits
		}
		if n == 2 && best < 0 {
			best = i
		}
	}
	if best < 0 {
		return hits
	}
	ranked := slices.Clone(hits)
	copy(ranked[1:], hits[:best])
	ranked[0] = hits[best]
	ranked[0].Reasons = append(slices.Clone(ranked[0].Reasons), "label_pair")
	return ranked
}

// Return -1 if any matched labels overlap or a third label makes the pair ambiguous.
func matchingPairLabels(query string, tags []string, matches map[string]int) int {
	first := ""
	count := 0
	for _, tag := range tags {
		if !IsRecallLabel(tag) {
			continue
		}
		label := strings.ToLower(tag)
		if _, ok := matches[label]; !ok {
			pos := strings.Index(query, " "+label+" ")
			if pos < 0 {
				continue
			}
			if len(matches) == 2 || overlapsPairLabel(matches, label, pos) {
				return -1
			}
			matches[label] = pos
		}
		if first == "" {
			first = label
			count = 1
		} else if first != label {
			count = 2
		}
	}
	return count
}

func overlapsPairLabel(matches map[string]int, label string, pos int) bool {
	for other, start := range matches {
		if pos < start+len(other) && start < pos+len(label) {
			return true
		}
	}
	return false
}

func useLabelPair(in SearchInput) bool {
	return !in.IncludeInactive && len(in.Modes) == 0 && in.Rerank != rerankOff && in.retrievalQuery == "" && in.RelatedTo == nil
}

// LiteralRecallLabels returns visible labels explicitly named in the query.
func LiteralRecallLabels(query string, labels []string) []string {
	return recalltext.LiteralRecallLabels(query, labels)
}

// TiedPartialRecallWords checks whether the visible texts cover the same incomplete question.
func TiedPartialRecallWords(query string, texts []string) bool {
	return recalltext.TiedPartialRecallWords(query, texts)
}
