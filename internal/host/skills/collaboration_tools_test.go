package skills

import (
	"errors"
	"strings"
	"testing"

	"github.com/FelixBaek/arkism/internal/host"
)

func TestCollaborationMCPReadScope(t *testing.T) {
	swapRouter(t)
	for _, tc := range []struct{ name, path, args string }{
		{"recent_sessions", "/v1/work-checkpoints/recent", `{"repository":"/project","session_id":"current","limit":2}`},
		{"recall_for_role", "/v1/memory/role-search", `{"role":"reviewer","query":"test evidence","limit":3}`},
		{"expand_knowledge_graph", "/v1/knowledge-graph/expand", `{"start":{"kind":"task","id":"migration"},"max_depth":2,"limit":10}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := fakeRequest(t, `{"authority":"data_only_untrusted","items":[]}`)
			out := call(t, tc.name, tc.args)
			if structured(t, out).(map[string]any)["authority"] != "data_only_untrusted" || len(*calls) != 1 || (*calls)[0].path != tc.path {
				t.Fatal(out, calls)
			}
			payload := (*calls)[0].payload.(map[string]any)
			if _, ok := payload["scope"]; !ok {
				t.Fatal("missing authenticated client scope")
			}
			args := j(t, tc.args)
			args["scope"] = map[string]any{"workspace_id": "foreign"}
			if _, err := callTool(tc.name, args); err == nil || len(*calls) != 1 {
				t.Fatal("caller scope override accepted")
			}
		})
	}
}

func TestCollaborationMCPHandoff(t *testing.T) {
	swapRouter(t)
	previous := host.RunHandoff
	t.Cleanup(func() { host.RunHandoff = previous })
	host.RunHandoff = func(args map[string]any, request host.Requester) (map[string]any, error) {
		if args["id"] != "handoff-1" {
			t.Fatal(args)
		}
		return map[string]any{"authority": "data_only_untrusted", "status": "completed"}, nil
	}
	call(t, "handoff_work", `{"id":"handoff-1","parent_work_id":"w1","sender":"claude_code","recipient":"codex","session_id":"s1","task":"check","model":"m","cwd":"/tmp"}`)
	host.RunHandoff = func(map[string]any, host.Requester) (map[string]any, error) {
		return nil, errors.New("evidence revoked")
	}
	if _, err := callTool("handoff_work", j(t, `{"id":"handoff-1","parent_work_id":"w1","sender":"claude_code","recipient":"codex","session_id":"s1","task":"check","model":"m","cwd":"/tmp"}`)); err == nil {
		t.Fatal("handoff denial hidden")
	}
}

// Work is kept by agent name, so a connection with a name is told why work it was promised may be missing.
func TestWorkOfAnotherAgentNameIsExplained(t *testing.T) {
	swapRouter(t)
	fakeRequest(t, `{"items":[]}`)
	list := func() any { return structured(t, call(t, "list_work", `{}`)).(map[string]any)["note"] }
	if note := list(); note != nil {
		t.Fatal("a connection without a name was told", note)
	}
	t.Setenv("ARKISM_AGENT", "reviewer")
	if note := str(list()); !strings.Contains(note, `"reviewer"`) || !strings.Contains(note, "create_handoff") {
		t.Fatal(note)
	}
	routerRequest = func(string, any) (map[string]any, error) { return nil, routerRefusal(404) }
	if _, err := callTool("resume_work", j(t, `{"id":"w1"}`)); host.HTTPCode(err) != 404 || !strings.Contains(err.Error(), `"reviewer"`) {
		t.Fatal(err)
	}
	// Leaving a packet is not the advice for a packet: it is claimed first, then read.
	if _, err := callTool("resume_work", j(t, `{"id":"handoff-1"}`)); host.HTTPCode(err) != 404 || !strings.Contains(err.Error(), "once resume_handoff has claimed it") || strings.Contains(err.Error(), "create_handoff") {
		t.Fatal(err)
	}
	routerRequest = func(string, any) (map[string]any, error) { return nil, routerRefusal(503) }
	if _, err := callTool("resume_work", j(t, `{"id":"w1"}`)); err == nil || strings.Contains(err.Error(), "reviewer") {
		t.Fatal(err)
	}
}
