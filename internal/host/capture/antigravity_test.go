package capture

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
	"unicode/utf8"

	sqlite "github.com/ncruces/go-sqlite3"

	"github.com/FelixBaek/arkism/internal/host"
)

const (
	agyTestID     = "0b1e5a52-7c1f-4a39-9d52-6f0f8e1c2a3b"
	agyTestSchema = `{"type":"object","additionalProperties":false,"required":["claims"],"properties":{"claims":{"type":"array","items":{"type":"string"}}}}`
)

// fakeAgy stands in for a signed-in agy in a home of its own: it keeps what a run was given beside itself (agy.argv,
// agy.in, agy.agent, agy.settings, agy.schema, agy.env), saves the conversation as agy does, and then does what body
// says. With a file agy.out beside it, it is signed out.
func fakeAgy(t *testing.T, body string) (exe, data string) {
	t.Helper()
	oldHome, oldState, oldCap := host.Home, host.AgentsState, capState
	t.Cleanup(func() { host.Home, host.AgentsState, capState = oldHome, oldState, oldCap })
	home := t.TempDir()
	host.Home, host.AgentsState, capState = home, filepath.Join(home, "state"), filepath.Join(home, "capture")
	data = filepath.Join(home, ".gemini", "antigravity-cli")
	for _, dir := range []string{capState, host.AgentsState, filepath.Join(data, "conversations"), filepath.Join(data, "brain")} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	exe = filepath.Join(fakeCLI(t, "agy", `data='`+data+`'
case $1 in --version) echo 1.6.4; exit 0 ;; login) [ ! -e "$0.out" ]; exit $? ;; esac
if [ "$1" = conversations ]; then echo "$*" >> "$0.cleaned"; shift 3; for id; do rm -f "$data/conversations/$id.db"; done; exit 0; fi
printf '%s\n' "$*" >> "$0.argv"; env > "$0.env"
for a; do case "$prev" in --agent) agent=$a ;; --settings) cp "$a" "$0.settings" ;; --json-schema) cp "$a" "$0.schema" ;; esac; prev=$a; done
cp ".agents/agents/$agent.md" "$0.agent" && cat > "$0.in"
init() { : > "$data/conversations/`+agyTestID+`.db"; mkdir -p "$data/brain/`+agyTestID+`/scratch"
  printf '{"event":"init","conversation_id":"`+agyTestID+`","init":{"agent":"%s"}}\n' "$agent"; }
says() { printf '{"event":"step_update","step_update":{"step_index":%s,"state":"%s","step_type":"agent_response","text_delta":"%s"}}\n' "$1" "$2" "$3"; }
result() { printf '{"event":"result","result":%s}\n' "$1"; }
`+body+"\n"), "agy")
	t.Setenv("ARKISM_AGY_BIN", exe)
	return exe, data
}

func agyRead(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestAgyRunOnlyAnswersAndLeavesNothing(t *testing.T) {
	exe, data := fakeAgy(t, `init; result '{"status":"SUCCESS","structured_output":{"claims":["one"]},"usage":{"input_tokens":80,"output_tokens":35,"thinking_tokens":5,"cache_read_tokens":40}}'`)
	usage := recordSubscriptionUsage
	t.Cleanup(func() { recordSubscriptionUsage = usage })
	var used host.Obj
	recordSubscriptionUsage = func(_, requested string, result map[string]any) { used = host.CLIUsage(result, requested) }

	out, err := llm("rules\n# Form\nshort", "my private words", "antigravity-gemini-3.8-flash-low", 30*time.Second, agyTestSchema, "claims")
	if claims, _ := out.([]any); err != nil || len(claims) != 1 {
		t.Fatal(out, err)
	}
	if got := host.MustDumps(used, host.DumpOpts{}); got != `{"model": "antigravity-gemini-3.8-flash-low", "requests": 1, "input_tokens": 120, "output_tokens": 35}` {
		t.Fatal("usage", got)
	}
	// The text travels on stdin; nothing of it or of the rules is in the arguments, which other users can read.
	argv, in := agyRead(t, exe+".argv"), agyRead(t, exe+".in")
	if strings.Contains(argv, "private") || strings.Contains(argv, "rules") || !strings.Contains(argv, "--model=gemini-3.8-flash-low") || in != `{"event":"user","message":{"content":"my private words"}}`+"\n" {
		t.Fatal(argv, in)
	}
	// The agent has no tool but the answer's, no part of the person's setup, and the settings refuse every action.
	agent, settings := agyRead(t, exe+".agent"), agyRead(t, exe+".settings")
	for _, want := range []string{"tools: [finish]", "excludeDefaultComponents: true", `commandExecutionPolicy: "off"`, "inheritMcp: false", "inheritCustomizations: false", "---\n\nrules\n## Form\nshort\n"} {
		if !strings.Contains(agent, want) {
			t.Errorf("the agent lacks %q:\n%s", want, agent)
		}
	}
	for _, want := range []string{`"toolPermission":"strict"`, `"allow":[]`, `"command(*)"`, `"write_file(*)"`, `"mcp(*)"`, `"useG1Credits":false`} {
		if !strings.Contains(settings, want) {
			t.Errorf("the settings lack %q:\n%s", want, settings)
		}
	}
	if agyRead(t, exe+".schema") != agyTestSchema || !strings.Contains(agyRead(t, exe+".env"), "ARKISM_CAPTURE_CHILD=1\n") {
		t.Fatal("schema or environment")
	}
	// No conversation, no folder of its files, no note and none of the run's own files stay behind.
	if got := agyRead(t, exe+".cleaned"); got != "conversations clean --yes "+agyTestID+"\n" {
		t.Fatal(got)
	}
	left, _ := filepath.Glob(filepath.Join(capState, "extract-*"))
	agents, _ := os.ReadDir(filepath.Join(agyWorkspace(), ".agents", "agents"))
	notes, _ := os.ReadDir(agyRuns())
	if len(left)+len(agents)+len(notes) > 0 || exists(filepath.Join(data, "brain", agyTestID)) || exists(filepath.Join(data, "conversations", agyTestID+".db")) {
		t.Fatal("left behind", left, agents, notes)
	}
}

func TestAgyOutcomes(t *testing.T) {
	failed := func(said string) string { return `result '{"status":"ERROR","response":"","error":"` + said + `"}'` }
	const refusedHere = "FAILED_PRECONDITION (code 400): User location is not supported for the API use." // word for word
	for name, c := range map[string]struct {
		body, code string
		away       bool // waits without counting against the conversation
	}{
		"refused here":         {"init; " + failed(refusedHere) + "; exit 3", "extractor_region", true},
		"signed out":           {failed("authentication failed or timed out") + `; echo "Error: authentication required. Run 'agy' to log in, then retry." >&2; exit 1`, "extractor_exit_1", true},
		"limit reached":        {"init; " + failed("Individual quota reached. Resets in 3h20m.") + "; exit 3", "extractor_exit_3", true},
		"other limit wording":  {"init; " + failed("5-hour usage limit reached") + "; exit 3", "extractor_exit_3", true},
		"busy until the limit": {"init; " + failed("API error (attempt 3): Error 503, Message: The model is overloaded.") + "; exit 0", "extractor_exit_0", true},
		"no network":           {"init; " + failed("API error (attempt 3): doRequest: error sending request: dial tcp: lookup example.invalid: no such host") + "; exit 0", "extractor_exit_0", true},
		"not for this account": {"init; " + failed("Error 403, Message: The caller does not have permission, Status: PERMISSION_DENIED") + "; exit 3", "extractor_exit_3", true},
		"an older program":     {`printf 'flags provided but not defined: -json-schema\nUsage of agy:\n  --add-dir  Add a directory\n' >&2; exit 2`, "extractor_exit_2", true},
		"model withdrawn":      {failed(`invalid model selection (--model \"x\"): model x is not recognized`) + "; exit 1", "extractor_exit_1", true},
		"refused by safety":    {"init; " + failed(`A response attempt was blocked by content safety filters.\nOutput retries exhausted after 4 attempts`) + "; exit 3", "extractor_no_json", false},
		"blocked action":       {`init; result '{"status":"SUCCESS","response":""}'; exit 0`, "extractor_no_json", false},
		"text, not JSON":       {`init; says 1 DONE 'I cannot do that.'; result '{"status":"SUCCESS","response":"I cannot do that."}'`, "extractor_no_json", false},
		"text off the schema":  {`init; says 1 DONE '{\"claims\":[1]}'; result '{"status":"SUCCESS","response":"x"}'`, "extractor_no_json", false},
		"no end of answers":    {`init; for i in 1 2 3 4 5 6 7 8 9; do says $i DONE ''; done; exec sleep 60`, "extractor_no_json", false},
		"another agent":        {`agent=default; init; exec sleep 60`, "extractor_no_json", false},
		"time limit":           {`init; result '{"status":"SUCCESS","response":"","finished_reason":"print_timeout"}'`, "TimeoutExpired", false},
		"crash":                {`init; echo 'panic: boom' >&2; exit 7`, "extractor_exit_7", false},
	} {
		t.Run(name, func(t *testing.T) {
			_, data := fakeAgy(t, c.body)
			signIn := filepath.Join(host.AgentsState, "agy-login.json")
			started := time.Now()
			_, err := llm("system", "user", "antigravity-x", 40*time.Second, agyTestSchema, "claims")
			if errorCode(err) != c.code || captureOutage(err) != c.away || time.Since(started) > 20*time.Second {
				t.Fatal(errorCode(err), captureOutage(err), err, time.Since(started))
			}
			if exists(signIn) == (name == "signed out") {
				t.Fatal("only a refused sign-in is asked again at once")
			}
			if refused, _ := host.AgyRefused(); refused != (name == "refused here") {
				t.Fatal("only Google's refusal of this place is kept")
			}
			if exists(filepath.Join(data, "conversations", agyTestID+".db")) {
				t.Fatal("the conversation stayed")
			}
		})
	}
	t.Run("missing", func(t *testing.T) {
		fakeAgy(t, "")
		t.Setenv("ARKISM_AGY_BIN", filepath.Join(t.TempDir(), "agy"))
		if _, err := llm("system", "user", "antigravity-x", 9*time.Second, agyTestSchema, ""); errorCode(err) != "extractor_missing" {
			t.Fatal(err)
		}
	})
}

// A model that answers in plain text answers several times: agy asks again for the tool. The last one counts.
func TestAgyTakesTheLastPlainAnswer(t *testing.T) {
	fakeAgy(t, `init; says 1 ACTIVE '{\"claims\":[\"dr'; says 1 DONE 'aft\"]}'; says 3 ACTIVE '`+"```json"+`\n{\"claims\":'; says 3 DONE '[\"final\"]}\n`+"```"+`'
result '{"status":"SUCCESS","response":"both"}'`)
	out, err := llm("system", "user", "antigravity-x", 30*time.Second, agyTestSchema, "claims")
	if claims, _ := out.([]any); err != nil || len(claims) != 1 || claims[0] != "final" {
		t.Fatal(out, err)
	}
}

// Where Google refuses Gemini, the model that ran before does the work, and agy is not started for each conversation.
func TestAgyRefusedHereLeavesTheWorkToTheModelBefore(t *testing.T) {
	exe, _ := fakeAgy(t, `init; result '{"status":"ERROR","response":"","error":"FAILED_PRECONDITION (code 400): User location is not supported for the API use."}'; exit 3`)
	t.Setenv("ARKISM_CAPTURE_SETTINGS", filepath.Join(t.TempDir(), "capture.json"))
	oldClaude, oldFallback := host.ClaudeBin, fallbackModel
	t.Cleanup(func() { host.ClaudeBin, fallbackModel = oldClaude, oldFallback })
	host.ClaudeBin = filepath.Join(fakeCLI(t, "claude", `cat >/dev/null; echo '{"structured_output":{"claims":["by claude"]}}'`+"\n"), "claude")
	fallbackModel = map[string]string{"antigravity-x": "haiku"}
	for range 3 {
		out, err := privateModel("system", "user", "antigravity-x", 30*time.Second, agyTestSchema, "claims")
		if claims, _ := out.([]any); err != nil || len(claims) != 1 || claims[0] != "by claude" {
			t.Fatal(out, err)
		}
	}
	if runs := strings.Count(agyRead(t, exe+".argv"), "\n"); runs != 1 {
		t.Fatal("started again for the next conversation", runs)
	}
	// With no other program the conversation waits, and the reason named is the picked model's.
	host.ClaudeBin = filepath.Join(t.TempDir(), "no-claude")
	if _, err := privateModel("system", "user", "antigravity-x", 30*time.Second, agyTestSchema, "claims"); errorCode(err) != "extractor_region" || !captureOutage(err) {
		t.Fatal(err)
	}
}

// Signed out, a run would only wait for a code: none is started.
func TestAgyIsNotStartedSignedOut(t *testing.T) {
	exe, _ := fakeAgy(t, "init")
	if err := os.WriteFile(exe+".out", nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := llm("system", "user", "antigravity-x", 30*time.Second, agyTestSchema, "claims"); errorCode(err) != "extractor_exit_1" || !captureOutage(err) || exists(exe+".argv") {
		t.Fatal(err)
	}
}

func TestAgyLongConversation(t *testing.T) {
	exe, _ := fakeAgy(t, `init; result '{"status":"SUCCESS","structured_output":{"claims":[]}}'`)
	line := "사용자: 오래 이어진 대화의 한 줄이에요.\n"
	sent := func(text string) string {
		t.Helper()
		if _, err := llm("system", text, "antigravity-x", 30*time.Second, agyTestSchema, "claims"); err != nil {
			t.Fatal(err)
		}
		event, err := loadObj([]byte(agyRead(t, exe+".in")))
		if err != nil {
			t.Fatal(err)
		}
		return event["message"].(map[string]any)["content"].(string)
	}
	whole := "first\n" + strings.Repeat(line, 3000) + "last" // over 128 KB, the limit of one argument
	if len(whole) < 128<<10 || len(whole) > agyMaxInput || sent(whole) != whole {
		t.Fatal("a text agy takes whole must arrive whole", len(whole))
	}
	long := "first\n" + strings.Repeat(line, 8000) + "last"
	got := sent(long)
	if len(got) > agyMaxInput+200 || len(got) < agyMaxInput-1000 || !strings.HasPrefix(got, "first\n"+line) || !strings.HasSuffix(got, "\n"+line+"last") ||
		!strings.Contains(got, "\n\n[... the middle of this text is left out: it is too long ...]\n\n") {
		t.Fatal(len(got))
	}
	if one := agyFit(strings.Repeat("가", 100_000)); !utf8.ValidString(one) || strings.Contains(one, "\uFFFD") || len(one) > agyMaxInput+200 { // one line
		t.Fatal(len(one))
	}
}

// A run past its time ends with everything it started, and its conversation goes too.
func TestAgyTimeLimitEndsTheWholeRun(t *testing.T) {
	exe, data := fakeAgy(t, `sleep 60 & echo $! > "$0.child"; init; sleep 60`)
	if _, err := llm("system", "user", "antigravity-x", 2*time.Second, agyTestSchema, "claims"); !errors.Is(err, errTimeoutExpired) {
		t.Fatal(err)
	}
	if !strings.Contains(agyRead(t, exe+".argv"), "--print-timeout 1s") {
		t.Fatal("agy must know when to give up by itself")
	}
	pid, err := strconv.Atoi(strings.TrimSpace(agyRead(t, exe+".child")))
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; agyAlive(pid); i++ {
		if i == 50 {
			t.Fatal("a program the run started outlived it")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if exists(filepath.Join(data, "conversations", agyTestID+".db")) {
		t.Fatal("the conversation stayed")
	}
}

// agyAlive: a killed child whose parent is gone may stay as a zombie for a moment.
func agyAlive(pid int) bool {
	process, err := os.FindProcess(pid)
	if err != nil || process.Signal(syscall.Signal(0)) != nil {
		return false
	}
	stat, _ := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	return !strings.Contains(string(stat), ") Z ")
}

// A run whose Arkism was ended with it is cleaned up by a later one; a run that may still go on is left alone.
func TestAgyCleansUpAfterAnEarlierRun(t *testing.T) {
	exe, data := fakeAgy(t, `init; result '{"status":"SUCCESS","structured_output":{"claims":[]}}'`)
	const old, running, foreign = "11111111-2222-3333-4444-555555555555", "66666666-7777-8888-9999-000000000000", "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"
	for _, id := range []string{old, running, foreign} {
		if err := os.WriteFile(filepath.Join(data, "conversations", id+".db"), nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(data, "brain", id), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	agyNote(old)
	agyNote(running)
	agyNote("../../escape")
	leftover := filepath.Join(agyWorkspace(), ".agents", "agents", agyAgent+"1.md")
	if err := os.MkdirAll(filepath.Dir(leftover), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(leftover, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	before := time.Now().Add(-2 * time.Hour)
	for _, file := range []string{leftover, filepath.Join(agyRuns(), old)} {
		if err := os.Chtimes(file, before, before); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := agyJSON(context.Background(), "system", "user", "antigravity-x", agyTestSchema); err != nil {
		t.Fatal(err)
	}
	if got := agyRead(t, exe+".cleaned"); strings.Count(got, "\n") != 1 || !strings.Contains(got, old) || strings.Contains(got, running) || strings.Contains(got, foreign) {
		t.Fatal(got)
	}
	if exists(leftover) || exists(filepath.Join(agyRuns(), old)) || exists(filepath.Join(data, "brain", old)) || !exists(filepath.Join(agyRuns(), running)) || !exists(filepath.Join(data, "brain", foreign)) {
		t.Fatal("only what an ended run of Arkism's left may go")
	}
}

// The archive collector never sends one of Arkism's own runs, whichever sign of it is there first.
func TestArchiveSkipsArkismsOwnAgyRuns(t *testing.T) {
	archiveHome(t)
	old := capState
	t.Cleanup(func() { capState = old })
	capState = t.TempDir()
	conversations := filepath.Join(host.Home, ".gemini/antigravity-cli/conversations")
	if err := os.MkdirAll(conversations, 0o700); err != nil {
		t.Fatal(err)
	}
	const noted, named, mine = "11111111-2222-3333-4444-555555555555", "66666666-7777-8888-9999-000000000000", "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"
	for id, agent := range map[string]string{noted: "?", named: "\x0a\x16arkism-answer-12345\x12", mine: "default"} {
		db, err := sqlite.Open(filepath.Join(conversations, id+".db"))
		if err != nil {
			t.Fatal(err)
		}
		if err := db.Exec(`CREATE TABLE trajectory_metadata_blob (id TEXT, data BLOB); INSERT INTO trajectory_metadata_blob VALUES ('main', CAST('` + agent + `' AS BLOB))`); err != nil {
			t.Fatal(err)
		}
		db.Close()
	}
	agyNote(noted)
	client, state := newFakeArchive(t), host.Obj{}
	c := newCollector(client, &state, true)
	c.collect()
	if len(client.commits) != 1 || client.commits[0]["session_id"] != mine || c.counts.n["own_run_skipped"] != 2 {
		t.Fatal(client.commits, c.counts.n)
	}
}
