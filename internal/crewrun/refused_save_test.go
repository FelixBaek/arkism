package crewrun

import (
	"context"
	"strings"
	"testing"
)

// refusingStore refuses a save that says the step "paid" is done: the first one whatever it holds, or each one that
// still holds an output.
type refusingStore struct {
	*fakeStore
	outputs bool
	refused int
}

func (s *refusingStore) UpdateRun(ctx context.Context, r Run) (Run, error) {
	paid, holds := r.State.Nodes["paid"], false
	for _, st := range r.State.Nodes {
		holds = holds || st.Output != ""
	}
	if s.refused == 0 && paid.Status == "done" || s.refused > 0 && s.outputs && holds {
		s.refused++
		return Run{}, &APIError{400, "invalid_request"}
	}
	return s.fakeStore.UpdateRun(ctx, r)
}

// A save that the server refuses ends the run, but every result stays that the server takes.
func TestRefusedSaveKeepsTheResults(t *testing.T) {
	step := func(id, code string) Node { return node(id, "code", "lang", "sh", "code", code) }
	items := wf("w", chain(step("first", `echo '"처음"'`), step("paid", `echo '"비싼 결과"'`)))
	for _, outputs := range []bool{false, true} {
		fs := newFakeStore(items)
		e := testEngine(t, fs)
		s := &refusingStore{fakeStore: fs, outputs: outputs}
		e.Store = s
		r := runOnce(t, e, "w", nil)
		n := r.State.Nodes
		if r.State.Status != "failed" || !strings.HasPrefix(r.State.Summary, "store_refused") {
			t.Fatal("run left open", outputs, r.State.Status, r.State.Summary)
		}
		if !outputs && (n["first"].Output != `"처음"` || n["paid"].Status != "done" || n["paid"].Output != `"비싼 결과"`) {
			t.Fatal("a result is gone", n["first"], n["paid"])
		}
		if outputs && (s.refused != 3 || n["paid"].Status != "failed") {
			t.Fatal("not tried step by step", s.refused, n["paid"])
		}
	}
	for refused, code := range map[string]string{"store_refused": `echo '"REFUSE-ME"'`, "secret_detected": `echo '"sk-live-abc"'`} {
		fs := newFakeStore(wf("w", chain(step("first", `echo '"처음"'`), step("bad", code))))
		fs.refuse = "REFUSE-ME"
		r := runOnce(t, testEngine(t, fs), "w", nil)
		if n := r.State.Nodes; r.State.Status != "failed" || !strings.HasPrefix(r.State.Summary, refused) || n["first"].Output != `"처음"` || n["bad"].Status != "failed" || n["bad"].Output != "" {
			t.Fatal(refused, r.State.Status, r.State.Summary, n["first"], n["bad"])
		}
	}
}
