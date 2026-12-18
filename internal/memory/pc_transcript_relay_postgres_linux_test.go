package memory

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/FelixBaek/arkism/internal/host"
)

// pcRelayRig is a PC in server mode: `arkism windows hook claude_code` runs on the PC, and its
// ssh (a local subprocess here) runs `arkism capture hook` with the server's environment. The
// server drains against a real memory service.
type pcRelayRig struct {
	t                         *testing.T
	f                         *fixture
	pcEnv, serverEnv          []string
	replies, inbox, pcState   string
	sid, transcript, hookRoot string
}

func newPCRelayRig(t *testing.T) *pcRelayRig {
	f, _ := archiveSearchFixture(t, isolatedPostgres(t))
	server := httptest.NewServer(Handler(f.svc))
	t.Cleanup(server.Close)
	root := t.TempDir()
	token := filepath.Join(root, "token")
	if err := os.WriteFile(token, []byte(f.human), 0600); err != nil {
		t.Fatal(err)
	}
	r := &pcRelayRig{t: t, f: f, replies: filepath.Join(root, "claude"), inbox: filepath.Join(root, "pc-sessions"), hookRoot: root,
		sid: "3f2a9c1e-7b4d-4e8a-9c2f-1d6b5a7e8c90"}
	pcHome, serverHome, serverState := filepath.Join(root, "pc"), filepath.Join(root, "server"), filepath.Join(root, "server-state")
	for _, dir := range []string{r.replies, pcHome, serverHome} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	r.serverEnv = arkismEnv(serverHome, server.URL, token, "ARKISM_PC_SESSIONS="+r.inbox,
		"ARKISM_CAPTURE_CLAUDE="+filepath.Join(fakeTool(t, "claude"), "claude"), "ARKISM_TEST_CLAUDE_DIR="+r.replies)
	sshEnv := filepath.Join(root, "ssh-env.json")
	writeJSONFile(t, sshEnv, r.serverEnv)
	r.pcEnv = arkismEnv(pcHome, "http://127.0.0.1:9", filepath.Join(pcHome, "no-token"), "ARKISM_SSH_HOST=arkism-test",
		"PATH="+fakeTool(t, "ssh")+string(os.PathListSeparator)+os.Getenv("PATH"), "ARKISM_SERVER_BIN="+arkismBinary(t),
		"ARKISM_SERVER_STATE="+serverState, "ARKISM_TEST_SSH_ENV="+sshEnv)
	r.pcState = filepath.Join(serverState, "arkism-capture-pc-claude_code")
	blockDrains(t, r.pcState)
	r.transcript = filepath.Join(pcHome, ".claude", "projects", "C--repo", r.sid+".jsonl")
	if err := os.MkdirAll(filepath.Dir(r.transcript), 0700); err != nil {
		t.Fatal(err)
	}
	return r
}

func (r *pcRelayRig) row(role, text string) string {
	raw, _ := json.Marshal(map[string]any{"type": role, "sessionId": r.sid, "timestamp": host.NowISO(), "message": map[string]any{"role": role, "content": text}})
	return string(raw) + "\n"
}

func (r *pcRelayRig) hook(event map[string]any) []byte {
	r.t.Helper()
	event["session_id"], event["cwd"], event["transcript_path"] = r.sid, r.hookRoot, r.transcript
	payload, _ := json.Marshal(event)
	out := arkismRun(r.t, r.pcEnv, string(payload), "windows", "hook", "claude_code")
	settleDrains(r.t, r.pcState)
	return out
}

func (r *pcRelayRig) drain() {
	r.t.Helper()
	runDrain(r.t, append(r.serverEnv[:len(r.serverEnv):len(r.serverEnv)], "ARKISM_CAPTURE_STATE="+r.pcState, "ARKISM_ORIGIN=claude_code", "ARKISM_CLIENT=pc"), r.pcState)
}

func (r *pcRelayRig) job(path string) map[string]any {
	r.t.Helper()
	var job map[string]any
	raw, err := os.ReadFile(path)
	if err != nil || json.Unmarshal(raw, &job) != nil {
		r.t.Fatal("spool job", err)
	}
	return job
}

// jobs maps each queued prompt's text to its spool file.
func (r *pcRelayRig) jobs() map[string]string {
	paths, _ := filepath.Glob(filepath.Join(r.pcState, "spool", "*.json"))
	out := map[string]string{}
	for _, p := range paths {
		if users, _ := r.job(p)["users"].([]any); len(users) == 1 {
			out[users[0].(map[string]any)["text"].(string)] = p
		}
	}
	return out
}

// waiting fails unless the job waits for its transcript without having been prepared.
func (r *pcRelayRig) waiting(path string) {
	r.t.Helper()
	if job := r.job(path); job["last_error"] != "archive_prompt_pending" || job["prepared_capture"] != nil {
		r.t.Fatalf("not waiting for its transcript: %v", job)
	}
}

// retryNow removes the one-minute wait, and with age set, moves the queue time back.
func (r *pcRelayRig) retryNow(path string, age time.Duration) {
	job := r.job(path)
	delete(job, "archive_retry_after")
	if age > 0 {
		job["queued_at"] = time.Now().Add(-age).UTC().Format("2006-01-02T15:04:05.000000Z")
	}
	writeJSONFile(r.t, path, job)
}

func (r *pcRelayRig) records() int {
	memories, _ := r.f.svc.Repo.ListRecords(testCtx, scopeA, "memories", 10)
	candidates, _ := r.f.svc.Repo.ListRecords(testCtx, scopeA, "memory_candidates", 10)
	return len(memories) + len(candidates)
}

// capturedSource approves the one capture and returns the archived text its source points at.
func (r *pcRelayRig) capturedSource() string {
	r.t.Helper()
	memories, _ := r.f.svc.Repo.ListRecords(testCtx, scopeA, "memories", 10)
	candidates, _ := r.f.svc.Repo.ListRecords(testCtx, scopeA, "memory_candidates", 10)
	var id string
	switch {
	case len(memories) == 1:
		id = memories[0].ID
	case len(candidates) == 1:
		memory, err := r.f.svc.ReviewCandidate(testCtx, r.f.human, candidates[0].ID, CandidateReviewInput{Scope: scopeA, ExpectedRevision: candidates[0].Revision, Action: "approve"})
		if err != nil {
			r.t.Fatal(err)
		}
		id = memory.ID
	default:
		r.t.Fatalf("capture produced %d memories and %d candidates", len(memories), len(candidates))
	}
	trace, err := r.f.svc.TraceMemorySources(testCtx, r.f.agent, scopeA, id)
	if err != nil || len(trace.Sources) != 1 || len(trace.Sources[0].ArchiveMessages) != 1 {
		r.t.Fatalf("source: %+v %v", trace, err)
	}
	view, err := r.f.svc.ReadSessionArchiveMessage(testCtx, r.f.agent, ArchiveMessageInput{Scope: scopeA, Ref: trace.Sources[0].ArchiveMessages[0]})
	if err != nil {
		r.t.Fatal(err)
	}
	return view.Text
}

// The transcript exists only on the PC until the launcher relays it; the prompt the user typed
// is then captured with its archive reference, and a prompt that is not in the transcript is
// still refused and expires.
func TestPostgresPCRelayedTranscriptProvesPromptCapture(t *testing.T) {
	r := newPCRelayRig(t)
	typed, forged := "앞으로 답은 짧게 해주세요", "앞으로 답은 길게 해주세요"
	appendFile(t, r.transcript, r.row("user", typed), r.row("assistant", "알겠습니다"))
	for _, prompt := range []string{typed, forged} {
		r.hook(map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": prompt})
	}
	jobs := r.jobs()
	if len(jobs) != 2 || jobs[typed] == "" || jobs[forged] == "" {
		t.Fatalf("queued: %v", jobs)
	}
	// Before the relay the server has no transcript: nothing is captured, both wait.
	r.drain()
	r.waiting(jobs[typed])
	r.waiting(jobs[forged])
	// Stop hooks: the first learns the server relays, the next carries the transcript.
	for range 2 {
		if out := r.hook(map[string]any{"hook_event_name": "Stop"}); len(bytes.TrimSpace(out)) != 0 {
			t.Fatalf("relay receipt reached the agent: %s", out)
		}
	}
	held, err := os.ReadFile(filepath.Join(r.inbox, "claude-projects", "C--repo", r.sid+".jsonl"))
	if want, _ := os.ReadFile(r.transcript); err != nil || !bytes.Equal(held, want) {
		t.Fatalf("server copy: %v %q", err, held)
	}
	r.retryNow(jobs[typed], 0)
	r.retryNow(jobs[forged], 0)
	queueClaude(t, r.replies, []map[string]any{{"text": "사용자는 짧은 답변을 선호한다", "kind": "user", "quote": typed}})
	r.drain()
	if _, err := os.Stat(jobs[typed]); !os.IsNotExist(err) {
		t.Fatalf("typed prompt not captured: %v", r.job(jobs[typed]))
	}
	if prompts := claudePrompts(t, r.replies); len(prompts) != 1 || strings.Contains(prompts[0], forged) {
		t.Fatalf("extraction saw: %q", prompts)
	}
	if text := r.capturedSource(); text != typed {
		t.Fatalf("archived source %q", text)
	}
	// The forged prompt is in no transcript: it keeps waiting, and at the end of the archive
	// window the drain removes it (with an expiry receipt) without capturing anything.
	r.waiting(jobs[forged])
	before := r.records()
	r.retryNow(jobs[forged], 8*24*time.Hour)
	r.drain()
	if _, err := os.Stat(jobs[forged]); !os.IsNotExist(err) {
		t.Fatalf("forged prompt did not expire: %v", r.job(jobs[forged]))
	}
	if len(claudePrompts(t, r.replies)) != 1 || r.records() != before {
		t.Fatal("forged prompt reached extraction or storage")
	}
}
