package capture

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/FelixBaek/arkism/internal/host"
)

// Antigravity's app, CLI and IDE run the hooks in ~/.gemini/config/hooks.json with events of their own shape and read
// an answer of their own. Here both are turned into the ones the other agents use, so recall, capture and ark: commands
// stay one code path. Only what its documentation names is used: SessionStart, and PreInvocation, which carries the
// person's words. The conversation log the hook points at has no documented format and is not read: the person's words
// are captured as they are sent, the agent's answers are not.

// agyHook runs hook for an event of Antigravity and answers in its shape; any other event goes through as it is.
func agyHook(stdin io.Reader, stdout io.Writer, hook func(io.Reader, io.Writer) int) int {
	raw, err := io.ReadAll(stdin)
	if err != nil {
		return 0
	}
	event, mine := agyHookEvent(raw)
	if !mine {
		return hook(bytes.NewReader(raw), stdout)
	}
	if event == nil || os.Getenv("ARKISM_CAPTURE_CHILD") != "" {
		return 0
	}
	sid, prompt := sstr(autosaveGet(event, "session_id")), sstr(autosaveGet(event, "prompt"))
	if _, _, command := arkParse(prompt); command {
		prompt = "" // asked twice is meant twice
	}
	if prompt != "" && agyPromptSeen(sid, prompt) {
		return 0
	}
	var out bytes.Buffer
	code := hook(strings.NewReader(host.MustDumps(event, host.DumpOpts{NoASCII: true})), &out)
	if prompt != "" {
		agyNotePrompt(sid, prompt)
	}
	if answer := agyAnswer(out.Bytes()); answer != nil {
		fmt.Fprintln(stdout, host.MustDumps(answer, host.DumpOpts{NoASCII: true}))
	}
	return code
}

// agyHookEvent is Antigravity's event as the other agents send it: nil when Arkism has nothing to do with it. mine is
// false for a payload that is not Antigravity's; a PC sends its event on already turned.
func agyHookEvent(raw []byte) (event host.Obj, mine bool) {
	var in struct {
		Event      string   `json:"hookEventName"`
		Session    string   `json:"conversationId"`
		Root       string   `json:"rootConversationId"`
		CWD        string   `json:"cwd"`
		Workspaces []string `json:"workspacePaths"`
		Model      string   `json:"modelName"`
		Prompt     string   `json:"lastUserInput"`
		Call       int      `json:"invocationNum"` // of this turn: 0 comes right after the person's words
	}
	err := json.Unmarshal(raw, &in)
	if in.Event == "" {
		return nil, false
	}
	// In a subagent the "user" is the agent that started it.
	if err != nil || in.Session == "" || in.Root != "" && in.Root != in.Session {
		return nil, true
	}
	if slices.ContainsFunc(in.Workspaces, captureSkipped) { // the hook itself asks about cwd only
		return nil, true
	}
	if in.CWD == "" && len(in.Workspaces) > 0 {
		in.CWD = in.Workspaces[0]
	}
	event = host.Obj{{Key: "session_id", Value: in.Session}, {Key: "cwd", Value: in.CWD}, {Key: "model", Value: in.Model}}
	switch {
	case in.Event == "SessionStart":
		return append(event, host.KV{Key: "hook_event_name", Value: "SessionStart"}, host.KV{Key: "source", Value: "startup"}), true
	case in.Event == "PreInvocation" && in.Call == 0 && strings.TrimSpace(in.Prompt) != "":
		return append(event, host.KV{Key: "hook_event_name", Value: "UserPromptSubmit"}, host.KV{Key: "prompt", Value: in.Prompt}), true
	}
	return nil, true
}

// hookSaid reads one line of the shared hook's answer; a line of another shape says nothing.
func hookSaid(line []byte) (said struct {
	Hook struct {
		Context string `json:"additionalContext"`
	} `json:"hookSpecificOutput"`
	Decision string `json:"decision"`
	Reason   string `json:"reason"`
}) {
	_ = json.Unmarshal(line, &said)
	return said
}

// agyAnswer is the hook's answer in Antigravity's shape, nil when there is none: context goes in as a system message,
// and an ark: command's answer is shown and ends the turn before the model is called.
func agyAnswer(out []byte) host.Obj {
	var steps []any
	answer := host.Obj{}
	for _, line := range winSplitLines(out) {
		said := hookSaid(line)
		if said.Hook.Context != "" {
			steps = append(steps, host.Obj{{Key: "systemMessage", Value: host.Obj{{Key: "systemMessage", Value: said.Hook.Context}}}})
		}
		if said.Decision == "block" {
			steps = append(steps, host.Obj{{Key: "errorMessage", Value: host.Obj{{Key: "userMessage", Value: said.Reason}}}})
			answer = host.Obj{{Key: "terminationBehavior", Value: "terminate"}}
		}
	}
	if len(steps) == 0 {
		return nil
	}
	return append(host.Obj{{Key: "injectSteps", Value: steps}}, answer...)
}

// A background command that ends wakes the agent, and that turn starts with the words the person sent before it. The
// last words of each conversation are remembered (only their hash), so they are captured once.
type agyPrompt struct {
	Session string `json:"session"`
	Prompt  string `json:"prompt"`
}

const agyPromptsKept = 100 // conversations

func agyPromptsFile() string { return filepath.Join(host.AgentsState, "agy-prompts.json") }

func agyPrompts() (kept []agyPrompt) {
	raw, err := os.ReadFile(agyPromptsFile())
	if err != nil || json.Unmarshal(raw, &kept) != nil {
		return nil
	}
	return kept
}

func agyPromptMark(sid, prompt string) agyPrompt {
	return agyPrompt{sid, sha256Hex([]byte(sid + "\x00" + prompt))[:24]}
}

func agyPromptSeen(sid, prompt string) bool {
	return slices.Contains(agyPrompts(), agyPromptMark(sid, prompt))
}

func agyNotePrompt(sid, prompt string) {
	kept := slices.DeleteFunc(agyPrompts(), func(p agyPrompt) bool { return p.Session == sid })
	kept = append(kept, agyPromptMark(sid, prompt))
	raw, err := json.Marshal(kept[max(0, len(kept)-agyPromptsKept):])
	if err == nil && os.MkdirAll(host.AgentsState, 0o700) == nil {
		_ = writePrivate(agyPromptsFile(), raw) // without it a repeated turn is only captured again
	}
}
