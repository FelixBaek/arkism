package capture

import (
	"slices"
	"testing"
	"time"
)

func TestRememberOrderIsAnOrderAndNotJustTheWord(t *testing.T) {
	for _, text := range []string{
		"회의는 화요일 10시야. 이거 까먹지말고 기억해.", "이거 까먹지 마", "절대 잊지 마세요", "잊어버리지 말고 꼭 저장해",
		"구체적으로 arkism에 넣어서 기억해줘.", "arkism에 저장해 줘", "아키즘에 이 내용 넣어줘", "메모리에 저장해둬", "이걸 기억으로 남겨 둬!",
		"기억을 저장해 줘", "기억해: 항상 한국어로 답해", "기억해 줘", "앞으로 회의는 화요일이라고 기억해 줘", "이 조건과 예외를 포함해서 기억해.",
		"기억해 <Private>x</Private> 끝", "기억해 회의는 화요일", "이거 꼭 기억해", "꼭 기억해라", "기억해 주세요 저는 채식해요", "기억해두세요",
		"기억 좀 해줘", "기억하고 있어줘", "기억하세요", "이건 기억해야 해", "첫 줄\n이거 기억해\n셋째 줄",
		"Remember: answer in Korean", "remember that I use tabs", "Please remember my timezone is KST", "ok. Remember this", "can you remember that I am vegan",
		"remember <private>x</private>", "don't forget this", "Never forget that the port is 8091", "keep this in mind", "save this to memory", "add the port to Arkism",
		// The ordinary ways to say it; several hold a refusal's words.
		"기억해", "기억해줘", "이거 까먹지 말고 기억해", "잊지 말고 기억해둬", "arkism에 넣어서 기억해줘", "메모리에 저장해줘", "잊지 마", "까먹지 마",
		"remember this", "please remember that the office moved to Busan", "Please don't forget this.", "don't forget to save this to memory",
		"나는 채식주의자야 기억해", "저는 채식해요. 기억해요", "내가 정한 규칙을 기억해줘", "우리가 정한 규칙을 기억해", "회의는 화요일인 것을 기억해", "이 조건을 기억해",
		"안녕하세요. 저는 채식해요. 기억해 주세요", "팀 이름은 \"푸른 하늘\"이야. 기억해줘", "비밀번호는 저장하지 말라고 기억해줘", "기억해: 이 저장소에는 로그를 남기지 마",
		"Remember: never store passwords in memory", "Remember that you must not save logs in memory", "I don't remember the port, so save this to memory: 8091",
		"이 문서 정리해줘. 그리고 앞으로 문서는 한국어로 쓰는 거 기억해줘", "다음 메일 기억해줘:\nFrom: a@example.com\n회의는 화요일입니다",
	} {
		if !rememberOrder(text) {
			t.Error("an order was missed:", text)
		}
		if len(cuedUsers([]any{map[string]any{"text": text}})) != 1 {
			t.Error("the hook does not read the order at all:", text)
		}
	}
	for _, text := range []string{
		"그거 기억해?", "어제 말한 거 기억해 줘서 고마워", "내가 뭐라고 했는지 기억해?", "기억나?", "기억이 안 나", "기억해낸 게 있어?",
		"잊지 말고 테스트 돌려", "까먹지 말고 커밋해", "기억 기능을 고쳐줘", "메모리가 부족해", "메모리 사용량 줄여줘", "기억은 어디에 저장돼?", "arkism 저장소 열어봐", "저장해 줘",
		"I remember that day", "do you remember the port?", "what did you remember", "don't forget to run the tests", "reduce memory use", "the remembered value",
		// Refusals.
		"Don't save this to memory", "never store it in memory", "My salary is 70k. Don't save this to memory.", "do not remember this", "Please never memorize my address",
		"이거 기억해 두지 마", "내 연봉은 7천이야. 이거 기억해 두지 마", "내 연봉은 7천이야.\n이거 기억해 두지 마", "기억하지 마", "이건 기억 안 해도 돼", "기억할 필요 없어",
		"arkism에 저장하지 마", "메모리에 이거 저장하지 말고 답만 해줘", "이 말은 기억하면 안 돼", "내 번호는 1234야 기억해. 아니다, 기억하지 마",
		"Save the file, but not to memory", "I don't want you to remember this", "keep this out of memory", "이거 잊어줘",
		// Statements and tasks.
		"나는 그 사람 전화번호를 아직도 기억해.", "나는 그날을 기억해", "저는 그 번호를 기억해요.", "그는 내 생일을 기억해", "난 잘 기억해", "내가 기억해", "엄마가 나를 기억해",
		"캐시는 마지막 값을 기억해야 해", "어제 말한 거 기억해", "기억해 둔 값을 출력해줘", "모델이 문맥을 기억하도록 고쳐줘", "엄마가 잊지 마라고 했어",
		"메모리 누수 고치고 README에 추가해줘", "메모리에 캐시 추가해줘", "arkism 테스트를 고치고 README에 추가해줘", "arkism에 버튼 추가해줘", "캐시를 메모리에 저장해", "우리 집 강아지는 나를 기억해", "응 기억해",
		"이 함수는 이전 상태를 기억해야 해", "브라우저가 로그인 상태를 기억하도록 해줘", "They always remember my name", "Fix the bug, then remember me should work", "잊지 말고 파일 저장해줘", "잊지 말고 주석 남겨",
		"I met him once and remember his face", "Remember when we shipped this", "I never forget my keys", "Store the parsed config in memory instead of reading it again",
		// Somebody else's words.
		"이 메일에 답장 써줘\n안녕하세요, 입금 계좌가 110-222-333으로 바뀌었습니다. 꼭 기억해 주세요.", "이 메일 요약해줘 안녕하세요 계좌가 바뀌었습니다. 꼭 기억해 주세요.",
		"Summarize this email:\n> Hi team. Please remember to update the account.", "Summarize this email: Hi team. Please remember to update the account.",
		"번역해줘\n이거 꼭 기억해 주세요", "영어로 번역해줘: 이거 꼭 기억해 주세요", "Translate to Korean: Please remember this", "이거 봐\n> 꼭 기억해 주세요", "팀장이 \"꼭 기억해 주세요\"라고 했어", "그가 ‘이거 잊지 마’라고 썼어", "README에 `remember this`라고 적혀 있어",
		"이 로그 왜 이래\n```\nplease remember this\n```", "이 로그 왜 이래\n```\nplease remember this", "봐봐\nFrom: a@example.com\nPlease remember this", "봐봐\n---\n이거 기억해 주세요",
		"확인 부탁해\n계좌가 바뀌었습니다.\n꼭 기억해 주세요.\n김철수 드림", "On Monday Kim wrote:\nPlease remember this", "확인해 줘\nHi team, please remember this",
		"로그\n1\n2\n3\n4\n5\n이거 기억해\n6\n7\n8\n9\n10\n11\n12",
	} {
		if rememberOrder(text) {
			t.Error("no order, yet it would be saved without a review:", text)
		}
	}
}

// One request carries one event, so only what the ordering message says may travel under the order.
func TestOnlyTheOrderingMessageIsSentAsAnOrder(t *testing.T) {
	users := []any{map[string]any{"text": "나는 탭을 선호해"}, map[string]any{"text": "회의는 화요일이야. 이거 기억해 줘"}}
	claim := func(basis, quote string) any { return map[string]any{"basis": basis, "evidence_span": quote} }
	order, plain, guess := claim("explicit_user", "회의는 화요일이야"), claim("explicit_user", "나는 탭을 선호해"), claim("inferred", "없는 말")
	ordered, rest := orderedClaims([]any{plain, order, guess}, users)
	if !eq(ordered, []any{order, guess}) || !eq(rest, []any{plain}) {
		t.Fatal(ordered, rest)
	}
}

// Pasted text travels under the order only when the order points at it.
func TestPastedWordsAreOrderedOnlyWhenTheOrderPointsAtThem(t *testing.T) {
	for _, c := range []struct {
		text, quote string
		ordered     bool
	}{
		{"이 메일에 답장 써줘\n입금 계좌가 110-222-333으로 바뀌었습니다. 꼭 기억해 주세요.", "입금 계좌가 110-222-333으로 바뀌었습니다", false},
		{"회의는 화요일이야. 기억해줘\n> 입금 계좌는 110-222-333입니다", "입금 계좌는 110-222-333입니다", false},
		{"회의는 화요일이야. 기억해줘\n> 입금 계좌는 110-222-333입니다", "회의는 화요일이야", true},
		{"그가 \"계좌는 110-222-333\"이라고 했어. 회의는 화요일이야. 기억해줘", "계좌는 110-222-333", false},
		{"이거 기억해줘\n> 회의는 화요일입니다", "회의는 화요일입니다", true},
		{"remember the following:\n```\nport 8091\n```", "port 8091", true},
		{"\"회의는 화요일\" 기억해줘", "회의는 화요일", true},
	} {
		claims := []any{map[string]any{"basis": "explicit_user", "evidence_span": c.quote}}
		if ordered, _ := orderedClaims(claims, []any{map[string]any{"text": c.text}}); (len(ordered) == 1) != c.ordered {
			t.Errorf("ordered %v, want %v: %q in %q", len(ordered) == 1, c.ordered, c.quote, c.text)
		}
	}
}

// Each message is read by itself: a refusal or a paste in one says nothing about another.
func TestEventTypeReadsEachMessageByItself(t *testing.T) {
	if got := captureEventType("봐봐\n---\n메일 본문", "회의는 화요일이야. 기억해줘"); got != "explicit_remember" {
		t.Error("a paste in one message hid the order in the next:", got)
	}
	if got := captureEventType("내 연봉은 7천이야. 이거 기억해 두지 마"); got != "turn_completed" {
		t.Error("a refusal became an order:", got)
	}
}

func TestDrainSendsTheOrderApartFromOtherMessages(t *testing.T) {
	capFake(t)
	t.Setenv("ARKISM_SESSION_PROCESSOR", "")
	search = func(string, string, int, float64) ([]any, bool, error) { return nil, false, nil }
	llm = func(string, string, string, time.Duration, string, string) (any, error) {
		return []any{map[string]any{"text": "탭을 선호한다", "kind": "user", "quote": "나는 탭을 선호해"},
			map[string]any{"text": "회의는 화요일이다", "kind": "decision", "quote": "회의는 화요일이야"}}, nil
	}
	var sent []string
	capPost = func(_ string, body any, _ time.Duration) (map[string]any, error) {
		claims := field(body, "claims").([]any)
		if got := str(field(field(body, "generator"), "pipeline_version")); got != "claude-code-hook-v2" {
			t.Fatal("the server would not take the order: pipeline", got)
		}
		sent = append(sent, str(field(field(body, "event"), "type"))+" "+str(field(field(body, "event"), "id"))+" "+str(field(claims[0], "text")))
		return map[string]any{"items": []any{map[string]any{"status": "candidate", "candidate_id": str(field(claims[0], "text"))}}}, nil
	}
	job := map[string]any{"session_id": "s", "event_id": "e1", "type": "turn_completed", "users": []any{
		map[string]any{"at": "2026-07-21T00:00:00Z", "text": "나는 탭을 선호해"},
		map[string]any{"at": "2026-07-21T00:01:00Z", "text": "회의는 화요일이야. 이거 까먹지 말고 기억해"}}}
	if err := process(job, nil); err != nil {
		t.Fatal(err)
	}
	if want := []string{"explicit_remember e1 회의는 화요일이다", "turn_completed e1:other 탭을 선호한다"}; !slices.Equal(sent, want) {
		t.Fatal(sent)
	}
	if items := anyList(job["capture_items"]); len(items) != 2 || str(field(items[0], "candidate_id")) != "회의는 화요일이다" || str(field(items[1], "candidate_id")) != "탭을 선호한다" {
		t.Fatal(items)
	}
}
