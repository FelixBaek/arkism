// Package recalltext supplies the same text normalization to stored search indexes and rendered recall evidence.
package recalltext

import (
	"golang.org/x/text/unicode/norm"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	MinRunes              = 2
	searchTokenMaxRunes   = 64
	searchKoreanStripPass = 3
)

// koreanSuffixes are particles and common 하다/되다 endings, longest first so
// "에서" wins over "서"-less "에" and "으로" over "로".
var koreanSuffixes = longestFirst([]string{
	// particles
	"은", "는", "이", "가", "을", "를", "에", "에서", "으로", "로", "와", "과", "의", "도", "만",
	"까지", "부터", "에게", "한테", "하고", "이나", "나",
	// endings
	"했습니다", "합니다", "됩니다", "입니다", "했다", "한다", "하는", "하면", "해서", "하여", "하기", "했던",
	"된다", "되는", "되면", "됐다", "이다", "할", "한", "된", "됨", "함",
})

func longestFirst(s []string) []string {
	slices.SortStableFunc(s, func(a, b string) int { return utf8.RuneCountInString(b) - utf8.RuneCountInString(a) })
	return s
}

func isHangul(r rune) bool { return unicode.Is(unicode.Hangul, r) }

// stripKoreanSuffix removes trailing particles/endings while at least keep runes
// remain. keep is 0 for a Hangul run glued to a Latin word ("PR을" → "PR").
func StripKoreanSuffix(word string, keep int) string {
	return stripSuffixes(word, keep, koreanSuffixes)
}

func stripSuffixes(word string, keep int, suffixes []string) string {
	for range searchKoreanStripPass {
		n := utf8.RuneCountInString(word)
		cut := false
		for _, suffix := range suffixes {
			if strings.HasSuffix(word, suffix) && n-utf8.RuneCountInString(suffix) >= keep {
				word = strings.TrimSuffix(word, suffix)
				cut = true
				break
			}
		}
		if !cut || word == "" {
			break
		}
	}
	return word
}

// SearchTokens applies canonical NFC and lowercase, keeps letters, digits and
// attached combining marks, separates Hangul from other scripts, strips Korean
// particles and endings, and keeps tokens of two or more runes. Order and
// repeats are kept so that rank can use frequency and proximity.
func SearchTokens(text string) []string { return TokensWith(text, koreanSuffixes) }

func TokensWith(text string, suffixes []string) []string {
	out := []string{}
	word := []rune{}
	for _, r := range strings.ToLower(norm.NFC.String(text)) {
		if unicode.IsLetter(r) || unicode.IsNumber(r) || unicode.IsMark(r) && len(word) > 0 {
			word = append(word, r)
			continue
		}
		out = appendScriptRuns(out, word, suffixes)
		word = word[:0]
	}
	return appendScriptRuns(out, word, suffixes)
}

// appendScriptRuns splits the word into runs of one script: "Docker컨테이너를" → Docker, 컨테이너를.
func appendScriptRuns(out []string, word []rune, suffixes []string) []string {
	start := 0
	for i := 1; i <= len(word); i++ {
		if i < len(word) && isHangul(word[i]) == isHangul(word[start]) {
			continue
		}
		run := string(word[start:i])
		if isHangul(word[start]) {
			keep := MinRunes
			if start > 0 {
				keep = 0
			}
			run = stripSuffixes(run, keep, suffixes)
		}
		if n := utf8.RuneCountInString(run); n >= MinRunes && n <= searchTokenMaxRunes {
			out = append(out, run)
		}
		start = i
	}
	return out
}

// Question scaffolding is not topic evidence. Keep negation, quantities and
// temporal operators; exact keyword search remains independent of this lane.
var searchQueryScaffolding = map[string]bool{
	"what": true, "when": true, "where": true, "who": true, "whose": true,
	"why": true, "how": true, "which": true,
	"do": true, "does": true, "did": true, "is": true, "are": true,
	"was": true, "were": true, "be": true, "been": true,
	"has": true, "have": true, "had": true, "can": true, "could": true,
	"would": true, "should": true, "the": true, "an": true,
	"and": true, "or": true, "of": true, "in": true, "on": true,
	"at": true, "to": true, "for": true, "with": true, "by": true,
	"you": true, "your": true, "me": true, "my": true, "his": true,
	"her": true, "their": true, "they": true, "he": true, "she": true,
	"언제": true, "어디": true, "어디서": true, "누가": true, "누구": true,
	"무엇": true, "뭐": true, "왜": true, "어떻게": true, "어느": true, "무슨": true,
	// The Korean counterparts of "which", "how much" and "me" (the last as a particle-bearing word).
	"어떤": true, "얼마": true, "얼마나": true, "나한테": true, "저한테": true, "나에게": true, "저에게": true,
}

// QuerySuffixes extends ordinary document normalization with optional query endings.
func QuerySuffixes(particles, endings []string) []string {
	return longestFirst(slices.Concat(koreanSuffixes, particles, endings))
}

func QueryScaffolding(term string) bool { return searchQueryScaffolding[term] }
