package memory

import (
	"slices"
	"testing"
)

func TestKoreanAnswerRequestTopicCoverage(t *testing.T) {
	for _, q := range []string{"한글로 답해줘", "한글로 답해 주세요!", "한글로 답변해주세요", "한글로 응답해주십시오"} {
		if got := searchQueryTerms(q); !slices.Equal(got, []string{"한글"}) {
			t.Errorf("%s: %v", q, got)
		}
		h := Hit{Text: "한글 사용을 선호한다", Reasons: []string{reasonTextSearch}}
		if share, ok := keywordTermShare(SearchInput{Query: q}, searchQueryTerms(q), false, h); !ok || share != 1 {
			t.Errorf("topic-only match credit for %q: %v %v", q, share, ok)
		}
	}
	if got := searchQueryTerms("백업 복원 답변해줘"); !slices.Equal(got, searchQueryTerms("백업 복원")) {
		t.Fatalf("lost a topic: %v", got)
	}
	for _, q := range []string{"답해줘", "어떻게 답해줘", "그렇게 답해줘 라고 말했다", "한글로 '답해줘'", "한글로 답하지 마", "답해 주세요"} {
		if got := koreanAnswerTopic(q); got != q {
			t.Errorf("changed literal or non-request %q to %q", q, got)
		}
	}
}

func TestKoreanWrittenReplyTopic(t *testing.T) {
	for q, expect := range map[string]string{
		"답변은 한국어로 작성해 주세요": "한국어로", "응답을 일본어로 써 주세요!": "일본어로",
		"대답을 존댓말로 작성해주십시오": "존댓말로", "이 답은 한국어로 작성해 주세요": "한국어로",
		"이번 답변을 영어로 써주세요": "영어로",
	} {
		if got := koreanAnswerTopic(q); got != expect {
			t.Errorf("%q: got %q, want %q", q, got, expect)
		}
	}
	for _, q := range []string{"문서를 한국어로 작성해 주세요", "이번 문서를 한국어로 써 주세요", "시험 답을 한국어로 작성해 주세요", "답변은 한국어로 작성하지 마", "답변은 한국어로 간단히 작성해 주세요", "답변을 '한국어로' 써줘"} {
		if got := koreanAnswerTopic(q); got != q {
			t.Errorf("unexpected change to %q: %q", q, got)
		}
	}
}

func TestCompactKoreanReplyKeepsLiteralLookupsDistinct(t *testing.T) {
	for _, q := range []string{"한글로답해줘", "우리말로대답해주세요!", "한국어로만 말해 줘", "한국어로만말해주십시오", "한글로 답변해줘"} {
		if !asksForKoreanReply(q) {
			t.Error(q)
		}
	}
	for _, q := range []string{"한글로답해줘 뜻", "‘한글로답해줘’", "파일을한글로답해줘", "한국어로만 번역해 줘", "한국어로만 말해 줘라는 문장", "한글파일을읽어줘", "영어로만말해줘", "한글로답해줘.md"} {
		if asksForKoreanReply(q) || directReplyModifier(q) != "" {
			t.Error(q)
		}
	}
}
