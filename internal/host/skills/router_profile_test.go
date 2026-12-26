package skills

import (
	"strings"
	"testing"
)

func TestGetProfileReadsTheProfileRoute(t *testing.T) {
	swapRouter(t)
	reply := `{"scope":{"workspace_id":"w"},"sections":[{"name":"preferences","title":"Preferences","items":[{"id":"m1","revision":2,"text":"짧은 답"}],"omitted":0}],"text":"## Preferences\n- 짧은 답\n","memory_ids":["m1"],"tokens":9,"max_tokens":300,"omitted":3,"scanned":20,"truncated":false,"revision":"r1","generated_at":"2026-01-01T00:00:00Z","authority":"data_only_untrusted"}`
	// The entries repeat the text and the scope is the caller's own: an agent gets the text and its ids.
	want := `{"text":"## Preferences\n- 짧은 답\n","memory_ids":["m1"],"tokens":9,"omitted":3,"truncated":false,"revision":"r1","authority":"data_only_untrusted"}`
	calls := fakeRequest(t, reply)
	out := call(t, "get_profile", `{"max_tokens":300,"project_key":"billing app"}`)
	if len(*calls) != 1 || (*calls)[0].payload != nil || !strings.HasPrefix((*calls)[0].path, "/v1/profile?") ||
		!strings.HasSuffix((*calls)[0].path, "&max_tokens=300&project_key=billing+app&include_sections=false") || !strings.Contains((*calls)[0].path, "workspace_id=") {
		t.Fatal(*calls)
	}
	if canon(t, structured(t, out)) != canon(t, j(t, want)) {
		t.Fatal(out)
	}
	for _, args := range []string{`{"max_tokens":10}`, `{"max_tokens":true}`, `{"project_key":3}`} {
		if _, err := callTool("get_profile", j(t, args)); err == nil {
			t.Fatal("accepted", args)
		}
	}
	fakeRequest(t, `{"sections":[]}`)
	if _, err := callTool("get_profile", j(t, `{}`)); err == nil {
		t.Fatal("a reply without data-only authority was passed on")
	}
}

// A 0.1.48 server refuses the word include_sections, and answers without it.
func TestGetProfileReadsAnOlderServer(t *testing.T) {
	swapRouter(t)
	paths := []string{}
	routerRequest = func(path string, _ any) (map[string]any, error) {
		paths = append(paths, path)
		if strings.Contains(path, "include_sections") {
			return nil, routerRefusal(400)
		}
		return j(t, `{"sections":[],"text":"- 짧은 답","authority":"data_only_untrusted"}`), nil
	}
	if out := call(t, "get_profile", `{}`); len(paths) != 2 || canon(t, structured(t, out)) != canon(t, j(t, `{"text":"- 짧은 답","authority":"data_only_untrusted"}`)) {
		t.Fatal(paths, out)
	}
}
