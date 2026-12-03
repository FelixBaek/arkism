package memory

import (
	"context"
	"regexp"
	"slices"
	"strings"
	"unicode"
)

const reasonNamedSubject = "named_subject"

// A rare subject name on its own is insufficient evidence. Require both the
// name and a topic match in records that passed the original search filters.
func (s *Service) appendNamedSubjectLane(ctx context.Context, token, collection string, in SearchInput, lists [][]Hit, clean func([]Hit) ([]Hit, error)) ([][]Hit, error) {
	if collection != colMemories || len(in.Modes) != 0 || in.IncludeInactive || in.RelatedTo != nil || in.contextView != nil || in.retrievalQuery != "" {
		return lists, nil
	}
	name := mixedQueryName(in.Query)
	project := englishProjectQuestion.FindStringSubmatch(strings.TrimSpace(in.Query))
	if len(project) != 0 {
		name = project[2]
	}
	if name == "" {
		return lists, nil
	}
	sub := in
	sub.Query, sub.Modes, sub.Limit = name, []string{"fts"}, 3
	lanes, err := s.searchLists(ctx, token, collection, sub, nil, "")
	if err != nil {
		return nil, err
	}
	var hits []Hit
	for _, lane := range lanes {
		hits = append(hits, lane...)
	}
	if len(hits) == 0 || len(hits) > 2 {
		return lists, nil
	}
	hits, err = clean(hits)
	if err != nil {
		return nil, err
	}
	var named []Hit
	for _, h := range hits {
		if namedSubjectEvidence(name, in.Query, project, h) {
			h.Reasons = append(h.Reasons, reasonNamedSubject)
			named = append(named, h)
		}
	}
	if len(named) != 0 {
		lists = append(lists, named)
	}
	return lists, nil
}

func namedSubjectEvidence(name, query string, project []string, h Hit) bool {
	if len(project) != 0 {
		return projectQuestionEvidence(project, h.Text) || projectQuestionEvidence(project, h.Summary)
	}
	return (mixedNameMatch(name, h.Text) || mixedNameMatch(name, h.Summary)) && mixedTopicMatch(name, query, h)
}

func mixedQueryName(query string) string {
	if !strings.ContainsFunc(query, isHangul) {
		return ""
	}
	fields := strings.Fields(query)
	end := 0
	for _, word := range fields {
		if word[0] < 'A' || word[0] > 'Z' || strings.Trim(word, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789") != "" {
			break
		}
		end++
	}
	if end == 0 || end == len(fields) {
		return ""
	}
	rest := strings.Join(fields[end:], " ")
	if strings.ContainsAny(rest, "ABCDEFGHIJKLMNOPQRSTUVWXYZ") {
		return ""
	}
	for _, v := range []string{"말고", "제외", "아니", "아닌", "빼고", "대신", "비교"} {
		if strings.Contains(rest, v) {
			return ""
		}
	}
	return strings.Join(fields[:end], " ")
}

func mixedNameMatch(name, text string) bool {
	words := strings.FieldsFunc(strings.ToLower(text), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsNumber(r) && r != '_' })
	return strings.Contains(" "+strings.Join(words, " ")+" ", " "+strings.ToLower(name)+" ")
}

func mixedTopicMatch(name, query string, h Hit) bool {
	text := SearchTokens(h.Text + " " + h.Summary)
	topic := strings.Join(strings.Fields(query)[len(strings.Fields(name)):], " ")
	for _, term := range searchQueryTerms(topic) {
		if termInTokens(term, func(word string) bool { return slices.Contains(text, word) }) {
			return true
		}
		switch term {
		case "로드맵":
			if slices.Contains(text, "roadmap") || slices.Contains(text, "roadmaps") {
				return true
			}
		case "라벨", "레이블":
			if slices.Contains(text, "label") || slices.Contains(text, "labels") {
				return true
			}
		}
	}
	return false
}

// Match a direct request for the item a named project uses. Restrict the
// grammar so comparative and negative questions keep ordinary retrieval.
var englishProjectQuestion = regexp.MustCompile(`^(?:Which|What|which|what) ([a-z]+(?: [a-z]+){0,4}) (?:does|did|should) the ([A-Z][A-Za-z0-9]*(?: [A-Z][A-Za-z0-9]*){1,3}) project use(?: for (?:each|every) ([a-z]+(?: [a-z]+){0,3}))?\??$`)

func projectQuestionEvidence(parts []string, text string) bool {
	if qualifier := parts[3]; qualifier != "" && !mixedNameMatch("every "+qualifier, text) && !mixedNameMatch("each "+qualifier, text) {
		return false
	}
	for _, phrase := range parts[1:3] {
		if phrase != "" && !mixedNameMatch(phrase, text) {
			return false
		}
	}
	return true
}
