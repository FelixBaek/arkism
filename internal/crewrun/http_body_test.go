package crewrun

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

// A value put between the quotes of a JSON body arrives as it is: quotes, line breaks, backslashes and all, and it cannot
// add fields.
func TestHTTPBodyStaysJSON(t *testing.T) {
	var body string
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		body = string(b)
	}))
	defer srv.Close()
	const said = "He said \"hi\"\nline 2 \\ <끝>"
	asJSON := func(s string) string { b, _ := json.Marshal(s); return string(b) }
	in := map[string]any{"output": said, "items": []any{"a", 1.0}, "n": 3.0}
	for _, c := range []struct {
		name, body string
		input      any
		want       string
	}{
		{"a text", `{"text":"{{in.output}}"}`, in, `{"text":` + asJSON(said) + `}`},
		{"with words around it", `{"text": "답: {{ in.output }}!", "to": "a"}`, in, `{"text": ` + asJSON("답: "+said+"!") + `, "to": "a"}`},
		{"in escaped quotes", `{"text":"\"{{in.output}}\""}`, in, `{"text":` + asJSON(`"`+said+`"`) + `}`},
		{"the request and an earlier step", `["{{trigger.request}}","{{nodes.first}}"]`, in, `["{{in.n}} \"",` + asJSON("앞\n단계") + `]`},
		{"an object as text", `{"payload":"{{in}}"}`, map[string]any{"a": "b"}, `{"payload":"{\"a\":\"b\"}"}`},
		{"no added fields", `{"text":"{{in}}"}`, `x","admin":true,"y":"z`, `{"text":"x\",\"admin\":true,\"y\":\"z"}`},
		{"a path", `{"text":"{{in}}"}`, `C:\new\temp`, `{"text":"C:\\new\\temp"}`},
		{"a formula", `{"text":"답: {{in}}"}`, `\frac{1}{2} \"x\"`, `{"text":"답: \\frac{1}{2} \\\"x\\\""}`},
		{"escapes of the template", `{"text":"하나\n둘 \\ {{in}}\t."}`, `a\nb`, `{"text":"하나\n둘 \\ a\\nb\t."}`},
		// What was valid before is sent as before.
		{"values without quotes", `{"items":{{in.items}},"n":{{in.n}}}`, in, `{"items":["a",1],"n":3}`},
		{"the whole body", `{{input}}`, map[string]any{"a": "b\n"}, `{"a":"b\n"}`},
		{"a plain text body", `메모 "{{in.output}}"`, in, `메모 "` + said + `"`},
		{"a form", `a=1&b={{in.n}}`, in, `a=1&b=3`},
	} {
		x := &runExec{e: testEngine(t, newFakeStore()), run: Run{State: RunState{Input: `{"request":"{{in.n}} \""}`,
			Nodes: map[string]*NodeState{"first": {Status: "done", Output: asJSON("앞\n단계")}}}}}
		if _, err := x.e.execute(t.Context(), x, node("post", "http", "url", srv.URL, "body", c.body), c.input); err != nil || body != c.want {
			t.Errorf("%s:\n got %s\nwant %s (%v)", c.name, body, c.want, err)
		}
	}
}
