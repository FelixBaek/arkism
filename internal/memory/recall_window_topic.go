package memory

import (
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
)

// A question that names a period asks either for everything in it ("어제 뭐 했지") or about one
// subject in it ("이번 주 배포"). The temporal lane lists the whole period only for the first; for
// the second a memory must also be about the subject, or the newest records of the period would
// outrank the answer.

// periodListing are the words that ask for the whole of a period, or name a part of it.
var periodListing = map[string]bool{}

// koreanRequest is what a request puts after its verb ("요약해줄래", "이어서 하자").
var koreanRequest = regexp.MustCompile(`(?:해|하)?(?:줘|줘요|줄래|줄래요|주세요|주라|봐|봐요|보자|자)$`)

func init() {
	for _, w := range strings.Fields(`
		일을 일이 일은 일도 일들 작업 작업한 업무 활동 내용 기록 기억 이야기 이야기한 얘기 얘기한 대화 나눈 말한 회고 정리 요약 결정 결정한 결정사항
		변경 변경한 변경사항 변화 바뀐 바꾼 정한 진행 진행한 진행상황 상황 현황 저장 저장한 새로 새로운 하던 했던 하고 전부 모두 모든 다시 이어서 계속 보여 알려 말해 찾아
		목록 리스트 주요 중요한 가장 제일 최근 요즘 오늘 어제 그제 내일 오전 오후 아침 점심 저녁 새벽 월요일 화요일 수요일 목요일 금요일 토요일 일요일 주말
		it that this us so far there any anything everything all something thing things stuff new happen happened happening
		work worked working done doing made make change changed changes decide decided decision decisions note notes memory memories record records activity
		show list give find recap summary summarize summarise review go went going get got up
		today yesterday tomorrow morning afternoon evening night recently latest recent monday tuesday wednesday thursday friday saturday sunday weekend`) {
		periodListing[w] = true
	}
}

// readPeriod notes the relative period the question names, so the lexical lanes do not look for
// memories that happen to be written with "오늘" or "last week".
func (in *SearchInput) readPeriod(collection string, now time.Time) {
	if collection != colMemories || in.TemporalWindow != nil || len(in.TemporalWindows) > 0 {
		return
	}
	if w, ok := in.timeWindow(now); ok && w.relative && w.spoken {
		in.period = &w
	}
}

// topicTerms are the query's terms without its words for a relative period.
func (c SearchCriteria) topicTerms(query string) []string {
	if c.period != nil {
		query = withoutTimePhrase(query, c.period.Phrase)
	}
	return searchQueryTerms(query)
}

// relevanceTerms are the terms h is judged by: for a hit outside the question's period that period
// is one more concept, which it lacks.
func (c SearchCriteria) relevanceTerms(terms []string, h Hit) []string {
	if c.period == nil || len(terms) == 0 || hitInWindow(h, *c.period, c.period.From.Location()) {
		return terms
	}
	return append(slices.Clip(terms), " "+c.period.Phrase) // no search token has a space
}

// topicIn are the terms of what the question asks about in w, none when it asks for the whole
// period or the caller set the period itself.
func (in SearchInput) topicIn(w timeWindow) []string {
	if in.TemporalWindow != nil || len(in.TemporalWindows) > 0 || !w.spoken && !strings.ContainsFunc(in.Query, isHangul) {
		return nil
	}
	return slices.DeleteFunc(searchQueryTerms(withoutTimePhrase(in.Query, w.Phrase)), func(t string) bool {
		verb := koreanRequest.ReplaceAllString(t, "")
		return searchQueryFraming[t] || periodListing[t] || verb == "" || periodListing[verb]
	})
}

// holdsWindowTopic says whether h has the words of what the question asks about, or it asks for the
// whole period.
func (in SearchInput) holdsWindowTopic(h Hit) bool {
	return len(in.windowTopic) == 0 || lexicallyRelevantTerms(in.windowTopic, h)
}

// datedMemoryMargin is how much farther than maxDistance a memory with an event date may be from a
// question about that date: the date is evidence of its own, the day it was saved is not.
const datedMemoryMargin = 0.08

// The groups a memory of the asked period falls into, best first.
const (
	windowTopicWords = iota // holds the topic's words, or the question has no topic
	windowTopicClose        // only its meaning is close to the question
	windowOffTopic
)

func (in SearchInput) windowTopicGroup(r Record, h Hit, maxDistance float64) int {
	if in.holdsWindowTopic(h) {
		return windowTopicWords
	}
	if h.Occurred != nil {
		maxDistance += datedMemoryMargin
	}
	if verifiedSemanticMatch(r, in.queryVector, in.querySpace, maxDistance) != nil {
		return windowTopicClose
	}
	return windowOffTopic
}

// withoutTimePhrase is text without the time phrase and the particles written onto it; text itself
// when the phrase is not a word of its own there.
func withoutTimePhrase(text, phrase string) string {
	text = strings.Join(strings.Fields(text), " ")
	folded, original := []rune(foldTimeText(text)), []rune(text)
	at := strings.Index(string(folded), phrase)
	if phrase == "" || at < 0 || len(folded) != len(original) {
		return text
	}
	from := len([]rune(string(folded)[:at]))
	to := from + len([]rune(phrase))
	end := to
	for end < len(folded) && isHangul(folded[end]) {
		end++
	}
	if isHangul(folded[to-1]) && end > to {
		if !timeWordTail.MatchString(string(folded[to:end])) {
			return text
		}
		to = end
	}
	return string(original[:from]) + " " + strings.TrimLeftFunc(string(original[to:]), unicode.IsPunct)
}
