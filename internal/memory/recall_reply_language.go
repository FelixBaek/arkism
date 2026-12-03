package memory

import (
	"context"
	"regexp"
	"slices"
	"strings"
)

const reasonReplyLanguage = "reply_language"

func isGroundedSubjectReason(reason string) bool {
	return reason == reasonNamedSubject || reason == reasonReplyLanguage
}

// A direct language request and a query with a named subject are disjoint.
func (s *Service) appendSubjectLanes(ctx context.Context, token, collection string, in SearchInput, lists [][]Hit, clean func([]Hit) ([]Hit, error)) ([][]Hit, error) {
	if (in.Purpose == "" || in.Purpose == "answer") && !in.ExpandCausal && in.literalPhrase == nil && asksForKoreanReply(in.Query) {
		return s.appendReplyLanguageLane(ctx, collection, in, lists, clean)
	}
	return s.appendNamedSubjectLane(ctx, token, collection, in, lists, clean)
}

// Korean chat often joins the language modifier and the request into one word.
// Anchor the entire instruction so a quoted expression or file request stays literal.
var directKoreanReply = regexp.MustCompile("^" + koreanLang + "로(?:만)?[[:space:]]*(?:답해|답변해|응답해|대답해|말해)[[:space:]]*(?:줘|주세요|주십시오)[.!?。！？]*$")

func directReplyModifier(q string) string {
	if strings.Contains(q, "로") {
		if match := directKoreanReply.FindStringSubmatch(strings.TrimSpace(q)); match != nil {
			return match[1] + "로"
		}
	}
	return ""
}

// Match an instruction about the reply itself. A request to translate a file,
// write an email or look up the expression has a different search intent.
func asksForKoreanReply(q string) bool {
	topic := koreanAnswerTopic(q)
	fields := strings.Fields(q)
	if len(fields) >= 3 {
		switch strings.TrimRight(fields[len(fields)-1], ".!?。！？") {
		case "부탁해", "부탁해요", "부탁합니다", "부탁드려요":
			if modifier, ok := writtenReplyModifier(fields[:len(fields)-1]); ok {
				topic = modifier
			}
		}
	}
	return topic != q && (topic == "한국어로" || topic == "우리말로" || topic == "한글로")
}

// A language name is common in translations and UI settings. Require the
// approved text to connect that language directly to an answer or its language.
const (
	replyNoun   = `(답변|응답|대답)`
	koreanLang  = `(한국어|우리말|한글)`
	replyAction = `(쓴다|씁니다|작성한다|작성합니다|한다|합니다|해요)`
	// Only unconditional types of communication can introduce “including ...”.
	// An arbitrary noun phrase here can itself start with a condition or audience.
	includedReply = `((진행|상태|결과|업무|질의|질문|중간|최종)\s+)?(보고|회신|답변|응답|요약|안내|공지)(를|을)\s+포함해\s+`
	replyScope    = `((` + includedReply + `)?모든\s+|기본적으로\s+)?`
	// An independent presentation setting has its own subject and a single
	// literal value. It can coexist with a language preference in one memory.
	presentationSetting = `((본문|제목)\s+)?(글꼴|폰트|글자색|글자\s+크기|글자\s+색상|줄\s+간격|문단\s+간격|텍스트\s+정렬)(은|는)\s+[가-힣A-Za-z0-9#%-]+(이다|입니다)`
)

// Only a complete affirmative statement gets the extra ranking signal. A
// clause quoted, narrowed or revoked by its context remains available through
// ordinary search without being promoted as a general preference.
var koreanReplyEvidence = regexp.MustCompile(
	`^\s*(` + presentationSetting + `[.。]\s*)*` + replyScope +
		`(` + replyNoun + `(에 사용하는 언어는| 언어는)\s+` + koreanLang + `(를|을)\s+(선호|사용)(한다|합니다|해요)|` +
		replyNoun + `(을|은|는)\s+(항상\s+|기본적으로\s+)?` + koreanLang + `로\s+` + replyAction + `|` +
		koreanLang + `로\s+(항상\s+)?` + replyNoun + replyAction + `)([.。]\s*` + presentationSetting + `)*[.!。！]?\s*$`)

// These subjects often match the language name alone. Keep mixed memories
// whenever they also mention conversational use, including contrary preferences.
var replyContext = regexp.MustCompile(`답변|대답|응답|대화|답해|답하|답할|말해|말하|말할|소통|선호|모국어|편하다|편해|reply|respond|conversation`)
var otherLanguageUse = regexp.MustCompile(`번역|확장자|파일 형식|문서 형식|메뉴 언어|메뉴의 언어`)

func otherLanguageSubject(h Hit) bool {
	body := strings.ToLower(h.Text + " " + h.Summary)
	return otherLanguageUse.MatchString(body) && !replyContext.MatchString(body)
}

func (s *Service) appendReplyLanguageLane(ctx context.Context, collection string, in SearchInput, lists [][]Hit, clean func([]Hit) ([]Hit, error)) ([][]Hit, error) {
	if collection != colMemories || len(in.Modes) != 0 || in.IncludeInactive || in.RelatedTo != nil || in.contextView != nil || in.retrievalQuery != "" {
		return lists, nil
	}
	for index, lane := range lists {
		lists[index] = slices.DeleteFunc(slices.Clone(lane), otherLanguageSubject)
	}
	candidates, err := s.replyLanguageCandidates(ctx, collection, in)
	if err != nil {
		return nil, err
	}
	approved, err := clean(candidates)
	if err != nil {
		return nil, err
	}
	var hits []Hit
	for _, h := range approved {
		if koreanReplyEvidence.MatchString(h.Text) {
			h.Reasons = append(slices.Clone(h.Reasons), reasonReplyLanguage)
			hits = append(hits, h)
		}
	}
	if len(hits) > 0 {
		lists = append(lists, hits)
	}
	return lists, nil
}

// Search each language name separately. Combining them into one keyword
// query would require terms from unrelated spellings to occur together.
func (s *Service) replyLanguageCandidates(ctx context.Context, collection string, sub SearchInput) ([]Hit, error) {
	sub.Modes, sub.Limit = []string{"fts"}, 24
	var candidates []Hit
	seen := make(map[string]bool)
	for _, alias := range []string{"한국어", "우리말", "한글"} {
		sub.Query = alias
		lanes, err := s.Repo.SearchCollection(ctx, collection, sub, nil, "")
		if err != nil {
			return nil, err
		}
		for _, lane := range lanes {
			for _, h := range lane {
				key := hitKey(h)
				if !seen[key] && koreanReplyEvidence.MatchString(h.Text) {
					seen[key] = true
					candidates = append(candidates, h)
				}
			}
		}
	}
	return candidates, nil
}
