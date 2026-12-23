package memory

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/FelixBaek/arkism/internal/recalltext"
)

// The full-text lane matches on search_tokens, a tsvector built in Go from the
// same normalizer that turns a query into terms. Postgres' 'simple' parser keeps
// Korean particles attached ("서버를" never meets "서버"), and no dictionary
// for them ships with stock Postgres, so the stem is cut here on both sides.

// searchTokenCollections share the ordinary FTS document normalizer. Knowledge
// chunks use their own heading/bigram projection through pgSearchTokens. The
// versioned backfill refreshes both projections without changing source text.
var searchTokenCollections = []string{colMemories, colSkillVersions, colReflections, colObservations, "memory_candidates", "sources"}

// searchTokensPending is literal so PostgreSQL can use the pending indexes
// for missing tokens and for pre-context indexes that need refreshing.
const searchContextPending = `NOT search_context_indexed AND (COALESCE(doc->'memory_context'->>'applicability','') <> '' OR COALESCE(doc->'memory_context'->>'uncertainty','') <> '' OR COALESCE(doc->'memory_context'->>'valid_from','') <> '')`
const searchTokensPending = `collection IN ('memories','skill_versions','reflections','observations','memory_candidates','sources','knowledge_chunks') AND (search_tokens IS NULL OR search_tokens_version < 2 OR (` + searchContextPending + `))`

const (
	searchTokenMinRunes  = recalltext.MinRunes
	searchTokenMaxPerDoc = 8192  // keeps a tsvector far below its 1MB limit
	searchTokenMaxPos    = 16383 // tsvector position ceiling
	searchQueryMaxTokens = 32
)

// koreanQuerySuffixes also cut the rarer particles and request endings a
// question carries ("김철수랑", "정리해"). Stored tokens keep the narrower
// list, so searchQueryTerms offers this stem beside the word, never instead.
// shortcut: a stored "김철수랑" still misses the query "김철수"; widen
// koreanSuffixes with a search_tokens_version bump when that matters.
var koreanQuerySuffixes = recalltext.QuerySuffixes(koreanParticles, []string{"해야", "해줘", "해요", "했어", "하자", "해"})

func isHangul(r rune) bool { return unicode.Is(unicode.Hangul, r) }

func stripKoreanSuffix(word string, keep int) string { return recalltext.StripKoreanSuffix(word, keep) }

// SearchTokens uses the same normalizer for indexed terms and evidence comparisons.
func SearchTokens(text string) []string { return recalltext.SearchTokens(text) }

// A final Korean request to give an answer describes the action, not a second
// fact to retrieve. Keep quoted uses, standalone requests and embedded verbs:
// their wording can itself be the subject (e.g. a phrase lookup).
func koreanAnswerTopic(query string) string {
	if modifier := directReplyModifier(query); modifier != "" {
		return modifier
	}
	words := strings.Fields(query)
	if len(words) < 2 {
		return query
	}
	last := strings.TrimRight(words[len(words)-1], ".!?。！？")
	start := len(words) - 1
	switch last {
	case "줘", "주세요", "주십시오":
		if start < 2 {
			return query
		}
		last = words[start-1] + last
		start--
	}
	switch last {
	case "작성해줘", "작성해주세요", "작성해주십시오", "써줘", "써주세요", "써주십시오":
		// In "답변은 한국어로 작성해 주세요" the modifier is the topic.
		// Keep requests about writing a particular document or quoted text intact.
		if topic, ok := writtenReplyModifier(words[:start]); ok {
			return topic
		}
	case "답해줘", "답해주세요", "답해주십시오",
		"답변해줘", "답변해주세요", "답변해주십시오",
		"대답해줘", "대답해주세요", "대답해주십시오",
		"응답해줘", "응답해주세요", "응답해주십시오":
		topic := strings.Join(words[:start], " ")
		if slices.ContainsFunc(SearchTokens(topic), func(t string) bool { return !recalltext.QueryScaffolding(t) }) {
			return topic
		}
	}
	return query
}

// Isolate the requested style or language only when the object is the reply itself.
func writtenReplyModifier(words []string) (string, bool) {
	if len(words) == 3 && (words[0] == "이" || words[0] == "이번") {
		words = words[1:]
	}
	if len(words) != 2 || !strings.HasSuffix(words[1], "로") {
		return "", false
	}
	switch words[0] {
	case "답은", "답을", "답변은", "답변을", "응답은", "응답을", "대답은", "대답을":
		return words[1], true
	}
	return "", false
}

// agreedVerb is the light verb of "쓰기로 했지", "하기로 정했나": what was agreed is the noun
// before it, and "쓰기" on its own also means writing.
var agreedVerb = regexp.MustCompile(`(?:^|\s)(?:쓰|하|가|두|주|보|되|넣|놓|사|잡)기로\s+(?:하|한|할|했|정하|정한|정할|정했|결정)\p{Hangul}*`)

// searchQueryTerms are the distinct normalized topic tokens of a query, capped
// at searchQueryMaxTokens concepts so alias spellings do not consume the budget.
func searchQueryTerms(query string) []string {
	query = agreedVerb.ReplaceAllString(koreanAnswerTopic(query), " ")
	terms := []string{}
	for _, t := range SearchTokens(query) {
		if t = recalltext.QueryTopic(t); t != "" && !slices.Contains(terms, t) {
			terms = append(terms, t)
			if len(searchQueryConcepts(terms)) == searchQueryMaxTokens {
				break
			}
		}
	}
	// A shorter stem follows the word it was cut from, so searchConceptGroups
	// keeps both as that word's one concept.
	for _, stem := range recalltext.TokensWith(query, koreanQuerySuffixes) {
		if !slices.Contains(terms, stem) && slices.ContainsFunc(terms, func(term string) bool { return strings.HasPrefix(term, stem) }) {
			terms = append(terms, stem)
		}
	}
	return terms
}

// Related backup terminology forms one lexical concept. Count the concept
// once even when the query or document contains both spellings, so expansion
// cannot manufacture the two independent matches a long query requires. A term
// produced by the Korean prefix expansion, or a known English plural spelling,
// joins that word's concept for the same reason; arbitrary Latin prefixes do not.
func searchQueryConcepts(terms []string) []string {
	concepts, _ := searchConceptGroups(terms)
	return concepts
}

// searchConceptGroups also returns each concept's first term, the word as the query spelled it.
func searchConceptGroups(terms []string) (concepts, heads []string) {
	concepts, heads = []string{}, []string{}
	standalone := [][]string{}
	for _, term := range terms {
		if i := slices.IndexFunc(heads, func(head string) bool { return sameSearchConcept(head, term) }); i >= 0 {
			// A compound branch may contain this word only as one half of
			// an AND expression. Only independent OR alternatives suppress
			// adding a stem; inspecting the rendered query loses that distinction.
			if !slices.Contains(standalone[i], term) {
				concepts[i] = strings.TrimSuffix(concepts[i], ")") + " | " + tsQuote(term) + ")"
				standalone[i] = append(standalone[i], term)
			}
			continue
		}
		words := searchConceptWords(term)
		parts := make([]string, len(words))
		for i, word := range words {
			parts[i] = tsQuote(word)
		}
		for _, split := range compoundSplits(term) {
			parts = append(parts, "("+tsQuote(split[0])+" & "+tsQuote(split[1])+")")
		}
		concept := "(" + strings.Join(parts, " | ") + ")"
		if !slices.Contains(concepts, concept) {
			concepts, heads = append(concepts, concept), append(heads, term)
			standalone = append(standalone, words)
		}
	}
	return concepts, heads
}

// English prefixes are not stems: java/javascript and plan/planet remain
// separate evidence. Keep the existing plural spellings and the explicit
// Hangul prefix expansion used by skill routing.
func sameSearchConcept(head, term string) bool {
	if head == term || slices.Contains(searchConceptWords(head), term) {
		return true
	}
	return strings.HasPrefix(head, term) && strings.IndexFunc(head, func(r rune) bool { return !isHangul(r) }) < 0
}

// searchConceptWords are the spellings that count as term's one lexical concept. An English word
// also counts in its other number ("deploys" and "deploy"), sorted so both spellings name the same
// concept: stored tokens are not stemmed, so the query offers both.
// shortcut: -s, -es and -ies only; stem the index with a search_tokens_version bump for more.
func searchConceptWords(term string) []string {
	for _, group := range [][]string{{"사본", "백업"}, {"복원", "복구"}} {
		if slices.Contains(group, term) {
			return group
		}
	}
	if len(term) < 4 || strings.IndexFunc(term, func(r rune) bool { return r < 'a' || r > 'z' }) >= 0 || strings.HasSuffix(term, "ss") {
		return []string{term}
	}
	sibilant := func(w string) bool {
		return slices.ContainsFunc([]string{"s", "x", "z", "ch", "sh"}, func(end string) bool { return strings.HasSuffix(w, end) })
	}
	base := term
	switch {
	case strings.HasSuffix(term, "ies"):
		base = strings.TrimSuffix(term, "ies") + "y"
	case strings.HasSuffix(term, "es") && sibilant(strings.TrimSuffix(term, "es")):
		base = strings.TrimSuffix(term, "es")
	case strings.HasSuffix(term, "s"):
		base = strings.TrimSuffix(term, "s")
	}
	words := []string{base, base + "s"}
	switch {
	case sibilant(base):
		words[1] = base + "es"
	case strings.HasSuffix(base, "y"):
		words = append(words, strings.TrimSuffix(base, "y")+"ies")
	}
	slices.Sort(words)
	return words
}

// compoundSplits are the two-part readings of a Korean word typed without its space ("재정렬모델"
// as 재정렬 + 모델): every cut that leaves two letters or more on each side. A document that
// holds both parts matches the word.
// shortcut: two parts only and query side only; the index keeps words as they were spaced.
func compoundSplits(term string) [][2]string {
	runes := []rune(term)
	if len(runes) < 2*searchTokenMinRunes || slices.ContainsFunc(runes, func(r rune) bool { return !isHangul(r) }) {
		return nil
	}
	splits := [][2]string{}
	for i := searchTokenMinRunes; i <= len(runes)-searchTokenMinRunes; i++ {
		splits = append(splits, [2]string{string(runes[:i]), string(runes[i:])})
	}
	return splits
}

// termInTokens: has holds one spelling of term's concept, or both parts of one compound reading.
func termInTokens(term string, has func(string) bool) bool {
	return slices.ContainsFunc(searchConceptWords(term), has) ||
		slices.ContainsFunc(compoundSplits(term), func(p [2]string) bool { return has(p[0]) && has(p[1]) })
}

// A pair of generic procedure words is not evidence about the subject of a
// longer question. Keep these words in the query and its rank, but require a
// substantive concept too when one is present. Short and entirely generic
// lookups remain permissive. This applies only to the lexical lane.
var searchQueryFraming = map[string]bool{
	"규칙": true, "체계": true, "분류": true, "분류체계": true,
	"경로": true, "이동": true, "방법": true, "방식": true,
	"기준": true, "절차": true, "정책": true,
	"관련": true, "대한": true, "관한": true, "대해": true,
	"무엇": true, "어떤": true, "어떻게": true,
	"알려줘": true, "알려주세요": true, "설명": true,
	"설명해줘": true, "설명해주세요": true, "정리": true, "정리해줘": true,
	"rule": true, "rules": true, "system": true, "systems": true,
	"classification": true, "classify": true, "path": true, "paths": true,
	"method": true, "methods": true, "procedure": true, "procedures": true,
	"criteria": true, "policy": true, "policies": true,
	"about": true, "regarding": true, "please": true, "tell": true,
	"explain": true, "describe": true, "use": true, "used": true, "using": true,
	"from": true,
}

func searchQueryTopics(terms []string) []string {
	concepts, heads := searchConceptGroups(terms)
	if len(concepts) < 3 {
		return nil
	}
	// Apply the additional subject gate to procedural framing, where generic
	// overlaps cause unrelated matches. Ordinary questions can need several
	// complementary partial facts (for example current age and graduation age).
	procedural := false
	for _, term := range terms {
		switch term {
		case "규칙", "체계", "분류", "분류체계", "경로", "방법", "방식", "기준", "절차", "정책",
			"rule", "rules", "system", "systems", "classification", "classify", "path", "paths",
			"method", "methods", "procedure", "procedures", "criteria", "policy", "policies":
			procedural = true
		}
	}
	if !procedural {
		return nil
	}
	topics := []string{}
	for i, head := range heads {
		// A shared date or quantity cannot supply the missing subject. Numeric
		// terms still participate in the distinct-match threshold and rank.
		if !searchQueryFraming[head] && strings.IndexFunc(head, unicode.IsLetter) >= 0 {
			topics = append(topics, concepts[i])
		}
	}
	return topics
}

func tsQuote(token string) string {
	return "'" + strings.NewReplacer(`\`, `\\`, `'`, `''`).Replace(token) + "'"
}

// searchTokensVector renders tokens as a tsvector literal ('word':pos ...).
// Building the literal avoids running the text parser a second time, so the
// stored lexemes are exactly the Go tokens the query is compared against.
func searchTokensVector(text string) string {
	tokens := SearchTokens(text)
	if len(tokens) > searchTokenMaxPerDoc {
		tokens = tokens[:searchTokenMaxPerDoc]
	}
	var b strings.Builder
	for i, t := range tokens {
		if i > 0 {
			b.WriteByte(' ')
		}
		b.WriteString(tsQuote(t))
		b.WriteByte(':')
		b.WriteString(strconv.Itoa(min(i+1, searchTokenMaxPos)))
	}
	return b.String()
}

// searchTermsQuery renders terms as an OR tsquery literal.
func searchTermsQuery(terms []string) string {
	quoted := make([]string, len(terms))
	for i, t := range terms {
		quoted[i] = tsQuote(t)
	}
	return strings.Join(quoted, " | ")
}

// searchTokensText is the text the legacy expression indexed: text, summary
// and keywords.
func searchTokensText(text, summary string, keywords []string) string {
	return text + " " + summary + " " + strings.Join(keywords, " ")
}

// searchTokensRecordText also indexes the descriptive conditions under which a
// memory applies. Classification labels and observation timestamps are omitted:
// they describe provenance, not a subject a user is trying to recall.
func searchTokensRecordText(r Record) string {
	// Reserve the bounded context ahead of the body so a long record cannot
	// consume the document token budget before its conditions are indexed.
	var prefix strings.Builder
	if c := r.MemoryContext; c != nil {
		for _, qualifier := range []string{c.Applicability, c.Uncertainty, c.ValidFrom} {
			if qualifier != "" {
				prefix.WriteString(qualifier)
				prefix.WriteByte(' ')
			}
		}
	}
	return prefix.String() + searchTokensText(r.Text, r.Summary, r.Keywords)
}

// pgSearchTokens is the search_tokens value for a write: NULL for collections
// the fts lane never reads.
func pgSearchTokens(collection string, r Record) any {
	if collection == colKnowledgeChunks {
		return knowledgeSearchVector(r)
	}
	if !slices.Contains(searchTokenCollections, collection) {
		return nil
	}
	return searchTokensVector(searchTokensRecordText(r))
}

const searchTokensBackfillBatch = 500

// searchQueryNames are the query's topic terms written like names: a word with two capitals
// ("CI", "GitHub"), a capital after the first word ("Atlas" in "Who owns … in Atlas?"), a word
// mixing letters and digits ("k8s"), or a non-Hangul word in a Hangul question ("postgres 테이블").
// A memory often keeps such a name while saying the rest in another language.
func searchQueryNames(query string) []string {
	terms := searchQueryTerms(query)
	korean := strings.IndexFunc(query, isHangul) >= 0
	names := []string{}
	for i, word := range strings.Fields(query) {
		if !nameLikeWord(word, i, korean) {
			continue
		}
		for _, t := range SearchTokens(word) {
			if strings.IndexFunc(t, isHangul) < 0 && slices.Contains(terms, t) && !slices.Contains(names, t) {
				names = append(names, t)
			}
		}
	}
	return names
}

func nameLikeWord(word string, position int, korean bool) bool {
	upper, letters, digits := 0, 0, 0
	for _, r := range word {
		switch {
		case unicode.IsUpper(r):
			upper++
			letters++
		case unicode.IsLetter(r) && !isHangul(r):
			letters++
		case unicode.IsDigit(r):
			digits++
		}
	}
	switch {
	case letters == 0:
		return false
	case korean || upper >= 2 || digits > 0:
		return true
	}
	return upper == 1 && position > 0 && word != "I"
}
