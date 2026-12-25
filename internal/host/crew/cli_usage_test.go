package crew

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/FelixBaek/arkism/internal/host"
)

func init() {
	// The model CLI's own first argument: it answers with the folder it runs in.
	helperModes["-p"] = func([]string) int {
		dir, _ := os.Getwd()
		fmt.Println(host.MustDumps(map[string]any{"structured_output": map[string]any{"dir": dir, "verdicts": []any{dir}, "pairs": []any{dir}}}, host.DumpOpts{}))
		return 0
	}
}

// The first run on a new computer has no capture state folder yet.
func TestFirstModelCallMakesItsFolder(t *testing.T) {
	patch(t, &host.ClaudeBin, testBinary(t))
	for name, call := range map[string]func() (any, error){
		"digests":         func() (any, error) { out, _, err := digestModel("sonnet", "", "{}", "x"); return out["dir"], err },
		"merge-proposals": func() (any, error) { out, _, err := mergeJudge("x"); return append(out, nil)[0], err },
		"maintain":        func() (any, error) { out, err := judge(nil); return append(out, nil)[0], err },
	} {
		patch(t, &host.CaptureState, filepath.Join(t.TempDir(), "new", "state"))
		if dir, err := call(); err != nil || !strings.HasSuffix(pyStr(dir), filepath.Join("new", "state")) {
			t.Fatal(name, dir, err)
		}
	}
}

// A judge picked on another program than Claude Code is asked there.
func TestModelAnswerAsksThePickedProgram(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell scripts")
	}
	patch(t, &host.ClaudeBin, filepath.Join(t.TempDir(), "no-claude"))
	exe := filepath.Join(t.TempDir(), "agy")
	if err := os.WriteFile(exe, []byte("#!/bin/sh\ncase $1 in conversations|login|--version) exit 0 ;; esac\ncat >/dev/null\n"+
		`echo '{"event":"result","result":{"status":"SUCCESS","structured_output":{"verdicts":["v"]}}}'`+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ARKISM_AGY_BIN", exe)
	out, usage, err := modelAnswer("judge", "antigravity-x", host.BillingSubscription, "system", mergeSchema, "input")
	if err != nil || usage != nil || len(list(out["verdicts"])) != 1 {
		t.Fatal(out, usage, err)
	}
	if _, _, err := modelAnswer("judge", "gpt-5.5", host.BillingAPI, "system", mergeSchema, "input"); err == nil || err.Error() != "extractor_no_key" {
		t.Fatal("a missing key must be said, not billed elsewhere", err)
	}
}

func TestCLIUsageFromClaudeJSON(t *testing.T) {
	v, err := host.Loads(`{"structured_output":{},"usage":{"input_tokens":3,"output_tokens":9},
		"modelUsage":{"claude-haiku-5":{"inputTokens":10,"outputTokens":1},"claude-sonnet-5-5":{"inputTokens":200,"cacheReadInputTokens":50,"cacheCreationInputTokens":25,"outputTokens":40}}}`)
	if err != nil {
		t.Fatal(err)
	}
	u := cliUsage(obj(v), "sonnet")
	if u[0].Value != "claude-sonnet-5-5" || u[2].Value != int64(285) || u[3].Value != int64(41) {
		t.Fatalf("modelUsage: %v", u)
	}
	v, _ = host.Loads(`{"usage":{"input_tokens":7,"cache_read_input_tokens":3,"output_tokens":5}}`)
	if u = cliUsage(obj(v), "haiku"); u[0].Value != "haiku" || u[2].Value != int64(10) || u[3].Value != int64(5) {
		t.Fatalf("usage only: %v", u)
	}
	v, _ = host.Loads(`{"usage":{"input_tokens":7,"cache_read_tokens":3,"output_tokens":5,"thinking_tokens":2}}`)
	if u = cliUsage(obj(v), "antigravity-x"); u[2].Value != int64(10) || u[3].Value != int64(5) {
		t.Fatalf("Antigravity's names: %v", u)
	}
	if u = cliUsage(map[string]any{}, "haiku"); u != nil {
		t.Fatalf("nothing reported: %v", u)
	}
	if got := withUsage(host.Obj{{Key: "a", Value: 1}}, nil); len(got) != 1 {
		t.Fatal("empty usage added", got)
	}
}
