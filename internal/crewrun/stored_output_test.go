package crewrun

import (
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/FelixBaek/arkism/internal/flowresult"
)

// An answer over the storage limit is cut, but the next step still finds it by its name and sees where it was cut.
func TestLongAnswerReachesTheNextStep(t *testing.T) {
	g := &Graph{Nodes: []Node{node("start", "start"), node("write", "ai", "goal", "보고서 "+strings.Repeat("가", 25000)),
		node("sum", "ai", "goal", "이 글을 요약해: {{in.output}}"), node("end", "end")},
		Edges: []Edge{edge("start", "write"), edge("write", "sum"), edge("sum", "end")}}
	e := testEngine(t, newFakeStore(wf("a", g)))
	log := fakeAI(t, e)
	r := runOnce(t, e, "a", nil)
	got := specs(t, log)
	if r.State.Status != "succeeded" || len(got) != 2 {
		t.Fatal(r.State.Status, r.State.Summary, len(got))
	}
	ask := got[1].Task
	if !strings.Contains(ask, "보고서 "+strings.Repeat("가", 15000)) || !strings.HasSuffix(ask, flowresult.CutMark) {
		t.Fatalf("the next step was asked %d chars: %s", utf8.RuneCountInString(ask), clip(ask, 60))
	}
	var out map[string]any
	st := r.State.Nodes["write"].Output
	if json.Unmarshal([]byte(st), &out) != nil || out["truncated"] != true || out["cli"] != "fake" || utf8.RuneCountInString(st) > maxStored {
		t.Fatal("stored shape", clip(st, 200))
	}
}

func TestStoredValuesKeepTheirShape(t *testing.T) {
	long := func(n int) string { return strings.Repeat("나", n) }
	decode := func(v any) any {
		t.Helper()
		s := encodeStored(v)
		if n := utf8.RuneCountInString(s); n > maxStored || n < maxStored*9/10 {
			t.Fatalf("stored %d of %d chars", n, maxStored)
		}
		return decodeStored(s)
	}
	if s, ok := decode(long(30000)).(string); !ok || !strings.HasPrefix(s, long(19000)) || !strings.HasSuffix(s, flowresult.CutMark) {
		t.Fatal("a plain text did not stay a text")
	}
	// The longest texts are cut first; short ones, numbers and nesting stay as they are.
	report := map[string]any{"id": json.Number("1234567890123456789"), "url": "https://example.com/" + strings.Repeat("a", 400), "note": long(900),
		"parts": []any{map[string]any{"body": long(30000)}, map[string]any{"body": long(9000)}, map[string]any{"body": long(30000)}}}
	stored := encodeStored(report)
	if !strings.Contains(stored, `"id":1234567890123456789`) {
		t.Fatal("a long number changed")
	}
	m, _ := decode(report).(map[string]any)
	parts, _ := m["parts"].([]any)
	if m["truncated"] != true || m["url"] != report["url"] || m["note"] != report["note"] || len(parts) != 3 {
		t.Fatal("fields lost or cut", clip(stored, 300))
	}
	for i, p := range parts {
		body, _ := p.(map[string]any)["body"].(string)
		if n := utf8.RuneCountInString(body); n < 6000 || n > 6500 || !strings.HasSuffix(body, flowresult.CutMark) {
			t.Fatal("part", i, n)
		}
	}
	// A list that is long because of its many items is not shortened in silence: a loop would call that the whole list.
	many := make([]any, 900)
	for i := range many {
		many[i] = map[string]any{"title": long(30)}
	}
	if m, ok := decode(many).(map[string]any); !ok || m["truncated"] != true || !strings.HasPrefix(m["text"].(string), `[{"title":"나`) {
		t.Fatal("a list lost items without a word")
	}
}
