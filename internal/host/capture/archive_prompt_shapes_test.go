package capture

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/FelixBaek/arkism/internal/host"
)

// relayHeld writes a relayed Claude Code transcript straight into the server's PC inbox.
func relayHeld(t *testing.T, w *relayWorld, lines ...string) {
	t.Helper()
	path := filepath.Join(w.inbox, "C--repo", relaySID+".jsonl")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(strings.Join(lines, "")), 0o600); err != nil {
		t.Fatal(err)
	}
}

func relayLine(t *testing.T, row host.Obj) string {
	t.Helper()
	return host.MustDumps(append(host.Obj{{Key: "sessionId", Value: relaySID}}, row...), host.DumpOpts{NoASCII: true}) + "\n"
}

// queuedRow is a prompt typed while a turn ran: Claude Code keeps it as an attachment only.
func queuedRow(t *testing.T, prompt any, origin host.Obj, human bool) string {
	a := host.Obj{{Key: "type", Value: "queued_command"}, {Key: "prompt", Value: prompt}, {Key: "commandMode", Value: "prompt"},
		{Key: "origin", Value: origin}}
	if human {
		a = append(a, host.KV{Key: "humanTurn", Value: true})
	}
	return relayLine(t, host.Obj{{Key: "type", Value: "attachment"}, {Key: "attachment", Value: a}})
}

func locateCode(locator host.Obj) (hint host.Obj, err error) {
	_, hint, _, err = evidenceLocatePrompt(locator)
	return hint, err
}

// Live jobs stayed archive_prompt_pending for days: the hook hashes "/name args" for a slash
// command, but the transcript keeps it wrapped in <command-*> tags.
func TestLocatePromptFindsSlashCommandRecords(t *testing.T) {
	w := relayFixture(t)
	user := func(content string) string {
		return relayLine(t, host.Obj{{Key: "type", Value: "user"}, {Key: "message", Value: host.Obj{{Key: "role", Value: "user"}, {Key: "content", Value: content}}}})
	}
	relayHeld(t, w,
		user("<command-message>deep-research</command-message>\n<command-name>/deep-research</command-name>\n<command-args>이 질문을 조사해 줘</command-args>"),
		user("<command-name>/review</command-name>\n            <command-message>review</command-message>\n            <command-args>PR 12</command-args>"),
		user("<command-message>clear</command-message>\n<command-name>/clear</command-name>\n<command-args></command-args>"),
		user("<command-name>/x</command-name><command-args>a</command-args> 덧붙인 말"),
	)
	for _, prompt := range []string{"/deep-research 이 질문을 조사해 줘", "/review PR 12", "/clear"} {
		hint, err := locateCode(evidencePromptLocator("claude_code", "pc", relaySID, prompt))
		if err != nil || hint == nil {
			t.Fatal(prompt, err)
		}
	}
	// Only the exact typed form matches; a record with more than the tags is not a command.
	for _, forged := range []string{"/deep-research", "/deep-research  이 질문을 조사해 줘", "deep-research 이 질문을 조사해 줘", "/clear ", "/x a"} {
		if _, err := locateCode(evidencePromptLocator("claude_code", "pc", relaySID, forged)); err == nil || err.Error() != "archive_prompt_pending" {
			t.Fatal("forged command accepted", forged, err)
		}
	}
}

// A prompt queued mid-turn never becomes a user record: it is proved present and goes on
// without a source link instead of waiting out the archive window. Peer hand-backs and task
// notifications share the attachment shape but are not the person's words.
func TestLocatePromptQueuedCommandGoesOnUnlinked(t *testing.T) {
	w := relayFixture(t)
	human := host.Obj{{Key: "kind", Value: "human"}}
	relayHeld(t, w,
		queuedRow(t, "큐에 넣은 질문", human, true),
		queuedRow(t, []any{host.Obj{{Key: "type", Value: "text"}, {Key: "text", Value: "블록으로 넣은 질문"}}}, human, true),
		queuedRow(t, "서브에이전트 보고", host.Obj{{Key: "kind", Value: "peer"}}, false),
		queuedRow(t, "작업 알림", host.Obj{{Key: "kind", Value: "task-notification"}}, true),
		relayRow(relaySID, "user", "보통 질문"),
		queuedRow(t, "보통 질문", human, true),
	)
	for _, prompt := range []string{"큐에 넣은 질문", "블록으로 넣은 질문"} {
		context, hint, root, err := evidenceLocatePrompt(evidencePromptLocator("claude_code", "pc", relaySID, prompt))
		if err != nil || hint != nil || context == nil || root != w.inbox {
			t.Fatal(prompt, err, hint)
		}
	}
	for _, other := range []string{"서브에이전트 보고", "작업 알림", "큐에 넣지 않은 질문"} {
		if _, err := locateCode(evidencePromptLocator("claude_code", "pc", relaySID, other)); err == nil || err.Error() != "archive_prompt_pending" {
			t.Fatal("not a queued human prompt", other, err)
		}
	}
	// A user record still wins over a queued copy of the same words, so the job stays linked.
	if hint, err := locateCode(evidencePromptLocator("claude_code", "pc", relaySID, "보통 질문")); err != nil || hint == nil {
		t.Fatal(err)
	}
	// Linking the users then keeps the text and adds no archive ref.
	context, hint, root, err := evidenceLocatePrompt(evidencePromptLocator("claude_code", "pc", relaySID, "큐에 넣은 질문"))
	if err != nil || hint != nil {
		t.Fatal(err)
	}
	post := func(string, any, time.Duration) (map[string]any, error) {
		t.Fatal("no archive request for an unlinked user")
		return nil, nil
	}
	users, err := evidencePrepareUsers(context, []any{map[string]any{"text": "큐에 넣은 질문"}}, root, post, nil)
	if err != nil || len(users) != 1 || autosaveGet(users[0], "archive_ref") != nil || autosaveGet(users[0], "text") != "큐에 넣은 질문" {
		t.Fatal(err, users)
	}
}

func TestClaudeCommandPromptShapes(t *testing.T) {
	for text, want := range map[string]string{
		"<command-message>a</command-message>\n<command-name>/a</command-name>\n<command-args>b c</command-args>": "/a b c",
		"<command-name>/a</command-name><command-args></command-args>":                                            "/a",
		"<command-name>/a:b</command-name>\n<command-args>\n여러 줄\n</command-args>":                                "/a:b \n여러 줄\n",
	} {
		if got, ok := claudeCommandPrompt(text); !ok || got != want {
			t.Fatalf("%q: %q %v", text, got, ok)
		}
	}
	for _, text := range []string{"/a b", "<command-name>/a</command-name>", "<command-name>a</command-name><command-args>b</command-args>",
		"<command-name>/a b</command-name><command-args>c</command-args>", "x <command-name>/a</command-name><command-args>b</command-args>",
		"<command-name>/</command-name><command-args>b</command-args>", "<command-name>/a<command-args>b</command-args>"} {
		if got, ok := claudeCommandPrompt(text); ok {
			t.Fatalf("%q accepted as %q", text, got)
		}
	}
}
