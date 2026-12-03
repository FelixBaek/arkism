package memory

import (
	"slices"
	"strings"
	"unicode"
)

// preferLabelPair breaks a vector ambiguity when the query names two labels
// and the vector leader has only one. Keep every admitted candidate and its
// distance. Ambiguous labels and unlabelled leaders retain their original rank.
func preferLabelPair(query string, hits []Hit) []Hit {
	if len(hits) < 2 || len(hits[0].Tags) == 0 || !slices.Contains(hits[0].Reasons, reasonVector) {
		return hits
	}
	query = labelQuery(query)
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

func labelQuery(query string) string {
	return " " + strings.Join(strings.FieldsFunc(strings.ToLower(query), func(r rune) bool {
		return unicode.IsSpace(r) || strings.ContainsRune("?!,。？！", r)
	}), " ") + " "
}

// LiteralRecallLabels returns visible labels explicitly named in the query.
// Quoted phrases count as literal evidence, without changing retrieval rank.
func LiteralRecallLabels(query string, labels []string) []string {
	q := labelQuery(query)
	quoted := strings.ContainsAny(q, "\"'“‘「『«")
	var found []string
	for _, label := range labels {
		phrase := strings.ToLower(label)
		if IsRecallLabel(label) && (strings.Contains(q, " "+phrase+" ") || quoted && mentionsQuotedRecallLabel(q, phrase)) {
			found = append(found, label)
		}
	}
	return found
}

func mentionsQuotedRecallLabel(query, label string) bool {
	for _, pair := range [][2]string{{"“", "”"}, {"‘", "’"}, {"\"", "\""}, {"'", "'"}, {"「", "」"}, {"『", "』"}, {"«", "»"}} {
		if strings.Contains(query, " "+pair[0]+label+pair[1]+" ") {
			return true
		}
	}
	return false
}

// TiedPartialRecallWords compares visible text only. Require the same
// nonempty, incomplete set of normalized query words in every result.
// No distances, synonyms, thresholds or semantic judgments enter this check.
func TiedPartialRecallWords(query string, texts []string) bool {
	if len(texts) < 2 {
		return false
	}
	terms := slices.DeleteFunc(SearchTokens(query), func(s string) bool { return searchQueryScaffolding[s] })
	if len(terms) < 2 {
		return false
	}
	var first []bool
	for _, text := range texts {
		have := make(map[string]bool)
		for _, word := range SearchTokens(text) {
			have[word] = true
		}
		found := make([]bool, len(terms))
		for i, term := range terms {
			found[i] = have[term]
		}
		if first == nil {
			if !slices.Contains(found, true) || !slices.Contains(found, false) {
				return false
			}
			first = found
		} else if !slices.Equal(first, found) {
			return false
		}
	}
	return true
}
