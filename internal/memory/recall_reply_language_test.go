package memory

import (
	"context"
	"errors"
	"slices"
	"testing"
)

func TestGroundedReplyLanguage(t *testing.T) {
	for _, q := range []string{"답변은 우리말로 부탁해", "한국어로 답해줘", "한글로 대답해 주세요"} {
		if !asksForKoreanReply(q) {
			t.Fatal(q)
		}
	}
	for _, q := range []string{"우리말 뜻을 알려줘", "계약서를 한글로 작성해 주세요", "영어로 답해줘", "일본어 답변을 한국어로 번역해줘"} {
		if asksForKoreanReply(q) {
			t.Fatal(q)
		}
	}
	for _, body := range []string{"답변에 사용하는 언어는 한국어를 선호한다.", "진행 보고를 포함해 모든 응답을 한국어로 쓴다.", "한국어로 답변합니다."} {
		if !koreanReplyEvidence.MatchString(body) {
			t.Fatal(body)
		}
	}
	for _, body := range []string{"답변을 한국어로 번역한 소설이다.", "메뉴의 언어는 한국어로 설정한다.", "고객 이메일 답변을 한국어로 작성한다.", "예시 문구는 ‘한글로 답변합니다’이다."} {
		if koreanReplyEvidence.MatchString(body) {
			t.Fatal(body)
		}
	}
}

func TestOnlyAffirmativeReplyPreferenceGetsGrounding(t *testing.T) {
	for _, body := range []string{
		" 응답 언어는 우리말을 사용합니다. ",
		"기본적으로 대답은 한글로 작성한다.",
		"질의 회신을 포함해 모든 답변을 우리말로 씁니다.",
		"응답은 한국어로 한다. 글꼴은 고딕이다.",
		"본문 글자색은 남색입니다. 한글로 응답합니다. 문단 간격은 8pt입니다.",
	} {
		if !koreanReplyEvidence.MatchString(body) {
			t.Errorf("unrecognized affirmative statement: %q", body)
		}
	}
	for _, body := range []string{
		"응답 언어는 한글을 선호하지 않습니다.",
		"답변은 한국어로 하는 대신 영어로 한다.",
		"한국어로 답변합니다. 이제 이 규칙은 따르지 않는다.",
		"예시입니다. 한글로 응답해요.",
		"상담 시 모든 대답을 우리말로 쓴다.",
		"우리말로 대답합니다. 단, 신청자에게만 해당한다.",
		"대답은 한국어로 합니다?",
		"응답은 한국어로 한다. 글꼴은 고딕이다. 단, 신청자에게만 해당한다.",
		"글자 크기는 12pt이다. 응답은 한국어로 한다. 이제 이 규정은 폐지됐다.",
		"응답은 한국어로 한다. 대상은 고객이다.",
		"응답은 한국어로 한다. 글꼴은 상담 요청 때만 고딕이다.",
		"고객 요청 시 상담을 포함해 모든 답변을 우리말로 씁니다.",
		"상담 시 고객을 포함해 모든 답변을 한국어로 쓴다.",
		"필요시 보고를 포함해 모든 응답을 한국어로 쓴다.",
	} {
		if koreanReplyEvidence.MatchString(body) {
			t.Errorf("unsupported general preference: %q", body)
		}
	}
}

func TestOtherLanguageSubject(t *testing.T) {
	for _, body := range []string{"HWP는 한글 문서 확장자다.", "영어를 한국어로 번역하는 도구다."} {
		if !otherLanguageSubject(Hit{Text: body}) {
			t.Fatal(body)
		}
	}
	for _, body := range []string{"문서는 한국어로 번역하되 대답은 영어로 한다.", "번역가와 대화할 때 영어를 쓴다.", "한국어는 편하지만 일본어는 어렵다."} {
		if otherLanguageSubject(Hit{Text: body}) {
			t.Fatal(body)
		}
	}
}

type replyLanguageSearch struct {
	Repository
	items   []Hit
	byAlias map[string][]Hit
	err     error
}

func (r replyLanguageSearch) SearchCollection(_ context.Context, col string, in SearchInput, vec []float64, space string) ([][]Hit, error) {
	if col != colMemories || !slices.Contains([]string{"한국어", "우리말", "한글"}, in.Query) || !slices.Equal(in.Modes, []string{"fts"}) || in.Scope != scopeA || len(vec) != 0 || space != "" {
		return nil, ErrInvalid
	}
	return [][]Hit{append(slices.Clone(r.items), r.byAlias[in.Query]...)}, r.err
}

func TestReplyLanguageLaneUsesReauthorizedBody(t *testing.T) {
	current := Hit{ID: "live", Text: "모든 응답을 한국어로 쓴다."}
	changed := current
	changed.ID = "changed"
	irrelevant := Hit{ID: "format", Text: "한글 문서 파일 형식은 HWP다."}
	repo := replyLanguageSearch{items: []Hit{current, changed, irrelevant}}
	svc := Service{Repo: repo}
	in := SearchInput{Scope: scopeA, Query: "우리말로 답해줘"}
	clean := func(hits []Hit) ([]Hit, error) {
		if len(hits) != 2 {
			t.Fatalf("expected two possible matches, got %d", len(hits))
		}
		hits[1].Text = "수정된 운영 시간은 오후다."
		return hits, nil
	}
	lists, err := svc.appendSubjectLanes(t.Context(), "", colMemories, in, [][]Hit{{irrelevant}}, clean)
	if err != nil || len(lists) != 2 || len(lists[0]) != 0 || len(lists[1]) != 1 || lists[1][0].ID != "live" {
		t.Fatal(lists, err)
	}
	h := lists[1][0]
	if !slices.Contains(h.Reasons, reasonReplyLanguage) || !lexicallyRelevant([]string{"우리말로"}, h) {
		t.Fatal(h)
	}
	repo.err = ErrUnavailable
	svc.Repo = repo
	if _, err = svc.appendSubjectLanes(t.Context(), "", colMemories, in, nil, clean); !errors.Is(err, ErrUnavailable) {
		t.Fatal(err)
	}
	repo.err = nil
	svc.Repo = repo
	if _, err = svc.appendSubjectLanes(t.Context(), "", colMemories, in, nil, func([]Hit) ([]Hit, error) { return nil, ErrDenied }); !errors.Is(err, ErrDenied) {
		t.Fatal(err)
	}
	in.Modes = []string{"vector"}
	lists, err = svc.appendSubjectLanes(t.Context(), "", colMemories, in, [][]Hit{{irrelevant}}, clean)
	if err != nil || len(lists) != 1 || len(lists[0]) != 1 {
		t.Fatal("explicit search changed", lists, err)
	}
}

func TestReplyLanguageFindsAlternateStoredSpelling(t *testing.T) {
	ours := Hit{ID: "ours", Text: "모든 응답을 우리말로 쓴다."}
	hangul := Hit{ID: "hangul", Text: "한글로 답변합니다."}
	svc := Service{Repo: replyLanguageSearch{byAlias: map[string][]Hit{"우리말": {ours}, "한글": {hangul, ours}}}}
	got, err := svc.replyLanguageCandidates(t.Context(), colMemories, SearchInput{Scope: scopeA})
	if err != nil || len(got) != 2 || got[0].ID != ours.ID || got[1].ID != hangul.ID {
		t.Fatal(got, err)
	}
}
