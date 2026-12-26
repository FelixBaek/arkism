package host

import (
	"errors"
	"strings"
	"testing"
)

const hermesHook = `"C:/Users/me/.config/arkism/arkism.exe" windows hook hermes`

func hermesOurs(command string) bool { return strings.Contains(command, "arkism") }

// Whatever stands in config.yaml, our entry comes and goes and every other line stays.
func TestYAMLHooksComeAndGo(t *testing.T) {
	for name, before := range map[string]string{
		"nothing":        "",
		"no hooks":       "model:\n  default: x  # mine\n",
		"empty map":      "hooks: {}\nmodel: x\n",
		"other events":   "hooks:\n  on_session_end:\n    - command: ~/bye.sh\n  output_spill: {max: 3}\nmodel: x\n",
		"their own hook": "hooks:\n    pre_llm_call:\n    # mine\n    - matcher: x\n      command: 'python me.py'  # keep\n      timeout: 5\n\n# the model\nmodel: x\n",
		"no last line":   "hooks:\n  pre_llm_call:\n    - command: a",
	} {
		text := before
		var err error
		for _, event := range []string{"pre_llm_call", "post_llm_call"} {
			if text, err = YAMLHookAdd(text, event, hermesHook, 30); err != nil {
				t.Fatal(name, err)
			}
		}
		commands, err := YAMLHookCommands(text)
		if pre := commands["pre_llm_call"]; err != nil || len(pre) == 0 || pre[len(pre)-1] != hermesHook || len(commands["post_llm_call"]) != 1 {
			t.Fatalf("%s: %v %v\n%s", name, err, commands, text)
		}
		for _, line := range strings.Split(strings.TrimSpace(before), "\n") {
			if line != "hooks: {}" && !strings.Contains(text, line) {
				t.Fatalf("%s: lost %q\n%s", name, line, text)
			}
		}
		for _, event := range []string{"post_llm_call", "pre_llm_call"} {
			if text, err = YAMLHookRemove(text, event, hermesOurs); err != nil {
				t.Fatal(name, err)
			}
		}
		if strings.TrimSpace(text) != strings.TrimSpace(before) {
			t.Fatalf("%s: not as before:\n%s", name, text)
		}
	}
}

// Hermes writes its settings back with long values broken over lines, and other letters escaped.
func TestYAMLHookCommandsReadWhatHermesWroteBack(t *testing.T) {
	text := "hooks:\n  post_llm_call:\n  - command: '\"C:/Users/some long name/.config/arkism/arkism.exe\" windows\n      hook hermes'\n    timeout: 30\n" +
		"  pre_llm_call:\n  - command: \"\\\"C:/Users/\\uD64D/.config/arkism/arkism.exe\\\" windows\\\n      \\ hook hermes\"\n    timeout: 30\n  pre_tool_call: []\nmodel: x\n"
	commands, err := YAMLHookCommands(text)
	if err != nil || commands["post_llm_call"][0] != `"C:/Users/some long name/.config/arkism/arkism.exe" windows hook hermes` ||
		commands["pre_llm_call"][0] != `"C:/Users/홍/.config/arkism/arkism.exe" windows hook hermes` || len(commands) != 2 {
		t.Fatal(err, commands)
	}
	if text, err = YAMLHookRemove(text, "post_llm_call", hermesOurs); err != nil || strings.Contains(text, "some long name") || strings.Contains(text, "post_llm_call") {
		t.Fatal(err, text)
	}
	if text, err = YAMLHookAdd(text, "pre_tool_call", "x", 5); err != nil || !strings.Contains(text, "  pre_tool_call:\n    - command: \"x\"\n      timeout: 5\nmodel: x\n") {
		t.Fatal(err, text)
	}
}

func TestYAMLHooksRefuseWhatTheyCannotRead(t *testing.T) {
	for _, text := range []string{
		"hooks: {pre_llm_call: [{command: x}]}\n",
		"hooks:\n  pre_llm_call: [{command: x}]\n",
		"\"hooks\":\n  a: b\n",
		"hooks:\n  - a\n",
		"hooks:\n  pre_llm_call: &a\n    - command: x\n",
		"hooks:\n  <<: *base\n",
		"hooks:\n  pre_llm_call:\n    - command: x\n  pre_llm_call:\n    - command: y\n",
		"hooks:\n\tpre_llm_call:\n",
		"hooks:\n  a:\n---\nmodel: x\n",
	} {
		if out, err := YAMLHookAdd(text, "pre_llm_call", "x", 30); !errors.Is(err, ErrYAMLLayout) {
			t.Errorf("accepted %q: %v\n%s", text, err, out)
		}
	}
}
