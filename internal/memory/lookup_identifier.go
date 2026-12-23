package memory

import (
	"regexp"
	"strings"
	"unicode"
)

// Restrict literal identifier lookups to a single ASCII alphanumeric token.
// Ordinary questions and explicit semantic/graph searches retain their lanes.
func lookupIdentifier(query string) string {
	words := strings.Fields(query)
	if len(words) == 0 {
		return ""
	}
	for _, word := range words[1:] {
		switch strings.ToLower(word) {
		case "표식", "라벨", "로드맵", "label", "marker":
		default:
			return ""
		}
	}
	id := words[0]
	if len(id) < 8 || !asciiIdentifierLetter(id[0]) {
		return ""
	}
	hasDigit := false
	for i := 0; i < len(id); i++ {
		if id[i] >= '0' && id[i] <= '9' {
			hasDigit = true
			continue
		}
		if !asciiIdentifierLetter(id[i]) {
			return ""
		}
	}
	if !hasDigit {
		return ""
	}
	return id
}

func asciiIdentifierLetter(b byte) bool { return b >= 'A' && b <= 'Z' || b >= 'a' && b <= 'z' }

func containsLookupIdentifier(text, id string) bool {
	for _, word := range strings.FieldsFunc(text, func(r rune) bool { return r != '_' && !unicode.IsLetter(r) && !unicode.IsNumber(r) }) {
		if strings.EqualFold(word, id) {
			return true
		}
	}
	return false
}

// quotedLookup recognizes a single explicitly quoted search phrase. A request
// containing prose outside the quotes or multiple phrases keeps normal recall.
func quotedLookup(query string) string {
	q := strings.TrimSpace(query)
	for _, pair := range [][2]string{{"\"", "\""}, {"“", "”"}} {
		body, ok := strings.CutPrefix(q, pair[0])
		if !ok {
			continue
		}
		body, ok = strings.CutSuffix(body, pair[1])
		if ok && !strings.Contains(body, pair[0]) && !strings.Contains(body, pair[1]) {
			return strings.TrimSpace(body)
		}
	}
	return ""
}

// A short name and a serial followed by an explicit label qualifier identifies
// one marker. Keep unqualified phrases and questions on the usual recall path.
var numberedLabel = regexp.MustCompile(`(?i)^((?:\p{L}[\p{L}\p{M}]* ){1,3}[0-9]{5,}) (?:label|marker|라벨|표식)$`)

func lookupPhrase(query string) string {
	if phrase := quotedLookup(query); phrase != "" {
		return phrase
	}
	words := strings.Fields(query)
	if len(words) >= 3 && len(words) <= 5 {
		if match := numberedLabel.FindStringSubmatch(strings.Join(words, " ")); match != nil {
			return match[1]
		}
	}
	return ""
}

// Match complete words at the edges so a quoted ticket number cannot also
// match a longer number. Treat all characters inside the quotes literally.
type quotedMatch struct {
	local    *regexp.Regexp
	postgres string
	// words are the phrase's words that a match holds as whole search tokens: not a last Korean
	// word, whose token in the text carries whatever is written onto it ("쿼리였다").
	words string
}

func (q *quotedMatch) matches(text, summary string) bool {
	return q == nil || q.local.MatchString(text) || q.local.MatchString(summary)
}

func quotedPattern(phrase string) *quotedMatch {
	runes := []rune(phrase)
	word := func(r rune) bool { return r == '_' || unicode.IsLetter(r) || unicode.IsNumber(r) }
	expr := regexp.QuoteMeta(phrase)
	pg := expr
	if word(runes[0]) {
		expr = "(?:^|[^\\pL\\pN_])" + expr
		// Some PostgreSQL locales classify only ASCII as word characters.
		// The Go matcher checks Unicode boundaries on every retained record.
		if runes[0] <= unicode.MaxASCII {
			pg = `\m` + pg
		}
	}
	// Korean writes a particle onto the word ("급여일은", "Postgres를"), so Hangul
	// may follow a phrase. After a digit only a particle may: "10만" is another number.
	last, words := runes[len(runes)-1], phrase
	switch {
	case unicode.Is(unicode.Hangul, last):
		words = phrase[:strings.LastIndexFunc(phrase, unicode.IsSpace)+1]
	case unicode.IsNumber(last):
		expr += "(?:$|[^\\pL\\pN_]|[은는이가을를의에로으과와도부까])"
	case word(last):
		expr += "(?:$|[^\\pL\\pN_]|\\p{Hangul})"
	}
	if last <= unicode.MaxASCII && word(last) {
		pg += `(?![0-9A-Za-z_])`
	}
	return &quotedMatch{local: regexp.MustCompile("(?i)" + expr), postgres: pg, words: words}
}

func (in *SearchInput) configureLiteralLookup(collection string) {
	if collection == colMemories && len(in.Modes) == 0 && !in.IncludeInactive && in.RelatedTo == nil && in.contextView == nil && in.retrievalQuery == "" && !in.ExpandCausal {
		if phrase := lookupPhrase(in.Query); phrase != "" {
			in.literalPhrase = quotedPattern(phrase)
			in.retrievalQuery = phrase
			in.Modes = []string{"fts"}
		} else if id := lookupIdentifier(in.Query); id != "" {
			in.literalIdentifier = id
			in.retrievalQuery = id
			in.Modes = []string{"fts"}
		}
	}
}
