package capture

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/FelixBaek/arkism/internal/host"
)

// Hermes Agent (app, CLI and TUI) runs the shell hooks of its config.yaml with events of its own shape and reads an
// answer of its own. Here both are turned into the ones the other agents use, so recall, capture and ark: commands
// stay one code path, with the connection and the credentials this PC's other agents use. pre_llm_call carries the
// person's words before the model runs; post_llm_call says that the turn ended.

const (
	hermesPayloadBytes = 64 << 20        // the payload carries the whole conversation so far
	hermesSpareAfter   = 5 * time.Second // a first request slower than this gets no second one: Hermes cuts hooks at 30 s
	hermesMarksKept    = 100             // conversations
	hermesNoted        = `<system-reminder source="arkism">` + "\n%s\n</system-reminder>"
)

// hermesNotedRE finds our own text where Hermes stored it: with something attached, it becomes part of the person's
// message. Hermes cuts a long one, and its end with it.
var hermesNotedRE = regexp.MustCompile(`(?s)\s*<system-reminder source="arkism">.*?(?:</system-reminder>|$)`)

// hermesPlatforms are the ones where the person of this computer talks. Messenger chats (other people write there
// too), scheduled runs, subagents and rooms of agents are left alone.
var hermesPlatforms = []string{"cli", "tui", "desktop"}

// hermesRuntimeRE marks a user message that Hermes wrote itself: a background process that ended, a skill's text, a
// summary of what was compacted, a turn picked up after a crash, a heartbeat, the next step towards a goal.
var hermesRuntimeRE = regexp.MustCompile(`^\[(IMPORTANT: |System: |System note: |Runtime note: |SYSTEM\]|SYSTEM NOTICE |CONTEXT |PRIOR CONTEXT|Your active task list |` +
	`Message withheld: |Heartbeat — |Continuing toward |Goal set\] |Internal notification, |Background process \S+ heartbeat |ASYNC DELEGATION )`)

// What Hermes puts around the person's words when results of its own arrived while they waited.
const hermesSaidMark, hermesAddedMark = "[User message]", "[Internal notification, not user input]"

type hermesEvent struct {
	Name      string `json:"hook_event_name"`
	SessionID string `json:"session_id"`
	CWD       string `json:"cwd"`
	Extra     struct {
		Prompt   any    `json:"user_message"` // text, or a list of parts when something is attached
		TurnID   string `json:"turn_id"`
		Platform string `json:"platform"`
		Model    string `json:"model"`
		Kanban   any    `json:"kanban_task_id"` // set for a worker of a task board, which calls itself "cli"
	} `json:"extra"`
}

// hermesHook answers one event of Hermes; send runs a shared event on the Arkism this PC is connected to.
func hermesHook(stdin io.Reader, stdout, stderr io.Writer, send func(event host.Obj) ([]byte, error)) int {
	raw, err := io.ReadAll(io.LimitReader(stdin, hermesPayloadBytes+1))
	var in hermesEvent
	if err != nil || len(raw) > hermesPayloadBytes || !utf8.Valid(raw) || json.Unmarshal(raw, &in) != nil ||
		os.Getenv("ARKISM_CAPTURE_CHILD") != "" || capAgentOff("hermes") ||
		!slices.Contains(hermesPlatforms, in.Extra.Platform) || truthy(in.Extra.Kanban) || !hermesSessionID.MatchString(in.SessionID) {
		return 0
	}
	row := hermesSession(in.SessionID)
	if row != nil && !hermesLocal(row) {
		return 0 // another program's run or a one-shot one, which call themselves "cli" too, or a messenger's chat
	}
	if _, local := winLocalConnection(); local && os.Getenv("ARKISM_HERMES_RECALL_TOKEN_FILE") != "" {
		// The person gave Hermes a reader of its own: everything stays with that one.
		if in.Name == "pre_llm_call" && len(raw) <= hermesHookBytes {
			return winHermesTurn(raw, stdout, stderr)
		}
		return 0
	}
	turn := hermesTurn{in: in, row: row, prompt: hermesTurnText(in), stderr: stderr, send: send, began: time.Now()}
	switch in.Name {
	case "pre_llm_call":
		if answer := turn.begin(); answer != nil {
			fmt.Fprintln(stdout, host.MustDumps(answer, host.DumpOpts{NoASCII: true}))
		}
	case "post_llm_call":
		turn.end()
	}
	return 0
}

type hermesTurn struct {
	in     hermesEvent
	row    map[string]any // the conversation as Hermes wrote it down, nil before that
	prompt string         // what the person typed, "" when Hermes wrote the message
	stderr io.Writer
	send   func(event host.Obj) ([]byte, error)
	began  time.Time
}

// hermesPersonText is the text of a user message, "" for one the person did not type.
func hermesPersonText(content any) string {
	text := hermesOwn(content)
	if said, marked := strings.CutPrefix(text, hermesSaidMark); marked {
		said, _, _ = strings.Cut(said, hermesAddedMark)
		text = strings.TrimSpace(said)
	}
	if hermesRuntimeRE.MatchString(text) {
		return ""
	}
	return text
}

// hermesTurnText is what the person typed for this turn, "" when Hermes wrote the message.
func hermesTurnText(in hermesEvent) string {
	text := hermesPersonText(in.Extra.Prompt)
	if text != "" && hermesNotice(in.SessionID, hermesText(in.Extra.Prompt)) {
		return ""
	}
	return text
}

// hermesOwn is a message's text without what the hook added to it.
func hermesOwn(content any) string {
	return strings.TrimSpace(hermesNotedRE.ReplaceAllString(hermesText(content), ""))
}

// folder is where the conversation works; known is false while Hermes has not written it down yet. A chat that Hermes
// wrote down without a folder stays without one: it belongs to the home folder.
// The payload's cwd is the folder Hermes itself runs in, which is the conversation's only in the CLI.
func (t hermesTurn) folder() (dir string, known bool) {
	stored, noted := t.row["cwd"]
	if dir, _ = stored.(string); filepath.IsAbs(dir) && len(dir) <= 4096 {
		return dir, true
	}
	if t.in.Extra.Platform == "cli" && filepath.IsAbs(t.in.CWD) {
		if dir = hermesWorkingDirectory(t.in.CWD, t.in.SessionID); dir != "" {
			return dir, true
		}
	}
	if noted && or(stored, "") == "" {
		return host.Home, true
	}
	return "", false
}

// skipped: capture is paused, or the conversation works in a folder the person excluded.
func (t hermesTurn) skipped(dir string) bool {
	return captureSkipped(dir) || t.in.Extra.Platform == "cli" && captureSkipped(t.in.CWD)
}

// begin hands the person's words over and answers with the memories for them, and at a conversation's first turn
// with the ones offered at the start.
func (t hermesTurn) begin() host.Obj {
	_, _, command := arkParse(t.prompt)
	dir, known := t.folder()
	if !known {
		// Nothing is captured before the folder is known. Without excluded folders the memories may still come, and
		// a command to Arkism itself is always answered.
		if len(readCaptureSettings().Exclude) > 0 && !command {
			return nil
		}
		dir = host.Home
	}
	if t.skipped(dir) {
		return nil
	}
	mark := hermesMarkOf(t.in.SessionID)
	var said, start []byte
	failed := false
	if t.prompt != "" && (known || command) && mark.Turn != t.key() {
		said, failed = t.hand(dir, &mark)
	}
	if !command && !failed && !mark.Started && time.Since(t.began) < hermesSpareAfter {
		var err error
		start, err = t.send(t.event("SessionStart", dir, host.KV{Key: "source", Value: "startup"}))
		mark.Started = err == nil
		winHookFailed(err, t.stderr)
	}
	hermesNote(mark)
	return hermesAnswer(append(winSplitLines(start), winSplitLines(said)...))
}

// end hands over what begin could not (Hermes had not written the folder down), then says that the turn is over,
// which sends the conversation along. Hermes reads no answer here, so the words are only kept: memories looked up for
// them would count as shown and be missing from the next turn.
func (t hermesTurn) end() {
	_, _, command := arkParse(t.prompt)
	dir, known := t.folder()
	if !known || t.skipped(dir) {
		return
	}
	mark := hermesMarkOf(t.in.SessionID)
	if t.prompt != "" && !command && mark.Turn != t.key() {
		if _, failed := t.hand(dir, &mark, host.KV{Key: hookCaptureOnly, Value: true}); failed {
			hermesNote(mark)
			return
		}
	}
	hermesNote(mark)
	if time.Since(t.began) < hermesSpareAfter {
		_, err := t.send(t.event("Stop", dir))
		winHookFailed(err, t.stderr)
	}
}

// hand sends the prompt; one that waits in this PC's spool counts as handed over, as it is sent again from there.
func (t hermesTurn) hand(dir string, mark *hermesMark, more ...host.KV) (out []byte, failed bool) {
	out, err := t.send(t.event("UserPromptSubmit", dir, append(more, host.KV{Key: "prompt", Value: t.prompt})...))
	if !errors.Is(err, errPromptNotSaved) {
		mark.Turn = t.key()
	}
	winHookFailed(err, t.stderr)
	return out, err != nil
}

func (t hermesTurn) event(name, dir string, more ...host.KV) host.Obj {
	return append(host.Obj{{Key: "session_id", Value: t.in.SessionID}, {Key: "cwd", Value: dir}, {Key: "model", Value: t.in.Extra.Model},
		{Key: "hook_event_name", Value: name}}, more...)
}

// key tells one turn from the next without its words.
func (t hermesTurn) key() string {
	return sha256Hex([]byte(t.in.SessionID + "\x00" + or(t.in.Extra.TurnID, t.prompt).(string)))[:24]
}

// hermesAnswer is the hooks' answer in Hermes's shape, nil when there is none: context goes in beside the person's
// message, and an ark: command's answer ends the turn before the model is called.
func hermesAnswer(lines [][]byte) host.Obj {
	var parts []string
	for _, line := range lines {
		said := hookSaid(line)
		if said.Decision == "block" {
			return host.Obj{{Key: "decision", Value: "block"}, {Key: "reason", Value: said.Reason}}
		}
		if said.Hook.Context != "" {
			parts = append(parts, said.Hook.Context)
		}
	}
	if len(parts) == 0 {
		return nil
	}
	noted := strings.ReplaceAll(strings.Join(parts, "\n\n"), "</system-reminder", "< /system-reminder") // a memory's text cannot end the block
	return host.Obj{{Key: "context", Value: fmt.Sprintf(hermesNoted, noted)}}
}

// hermesMark is what was done for one conversation: the memories of the start were offered, and the last turn
// whose words were handed over (only its hash).
type hermesMark struct {
	Session string `json:"session"`
	Started bool   `json:"started"`
	Turn    string `json:"turn"`
}

func hermesMarksFile() string { return filepath.Join(host.AgentsState, "hermes-turns.json") }

func hermesMarks() (kept []hermesMark) {
	raw, err := os.ReadFile(hermesMarksFile())
	if err != nil || json.Unmarshal(raw, &kept) != nil {
		return nil
	}
	return kept
}

func hermesMarkOf(sid string) hermesMark {
	for _, m := range hermesMarks() {
		if m.Session == sid {
			return m
		}
	}
	return hermesMark{Session: sid}
}

func hermesNote(mark hermesMark) {
	kept := slices.DeleteFunc(hermesMarks(), func(m hermesMark) bool { return m.Session == mark.Session })
	kept = append(kept, mark)
	raw, err := json.Marshal(kept[max(0, len(kept)-hermesMarksKept):])
	if err == nil && os.MkdirAll(host.AgentsState, 0o700) == nil {
		_ = writePrivate(hermesMarksFile(), raw) // without it a turn is only handed over again, which the server recognizes
	}
}

// hermesText is the text of a message as Hermes gives or stores it: a string, or a list of parts, stored behind a mark.
func hermesText(content any) string {
	if s, ok := content.(string); ok {
		stored, listed := strings.CutPrefix(s, "\x00json:")
		if !listed {
			return s
		}
		v, err := loads([]byte(stored))
		if err != nil {
			return ""
		}
		if s, ok := v.(string); ok {
			return s
		}
		content = v
	}
	var parts []string
	for _, p := range dicts(anyList(content)) {
		if t, _ := p["text"].(string); t != "" && (p["type"] == "text" || p["type"] == "input_text") {
			parts = append(parts, t)
		}
	}
	return strings.Join(parts, "\n")
}
