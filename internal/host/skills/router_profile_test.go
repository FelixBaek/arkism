package skills

import (
	"strings"
	"testing"
)

func TestGetProfileReadsTheProfileRoute(t *testing.T) {
	swapRouter(t)
	reply := `{"sections":[{"name":"preferences","title":"Preferences","items":[{"id":"m1","revision":2,"text":"짧은 답"}],"omitted":0}],"text":"## Preferences\n- 짧은 답\n","authority":"data_only_untrusted"}`
	calls := fakeRequest(t, reply)
	out := call(t, "get_profile", `{"max_tokens":300,"project_key":"billing app"}`)
	if len(*calls) != 1 || (*calls)[0].payload != nil || !strings.HasPrefix((*calls)[0].path, "/v1/profile?") ||
		!strings.HasSuffix((*calls)[0].path, "&max_tokens=300&project_key=billing+app") || !strings.Contains((*calls)[0].path, "workspace_id=") {
		t.Fatal(*calls)
	}
	if canon(t, structured(t, out)) != canon(t, j(t, reply)) {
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
