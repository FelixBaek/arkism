package skills

import (
	"errors"
	"reflect"
	"strings"
	"testing"
)

func TestAlternateRecallReusesFilteredSearch(t *testing.T) {
	swapRouter(t)
	calls := fakeRequest(t, `{"items":[]}`, `{"items":[{"id":"expected","revision":1,"kind":"lesson","text":"test record","lanes":["keyword"],"score":0.04}]}`)
	out := structured(t, call(t, "recall", `{"query":"What should the invite include?","alternate_query":"초대장에 무엇을 적어?","timezone":"Asia/Seoul","query_time":"2025-02-05T12:00:00Z","rerank":false}`))
	if len(*calls) != 2 || field(out, "used_alternate_query") != true || field(out, "alternate_query_note") == nil || len(asList(field(out, "memories"))) != 1 {
		t.Fatal(out, *calls)
	}
	a, b := (*calls)[0], (*calls)[1]
	first, second := asMap(a.payload), asMap(b.payload)
	if a.path != "/v1/search" || b.path != a.path || first["query"] != "What should the invite include?" || second["query"] != "초대장에 무엇을 적어?" || first["timezone"] != "Asia/Seoul" {
		t.Fatal(*calls)
	}
	delete(first, "query")
	delete(second, "query")
	if _, ok := first["alternate_query"]; ok || !reflect.DeepEqual(first, second) {
		t.Fatal(first, second)
	}
}

func TestAlternateRecallOnlyAfterCompletedEmptyQuery(t *testing.T) {
	for _, tc := range []struct {
		name, first, alternate string
		want                   int
	}{
		{"primary match", `{"items":[{"id":"m","text":"test","lanes":["keyword"]}]}`, "번역", 1},
		{"degraded", `{"items":[],"degraded":["memory_vector_unavailable"]}`, "번역", 1},
		{"same wording", `{"items":[]}`, "  QUESTION  ", 1},
		{"both empty", `{"items":[]}`, "번역", 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			swapRouter(t)
			calls := fakeRequest(t, tc.first)
			out, err := recallTool(map[string]any{"query": "question", "alternate_query": tc.alternate})
			if err != nil || len(*calls) != tc.want || (field(out, "used_alternate_query") == true) != (tc.want == 2) {
				t.Fatal(out, err, *calls)
			}
		})
	}
}

func TestAlternateRecallFailsWithoutBroadening(t *testing.T) {
	swapRouter(t)
	calls := fakeRequest(t)
	for _, a := range []map[string]any{
		{"ids": []any{"m"}, "alternate_query": "word"},
		{"related_to": map[string]any{}, "query": "q", "alternate_query": "word"},
		{"query": "q", "alternate_query": " "},
		{"query": "q", "alternate_query": 1},
		{"query": "q", "alternate_query": strings.Repeat("긴", 1001)},
	} {
		if _, err := recallTool(a); err == nil {
			t.Fatal(a)
		}
	}
	if len(*calls) != 0 {
		t.Fatal(*calls)
	}
	for _, failAt := range []int{1, 2} {
		n := 0
		routerRequest = func(string, any) (map[string]any, error) {
			n++
			if n == failAt {
				return nil, errors.New("unavailable")
			}
			return map[string]any{"items": []any{}}, nil
		}
		_, err := recallTool(map[string]any{"query": "test", "alternate_query": "질문"})
		if err == nil || n != failAt {
			t.Fatal(failAt, n, err)
		}
	}
}

func TestRecallPreservesEachMemorysOwnTags(t *testing.T) {
	swapRouter(t)
	fakeRequest(t, `{"items":[{"id":"manager","text":"Approval required.","tags":["capture","event:turn_completed","event_id:private","basis:inferred","session:private","trace:private","sys:private","team leader","hotel reservation"]},{"id":"untagged","text":"Send by email."}]}`)
	out := structured(t, call(t, "recall", `{"query":"new employee hotel reservation"}`))
	memories := asList(field(out, "memories"))
	if len(memories) != 2 || canon(t, field(memories[0], "tags")) != `["team leader","hotel reservation"]` || field(memories[1], "tags") != nil {
		t.Fatal(memories)
	}
}

func TestSuggestTranslationOnlyAfterEmptyKoreanQuestion(t *testing.T) {
	for _, tc := range []struct {
		query, response string
		want            bool
	}{
		{"수리용 부품은 어디에 있나요?", `{"items":[]}`, true},
		{"수리용 부품은 어디에 있나요?", `{"items":[],"degraded":["vector"]}`, false},
		{"수리용 부품은 어디에 있나요?", `{"items":[{"id":"m","text":"수리용 부품은 지하에 있어요."}]}`, false},
		{"“수리용 부품”", `{"items":[]}`, false},
		{"케이블123", `{"items":[]}`, false},
	} {
		t.Run(tc.query, func(t *testing.T) {
			swapRouter(t)
			calls := fakeRequest(t, tc.response)
			out, err := recallTool(map[string]any{"query": tc.query})
			if err != nil || len(*calls) != 1 || (field(out, "alternate_query_hint") != nil) != tc.want {
				t.Fatal(out, err)
			}
		})
	}
}
