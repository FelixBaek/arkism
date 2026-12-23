package skills

import (
	"encoding/json"
	"fmt"
	"reflect"
	"regexp"
	"slices"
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
	// No arguments is a call without them.
	fakeRequest(t, `{"status":"ready"}`)
	if _, err := callTool("router_status", nil); err != nil {
		t.Fatal(err)
	}
}

// Clients that fill in every field send null or "" for what they leave out. Whatever the tool, and however
// deep the argument is, the tool gets the same arguments as without it.
func TestOptionalArgumentsSentEmptyCountAsLeftOut(t *testing.T) {
	checked := 0
	// around builds a whole new call with the value at this schema's place in it.
	var walk func(tool, at string, s *argSchema, around func(any) map[string]any)
	walk = func(tool, at string, s *argSchema, around func(any) map[string]any) {
		if s.Items != nil {
			walk(tool, at+"[]", s.Items, func(item any) map[string]any { return around([]any{item}) })
		}
		for k, p := range s.Properties {
			walk(tool, at+"."+k, p, func(v any) map[string]any { return around(map[string]any{k: v}) })
			if slices.Contains(s.Required, k) {
				continue
			}
			empties := []any{nil}
			if p.Type == "string" {
				empties = append(empties, "")
			}
			for _, empty := range empties {
				with, without := around(map[string]any{k: empty}), around(map[string]any{})
				got, want := fmt.Sprint(checkToolArgs(tool, with)), fmt.Sprint(checkToolArgs(tool, without))
				if got != want || !reflect.DeepEqual(with, without) {
					t.Errorf("%s.%s sent as %#v: %s, %v", at, k, empty, got, with)
				}
				checked++
			}
		}
	}
	for name, s := range toolSchemas() {
		walk(name, name, s, func(args any) map[string]any { return args.(map[string]any) })
	}
	if checked < 200 {
		t.Fatal("only", checked, "optional arguments checked")
	}

	// The tool itself sees them that way, and spaces around an identifier are not part of it.
	swapRouter(t)
	t.Setenv("ARKISM_AGENT", "codex")
	for _, c := range []struct{ tool, sent, meant string }{
		{"recall", `{"query":"x","alternate_query":null,"budget_tokens":null,"locale":""}`, `{"query":"x"}`},
		{"recall_digest", `{"query":"x","limit":null}`, `{"query":"x"}`},
		{"list_work", `{"limit":null,"after":""}`, `{}`},
		{"read_session_messages", `{"session_id":""}`, `{}`},
		{"search_session_archives", `{"query":"x","archive_id":""}`, `{"query":"x"}`},
		{"send_session_message", `{"target_session":" s1 ","text":"hi","event_id":"e1"}`, `{"target_session":"s1","text":"hi","event_id":"e1"}`},
	} {
		var bodies []string
		for _, args := range []string{c.sent, c.meant} {
			calls := fakeRequest(t, `{"items":[]}`)
			_, err := callTool(c.tool, j(t, args))
			if len(*calls) == 0 {
				t.Fatal(c.tool, args, "did not reach the server:", err)
			}
			bodies = append(bodies, fmt.Sprint(*calls))
		}
		if bodies[0] != bodies[1] {
			t.Errorf("%s %s\n sent %s\nmeant %s", c.tool, c.sent, bodies[0], bodies[1])
		}
	}
	// Free-form values are the caller's: nothing in them is dropped.
	free := map[string]any{"kind": "x", "params": map[string]any{"cleared": nil, "text": ""}}
	_ = checkToolArgs("propose_change", free)
	if !reflect.DeepEqual(free["params"], map[string]any{"cleared": nil, "text": ""}) {
		t.Error(free)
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
