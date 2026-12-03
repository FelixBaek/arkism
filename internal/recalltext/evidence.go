package recalltext

import (
	"slices"
	"strings"
	"unicode"
)

// systemTagPrefixes mark what the server writes itself: capture provenance that session archive
// use checks read (session_archive.go) and the reserved "sys:" space. A human edit must not forge
// or cut them.
var systemTagPrefixes = []string{"session:", "event_id:", "event:", "trace:", "basis:", "sys:"}

func SystemTagPrefixes() []string { return slices.Clone(systemTagPrefixes) }

func IsRecallLabel(tag string) bool {
	return tag != "" && tag != "capture" && !slices.ContainsFunc(systemTagPrefixes, func(p string) bool { return strings.HasPrefix(tag, p) })
}
func LabelQuery(query string) string {
	return " " + strings.Join(strings.FieldsFunc(strings.ToLower(query), func(r rune) bool {
		return unicode.IsSpace(r) || strings.ContainsRune("?!,。？！", r)
	}), " ") + " "
}

// LiteralRecallLabels returns visible labels explicitly named in the query.
// Quoted phrases count as literal evidence, without changing retrieval rank.
func LiteralRecallLabels(query string, labels []string) []string {
	q := LabelQuery(query)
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
