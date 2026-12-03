package recalltext

import (
	"regexp"
	"strings"
)

// Read only balanced, inline quotations. Straight apostrophes also occur in
// contractions and possessives, so they are not phrase delimiters here.
var inlineQuotation = regexp.MustCompile(`"[^"\r\n]*"|“[^“”\r\n]*”|‘(?:[\p{L}\p{N}]+(?:’[\p{L}\p{N}]+)+|[^‘’\r\n])*’|「[^「」\r\n]*」|『[^『』\r\n]*』|«[^«»\r\n]*»`)

// MissingQuotedText describes only the literal contents of displayed excerpts.
// Never infer that the complete source or the rest of the store lacks a phrase.
func MissingQuotedText(rows []Row, query string) bool {
	if len(rows) == 0 || strings.Contains(query, `\"`) {
		return false
	}
	var phrases []string
	for _, quoted := range inlineQuotation.FindAllString(query, -1) {
		runes := []rune(quoted)
		text := string(runes[1 : len(runes)-1])
		if strings.TrimSpace(text) != "" {
			phrases = append(phrases, text)
		}
	}
	if len(phrases) == 0 {
		return false
	}
	for _, row := range rows {
		all := true
		for _, phrase := range phrases {
			if !strings.Contains(row.Text, phrase) {
				all = false
				break
			}
		}
		if all {
			return false
		}
	}
	return true
}
