package capture

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/FelixBaek/arkism/internal/host"
)

// agyPayload is an event as Antigravity documents it, with the fields its hooks share.
func agyPayload(event string, more map[string]any) string {
	in := map[string]any{"hookEventName": event, "conversationId": "c-1", "rootConversationId": "c-1", "cwd": "/work/shop",
		"workspacePaths": []string{"/work/shop"}, "transcriptPath": "/x/transcript.jsonl", "artifactDirectoryPath": "/x/artifacts", "modelName": "gemini-x"}
	for k, v := range more {
		in[k] = v
	}
	raw, _ := json.Marshal(in)
	return string(raw)
}

func TestAgyHookTurnsOnlyThePersonsTurns(t *testing.T) {
	dir := capFake(t)
	t.Setenv("ARKISM_CAPTURE_CHILD", "")
	excluded := filepath.Join(dir, "secret")
	if err := os.MkdirAll(excluded, 0o700); err != nil {
		t.Fatal(err)
	}
	settings, _ := json.Marshal(map[string]any{"exclude": []string{excluded}})
	if err := os.WriteFile(os.Getenv("ARKISM_CAPTURE_SETTINGS"), settings, 0o600); err != nil {
		t.Fatal(err)
	}
	prompt := map[string]any{"invocationNum": 0, "initialNumSteps": 3, "lastUserInput": "배포는 금요일에 하지 마"}
	with := func(k string, v any) map[string]any {
		out := map[string]any{k: v}
		for key, value := range prompt {
			if _, set := out[key]; !set {
				out[key] = value
			}
		}
		return out
	}
	for name, c := range map[string]struct{ in, want string }{
		"session start": {agyPayload("SessionStart", nil),
			`{"session_id": "c-1", "cwd": "/work/shop", "model": "gemini-x", "hook_event_name": "SessionStart", "source": "startup"}`},
		"the person's words": {agyPayload("PreInvocation", prompt),
			`{"session_id": "c-1", "cwd": "/work/shop", "model": "gemini-x", "hook_event_name": "UserPromptSubmit", "prompt": "배포는 금요일에 하지 마"}`},
		"no folder of its own": {agyPayload("PreInvocation", with("cwd", "")),
			`{"session_id": "c-1", "cwd": "/work/shop", "model": "gemini-x", "hook_event_name": "UserPromptSubmit", "prompt": "배포는 금요일에 하지 마"}`},
		"a later model call":        {agyPayload("PreInvocation", with("invocationNum", 1)), ""},
		"a subagent":                {agyPayload("PreInvocation", with("rootConversationId", "parent")), ""},
		"nothing typed":             {agyPayload("PreInvocation", with("lastUserInput", " \n")), ""},
		"without a conversation":    {agyPayload("PreInvocation", with("conversationId", "")), ""},
		"the end of a turn":         {agyPayload("Stop", prompt), ""},
		"an excluded second folder": {agyPayload("PreInvocation", with("workspacePaths", []string{"/work/shop", excluded})), ""},
		"another agent's event": {`{"hook_event_name":"UserPromptSubmit","session_id":"s","prompt":"그대로"}`,
			`{"hook_event_name":"UserPromptSubmit","session_id":"s","prompt":"그대로"}`},
	} {
		got := ""
		os.Remove(agyPromptsFile())
		code := agyHook(strings.NewReader(c.in), io.Discard, func(in io.Reader, _ io.Writer) int {
			raw, _ := io.ReadAll(in)
			got = string(raw)
			return 0
		})
		if code != 0 || got != c.want {
			t.Errorf("%s: code %d\n got %s\nwant %s", name, code, got, c.want)
		}
	}
	// A run of Arkism's own never remembers or recalls anything.
	t.Setenv("ARKISM_CAPTURE_CHILD", "1")
	agyHook(strings.NewReader(agyPayload("PreInvocation", prompt)), io.Discard, func(io.Reader, io.Writer) int {
		t.Error("the hook ran inside a run of Arkism's own")
		return 0
	})
}

// The whole way on a server: recall reaches the model as a system message, the words are captured once, and a
// background command that wakes the agent does not repeat them.
func TestAgyHookRecallsAndCapturesOnce(t *testing.T) {
	capFake(t)
	hookEnv(t)
	t.Setenv("ARKISM_CAPTURE_CHILD", "")
	t.Setenv("ARKISM_CAPTURE_ACK", "")
	capOrigin, capOnPrompt = "antigravity", true
	asked := 0
	search = func(string, string, int, float64) ([]any, bool, error) {
		asked++
		return []any{map[string]any{"id": "m-1", "kind": "user", "text": "배포는 화요일에 한다"}}, true, nil
	}
	send := func(call, steps int, words string) map[string]any {
		t.Helper()
		var out bytes.Buffer
		in := agyPayload("PreInvocation", map[string]any{"invocationNum": call, "initialNumSteps": steps, "lastUserInput": words, "cwd": t.TempDir(), "workspacePaths": []string{}})
		if code := agyHook(strings.NewReader(in), &out, hookMain); code != 0 {
			t.Fatal("exit", code)
		}
		if out.Len() == 0 {
			return nil
		}
		answer := map[string]any{}
		if err := json.Unmarshal(out.Bytes(), &answer); err != nil {
			t.Fatal(err, out.String())
		}
		return answer
	}
	const words = "앞으로 배포는 금요일에 하지 마"
	first := send(0, 2, words)
	step, _ := anyList(first["injectSteps"])[0].(map[string]any)
	said, _ := step["systemMessage"].(map[string]any)
	if !strings.Contains(sstr(said["systemMessage"]), "배포는 화요일에 한다") || first["terminationBehavior"] != nil {
		t.Fatal("recall did not reach the model", first)
	}
	files, _ := filepath.Glob(filepath.Join(spoolDir(), "*.json"))
	if len(files) != 1 {
		t.Fatal("captured", len(files))
	}
	job, err := readJob(files[0])
	if err != nil || job["origin"] != "antigravity" || autosaveGet(anyList(job["users"])[0], "text") != words {
		t.Fatal("the person's words were not kept", job, err)
	}
	// The next model call of this turn, then a background command that ended.
	if send(1, 4, words) != nil || send(0, 9, words) != nil || asked != 1 || countJSON(spoolDir()) != 1 {
		t.Fatal("a turn nobody typed was recalled or captured", asked, countJSON(spoolDir()))
	}
	raw, _ := os.ReadFile(agyPromptsFile())
	if len(raw) == 0 || strings.Contains(string(raw), "배포") {
		t.Fatal("the note on the last words must hold no words", string(raw))
	}
	// Other words count again, also when they came before.
	send(0, 12, "그리고 짧게 답해")
	send(0, 15, words)
	if asked != 3 || countJSON(spoolDir()) != 3 {
		t.Fatal("typed words were dropped", asked, countJSON(spoolDir()))
	}
	// An ark: command is answered without the model each time it is sent.
	for range 2 {
		answer := send(0, 18, "ark:help")
		step, _ := anyList(answer["injectSteps"])[0].(map[string]any)
		shown, _ := step["errorMessage"].(map[string]any)
		if answer["terminationBehavior"] != "terminate" || !strings.Contains(sstr(shown["userMessage"]), "ark:remember") {
			t.Fatal("ark:help", answer)
		}
	}
	if countJSON(spoolDir()) != 3 {
		t.Fatal("a command was captured")
	}
}

func TestAgyPromptNotesStaySmall(t *testing.T) {
	capFake(t)
	for i := range agyPromptsKept + 5 {
		agyNotePrompt("c-"+string(rune('a'+i%26))+strings.Repeat("x", i/26), "말")
	}
	if kept := agyPrompts(); len(kept) != agyPromptsKept {
		t.Fatal(len(kept))
	}
	agyNotePrompt("c-b", "다른 말")
	if agyPromptSeen("c-b", "말") || !agyPromptSeen("c-b", "다른 말") || len(agyPrompts()) != agyPromptsKept {
		t.Fatal("a conversation keeps only its last words")
	}
}

// On a PC the event is turned here, before it is kept and sent; the server gets what every other agent sends.
func TestAgyHookFromAPC(t *testing.T) {
	winFixture(t)
	capFake(t)
	t.Setenv("ARKISM_CAPTURE_CHILD", "")
	var sent []host.Obj
	winSendHook = func(origin string, data []byte) ([]byte, error) {
		v, err := winLoadEvent(data)
		if err != nil || origin != "antigravity" {
			t.Fatal(origin, err)
		}
		sent = append(sent, v.(host.Obj))
		return []byte(`{"hookSpecificOutput": {"hookEventName": "SessionStart", "additionalContext": "기억 목차"}}` + "\n"), nil
	}
	run := func(event string, more map[string]any) string {
		var out, diagnostics bytes.Buffer
		if code := winMain([]string{"hook", "antigravity"}, strings.NewReader(agyPayload(event, more)), &out, &diagnostics); code != 0 || diagnostics.Len() != 0 {
			t.Fatal(code, diagnostics.String())
		}
		return strings.TrimSpace(out.String())
	}
	const index = `{"injectSteps": [{"systemMessage": {"systemMessage": "기억 목차"}}]}`
	if got := run("SessionStart", nil); got != index {
		t.Fatal(got)
	}
	words := map[string]any{"invocationNum": 0, "lastUserInput": "앞으로 짧게 답해"}
	if got := run("PreInvocation", words); got != index {
		t.Fatal(got)
	}
	if got := run("PreInvocation", words); got != "" { // a background command ended
		t.Fatal(got)
	}
	if len(sent) != 2 || field(sent[0], "hook_event_name") != "SessionStart" || field(sent[1], "hook_event_name") != "UserPromptSubmit" ||
		field(sent[1], "prompt") != "앞으로 짧게 답해" || field(sent[1], "session_id") != "c-1" || field(sent[1], "transcript_path") != nil {
		t.Fatal(sent)
	}
}
