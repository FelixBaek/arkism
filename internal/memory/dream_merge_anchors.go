package memory

// Fact anchors: a deterministic check under the merge model's answer. Two memories that name different
// numbers (amounts, versions, dates) or different named things (capitalised words such as products,
// teams and weekdays) state different facts, however close their wording, so a merge of them is refused.
// A member without anchors of a sort (a translation that spells names in its own script, say) does not
// take part in that sort's comparison. A capitalised word that opens a sentence may be an ordinary word
// ("Replies ...") or a name ("Lark replaced ..."): it counts as a name only when another member (or a
// later place) writes it capitalised inside a sentence, or when its shape marks it (GlitchTip, API, S3).

import (
	"regexp"
	"slices"
	"strings"
	"unicode"
)

var (
	anchorNumber = regexp.MustCompile(`\d+(?:[.,:/-]\d+)*`)
	anchorName   = regexp.MustCompile(`\b[A-Z][A-Za-z0-9]*(?:[-_.][A-Za-z0-9]+)*`)
)

// textAnchors are one text's numbers, its names inside sentences (strong) and the capitalised words
// that open a sentence (weak).
type textAnchors struct {
	numbers, strong, weak []string
}

func factAnchors(text string) textAnchors {
	var a textAnchors
	for _, n := range anchorNumber.FindAllString(text, -1) {
		n = strings.TrimLeft(strings.ReplaceAll(n, ",", ""), "0")
		if n == "" || n[0] == '.' {
			n = "0" + n
		}
		a.numbers = append(a.numbers, n)
	}
	for _, at := range anchorName.FindAllStringIndex(text, -1) {
		w := text[at[0]:at[1]]
		if anchorOpensSentence(text[:at[0]]) && !markedName(w) {
			a.weak = append(a.weak, strings.ToLower(w))
		} else {
			a.strong = append(a.strong, strings.ToLower(w))
		}
	}
	for _, s := range []*[]string{&a.numbers, &a.strong, &a.weak} {
		slices.Sort(*s)
		*s = slices.Compact(*s)
	}
	return a
}

// anchorOpensSentence: what comes before a word ends a sentence or a line, or is empty.
func anchorOpensSentence(before string) bool {
	before = strings.TrimRightFunc(before, unicode.IsSpace)
	return before == "" || strings.ContainsAny(before[len(before)-1:], ".!?:;\n-*•")
}

// markedName: a word whose shape says it is a name even where a sentence opens (GlitchTip, API, S3).
func markedName(w string) bool {
	return strings.IndexFunc(w[1:], func(r rune) bool { return unicode.IsUpper(r) || unicode.IsDigit(r) }) >= 0
}

// sameFactAnchors: every member that names numbers names the same ones, and likewise for names.
func sameFactAnchors(members []Record) bool {
	all := make([]textAnchors, len(members))
	known := map[string]bool{}
	for i, m := range members {
		all[i] = factAnchors(m.Text)
		for _, w := range all[i].strong {
			known[w] = true
		}
	}
	var numbers, names []string
	for _, a := range all {
		own := slices.Clone(a.strong)
		for _, w := range a.weak {
			if known[w] {
				own = append(own, w)
			}
		}
		slices.Sort(own)
		if !agreeAnchors(&numbers, a.numbers) || !agreeAnchors(&names, slices.Compact(own)) {
			return false
		}
	}
	return true
}

// agreeAnchors keeps the first non-empty set in seen and says whether got matches it.
func agreeAnchors(seen *[]string, got []string) bool {
	if len(got) == 0 {
		return true
	}
	if len(*seen) == 0 {
		*seen = got
		return true
	}
	return slices.Equal(*seen, got)
}
