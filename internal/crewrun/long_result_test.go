package crewrun

import (
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/FelixBaek/arkism/internal/flowresult"
)

// A run keeps only the start of a long result as its summary and says so there; whoever asks for the result gets all of it.
func TestLongResultIsHandedOnWhole(t *testing.T) {
	report := strings.Repeat("가", 7400) + "끝"
	child := func(text string) CrewItem {
		return wf("child", &Graph{Nodes: []Node{node("start", "start"), node("write", "code", "lang", "sh", "code", "printf "+report), node("end", "end", "message", text)},
			Edges: []Edge{edge("start", "write"), edge("write", "end")}})
	}
	for text, want := range map[string]string{"": report, "보고서예요": "보고서예요\n\n" + report, "앞\n{{input}}\n뒤": "앞\n" + report + "\n뒤"} {
		r := runOnce(t, testEngine(t, newFakeStore(child(text))), "child", nil)
		raw, _ := json.Marshal(r.State)
		if s := r.State.Summary; r.State.Status != "succeeded" || utf8.RuneCountInString(s) != flowresult.SummaryLimit || !strings.HasSuffix(s, flowresult.CutMark) || flowresult.Text(raw) != want {
			t.Errorf("%q: %s, summary of %d, result of %d characters", text, r.State.Status, utf8.RuneCountInString(s), utf8.RuneCountInString(flowresult.Text(raw)))
		}
	}

	parent := &Graph{Nodes: []Node{node("start", "start"), node("call", "subflow", "workflow", "child"), node("end", "end")}, Edges: []Edge{edge("start", "call"), edge("call", "end")}}
	for _, text := range []string{"", "{{input}}"} {
		r := runOnce(t, testEngine(t, newFakeStore(child(text), wf("parent", parent))), "parent", nil)
		if out := decodeStored(r.State.Nodes["call"].Output); out != report {
			t.Errorf("%q: a workflow got %d characters from the one it called", text, utf8.RuneCountInString(textOf(out)))
		}
		e, fs, root := childFixture(t, node("call", "subflow", "workflow", "child"), child(text))
		if err := e.Drive(t.Context(), root.ID); err != nil {
			t.Fatal(err)
		}
		if r, _ := childRun(t, fs, root.ID); decodeStored(r.State.Nodes["call"].Output) != report {
			t.Errorf("%q: an @ run got %d characters from the one it called", text, utf8.RuneCountInString(r.State.Nodes["call"].Output))
		}
	}
}
