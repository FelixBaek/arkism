package capture

import (
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPromptRecallEvidenceAfterBudgetAndDelivery(t *testing.T) {
	capFake(t)
	hookEnv(t)
	t.Setenv("ARKISM_RECALL_BUDGET", "user=2:1500")
	const query = "Evening with a jade kiln?"
	var raw []any
	for _, duplicate := range []struct {
		id   string
		tags []any
	}{
		{"kiln", []any{"jade kiln", "day"}}, {"shift", []any{"evening", "mill"}}, {"complete", []any{"jade kiln", "evening"}},
	} {
		m := memoryHit(duplicate.id, 1, "")
		m["kind"], m["tags"], m["text"] = "user", duplicate.tags, duplicate.id+" operating note"
		raw = append(raw, m)
	}
	fetch := func(string, string, int, float64) ([]any, error) { return raw, nil }
	part, delivery, err := promptPartsUsing(query, "ordinary", "", fetch, true)
	if err != nil || !strings.Contains(part.Full, partialPromptNote) || strings.Contains(part.Meta, partialPromptNote) || len(delivery.Items) != 2 {
		t.Fatal(part, delivery, err)
	}
	markShown("ordinary", part.Full, delivery)
	next, delivery, err := promptPartsUsing(query, "ordinary", "", fetch, true)
	if err != nil || strings.Contains(next.Full, partialPromptNote) || len(delivery.Items) != 1 || !strings.Contains(next.Full, "complete operating note") {
		t.Fatal(next, delivery, err)
	}
	view, _, err := promptPartsUsing(query, "filtered", "", fetch, false)
	if err != nil || strings.Contains(view.Full, partialPromptNote) {
		t.Fatal(view, err)
	}
}

func TestHermesRecallUsesOnlyEligibleEvidence(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("ARKISM_CAPTURE_SETTINGS", filepath.Join(dir, "config"))
	t.Setenv("ARKISM_HERMES_RECALL_MODEL", "local")
	t.Setenv("ARKISM_HERMES_RECALL_DESTINATION", "external:fixture")
	t.Setenv("ARKISM_HERMES_RECALL_TOKEN_FILE", filepath.Join(dir, "token"))
	t.Setenv("ARKISM_RECALL_BUDGET", "user=2:1500")
	previous := hermesRecallPost
	t.Cleanup(func() { hermesRecallPost = previous })
	private := map[string]any{"id": "p", "kind": "user", "text": "hidden fixture", "tags": []any{"west", "east"}, "sensitivity": "restricted"}
	visible := map[string]any{"id": "v", "kind": "user", "text": "ramp schedule", "tags": []any{"ramp", "day", "session:west"}, "sensitivity": "public"}
	hermesRecallPost = func(string, string, any, time.Duration) (map[string]any, error) {
		return map[string]any{"items": []any{private, visible}}, nil
	}
	for _, tc := range []struct {
		q    string
		warn bool
	}{{"west evening inspection", false}, {"session:west inspection", false}, {"ramp evening inspection", true}, {"ramp day inspection", false}} {
		var out strings.Builder
		if err := hermesRecall(&out, tc.q, dir, "local"); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(out.String(), "ramp schedule") || strings.Contains(out.String(), "hidden fixture") || strings.Contains(out.String(), partialPromptNote) != tc.warn {
			t.Fatal(tc, out.String())
		}
	}
}

func TestPromptEvidenceComparesOnlyDisplayedText(t *testing.T) {
	const query = "visita nocturna"
	rows := []map[string]any{
		{"text": "visita matinal " + strings.Repeat("x", indexText) + " nocturna", "tags": []any{"observatory", "morning"}},
		{"text": "visita diurna", "tags": []any{"observatory", "afternoon"}},
	}
	if !strings.Contains(promptRecallHeader(query, rows), tiedPromptNote) {
		t.Fatal("unshown suffix broke the visible tie")
	}
	rows[0]["text"] = "visita nocturna"
	if promptRecallHeader(query, rows) != promptHeader {
		t.Fatal("complete visible evidence marked ambiguous")
	}
}

func TestPromptQuotedEvidenceUsesVisibleText(t *testing.T) {
	const query = "‘도서 반납’ 확인 문구"
	note := "정확한 문구를 인용하려면 원문을 확인하세요."
	items := []map[string]any{{"text": strings.Repeat("가", indexText+1) + "도서 반납", "tags": []any{"도서 반납"}}}
	if !strings.Contains(promptRecallHeader(query, items), note) {
		t.Fatal("phrase outside the displayed snippet produced no note")
	}
	items[0]["text"] = "도서 반납 규칙"
	if strings.Contains(promptRecallHeader(query, items), note) {
		t.Fatal("visible phrase was reported missing")
	}
}
