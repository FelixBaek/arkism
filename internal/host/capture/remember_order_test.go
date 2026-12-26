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
	} {
		if !rememberRE.MatchString(text) {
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
	} {
		if rememberRE.MatchString(text) {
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
