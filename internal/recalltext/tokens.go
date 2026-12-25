// Package recalltext supplies the same text normalization to stored search indexes and rendered recall evidence.
package recalltext

import (
	"golang.org/x/text/unicode/norm"
	"regexp"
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
	"we": true, "our": true, "you": true, "your": true, "me": true, "my": true, "his": true,
	"her": true, "their": true, "they": true, "he": true, "she": true,
	// Korean question words with their endings are questionWord; these are the rest and "me".
	"누가": true, "무엇": true, "왜": true, "나한테": true, "저한테": true, "나에게": true, "저에게": true,
}

// QuerySuffixes extends ordinary document normalization with optional query endings.
func QuerySuffixes(particles, endings []string) []string {
	return longestFirst(slices.Concat(koreanSuffixes, particles, endings))
}

// QueryScaffolding: the word only asks; it says nothing about the question's subject.
func QueryScaffolding(term string) bool { return QueryTopic(term) == "" }

// questionWord starts a Korean question word whatever particle or ending speech puts on it
// ("뭘로", "언제야", "며칠까지"); no topic word starts this way.
var questionWord = regexp.MustCompile(`^(?:뭐|뭘|뭔|몇|며칠|언제|어디|누구|누군|누굴|얼마|무슨|어떤|어떻|어느)`)

// lightVerbs are the spoken forms of 하다, 되다, 쓰다 and 맞다 and the words that point at a thing:
// like "do" and "it" they carry the question. Absence ("없") and prohibition stay topics.
var lightVerbs = map[string]bool{
	"하지": true, "해야": true, "해도": true, "하는데": true, "하더라": true, "돼요": true, "되나": true, "되지": true, "되는데": true,
	"쓰는": true, "쓰고": true, "쓰지": true, "쓰나": true, "쓰면": true, "써도": true, "써야": true, "써요": true, "맞지": true, "맞나": true,
	"그거": true, "이거": true, "저거": true, "그게": true, "이게": true, "그건": true, "이건": true,
}

// pastQuestionEndings follow a past verb only in a question or in speech ("정했지", "먹었더라"). A
// memory is written in the plain form ("정했다"), so such a word never matches one.
var pastQuestionEndings = []string{"", "지", "죠", "어", "어요", "나", "나요", "니", "냐", "던", "던가", "더라", "더라고", "는지", "는데", "을까", "을까요", "습니까"}

// nounQuestionEndings make a question of the noun before them ("배포할까", "생일인가요").
var nounQuestionEndings = longestFirst([]string{
	"할까", "할까요", "될까", "될까요", "할지", "될지", "하는지", "되는지", "하나요", "되나요", "하죠", "되죠", "하더라", "되더라", "합니까", "됩니까",
	"인가", "인가요", "인지", "이야", "이냐", "이더라", "예요", "이에요",
})

// questionLikeNouns end like a question and are none: cognition and authorization.
var questionLikeNouns = map[string]bool{"인지": true, "오인지": true, "메타인지": true, "인가": true, "미인가": true, "비인가": true, "재인가": true}

// verbQuestionEndings end no noun, so what they follow is a verb ("쓰는지", "열리나요", "좋더라").
var verbQuestionEndings = []string{"는지", "나요", "더라", "더라고"}

// QueryTopic is what a question's word says about its subject: the word itself, the noun of a
// question verb ("배포했지" → "배포"), or "" for a word that only asks.
func QueryTopic(term string) string {
	runes := []rune(term)
	if len(runes) == 0 || searchQueryScaffolding[term] || lightVerbs[term] || slices.Contains(koreanSuffixes, term) || questionWord.MatchString(term) || runes[0] == '있' {
		return ""
	}
	if !isHangul(runes[0]) || runes[0] == '없' || questionLikeNouns[term] {
		return term
	}
	if past := slices.IndexFunc(runes, func(r rune) bool { return finalConsonant(r) == finalSS }); past >= 0 {
		end := past
		for end < len(runes) && finalConsonant(runes[end]) == finalSS { // "했었지"
			end++
		}
		if !slices.Contains(pastQuestionEndings, string(runes[end:])) {
			return term
		}
		return pastVerbNoun(runes[:past], runes[past])
	}
	for _, ending := range nounQuestionEndings {
		if noun, ok := strings.CutSuffix(term, ending); ok {
			return queryNoun(noun)
		}
	}
	bare := []rune(strings.TrimSuffix(term, "요")) // "쓸까", "좋을까요"
	if n := len(bare); n >= 2 && bare[n-1] == '까' && finalConsonant(bare[n-2]) == finalL ||
		slices.ContainsFunc(verbQuestionEndings, func(e string) bool { return strings.HasSuffix(term, e) }) {
		return ""
	}
	return term
}

// pastVerbNoun is the noun a past 하다, 되다 or 이다 was built on, "" for any other verb.
func pastVerbNoun(stem []rune, past rune) string {
	word := string(stem)
	switch {
	case past == '했' || past == '됐':
		return queryNoun(word)
	case past == '었' && strings.HasSuffix(word, "되"):
		return queryNoun(strings.TrimSuffix(word, "되"))
	case (past == '었' || past == '였') && strings.HasSuffix(word, "이"):
		return queryNoun(strings.TrimSuffix(word, "이"))
	case past == '였' && len(stem) > 0 && finalConsonant(stem[len(stem)-1]) == 0:
		return queryNoun(word)
	}
	return ""
}

// queryNoun drops what is left of a question verb when it is no noun of its own.
func queryNoun(word string) string {
	if utf8.RuneCountInString(word) < MinRunes || searchQueryScaffolding[word] || lightVerbs[word] {
		return ""
	}
	return word
}

// finalConsonant is a Hangul syllable's closing consonant in Unicode order, 0 for none.
func finalConsonant(r rune) rune {
	if r < '가' || r > '힣' {
		return 0
	}
	return (r - '가') % 28
}

const (
	finalL  = 8  // ㄹ
	finalSS = 20 // ㅆ
)
