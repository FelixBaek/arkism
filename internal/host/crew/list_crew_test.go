package crew

import (
	"encoding/json"
	"net/url"
	"strings"
	"testing"
	"time"
)

// A workflow is one row, and every handle on it is matched in a prompt and starts a run.
func TestWorkflowIsOneRowWithItsAliases(t *testing.T) {
	graph := map[string]any{"nodes": []any{map[string]any{"id": "a"}}}
	flow := func(handle, deep string) any {
		extra := map[string]any{"graph": graph, "enabled": true}
		if deep != "" {
			extra["research"] = map[string]any{"deep_alias": deep}
		}
		return atFixture("workflow", handle, extra)["item"]
	}
	items := []any{flow("리서치", "딥리서치"), flow("배포", ""), flow("검토", "배포"), atFixture("agent", "배포", nil)["item"]}
	patch(t, &apiGet, func(path string, _ time.Duration) (map[string]any, error) {
		u, err := url.Parse(path)
		if err != nil {
			t.Fatal(err)
		}
		switch {
		case u.Path == "/v1/crew":
			return map[string]any{"items": items}, nil
		case u.Path == "/v1/crew/resolve":
			res := map[string]any{"item": items[0]}
			if u.Query().Get("handle") == "@딥리서치" {
				res["mode"] = "deep"
			}
			return res, nil
		case strings.HasPrefix(u.Path, "/v1/flow/capabilities/"):
			return map[string]any{"supported": true}, nil
		}
		t.Fatal(path)
		return nil, nil
	})
	rows, err := listCrew(time.Second)
	if err != nil || len(rows) != 4 {
		t.Fatal(len(rows), rows, err)
	}
	eq(t, crewHandles(rows[0]), []string{"리서치", "@리서치", "@딥리서치"})
	eq(t, crewHandles(rows[1]), []string{"배포"}) // the expert owns @배포
	eq(t, crewHandles(rows[2]), []string{"검토", "@검토"})
	eq(t, crewHandles(rows[3]), []string{"@배포"})

	var runs []map[string]any
	patch(t, &apiPost, func(_ string, body any, _ time.Duration) (map[string]any, error) {
		var sent map[string]any
		if err := json.Unmarshal([]byte(dumpLine(body)), &sent); err != nil {
			t.Fatal(err)
		}
		runs = append(runs, obj(sent["run"]))
		return map[string]any{"id": "r", "crew_run": map[string]any{"status": "running"}}, nil
	})
	for _, handle := range crewHandles(rows[0]) {
		if _, err := startWorkflow(handle, "조사", 0, "", nil); err != nil {
			t.Fatal(handle, err)
		}
	}
	for _, prompt := range []string{"$리서치 해 줘", "@리서치 해 줘", "@딥리서치 해 줘"} {
		if text, err := hookContext(prompt, "", time.Second, nil, nil); err != nil || !strings.Contains(text, "워크플로우") {
			t.Fatal(prompt, err, text)
		}
	}
	if len(runs) != 3 || runs[0]["invocation_mode"] != nil || runs[1]["invocation_mode"] != "flow" || runs[1]["research_mode"] != nil || runs[2]["research_mode"] != "deep" {
		t.Fatal(runs)
	}
}
