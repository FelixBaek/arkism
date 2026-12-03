package memory

import "testing"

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
