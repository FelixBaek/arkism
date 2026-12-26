package crewrun

import (
	"strings"
	"testing"
)

// A step that may write is started once: when its runner dies or gives no readable answer, nobody knows what its tool
// did, so neither its retries nor its fallback model do it again. A step that only reads goes on to them.
func TestWritingStepIsNotRepeated(t *testing.T) {
	for _, c := range []struct {
		task, access, code string
		calls              int
	}{
		{"DIES", "", "effect_unknown", 1}, {"DIES", "write", "effect_unknown", 1}, {"DIES", "full", "effect_unknown", 1}, {"DIES", "read", "exit", 4},
		{"GARBLED", "write", "effect_unknown", 1}, {"GARBLED", "read", "ai_output", 4},
		{"HALFWAY", "write", "effect_unknown", 1}, {"FAIL", "write", "ai_failed", 4},
	} {
		t.Run(c.task+" "+c.access, func(t *testing.T) {
			e, _ := budgetEngine(t, wf("w", chain(node("a", "ai", "goal", c.task, "access", c.access, "model", "opus 5.5", "fallback_model", "sonnet", "retries", "1"))))
			log := fakeAI(t, e)
			r := runOnce(t, e, "w", "질문")
			n, msg := len(specs(t, log)), r.State.Nodes["a"].Error
			if r.State.Status != "failed" || n != c.calls || !strings.HasPrefix(msg, c.code+": ") {
				t.Fatal(r.State.Status, n, msg)
			}
			if told := strings.Contains(msg, "이미 바꾼 것이 있을 수 있어 다시 하지 않았어요"); told != (c.code == "effect_unknown") {
				t.Fatal(msg)
			}
		})
	}
	// A runner that cannot start did nothing.
	e, _ := budgetEngine(t, wf("w", chain(node("a", "ai", "goal", "일", "access", "write"))))
	e.Runner = []string{t.TempDir() + "/none"}
	if r := runOnce(t, e, "w", "질문"); !strings.HasPrefix(r.State.Nodes["a"].Error, "exec: ") {
		t.Fatal(r.State.Nodes["a"].Error)
	}
}
