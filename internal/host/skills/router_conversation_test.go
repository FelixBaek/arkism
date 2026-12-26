package skills

import (
	"strings"
	"testing"

	"github.com/FelixBaek/arkism/internal/host"
)

// fakeConversations answers a recall or trace with first and the conversations with conversations.
func fakeConversations(t *testing.T, first, conversations string) *[]reqCall {
	t.Helper()
	calls := &[]reqCall{}
	routerRequest = func(path string, payload any) (map[string]any, error) {
		*calls = append(*calls, reqCall{path, payload})
		if path == "/v1/memories/conversations" {
			return j(t, conversations), nil
		}
		return j(t, first), nil
	}
	return calls
}

func TestRecallNamesTheConversation(t *testing.T) {
	swapRouter(t)
	archive := strings.Repeat("a", 64)
	calls := fakeConversations(t, `{"items":[{"id":"m1","text":"후렴은 짧게","lanes":["exact"],"score":0.05},{"id":"m2","text":"표로 정리","lanes":["exact"],"score":0.05},{"id":"m3","text":"옛 기억","lanes":["exact"],"score":0.05}]}`,
		`{"items":[{"id":"m1","conversation":{"known":true,"agent":"codex","channel":"hook","title":"가사 다듬기","project":"songbook","folder":"/work/songbook","device":"desk","session_id":"s1","at":"2026-12-01T09:00:00Z","full_text":"available","archive_id":"`+archive+`"},
 "other_conversations":[{"known":true,"app":"Pickle","title":"듀엣","full_text":"none"}]},
 {"id":"m2","conversation":{"known":false,"agent":"muse","at":"2026-11-02T09:00:00Z","full_text":"none"}}],"missing":["m3"]}`)
	out := structured(t, call(t, "recall", `{"query":"후렴"}`))
	if len(*calls) != 2 || canon(t, asMap((*calls)[1].payload)["ids"]) != `["m1","m2","m3"]` || canon(t, asMap((*calls)[1].payload)["scope"]) != canon(t, host.Scope()) {
		t.Fatal(*calls)
	}
	memories := asList(field(out, "memories"))
	for i, want := range []string{
		`{"agent":"codex","title":"가사 다듬기","project":"songbook","at":"2026-12-01T09:00:00Z","archive_id":"` + archive + `","full_text":"available"}`,
		`{"known":false,"agent":"muse","at":"2026-11-02T09:00:00Z"}`,
		`null`,
	} {
		if got := host.MustDumps(field(memories[i], "conversation"), host.DumpOpts{Compact: true, NoASCII: true}); got != want {
			t.Errorf("memory %d: %s", i, got)
		}
	}
	if got := host.MustDumps(field(memories[0], "other_conversations"), host.DumpOpts{Compact: true, NoASCII: true}); got != `[{"app":"Pickle","title":"듀엣"}]` {
		t.Error(got)
	}
}

func TestRecallWithoutConversationsStillAnswers(t *testing.T) {
	swapRouter(t)
	for _, code := range []int{403, 404, 503} {
		routerRequest = func(path string, _ any) (map[string]any, error) {
			if path == "/v1/memories/conversations" {
				return nil, routerRefusal(code)
			}
			return j(t, `{"items":[{"id":"m1","text":"후렴은 짧게","lanes":["exact"],"score":0.05}]}`), nil
		}
		out := structured(t, call(t, "recall", `{"query":"후렴"}`))
		if memories := asList(field(out, "memories")); len(memories) != 1 || field(memories[0], "conversation") != nil {
			t.Fatal(code, out)
		}
	}
	calls := fakeConversations(t, `{"items":[]}`, `{}`)
	if call(t, "recall", `{"query":"nothing like it"}`); len(*calls) != 1 {
		t.Fatal("asked about no memory at all", *calls)
	}
}

func TestTraceNamesTheConversation(t *testing.T) {
	swapRouter(t)
	fakeConversations(t, `{"sources":[],"authority":"data_only_untrusted"}`, `{"items":[{"id":"m1","conversation":{"known":true,"agent":"codex","title":"가사 다듬기","full_text":"expired"}}]}`)
	out := structured(t, call(t, "trace_memory_sources", `{"memory_id":"m1"}`))
	if got := host.MustDumps(field(out, "conversation"), host.DumpOpts{Compact: true, NoASCII: true}); got != `{"agent":"codex","title":"가사 다듬기","full_text":"expired"}` {
		t.Fatal(got)
	}
}

func TestRememberNamesItsConversation(t *testing.T) {
	swapRouter(t)
	saved := `{"items":[{"status":"accepted","memory_id":"m1"}]}`
	calls := fakeRequest(t, saved)
	call(t, "remember", `{"text":"듀엣 가사를 좋아한다","conversation_title":" 듀엣 가사 쓰기 ","conversation_url":"https://chat.example.com/c/7"}`)
	event := asMap(asMap((*calls)[0].payload)["event"])
	if event["conversation_title"] != "듀엣 가사 쓰기" || event["conversation_url"] != "https://chat.example.com/c/7" || event["type"] != "turn_completed" {
		t.Fatal(event)
	}
	calls = fakeRequest(t, saved)
	call(t, "remember", `{"text":"듀엣 가사를 좋아한다"}`)
	if event = asMap(asMap((*calls)[0].payload)["event"]); len(event) != 4 {
		t.Fatal("an unnamed conversation is mentioned", event)
	}
	*calls = nil
	for _, bad := range []string{`"conversation_title":"` + strings.Repeat("가", 201) + `"`, `"conversation_url":"http://chat.example.com"`, `"conversation_title":7`} {
		if out, err := callTool("remember", j(t, `{"text":"x",`+bad+`}`)); err == nil && objGet(out, "isError") != true {
			t.Error("accepted", bad)
		}
	}
	if len(*calls) != 0 {
		t.Fatal("sent", *calls)
	}
}

// A server from before these fields still saves the memory; any other refusal stands.
func TestRememberOnOlderServer(t *testing.T) {
	swapRouter(t)
	sent := 0
	routerRequest = func(_ string, payload any) (map[string]any, error) {
		sent++
		if asMap(asMap(payload)["event"])["conversation_title"] != nil {
			return nil, serverRefusal{routerRefusal(400), `invalid: body: unknown field "conversation_title"`}
		}
		return j(t, `{"items":[{"status":"accepted","memory_id":"m1"}]}`), nil
	}
	if out := call(t, "remember", `{"text":"듀엣 가사를 좋아한다","conversation_title":"듀엣"}`); objGet(out, "isError") == true || sent != 2 {
		t.Fatal(sent, out)
	}
	sent = 0
	routerRequest = func(string, any) (map[string]any, error) {
		sent++
		return nil, serverRefusal{routerRefusal(400), "invalid: conversation_title: one line of 1 to 200 characters"}
	}
	if _, err := callTool("remember", j(t, `{"text":"듀엣 가사를 좋아한다","conversation_title":"듀엣"}`)); err == nil || sent != 1 {
		t.Fatal(sent, err)
	}
}
