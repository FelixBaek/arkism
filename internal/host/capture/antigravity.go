package capture

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	sqlite "github.com/ncruces/go-sqlite3"

	"github.com/FelixBaek/arkism/internal/host"
)

// Memory work on Antigravity's program (agy): one run, one answer.
//
// The text goes in on stdin, and agy tells what happens as JSON events. The run's agent is Arkism's own: its only tool
// hands in the answer, and it takes none of the person's rules, hooks, skills or MCP servers. Settings that hold for
// this run alone refuse every action all the same. agy still starts the person's MCP servers: nothing can call them, and
// they are ended with the run.
//
// agy saves every conversation, and no switch stops that. A run's is deleted when it ends (agyForget); until then the
// session archive passes it by (agyOwnRun).

const (
	agyAgent    = "arkism-answer-" // starts the name of every run's agent; agy writes that name into the saved conversation
	agyMaxInput = 180_000          // bytes of one message: agy cuts a message at 192,000 and drops its end without a word
	agyMaxCalls = 6                // model answers in one run: agy asks again for as long as one is empty or breaks the schema

	agySettings = `{"agentMode":"","toolPermission":"strict","allowNonWorkspaceAccess":false,"useG1Credits":false,"permissions":{"allow":[],"ask":[],` +
		`"deny":["command(*)","read_file(*)","write_file(*)","read_url(*)","execute_url(*)","mcp(*)"]}}`
	agyAgentHead = `---
name: %s
description: Answers one request with text only.
tools: [finish]
excludeDefaultComponents: true
mainAgent: true
subagent: false
commandExecutionPolicy: "off"
inheritMcp: false
inheritCustomizations: false
---

`
	agyAgentTail = "\n\nHand in the result once, with the finish tool. There is no other tool.\n"
)

// agyJSON is one run on model (antigravity-<its name in agy>); agy checks the answer against the schema itself. It is
// started only when it can answer: signed in, and not where Google refused it today.
func agyJSON(ctx context.Context, system, user, model, schema string) (map[string]any, error) {
	exe := host.Bin("ARKISM_AGY_BIN", "agy")
	if _, err := exec.LookPath(exe); err != nil {
		return nil, runtimeErr("extractor_missing")
	}
	if _, refused := host.AgyRefused(); refused {
		return nil, runtimeErr("extractor_region")
	}
	if !host.AgySignedIn(exe, host.Home) {
		return nil, outageErr{runtimeErr("extractor_exit_1")} // how a run without a sign-in ends
	}
	env, err := roleEnviron(ctx, model)
	if err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp(capState, "extract-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	work, agent := agyWorkspace(), agyAgent+strings.TrimPrefix(filepath.Base(dir), "extract-")
	agentFile := filepath.Join(work, ".agents", "agents", agent+".md")
	if err := os.MkdirAll(filepath.Dir(agentFile), 0o700); err != nil {
		return nil, err
	}
	defer os.Remove(agentFile)
	// agy takes a "# " line of an agent file for the start of a section and rewrites it.
	prompt := strings.ReplaceAll("\n"+system, "\n# ", "\n## ")[1:]
	settingsFile, schemaFile := filepath.Join(dir, "settings.json"), filepath.Join(dir, "schema.json")
	for path, text := range map[string]string{agentFile: fmt.Sprintf(agyAgentHead, agent) + prompt + agyAgentTail, settingsFile: agySettings, schemaFile: schema} {
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			return nil, err
		}
	}
	message, err := json.Marshal(map[string]any{"event": "user", "message": map[string]any{"content": agyFit(user)}})
	if err != nil {
		return nil, err
	}
	argv := []string{"--input-format", "stream-json", "--output-format", "stream-json", "--settings", settingsFile, "--agent", agent,
		"--json-schema", schemaFile, "--disable-slash-commands", "--no-server", "--print-timeout", agyTimeout(ctx).String(),
		"--log-file", filepath.Join(dir, "agy.log"), "--model=" + strings.TrimPrefix(model, "antigravity-")}
	cmd := exec.CommandContext(ctx, exe, argv...)
	cmd.Dir, cmd.Stdin = work, bytes.NewReader(append(message, '\n'))
	cmd.Env = append(env, "AGY_CLI_DISABLE_AUTO_UPDATE=true") // an update it starts would be ended with the run
	run, said, err := agyWait(cmd, dir, agent)
	if ctx.Err() != nil {
		return nil, errTimeoutExpired
	}
	if err != nil {
		return nil, err
	}
	return run.answer(cmd.ProcessState.ExitCode(), said, system, model, schema)
}

// agyWorkspace is the one folder every run works in: agy remembers each folder it ran in.
func agyWorkspace() string { return filepath.Join(capState, "agy") }

// agyTimeout is when agy gives up by itself: early enough to say why (the network, a limit) and to clean up in time.
func agyTimeout(ctx context.Context) time.Duration {
	deadline, ok := ctx.Deadline()
	if !ok {
		return 10 * time.Minute
	}
	left := time.Until(deadline)
	return max(time.Second, left-min(10*time.Second, left/4)).Truncate(time.Second)
}

// agyFit shortens a text that agy would cut itself. The middle goes: a session's start says what it is about, and its
// newest part is at the end.
func agyFit(text string) string {
	if len(text) <= agyMaxInput {
		return text
	}
	start, end := agyMaxInput/4, len(text)-agyMaxInput*3/4
	if at := strings.LastIndexByte(text[:start], '\n'); at > start/2 { // whole lines where there are lines
		start = at
	}
	if at := strings.IndexByte(text[end:], '\n'); at >= 0 && at < start {
		end += at
	}
	return strings.ToValidUTF8(text[:start], "") + "\n\n[... the middle of this text is left out: it is too long ...]\n\n" + strings.ToValidUTF8(text[end:], "")
}

// agyWait runs cmd and ends everything it started. said is what it printed as errors.
func agyWait(cmd *exec.Cmd, dir, agent string) (run agyRun, said []byte, err error) {
	stderr, err := os.OpenFile(filepath.Join(dir, "stderr"), os.O_CREATE|os.O_RDWR, 0o600) // a file: an MCP server that keeps it open holds nothing up
	if err != nil {
		return run, nil, err
	}
	defer stderr.Close()
	cmd.Stderr = stderr
	cmd.Cancel = func() error { killGroup(cmd); return nil }
	cmd.WaitDelay = 2 * time.Second
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return run, nil, err
	}
	stop, err := startContractProcess(cmd)
	if errors.Is(err, exec.ErrNotFound) || errors.Is(err, fs.ErrNotExist) {
		return run, nil, runtimeErr("extractor_missing")
	}
	if err != nil {
		return run, nil, err
	}
	stop = sync.OnceFunc(stop)
	run.read(stdout, agent)
	if run.stopped {
		stop()
	}
	late := time.AfterFunc(5*time.Second, stop) // it has said how it ended, and must end
	err = cmd.Wait()
	late.Stop()
	stop()
	agyForget(run.id)
	if exit := new(exec.ExitError); errors.As(err, &exit) || errors.Is(err, exec.ErrWaitDelay) {
		err = nil // answer reads the exit code
	}
	said, _ = os.ReadFile(stderr.Name())
	return run, said, err
}

// agyRun is what one run told.
type agyRun struct {
	id      string         // its saved conversation
	text    string         // the model's last answer as plain text
	result  map[string]any // how it ended; nil when it did not say
	stopped bool           // it went wrong and has to be ended
}

type agyEvent struct {
	Event string `json:"event"`
	ID    string `json:"conversation_id"`
	Init  struct {
		Agent string `json:"agent"`
	} `json:"init"`
	Step struct {
		Index int    `json:"step_index"`
		Type  string `json:"step_type"`
		State string `json:"state"`
		Text  string `json:"text_delta"`
	} `json:"step_update"`
	Result json.RawMessage `json:"result"`
}

// read follows the events up to the result.
func (r *agyRun) read(stdout io.Reader, agent string) {
	lines, step, answers := bufio.NewReader(stdout), -1, 0
	for {
		line, err := lines.ReadBytes('\n')
		var e agyEvent
		if json.Unmarshal(line, &e) == nil {
			switch {
			case e.Event == "init":
				r.id = e.ID
				agyNote(r.id)
				r.stopped = e.Init.Agent != "" && e.Init.Agent != agent // not the agent that can do nothing
			case e.Event == "result":
				r.result, _ = loadObj(e.Result)
				return
			case e.Step.Type == "agent_response":
				if e.Step.Index != step {
					step, r.text = e.Step.Index, ""
				}
				r.text += e.Step.Text
				if e.Step.State == "DONE" {
					answers++
				}
				r.stopped = answers > agyMaxCalls
			}
		}
		if err != nil || r.stopped {
			return
		}
	}
}

var (
	// agyAwayRE adds agy's own words for "nothing gets through now" to extractorAwayRE's.
	agyAwayRE = regexp.MustCompile(`(?i)\bAPI error \(attempt|\berror 403\b|permission_denied|not eligible|verify your account|capacity|` +
		`high (traffic|demand)|temporarily (unavailable|disabled)|maintenance|\boutage\b`)
	agySignInRE = regexp.MustCompile(`(?i)authenticat|\b(log|sign)(ged|ed)? in\b`)
	// agyRefusedRE: the model would not answer this text, or never in a shape that can be read.
	agyRefusedRE = regexp.MustCompile(`(?i)content safety|output retries exhausted`)
)

// answer is the run's answer, or a code the app can explain.
func (r *agyRun) answer(exit int, stderr []byte, system, model, schema string) (map[string]any, error) {
	recordSubscriptionUsage(llmOperation(system), model, r.result)
	said, _ := r.result["error"].(string)
	if r.result == nil {
		said = lastSaid(stderr)
	}
	failed := runtimeErr(fmt.Sprintf("extractor_exit_%d", exit))
	switch {
	case r.stopped || agyRefusedRE.MatchString(said):
		return nil, runtimeErr("extractor_no_json")
	case host.IsGeminiRefused(said):
		host.NoteAgyRefused(true)
		return nil, runtimeErr("extractor_region")
	case strings.Contains(said, "invalid model selection"):
		return nil, outageErr{failed} // agy's list of models changed, not this conversation
	case extractorAwayRE.MatchString(said) || agyAwayRE.MatchString(said):
		if agySignInRE.MatchString(said) {
			host.ForgetAgySignIn()
		}
		return nil, outageErr{failed}
	case r.result == nil && exit == 2:
		return nil, outageErr{failed} // it does not know one of the options: a version from before them, which updates itself
	case r.result == nil || said != "":
		return nil, failed
	}
	out, ok := r.result["structured_output"].(map[string]any)
	if !ok {
		if r.result["finished_reason"] == "print_timeout" {
			return nil, errTimeoutExpired
		}
		if exit != 0 {
			return nil, failed
		}
		var err error
		if out, err = answerObject(r.text); err != nil || !answerFits(out, schema) { // plain text, which agy does not check
			return nil, runtimeErr("extractor_no_json")
		}
	}
	host.NoteAgyRefused(false)
	return out, nil
}

func agyRuns() string { return filepath.Join(agyWorkspace(), "runs") }

// agyNote keeps the id of a run's saved conversation until that is deleted.
func agyNote(id string) {
	if uuidRE.FindString(id) != id || id == "" || os.MkdirAll(agyRuns(), 0o700) != nil {
		return
	}
	_ = os.WriteFile(filepath.Join(agyRuns(), id), nil, 0o600)
}

// agyForget deletes the saved conversation of a run that ended, and those of runs that were ended themselves before
// they could. One that cannot be deleted now is tried again after the next run.
func agyForget(ended string) {
	data := filepath.Join(host.Home, ".gemini", "antigravity-cli")
	saved := func(id string) bool { return exists(filepath.Join(data, "conversations", id+".db")) }
	notes, _ := os.ReadDir(agyRuns())
	var ids []string
	args := []string{"conversations", "clean", "--yes"}
	for _, note := range notes {
		id := note.Name()
		if info, err := note.Info(); uuidRE.FindString(id) != id || err != nil || id != ended && time.Since(info.ModTime()) < time.Hour || len(ids) == 50 {
			continue // under an hour: another process's run may still go on
		}
		ids = append(ids, id)
		if saved(id) {
			args = append(args, id)
		}
	}
	if len(args) > 3 {
		_ = host.RunAgy(host.Bin("ARKISM_AGY_BIN", "agy"), host.Home, nil, args...) // what it prints quotes the conversations: never logged
	}
	for _, id := range ids {
		if !saved(id) {
			_ = os.RemoveAll(filepath.Join(data, "brain", id)) // the folder of the conversation's files, which agy leaves
			_ = os.Remove(filepath.Join(agyRuns(), id))
		}
	}
	agents, _ := filepath.Glob(filepath.Join(globEscape(agyWorkspace()), ".agents", "agents", agyAgent+"*.md"))
	for _, file := range agents {
		if info, err := os.Stat(file); err == nil && time.Since(info.ModTime()) > time.Hour {
			_ = os.Remove(file)
		}
	}
}

// agyOwnRun reports whether the saved conversation db, a file of agy's, is a run of Arkism's: a noted one, or one whose
// agent is Arkism's (another installation's, or one that started this moment).
func agyOwnRun(path string, db *sqlite.Conn) bool {
	if exists(filepath.Join(agyRuns(), strings.TrimSuffix(filepath.Base(path), ".db"))) {
		return true
	}
	own := false
	_ = eachRow(db, "SELECT * FROM trajectory_metadata_blob", nil, func(_ []string, values []any) error { // no such table: not one to know by it
		for _, v := range values {
			own = own || bytes.Contains(archiveSQLiteBytes(v), []byte(agyAgent))
		}
		return nil
	})
	return own
}
