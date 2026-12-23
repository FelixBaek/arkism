package capture

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/FelixBaek/arkism/internal/host"
)

func TestHermesHookQueuesOnlyConsentableTypedTurns(t *testing.T) {
	oldState, oldOff, oldDrain := capState, capAgentOff, spawnDrain
	t.Cleanup(func() { capState, capAgentOff, spawnDrain = oldState, oldOff, oldDrain })
	capState = t.TempDir()
	capAgentOff = func(string) bool { return false }
	wakes := 0
	spawnDrain = func() { wakes++ }
	t.Setenv("ARKISM_CAPTURE_CHILD", "")
	t.Setenv("ARKISM_CAPTURE_SETTINGS", filepath.Join(capState, "settings.json"))
	working := t.TempDir()
	excluded := t.TempDir()
	if err := os.WriteFile(filepath.Join(excluded, ".arkism-ignore"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	run := func(cwd, platform, turn, text string) {
		t.Helper()
		data := map[string]any{"hook_event_name": "pre_llm_call", "session_id": "s-1", "cwd": cwd,
			"extra": map[string]any{"platform": platform, "turn_id": turn, "user_message": text,
				"conversation_history": []any{"not part of the new typed turn"}}}
		if code := hermesHookMain(strings.NewReader(string(dumps(data))), io.Discard); code != 0 {
			t.Fatalf("hook exit %d", code)
		}
	}
	const text = "앞으로 답은 짧게 해주세요"
	for _, platform := range []string{"", "cron", "subagent", "telegram"} {
		run(working, platform, "s-1:task:turn", text)
	}
	run(excluded, "cli", "s-1:task:turn", text)
	run("relative", "cli", "s-1:task:turn", text)
	run(working, "cli", "other:task:turn", text)
	run(working, "cli", "s-1:task:turn", text+" <private>synthetic</private>")
	run(working, "cli", "s-1:task:turn", text+" person@example.invalid")
	if wakes != 0 {
		t.Fatal("ineligible hooks queued work")
	}
	run(working, "cli", "s-1:task:first", text)
	run(working, "cli", "s-1:task:second", text)
	files, _ := filepath.Glob(filepath.Join(spoolDir(), "*.json"))
	if len(files) != 2 || wakes != 2 {
		t.Fatalf("spool files %d, wakes %d", len(files), wakes)
	}
	seen := map[string]bool{}
	for _, path := range files {
		raw, err := os.ReadFile(path)
		if err != nil || strings.Contains(string(raw), "not part of the new typed turn") {
			t.Fatal("unexpected spool content", err)
		}
		job, err := readJob(path)
		if err != nil || job["origin"] != "hermes" || autosaveGet(anyList(job["users"])[0], "text") != text {
			t.Fatal("Hermes job not preserved", err)
		}
		id := str(job["event_id"])
		if seen[id] || !strings.HasPrefix(id, "hermes:s-1:turn:") {
			t.Fatal("distinct Hermes turns lost their identity")
		}
		seen[id] = true
	}
}

func TestHermesRecallRequiresConfiguredModelAndExternalScope(t *testing.T) {
	dir := t.TempDir()
	token := filepath.Join(dir, "reader")
	t.Setenv("ARKISM_CAPTURE_SETTINGS", filepath.Join(dir, "settings.json"))
	t.Setenv("ARKISM_HERMES_RECALL_MODEL", "configured-model")
	t.Setenv("ARKISM_HERMES_RECALL_DESTINATION", "external:hermes-test")
	t.Setenv("ARKISM_HERMES_RECALL_TOKEN_FILE", token)
	t.Setenv("ARKISM_RECALL_BUDGET", "user=2:1500")
	original := hermesRecallPost
	t.Cleanup(func() { hermesRecallPost = original })
	calls := 0
	hermesRecallPost = func(file, path string, input any, timeout time.Duration) (map[string]any, error) {
		calls++
		body := input.(map[string]any)
		if file != token || path != "/v1/search" || body["destination"] != "external:hermes-test" || body["query"] != "approved release rules" {
			t.Fatalf("unexpected Hermes recall request: %s %v", path, body)
		}
		return map[string]any{"items": []any{
			map[string]any{"id": "public", "text": "Approved release note", "sensitivity": "internal", "kind": "user"},
			map[string]any{"id": "private", "text": "Hidden private text", "sensitivity": "private", "kind": "user"},
			map[string]any{"id": "restricted", "text": "Hidden restricted text", "sensitivity": "restricted", "kind": "user"},
			map[string]any{"id": "unknown", "text": "Hidden unclassified text", "kind": "user"},
		}}, nil
	}
	var out strings.Builder
	hermesRecall(&out, "approved release rules", dir, "different-model")
	t.Setenv("ARKISM_HERMES_RECALL_DESTINATION", "internal")
	hermesRecall(&out, "approved release rules", dir, "configured-model")
	if calls != 0 || out.Len() != 0 {
		t.Fatal("unconfigured model or transfer destination reached search")
	}
	t.Setenv("ARKISM_HERMES_RECALL_DESTINATION", "external:hermes-test")
	hermesRecall(&out, "approved release rules", dir, "configured-model")
	if calls != 1 || !strings.Contains(out.String(), "Approved release note") || strings.Contains(out.String(), "Hidden") {
		t.Fatal("Hermes context did not isolate public approved content")
	}
}

func TestHermesRecallDistinguishesMalformedAndEmptyResults(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("ARKISM_CAPTURE_SETTINGS", filepath.Join(dir, "settings.json"))
	t.Setenv("ARKISM_HERMES_RECALL_MODEL", "model")
	t.Setenv("ARKISM_HERMES_RECALL_DESTINATION", "external:hermes-test")
	t.Setenv("ARKISM_HERMES_RECALL_TOKEN_FILE", filepath.Join(dir, "reader"))
	original := hermesRecallPost
	t.Cleanup(func() { hermesRecallPost = original })
	for _, tc := range []struct {
		items any
		valid bool
	}{
		{nil, false},
		{[]any{map[string]any{"id": "valid", "text": "Approved note", "sensitivity": "public"}, "malformed"}, false},
		{[]any{}, true},
	} {
		hermesRecallPost = func(string, string, any, time.Duration) (map[string]any, error) {
			return map[string]any{"items": tc.items}, nil
		}
		var out strings.Builder
		err := hermesRecall(&out, "approved note", dir, "model")
		if out.Len() != 0 || (err == nil) != tc.valid {
			t.Fatalf("items=%v, output=%q, error=%v", tc.items, out.String(), err)
		}
	}
}

func TestHermesArchiveRechecksExactWorkingDirectory(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("ARKISM_CAPTURE_SETTINGS", filepath.Join(t.TempDir(), "settings.json"))
	if err := os.WriteFile(filepath.Join(dir, ".arkism-ignore"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	const text = "Always check the test result."
	locator := map[string]any{"origin": "hermes", "device": client(), "session_id": "s-1",
		"turn": strings.Repeat("a", 32), "prompt_sha256": sha256Hex([]byte(text))}
	users := []any{map[string]any{"text": text, "at": host.NowISO()}}
	oldPost := capPost
	t.Cleanup(func() { capPost = oldPost })
	capPost = func(string, any, time.Duration) (map[string]any, error) {
		t.Fatal("archive requested after exact working directory was excluded")
		return nil, nil
	}
	if _, err := evidencePrepareHermes(locator, users, dir); err == nil {
		t.Fatal("archive evidence accepted after folder exclusion")
	}
}

func assertArchivedHermesPrompt(t *testing.T, body []byte, prompt string) {
	t.Helper()
	var line map[string]string
	if err := json.Unmarshal(body, &line); err != nil || len(line) != 2 || line["role"] != "user" || line["content"] != prompt {
		t.Fatal("archive must contain the typed turn alone")
	}
}

func TestHermesArchiveVerifiesStoredTurnBeforeReturningEvidence(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("ARKISM_CAPTURE_SETTINGS", filepath.Join(dir, "settings.json"))
	const prompt = "Check the synthetic tulip receipt."
	locator := map[string]any{"origin": "hermes", "device": client(), "session_id": "tulip",
		"turn": strings.Repeat("b", 32), "prompt_sha256": sha256Hex([]byte(prompt))}
	users := []any{map[string]any{"text": prompt, "at": host.NowISO()}}
	oldPost := capPost
	t.Cleanup(func() { capPost = oldPost })
	var header map[string]any
	store := newFakeArchive(t)
	var calls []string
	echo := prompt
	capPost = func(route string, payload any, _ time.Duration) (map[string]any, error) {
		data := payload.(map[string]any)
		endpoint := filepath.Base(route)
		calls = append(calls, endpoint)
		switch endpoint {
		case "get":
			if header == nil {
				return nil, &host.HTTPError{Code: 404}
			}
			return header, nil
		case "chunks", "commit":
			result, err := store.post(endpoint, data)
			if endpoint == "commit" {
				header = data
				header["state"] = "active"
				assertArchivedHermesPrompt(t, store.chunks[str(header["sha256"])], prompt)
			}
			return result, err
		case "message":
			return map[string]any{"ref": data["ref"], "text": echo, "role": "user", "authority": "data_only_untrusted"}, nil
		default:
			t.Fatalf("unexpected endpoint %s", endpoint)
			return nil, nil
		}
	}
	for _, want := range []string{"get,chunks,commit,get,message", "get,message"} {
		calls = nil
		linked, err := evidencePrepareHermes(locator, users, dir)
		if err != nil || len(linked) != 1 || strings.Join(calls, ",") != want {
			t.Fatalf("archive sequence %v: %v", calls, err)
		}
		refs := anyList(autosaveGet(linked[0], "archive_refs"))
		if len(refs) != 1 || autosaveGet(refs[0], "sha256") != str(header["sha256"]) {
			t.Fatal("verified archive reference missing")
		}
	}
	echo = "another turn"
	if linked, err := evidencePrepareHermes(locator, users, dir); err == nil || len(linked) != 0 {
		t.Fatal("accepted an archive that returned a different message")
	}
	header["session_id"] = "different-session"
	if linked, err := evidencePrepareHermes(locator, users, dir); err == nil || len(linked) != 0 {
		t.Fatal("accepted a different session's archive")
	}
}

func TestHermesTurnReplayKeepsPreparedJobAndReceipt(t *testing.T) {
	oldState, oldOff, oldDrain := capState, capAgentOff, spawnDrain
	t.Cleanup(func() { capState, capAgentOff, spawnDrain = oldState, oldOff, oldDrain })
	capState = t.TempDir()
	capAgentOff = func(string) bool { return false }
	wakes := 0
	spawnDrain = func() { wakes++ }
	t.Setenv("ARKISM_CAPTURE_CHILD", "")
	t.Setenv("ARKISM_CAPTURE_SETTINGS", filepath.Join(capState, "settings.json"))
	cwd := t.TempDir()
	call := func(cwd, prompt string) {
		hook := map[string]any{"hook_event_name": "pre_llm_call", "session_id": "s-1", "cwd": cwd,
			"extra": map[string]any{"platform": "cli", "turn_id": "s-1:task:turn", "user_message": prompt}}
		if hermesHookMain(strings.NewReader(dumps(hook)), io.Discard) != 0 {
			t.Fatal("hook failed")
		}
	}
	call(cwd, "Always keep synthetic answers short.")
	files, _ := filepath.Glob(filepath.Join(spoolDir(), "*.json"))
	if len(files) != 1 || wakes != 1 {
		t.Fatalf("initial files=%d wakes=%d", len(files), wakes)
	}
	job, err := readJob(files[0])
	if err != nil {
		t.Fatal(err)
	}
	job["prepared_capture"] = map[string]any{"claims": []any{"prepared synthetic"}}
	if err = atomicWrite(files[0], dumps(job)); err != nil {
		t.Fatal(err)
	}
	prepared, _ := os.ReadFile(files[0])
	call(cwd, "Always keep synthetic answers short.")
	call(cwd, "A different prompt for the same turn.")
	after, _ := os.ReadFile(files[0])
	if string(after) != string(prepared) || wakes != 2 {
		t.Fatal("replay replaced prepared job or failed to wake drain")
	}
	if err = os.Remove(files[0]); err != nil {
		t.Fatal(err)
	}
	call(cwd, "Always keep synthetic answers short.")
	files, _ = filepath.Glob(filepath.Join(spoolDir(), "*.json"))
	if len(files) != 0 || wakes != 2 {
		t.Fatal("completed turn was enqueued again")
	}
	if err = os.WriteFile(filepath.Join(cwd, ".arkism-ignore"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	call(cwd, "Always keep synthetic answers short.")
	if wakes != 2 {
		t.Fatal("excluded folder resumed capture")
	}
}

func TestHermesInterruptedSpoolCannotBeReplacedByAnotherTurn(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "pending.json")
	const prompt = "Inspect the synthetic receipt."
	job := map[string]any{"event_id": "one", "cwd": dir, "users": []any{map[string]any{"text": prompt}}}
	if err := ensureHermesSpool(path, job, prompt); err != nil {
		t.Fatal(err)
	}
	prepared, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := ensureHermesSpool(path, job, prompt); err != nil {
		t.Fatal("recovering identical pending turn", err)
	}
	if err := ensureHermesSpool(path, job, "different"); err == nil {
		t.Fatal("changed turn accepted")
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != string(prepared) {
		t.Fatal("pending turn was overwritten")
	}
	if err := os.WriteFile(path, []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := ensureHermesSpool(path, job, prompt); err == nil {
		t.Fatal("corrupt pending turn reused")
	}
}

func TestHermesPrunesExpiredReceiptsAfterTheirJobHasCleared(t *testing.T) {
	root, spool := t.TempDir(), t.TempDir()
	old := time.Unix(int64(timeNow()-spoolTTL)-10, 0)
	for _, name := range []string{"pending", "completed", "recent"} {
		key := sha256Hex([]byte(name))
		receipt := filepath.Join(root, key+".json")
		if err := os.WriteFile(receipt, []byte("{}"), 0600); err != nil {
			t.Fatal(err)
		}
		if name != "recent" {
			if err := os.Chtimes(receipt, old, old); err != nil {
				t.Fatal(err)
			}
		}
		if name == "pending" {
			if err := os.WriteFile(filepath.Join(spool, "hermes-"+key+".json"), nil, 0600); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := pruneHermesReceipts(root, spool); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]bool{"pending": true, "completed": false, "recent": true} {
		if exists(filepath.Join(root, sha256Hex([]byte(name))+".json")) != want {
			t.Fatalf("incorrect receipt retention for %s", name)
		}
	}
}

func TestHermesDrainRecoversReceiptBeforeProcessing(t *testing.T) {
	capFake(t)
	t.Setenv("ARKISM_CAPTURE_CHILD", "")
	cwd := t.TempDir()
	hook := map[string]any{"hook_event_name": "pre_llm_call", "session_id": "s-1", "cwd": cwd,
		"extra": map[string]any{"platform": "cli", "turn_id": "s-1:task:crash", "user_message": "Always keep synthetic answers short."}}
	invoke := func() {
		if hermesHookMain(strings.NewReader(dumps(hook)), io.Discard) != 0 {
			t.Fatal("hook failed")
		}
	}
	invoke()
	files, _ := filepath.Glob(filepath.Join(spoolDir(), "*.json"))
	if len(files) != 1 {
		t.Fatalf("spool %d", len(files))
	}
	job, err := readJob(files[0])
	if err != nil {
		t.Fatal(err)
	}
	job["prepared_capture"] = map[string]any{"claims": []any{"original prepared"}}
	if err = atomicWrite(files[0], dumps(job)); err != nil {
		t.Fatal(err)
	}
	receipt := filepath.Join(capState, "hermes-turns", sha256Hex([]byte(str(job["event_id"])))+".json")
	if err = os.Remove(receipt); err != nil {
		t.Fatal(err)
	} // hook interrupted after spool publication
	old := processJob
	t.Cleanup(func() { processJob = old })
	calls := 0
	processJob = func(got map[string]any, _ func() error) error {
		calls++
		if _, err := os.Stat(receipt); err != nil {
			t.Fatal("model ran before receipt", err)
		}
		invoke() // retry races the still-in-flight process
		current, err := readJob(files[0])
		if err != nil || !eq(current["prepared_capture"], got["prepared_capture"]) {
			t.Fatal("prepared job changed", err)
		}
		return nil
	}
	if err = drainJob(files[0], func(string) error { t.Fatal("unexpected park"); return nil }, map[string]bool{}); err != nil {
		t.Fatal(err)
	}
	invoke()
	files, _ = filepath.Glob(filepath.Join(spoolDir(), "*.json"))
	if calls != 1 || len(files) != 0 {
		t.Fatalf("calls=%d files=%d", calls, len(files))
	}
}

func TestHermesDrainRejectsConflictingReceiptWithoutProcessing(t *testing.T) {
	capFake(t)
	t.Setenv("ARKISM_CAPTURE_CHILD", "")
	hook := map[string]any{"hook_event_name": "pre_llm_call", "session_id": "s-1", "cwd": t.TempDir(),
		"extra": map[string]any{"platform": "cli", "turn_id": "s-1:task:conflict", "user_message": "Always check synthetic tests."}}
	hermesHookMain(strings.NewReader(dumps(hook)), io.Discard)
	files, _ := filepath.Glob(filepath.Join(spoolDir(), "*.json"))
	if len(files) != 1 {
		t.Fatal("missing job")
	}
	job, err := readJob(files[0])
	if err != nil {
		t.Fatal(err)
	}
	receipt := filepath.Join(capState, "hermes-turns", sha256Hex([]byte(str(job["event_id"])))+".json")
	if err = os.WriteFile(receipt, []byte(`{"binding":"different"}`), 0600); err != nil {
		t.Fatal(err)
	}
	old := processJob
	t.Cleanup(func() { processJob = old })
	processJob = func(map[string]any, func() error) error { t.Fatal("conflicting receipt reached model"); return nil }
	parked := filepath.Join(t.TempDir(), "parked.json")
	if err = drainJob(files[0], func(path string) error { return os.Rename(path, parked) }, map[string]bool{}); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(parked); err != nil {
		t.Fatal("conflicting job not parked", err)
	}
}

func TestHermesReceiptFailureDoesNotBlockFollowingJob(t *testing.T) {
	for _, failure := range []string{"conflict", "transient", "symlink"} {
		t.Run(failure, func(t *testing.T) {
			checkFollowingHermesJob(t, failure)
		})
	}
}

func breakHermesReceipt(t *testing.T, failure, bad, receipt string) {
	t.Helper()
	var err error
	switch failure {
	case "conflict":
		if err = os.WriteFile(receipt, []byte(`{"binding":"wrong"}`), 0600); err != nil {
			t.Fatal(err)
		}
	case "transient":
		lock := filepath.Join(capState, "hermes-turns", ".lock")
		if err = os.Remove(lock); err != nil {
			t.Fatal(err)
		}
		if err = os.Mkdir(lock, 0700); err != nil {
			t.Fatal(err)
		}
	case "symlink":
		if err = os.Remove(bad); err != nil {
			t.Fatal(err)
		}
		if err = os.Symlink(receipt, bad); err != nil {
			t.Skipf("symlink unavailable: %v", err)
		}
	}
}

func checkFollowingHermesJob(t *testing.T, failure string) {
	t.Helper()
	capFake(t)
	t.Setenv("ARKISM_CAPTURE_CHILD", "")
	hook := map[string]any{"hook_event_name": "pre_llm_call", "session_id": "s-1", "cwd": t.TempDir(), "extra": map[string]any{"platform": "cli", "turn_id": "s-1:task:turn", "user_message": "Always check synthetic tests."}}
	hermesHookMain(strings.NewReader(dumps(hook)), io.Discard)
	files, _ := filepath.Glob(filepath.Join(spoolDir(), "*.json"))
	if len(files) != 1 {
		t.Fatal("missing job")
	}
	bad := files[0]
	job, err := readJob(bad)
	if err != nil {
		t.Fatal(err)
	}
	receipt := filepath.Join(capState, "hermes-turns", sha256Hex([]byte(str(job["event_id"])))+".json")
	breakHermesReceipt(t, failure, bad, receipt)
	good := filepath.Join(spoolDir(), "next.json")
	if err = atomicWrite(good, dumps(map[string]any{"queued_at": host.NowISO(), "session_id": "next", "origin": "codex", "event_id": "codex:next", "users": []any{}})); err != nil {
		t.Fatal(err)
	}
	old := processJob
	t.Cleanup(func() { processJob = old })
	calls := 0
	processJob = func(j map[string]any, _ func() error) error {
		if j["session_id"] != "next" {
			t.Fatal("invalid job processed")
		}
		calls++
		return nil
	}
	parked := filepath.Join(t.TempDir(), "parked.json")
	park := func(path string) error { return os.Rename(path, parked) }
	for _, path := range []string{bad, good} {
		if err = drainJob(path, park, map[string]bool{}); err != nil {
			t.Fatal(err)
		}
	}
	if calls != 1 {
		t.Fatalf("following job calls=%d", calls)
	}
	if failure == "transient" {
		if _, err = os.Stat(bad); err != nil {
			t.Fatal("transient job lost", err)
		}
	} else {
		if _, err = os.Lstat(parked); err != nil {
			t.Fatal("invalid job not parked", err)
		}
	}
}

func TestHermesRecallRetries503LexicallyWithinDeadline(t *testing.T) {
	dir := t.TempDir()
	token := filepath.Join(dir, "reader")
	t.Setenv("ARKISM_CAPTURE_SETTINGS", filepath.Join(dir, "settings.json"))
	t.Setenv("ARKISM_HERMES_RECALL_MODEL", "configured-model")
	t.Setenv("ARKISM_HERMES_RECALL_DESTINATION", "external:hermes-test")
	t.Setenv("ARKISM_HERMES_RECALL_TOKEN_FILE", token)
	t.Setenv("ARKISM_RECALL_BUDGET", "user=2:1500")
	original := hermesRecallPost
	t.Cleanup(func() { hermesRecallPost = original })
	calls := 0
	var first map[string]any
	var firstTimeout time.Duration
	hermesRecallPost = func(file, path string, input any, timeout time.Duration) (map[string]any, error) {
		calls++
		body := input.(map[string]any)
		if file != token || path != "/v1/search" || body["destination"] != "external:hermes-test" {
			t.Fatal(file, path, body)
		}
		raw, _ := json.Marshal(body)
		var snapshot map[string]any
		json.Unmarshal(raw, &snapshot)
		if calls == 1 {
			first = snapshot
			firstTimeout = timeout
			if !eq(body["modes"], []any{"exact", "fts", "vector"}) {
				t.Fatal(body)
			}
			time.Sleep(15 * time.Millisecond)
			return nil, &host.HTTPError{Code: 503}
		}
		if calls != 2 || timeout <= 0 || timeout >= firstTimeout || !eq(body["modes"], []any{"exact", "fts"}) {
			t.Fatal(calls, timeout, firstTimeout, body)
		}
		delete(first, "modes")
		delete(snapshot, "modes")
		if !eq(first, snapshot) {
			t.Fatal(first, snapshot)
		}
		return map[string]any{"items": []any{map[string]any{"id": "safe", "text": "Approved release note", "sensitivity": "internal", "kind": "user"}, map[string]any{"id": "hidden", "text": "Hidden private text", "sensitivity": "private", "kind": "user"}}}, nil
	}
	var out strings.Builder
	hermesRecall(&out, "approved release rules", dir, "configured-model")
	if calls != 2 || !strings.Contains(out.String(), "Approved release note") || strings.Contains(out.String(), "Hidden") {
		t.Fatal(calls, out.String())
	}
}

func TestHermesRecallDoesNotRetryOtherErrors(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("ARKISM_CAPTURE_SETTINGS", filepath.Join(dir, "settings"))
	t.Setenv("ARKISM_HERMES_RECALL_MODEL", "model")
	t.Setenv("ARKISM_HERMES_RECALL_DESTINATION", "external:hermes-test")
	t.Setenv("ARKISM_HERMES_RECALL_TOKEN_FILE", filepath.Join(dir, "token"))
	original := hermesRecallPost
	t.Cleanup(func() { hermesRecallPost = original })
	calls := 0
	hermesRecallPost = func(string, string, any, time.Duration) (map[string]any, error) {
		calls++
		return nil, &host.HTTPError{Code: 403}
	}
	var out strings.Builder
	hermesRecall(&out, "approved release rules", dir, "model")
	if calls != 1 || out.Len() != 0 {
		t.Fatal(calls, out.String())
	}
}

func TestHermesQueueFailureReportsNoPrivateData(t *testing.T) {
	capFake(t)
	t.Setenv("ARKISM_CAPTURE_CHILD", "")
	t.Setenv("ARKISM_CAPTURE_SETTINGS", filepath.Join(t.TempDir(), "settings"))
	root := t.TempDir()
	blocked := filepath.Join(root, "hermes-turns")
	if err := os.WriteFile(blocked, []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	capState = root
	t.Setenv("ARKISM_HERMES_RECALL_MODEL", "configured-model")
	t.Setenv("ARKISM_HERMES_RECALL_DESTINATION", "external:hermes-test")
	t.Setenv("ARKISM_HERMES_RECALL_TOKEN_FILE", filepath.Join(root, "reader"))
	t.Setenv("ARKISM_RECALL_BUDGET", "user=2:1500")
	original := hermesRecallPost
	t.Cleanup(func() { hermesRecallPost = original })
	calls := 0
	hermesRecallPost = func(string, string, any, time.Duration) (map[string]any, error) {
		if host.Client != "hermes" || host.Session != "s-1" {
			t.Fatal("recall receipt missing session labels")
		}
		calls++
		return map[string]any{"items": []any{map[string]any{
			"id": "m1", "text": "Approved reminder", "sensitivity": "internal", "kind": "user",
		}}}, nil
	}
	spawnDrain = func() { t.Fatal("capture drain started after failed enqueue") }
	hook := map[string]any{"hook_event_name": "pre_llm_call", "session_id": "s-1", "cwd": root, "extra": map[string]any{"platform": "cli", "turn_id": "s-1:task:one", "model": "configured-model", "user_message": "Always check synthetic tests."}}
	var out, stderr strings.Builder
	code := hermesHookMainWithDiagnostic(strings.NewReader(dumps(hook)), &out, &stderr)
	if code != 0 || calls != 1 || !strings.Contains(out.String(), "Approved reminder") || !strings.Contains(stderr.String(), "저장을 확인하지 못했습니다") {
		t.Fatal(code, out.String(), stderr.String())
	}
	if strings.Contains(stderr.String(), root) || strings.Contains(stderr.String(), "synthetic") || strings.Contains(stderr.String(), "s-1") {
		t.Fatal("diagnostic exposed input", stderr.String())
	}
	hook["extra"].(map[string]any)["user_message"] = "<private>synthetic</private>"
	stderr.Reset()
	out.Reset()
	if code := hermesHookMainWithDiagnostic(strings.NewReader(dumps(hook)), &out, &stderr); code != 0 || stderr.Len() != 0 || out.Len() != 0 || calls != 1 {
		t.Fatal("private turn produced output", code, stderr.String())
	}
	if err := os.Remove(blocked); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(blocked, 0700); err != nil {
		t.Fatal(err)
	}
	key := sha256Hex([]byte("hermes:s-1:turn:" + sha256Hex([]byte("s-1:task:one"))[:32]))
	if err := os.WriteFile(filepath.Join(blocked, key+".json"), []byte(`{"binding":"different"}`), 0600); err != nil {
		t.Fatal(err)
	}
	hook["extra"].(map[string]any)["user_message"] = "Always check synthetic tests."
	if code := hermesHookMainWithDiagnostic(strings.NewReader(dumps(hook)), &out, &stderr); code != 0 || calls != 1 || out.Len() != 0 {
		t.Fatal("turn conflict reached recall", code, calls)
	}
}

func TestHermesArchiveFailureStopsBeforePublishingEvidence(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("ARKISM_CAPTURE_SETTINGS", filepath.Join(dir, "settings.json"))
	old := capPost
	t.Cleanup(func() { capPost = old })
	const prompt = "Check the synthetic birch receipt."
	locator := map[string]any{"origin": "hermes", "session_id": "birch", "device": client(), "turn": strings.Repeat("c", 32), "prompt_sha256": sha256Hex([]byte(prompt))}
	for _, fail := range []string{"get", "chunks", "commit", "message"} {
		t.Run(fail, func(t *testing.T) {
			failed := failHermesArchiveAt(t, fail)
			users := []any{map[string]any{"text": prompt, "at": host.NowISO()}}
			evidence, err := evidencePrepareHermes(locator, users, dir)
			if !*failed || err == nil || len(evidence) != 0 || autosaveGet(users[0], "archive_refs") != nil {
				t.Fatal("unverified evidence after failure at", fail)
			}
		})
	}
}

func failHermesArchiveAt(t *testing.T, fail string) *bool {
	t.Helper()
	var header map[string]any
	failed := false
	capPost = func(route string, input any, _ time.Duration) (map[string]any, error) {
		endpoint := filepath.Base(route)
		if failed {
			t.Fatal("continued after an archive failure")
		}
		if endpoint == fail {
			failed = true
			return nil, &host.HTTPError{Code: 503}
		}
		switch endpoint {
		case "get":
			if header == nil {
				return nil, &host.HTTPError{Code: 404}
			}
			return header, nil
		case "chunks":
			return map[string]any{"id": "test-chunk"}, nil
		case "commit":
			header = input.(map[string]any)
			header["state"] = "active"
			return header, nil
		default:
			t.Fatalf("unexpected endpoint %s", endpoint)
			return nil, nil
		}
	}
	return &failed
}

func TestHermesTurnReachesTheServerFromTheHook(t *testing.T) {
	capFake(t)
	t.Setenv("ARKISM_CAPTURE_CHILD", "")
	capOrigin = "hermes"
	const prompt = "앞으로 커밋 메시지는 항상 영어로 써줘"
	hook := map[string]any{"hook_event_name": "pre_llm_call", "session_id": "s-1", "cwd": t.TempDir(),
		"extra": map[string]any{"platform": "cli", "turn_id": "s-1:task:one", "user_message": prompt}}
	if hermesHookMain(strings.NewReader(dumps(hook)), io.Discard) != 0 {
		t.Fatal("hook failed")
	}
	search = func(string, string, int, float64) ([]any, bool, error) { return nil, true, nil }
	llm = func(string, string, string, time.Duration, string, string) (any, error) {
		return []any{map[string]any{"subject": "commit", "text": "커밋 메시지는 영어로 쓴다.", "kind": "user", "quote": prompt}}, nil
	}
	store := newFakeArchive(t)
	var header, sent map[string]any
	capPost = func(route string, payload any, _ time.Duration) (map[string]any, error) {
		data := mustLoad(t, dumps(payload))
		switch endpoint := filepath.Base(route); endpoint {
		case "get":
			if header == nil {
				return nil, &host.HTTPError{Code: 404}
			}
			return header, nil
		case "chunks", "commit":
			if endpoint == "commit" {
				header = data
				header["state"] = "active"
			}
			return store.post(endpoint, data)
		case "message":
			return map[string]any{"ref": data["ref"], "text": prompt, "role": "user", "authority": "data_only_untrusted"}, nil
		case "capture":
			sent = data
			return mustLoad(t, `{"items": [{"status": "candidate", "reason": "review_required", "candidate_id": "n1"}]}`), nil
		}
		return map[string]any{}, nil
	}
	if err := drain(false); err != nil {
		t.Fatal(err)
	}
	if left, _ := filepath.Glob(filepath.Join(spoolDir(), "*.json")); sent == nil || len(left) != 0 {
		t.Fatal("not captured", left)
	}
	if text := dumps(sent); !strings.HasPrefix(str(field(sent["event"], "id")), "hermes:s-1:turn:") || !strings.Contains(text, str(header["id"])) {
		t.Fatal(text) // the claim must cite the archived turn
	}
}
