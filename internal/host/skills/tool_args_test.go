package skills

import (
	"encoding/json"
	"regexp"
	"strings"
	"testing"
)

// A wrong call names the argument and the rule, so a model can put it right without the API document.
func TestArgumentErrorsNameTheFieldAndRule(t *testing.T) {
	swapRouter(t)
	t.Setenv("ARKISM_AGENT", "codex")
	calls := fakeRequest(t, `{"items":[]}`)
	for _, c := range []struct{ tool, args, want string }{
		{"save_work", `{"id":"w","event_id":"e","expected_revision":0,"package":{"title":"t","goal":"g","origin":"o","status":"done"}}`, "missing required argument(s): package.repository; package.status must be one of in_progress, blocked, completed"},
		{"save_work", `{"id":"w","event_id":"e","expected_revision":0,"package":{"title":"t","goal":"g","repository":"r","origin":"o","current_state":"x"}}`, `unknown argument package."current_state"; package takes `},
		{"save_work", `{"id":"w","event_id":"e","expected_revision":0,"package":{"title":"t","goal":"g","repository":"r","origin":"o","files":[{"path":"a","sha256":"zz"}]}}`, "package.files[0].sha256 must match ^[a-f0-9]{64}$"},
		{"save_work", `{"work_id":"w","package":{}}`, `missing required argument(s): id, event_id, expected_revision; missing required argument(s): package.title, package.goal, package.repository, package.origin; unknown argument "work_id"`},
		{"recall", `{"query":"x","bogus":1}`, `unknown argument "bogus"; this tool takes alternate_query, `},
		{"recall", `{"query":"x","rerank":"yes"}`, "rerank must be true or false or model"},
		{"read_wiki", `{"depth":99}`, "depth"},
		{"read_session_messages", `{"session_id":"s","limit":21}`, "limit must be 1 to 20"},
		{"recall_digest", `{"limit":"5"}`, "limit must be a whole number"},
		{"remember", `{"text":""}`, "text must not be empty"},
		{"remember", `{"text":"x","keywords":["a","a"]}`, "keywords[1] repeats an earlier item"},
		{"remember", `{"text":"x","metadata":{"Bad Key":"v"}}`, `the key "Bad Key" of metadata must match`},
		{"router_status", `{"x":1}`, "this tool takes no arguments"},
	} {
		_, err := callTool(c.tool, j(t, c.args))
		if failed, ok := err.(rpcError); !ok || failed.code != -32602 || !strings.HasPrefix(failed.msg, c.tool+": ") || !strings.Contains(failed.msg, c.want) {
			t.Errorf("%s %s\n got %v\nwant %s", c.tool, c.args, err, c.want)
		}
	}
	if _, err := callTool("recall", []any{}); err == nil || err.Error() != "recall: arguments must be an object" {
		t.Error(err)
	}
	if len(*calls) != 0 {
		t.Fatal("a wrong call reached the server", *calls)
	}
	// No arguments, and an optional one sent as null, are calls without them.
	fakeRequest(t, `{"status":"ready"}`)
	if _, err := callTool("router_status", nil); err != nil {
		t.Fatal(err)
	}
	calls = fakeRequest(t, `{"items":[]}`)
	call(t, "recall_digest", `{"query":"x","limit":null}`)
	if len(*calls) != 1 {
		t.Fatal(*calls)
	}
}

// Waiting longer than the limit still waits up to it, as it always did, and an extension's own schema is
// the server's to judge.
func TestArgumentChecksStayLenientWhereTheToolIs(t *testing.T) {
	for _, wait := range []string{`{"run_id":"r","wait_seconds":600}`, `{"run_id":"r","wait_seconds":"30"}`} {
		if err := checkToolArgs("wait_workflow", j(t, wait)); err != nil {
			t.Error(wait, err)
		}
	}
	ext := json.RawMessage(`{"name":"ext_house_lookup","inputSchema":{"type":"object","additionalProperties":false,"required":["q"],"properties":{"q":{"type":["string","null"]}}}}`)
	stubToolLists(t, spaceToolLists{}, nil, []json.RawMessage{ext})
	if err := checkToolArgs("ext_house_lookup", map[string]any{"q": "x", "other": 1}); err != nil {
		t.Fatal(err)
	}
	if err := checkToolArgs("ext_house_lookup", map[string]any{}); err == nil || !strings.Contains(err.Error(), "missing required argument(s): q") {
		t.Fatal(err)
	}
}

// Every tool names what it takes and every pattern compiles, or the check above would be skipped.
func TestToolSchemasAreClosedAndReadable(t *testing.T) {
	var walk func(at string, s *argSchema)
	walk = func(at string, s *argSchema) {
		if s == nil {
			return
		}
		if _, err := regexp.Compile(s.Pattern); err != nil {
			t.Error(at, err)
		}
		for k, p := range s.Properties {
			walk(at+"."+k, p)
		}
		walk(at+"[]", s.Items)
		walk(at+" keys", s.PropertyNames)
	}
	for name, s := range toolSchemas() {
		if string(s.Additional) != "false" {
			t.Error(name, "takes any argument")
		}
		walk(name, s)
	}
	if len(toolSchemas()) != len(routerToolNames()) {
		t.Fatal(len(toolSchemas()))
	}
}
