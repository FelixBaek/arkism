package skills

import (
	"strings"
	"testing"

	"github.com/FelixBaek/arkism/internal/host"
)

// The listed handoff and lease tools are exactly host.HandoffTools.
func TestRouterHandoffToolsMatchHost(t *testing.T) {
	swapRouter(t)
	tools, err := routerTools()
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{}
	for _, tool := range host.HandoffTools {
		want[tool["name"].(string)] = canon(t, tool)
	}
	for _, raw := range tools {
		v, _ := host.Loads(string(raw))
		name := v.(map[string]any)["name"].(string)
		if w, ok := want[name]; ok {
			if canon(t, v) != w {
				t.Fatalf("%s differs from host.HandoffTools", name)
			}
			delete(want, name)
		}
	}
	if len(want) != 0 {
		t.Fatalf("not listed: %v", want)
	}
}

func TestRouterCreateAndResumeHandoff(t *testing.T) {
	swapRouter(t)
	calls := fakeRequest(t,
		`{"handoff_id":"handoff-0000000000001-abc","revision":1,"state":"open","expires_at":"2026-12-18T00:00:00Z"}`)
	out := structured(t, call(t, "create_handoff", `{"summary":"  leases done  ","open_issues":["ui"],"ttl_minutes":60}`)).(map[string]any)
	sent := (*calls)[0].payload.(map[string]any)
	if (*calls)[0].path != "/v1/handoffs/create" || sent["summary"] != "leases done" || !strings.HasPrefix(sent["event_id"].(string), "handoff-evt-") ||
		sent["scope"] == nil || out["authority"] != "data_only_untrusted" || out["handoff_id"] != "handoff-0000000000001-abc" {
		t.Fatalf("create sent %v, got %v", sent, out)
	}

	claim := `{"handoff_id":"handoff-0000000000001-abc","revision":2,"state":"claimed","package":{"goal":"leases done","handoff":{"state":"claimed","linked_skill_ids":["go-tests","x@3"]}}}`
	skills := `{"items":[{"ref":"go-tests@latest-approved","skill_id":"go-tests","name":"Go tests","description":"Run Go tests","instructions":"long body"},{"ref":"x@3","error":"skill_not_found"}]}`
	digests := `{"items":[{"id":"d1","title":"Leases","body":"` + strings.Repeat("가", 700) + `","members":[]},{"id":"d2","body":"b"},{"id":"d3","body":"c"},{"id":"d4","body":"d"}]}`
	calls = fakeRequest(t, claim, skills, digests)
	got := structured(t, call(t, "resume_handoff", `{}`)).(map[string]any)
	if len(*calls) != 3 || (*calls)[0].path != "/v1/handoffs/claim" || (*calls)[1].path != "/v1/skills/resolve" || (*calls)[2].path != "/v1/digests/recall" {
		t.Fatalf("calls = %v", *calls)
	}
	if session, _ := (*calls)[0].payload.(map[string]any)["session_id"].(string); !strings.HasPrefix(session, "mcp-") {
		t.Fatalf("session = %q", session)
	}
	refs := (*calls)[1].payload.(map[string]any)["refs"].([]any)
	if len(refs) != 2 || refs[0] != "go-tests@latest-approved" || refs[1] != "x@3" {
		t.Fatalf("refs = %v", refs)
	}
	linked := got["linked_skills"].(map[string]any)
	items := linked["items"].([]any)
	if linked["state"] != "ready" || len(items) != 2 || items[0].(map[string]any)["name"] != "Go tests" || items[0].(map[string]any)["instructions"] != nil {
		t.Fatalf("linked = %v", linked)
	}
	related := got["related_digests"].(map[string]any)
	ritems := related["items"].([]any)
	if related["state"] != "ready" || len(ritems) != 3 || len([]rune(ritems[0].(map[string]any)["body"].(string))) != 601 {
		t.Fatalf("related = %v", related)
	}
}

func TestRouterLeaseCalls(t *testing.T) {
	swapRouter(t)
	calls := fakeRequest(t, `{"acquired":false,"lease":{"resource_key":"file:a","holder":"other|x|y","expires_at":"2026-12-18T00:00:00Z"}}`)
	out := structured(t, call(t, "acquire_lease", `{"resource_key":"file:a","session_id":"s1"}`)).(map[string]any)
	sent := (*calls)[0].payload.(map[string]any)
	if (*calls)[0].path != "/v1/task-leases/acquire" || sent["session_id"] != "s1" || sent["resource_key"] != "file:a" || out["acquired"] != false || out["authority"] != "data_only_untrusted" {
		t.Fatalf("acquire sent %v got %v", sent, out)
	}
	calls = fakeRequest(t, `{"released":true}`)
	call(t, "release_lease", `{"resource_key":"file:a"}`)
	if (*calls)[0].path != "/v1/task-leases/release" || !strings.HasPrefix((*calls)[0].payload.(map[string]any)["session_id"].(string), "mcp-") {
		t.Fatalf("release = %v", *calls)
	}
	if _, err := callTool("acquire_lease", j(t, `{"resource_key":"file:a","holder":"someone"}`)); err == nil {
		t.Fatal("a caller-chosen holder was accepted")
	}
	if _, err := callTool("release_lease", j(t, `{}`)); err == nil {
		t.Fatal("missing resource_key accepted")
	}
}
