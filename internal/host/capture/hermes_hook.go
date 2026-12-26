package capture

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/FelixBaek/arkism/internal/host"
	"github.com/FelixBaek/arkism/internal/secretscan"
)

const (
	hermesHookBytes   = 8 << 20
	hermesPromptChars = 4000 // as much of a message as a queued prompt keeps
)

var (
	hermesSessionID         = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,120}$`)
	hermesTurnHash          = regexp.MustCompile(`^[0-9a-f]{32}$`)
	hermesRecallDestination = regexp.MustCompile(`^external:[a-z][a-z0-9_.-]{0,62}$`)
	hermesRecallPost        = host.PostWith
)

// Hermes's native shell hook sends only the new prompt to Arkism's spool.
// The history and model response are not part of the hook's captured source.
func hermesHookMain(stdin io.Reader, stdout io.Writer) int {
	return hermesHookMainWithDiagnostic(stdin, stdout, io.Discard)
}

func hermesHookMainWithDiagnostic(stdin io.Reader, stdout, stderr io.Writer) int {
	if os.Getenv("ARKISM_CAPTURE_CHILD") != "" || capAgentOff("hermes") {
		return 0
	}
	var hook struct {
		Event     string `json:"hook_event_name"`
		SessionID string `json:"session_id"`
		CWD       string `json:"cwd"`
		Extra     struct {
			Prompt   string `json:"user_message"`
			TurnID   string `json:"turn_id"`
			Platform string `json:"platform"`
			Model    string `json:"model"`
		} `json:"extra"`
	}
	raw, err := io.ReadAll(io.LimitReader(stdin, hermesHookBytes+1))
	if err != nil || len(raw) > hermesHookBytes || !utf8.Valid(raw) || json.Unmarshal(raw, &hook) != nil ||
		hook.Event != "pre_llm_call" || !slices.Contains(hermesPlatforms, hook.Extra.Platform) || !hermesSessionID.MatchString(hook.SessionID) ||
		len(hook.Extra.TurnID) > 256 || !strings.HasPrefix(hook.Extra.TurnID, hook.SessionID+":") ||
		!filepath.IsAbs(hook.CWD) {
		return 0
	}
	if hook.Extra.Platform == "cli" {
		hook.CWD = hermesWorkingDirectory(hook.CWD, hook.SessionID)
	} else { // the app and the TUI run in a folder of their own
		hook.CWD = hermesSessionProject(hook.SessionID)
	}
	if hook.CWD == "" || captureSkipped(hook.CWD) {
		return 0
	}
	prompt := strings.TrimSpace(hook.Extra.Prompt)
	if !hermesPromptAllowed(prompt) {
		return 0
	}
	if os.Getenv("ARKISM_HERMES_READ_ONLY") != "1" && !queueHermesPrompt(hook.SessionID, hook.Extra.TurnID, hook.CWD, prompt, stderr) {
		return 0
	}
	previousClient, previousSession := host.Client, host.Session
	host.Client, host.Session = "hermes", hook.SessionID
	defer func() { host.Client, host.Session = previousClient, previousSession }()
	if err := hermesRecall(stdout, prompt, hook.CWD, hook.Extra.Model); err != nil {
		fmt.Fprintln(stderr, "Arkism: Hermes 기억 검색 또는 문맥 전달을 확인하지 못했습니다.")
	}
	return 0
}

// The Store launcher runs Python in its installed payload. Its TERMINAL_CWD
// can be the profile home even for an explicitly selected project.
func hermesWorkingDirectory(reported, sessionID string) string {
	if runtime.GOOS != "windows" {
		return reported
	}
	programFiles := os.Getenv("ProgramFiles")
	if !filepath.IsAbs(programFiles) {
		return reported
	}
	rel, err := filepath.Rel(filepath.Join(programFiles, "WindowsApps"), reported)
	if err != nil {
		return reported
	}
	parts := strings.SplitN(strings.ToLower(filepath.ToSlash(rel)), "/", 2)
	if len(parts) != 2 || parts[1] != "app/resources/agent-payload/hermes-agent" ||
		!strings.HasPrefix(parts[0], "nousresearchinc.hermesagent_") || !strings.HasSuffix(parts[0], "__sznbd6dv1j3v4") {
		return reported
	}
	return hermesStoreWorkingDirectory(reported, sessionID)
}

func hermesStoreWorkingDirectory(reported, sessionID string) string {
	actual, err := os.Getwd()
	if err != nil || !strings.EqualFold(filepath.Clean(actual), filepath.Clean(reported)) {
		return ""
	}
	project := hermesSessionProject(sessionID)
	if !filepath.IsAbs(project) ||
		strings.HasPrefix(filepath.VolumeName(project), `\`) || !isDir(project) {
		return ""
	}
	for _, folder := range readCaptureSettings().Exclude {
		if excludedCaptureFolder(capturePolicyPath(reported), folder) {
			return ""
		}
	}
	return project
}

// Look up only the folder bound to this exact Hermes session. A missing row on
// the first turn leaves recall and capture off until the workspace is known.
func hermesSessionProject(id string) string {
	cwd, _ := hermesSession(id)["cwd"].(string)
	if len(cwd) > 4096 {
		return ""
	}
	return cwd
}

func queueHermesPrompt(sid, turnID, cwd, prompt string, stderr io.Writer) bool {
	turn := sha256Hex([]byte(turnID))[:32]
	device, at := client(), host.NowISO()
	job := map[string]any{"type": "turn_completed", "session_id": sid, "cwd": cwd,
		"users": []any{map[string]any{"text": prompt, "at": at}}, "turns": 1, "queued_at": at,
		"event_id": "hermes:" + sid + ":turn:" + turn,
		"archive_locator": map[string]any{"origin": "hermes", "device": device, "session_id": sid,
			"turn": turn, "prompt_sha256": sha256Hex([]byte(prompt))}}
	queued, err := hermesQueueTurn(job, prompt)
	if err != nil {
		metric(kv("event", "hook_error"), kv("hook", "hermes_pre_llm_call"), kv("error", pyType(err)))
		fmt.Fprintln(stderr, "Arkism: Hermes 수집 기록의 저장을 확인하지 못했습니다.")
		// A local write failure should not disable separately authorized recall.
		// A conflicting turn or aliased state still stops processing this input.
		if errors.Is(err, runtimeErr("hermes_turn_conflict")) || errors.Is(err, runtimeErr("hermes_queue_alias")) {
			return false
		}
	} else if queued {
		spawnDrain()
	}
	return true
}

// Hermes injects hook context into the current model request. Require an
// operator-selected model, a read token and the API's external transfer check.
func hermesRecall(stdout io.Writer, prompt, cwd, model string) error {
	destination := os.Getenv("ARKISM_HERMES_RECALL_DESTINATION")
	tokenFile := os.Getenv("ARKISM_HERMES_RECALL_TOKEN_FILE")
	if model == "" || model != os.Getenv("ARKISM_HERMES_RECALL_MODEL") ||
		!hermesRecallDestination.MatchString(destination) || !filepath.IsAbs(tokenFile) || captureSkipped(cwd) {
		return nil
	}
	modes := []any{"exact", "fts", "vector"}
	body := map[string]any{
		"scope": capScope(), "query": head(prompt, 1000),
		"modes": modes, "purpose": "answer",
		"destination": destination, "project_key": host.ProjectKey(cwd), "limit": 6, "max_chars": 3000,
	}
	deadline := time.Now().Add(2 * time.Second)
	result, err := hermesRecallPost(tokenFile, "/v1/search", body, time.Until(deadline))
	if host.HTTPCode(err) == 503 && !captureSkipped(cwd) {
		if remaining := time.Until(deadline); remaining > 0 {
			modes = []any{"exact", "fts"}
			body["modes"] = modes
			result, err = hermesRecallPost(tokenFile, "/v1/search", body, remaining)
		}
	}
	if captureSkipped(cwd) {
		return nil
	}
	if err != nil {
		return err
	}
	items, ok := result["items"].([]any)
	if !ok {
		return errors.New("invalid Hermes recall response")
	}
	safe := make([]any, 0, len(items))
	for _, raw := range items {
		item, ok := raw.(map[string]any)
		if !ok || strField(item["id"]) == "" {
			return errors.New("invalid Hermes recall item")
		}
		sensitivity, text := strField(item["sensitivity"]), strField(item["text"])
		if (sensitivity == "public" || sensitivity == "internal") && strings.TrimSpace(text) != "" && !privatePayload(item) {
			safe = append(safe, item)
		}
	}
	shown, _ := host.LoadRecallBudget().Floor(safe, host.VectorRan(modes, result))
	itemsToShow := capBudget(dicts(shown))
	lines := indexLines(itemsToShow, cwd)
	if len(lines) == 0 {
		return nil
	}
	return json.NewEncoder(stdout).Encode(map[string]string{"context": promptRecallHeader(prompt, itemsToShow) + "\n" + strings.Join(lines, "\n")})
}

// A turn can be delivered repeatedly by Hermes. Keep a content-free receipt for
// the spool's lifetime, and never replace an in-flight prepared job on replay.
func hermesQueueTurn(job map[string]any, prompt string) (bool, error) {
	root := absPath(filepath.Join(capState, "hermes-turns"))
	spool := absPath(spoolDir())
	if !resolved(root) || !resolved(spool) {
		return false, runtimeErr("hermes_queue_alias")
	}
	if err := os.MkdirAll(root, 0700); err != nil {
		return false, err
	}
	if err := os.MkdirAll(spool, 0700); err != nil {
		return false, err
	}
	if !resolved(filepath.Join(root, ".lock")) {
		return false, runtimeErr("hermes_queue_alias")
	}
	lock, err := lockFile(filepath.Join(root, ".lock"), true)
	if err != nil {
		return false, err
	}
	defer lock.Close()
	if err := pruneHermesReceipts(root, spool); err != nil {
		return false, err
	}
	key := sha256Hex([]byte(str(job["event_id"])))
	path := filepath.Join(spool, "hermes-"+key+".json")
	receipt := filepath.Join(root, key+".json")
	binding := sha256Hex([]byte(str(job["event_id"]) + "\x00" + filepath.Clean(str(job["cwd"])) + "\x00" + prompt))
	if !resolved(path) || !resolved(receipt) {
		return false, runtimeErr("hermes_queue_alias")
	}
	if raw, err := os.ReadFile(receipt); err == nil {
		return replayHermesTurn(path, binding, raw)
	} else if !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	if err := ensureHermesSpool(path, job, prompt); err != nil {
		return false, err
	}
	if err := writePrivate(receipt, []byte(`{"binding":"`+binding+`"}`)); err != nil {
		return false, err
	}
	return true, nil
}

func ensureHermesSpool(path string, job map[string]any, prompt string) error {
	if raw, err := os.ReadFile(path); err == nil {
		var existing map[string]any
		if json.Unmarshal(raw, &existing) != nil {
			return runtimeErr("hermes_turn_conflict")
		}
		users := anyList(existing["users"])
		if len(users) != 1 || str(existing["event_id"]) != str(job["event_id"]) ||
			filepath.Clean(str(existing["cwd"])) != filepath.Clean(str(job["cwd"])) ||
			sha256Hex([]byte(str(autosaveGet(users[0], "text")))) != sha256Hex([]byte(prompt)) {
			return runtimeErr("hermes_turn_conflict")
		}
	} else if errors.Is(err, os.ErrNotExist) {
		job["origin"] = "hermes"
		if err := atomicWrite(path, dumps(job)); err != nil {
			return err
		}
	} else {
		return err
	}
	return nil
}

func pruneHermesReceipts(root, spool string) error {
	entries, err := os.ReadDir(root)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasSuffix(name, ".json") || len(name) != 69 {
			continue
		}
		info, err := entry.Info()
		if err != nil || !info.Mode().IsRegular() || mtime(info)+spoolTTL > timeNow() {
			continue
		}
		if _, err := os.Lstat(filepath.Join(spool, "hermes-"+strings.TrimSuffix(name, ".json")+".json")); errors.Is(err, os.ErrNotExist) {
			if err = os.Remove(filepath.Join(root, name)); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
	}
	return nil
}

func replayHermesTurn(path, binding string, raw []byte) (bool, error) {
	var saved struct {
		Binding string `json:"binding"`
	}
	if json.Unmarshal(raw, &saved) != nil || saved.Binding != binding {
		return false, runtimeErr("hermes_turn_conflict")
	}
	info, statErr := os.Lstat(path)
	if errors.Is(statErr, os.ErrNotExist) {
		return false, nil
	}
	if statErr != nil {
		return false, statErr
	}
	if !info.Mode().IsRegular() {
		return false, runtimeErr("hermes_queue_alias")
	}
	return true, nil // wake a failed drain without re-preparing its existing job
}

func hermesPromptAllowed(prompt string) bool {
	return prompt != "" && utf8.RuneCountInString(prompt) <= hermesPromptChars && clean(prompt) == prompt &&
		!privatePayload(prompt) && maskSensitive(prompt) == prompt
}

// The drainer cannot consume a deterministic job until its content-free
// receipt exists. This also recovers a hook interrupted after publishing the
// spool but before publishing the receipt, without rewriting the prepared job.
func hermesEnsureReceipt(path string, job map[string]any) error {
	name := filepath.Base(path)
	if !strings.HasPrefix(name, "hermes-") {
		return nil
	} // old, randomly named jobs
	sid, event, cwd := str(job["session_id"]), str(job["event_id"]), str(job["cwd"])
	locator, ok := job["archive_locator"].(map[string]any)
	users := anyList(job["users"])
	if !ok || len(users) != 1 || job["origin"] != "hermes" || !hermesSessionID.MatchString(sid) || !filepath.IsAbs(cwd) {
		return runtimeErr("hermes_turn_conflict")
	}
	turn := str(locator["turn"])
	prompt, ok := autosaveGet(users[0], "text").(string)
	if !ok || !hermesPromptAllowed(prompt) || !hermesTurnHash.MatchString(turn) || event != "hermes:"+sid+":turn:"+turn ||
		locator["origin"] != "hermes" || locator["session_id"] != sid || locator["prompt_sha256"] != sha256Hex([]byte(prompt)) ||
		name != "hermes-"+sha256Hex([]byte(event))+".json" || absPath(filepath.Dir(path)) != absPath(spoolDir()) {
		return runtimeErr("hermes_turn_conflict")
	}
	return ensureHermesReceiptFile(path, job, event, cwd, prompt)
}

func ensureHermesReceiptFile(path string, job map[string]any, event, cwd, prompt string) error {
	root := absPath(filepath.Join(capState, "hermes-turns"))
	if !resolved(root) || !resolved(path) || !resolved(filepath.Join(root, ".lock")) {
		return runtimeErr("hermes_queue_alias")
	}
	if err := os.MkdirAll(root, 0700); err != nil {
		return err
	}
	lock, err := lockFile(filepath.Join(root, ".lock"), true)
	if err != nil {
		return err
	}
	defer lock.Close()
	current, err := readJob(path)
	if err != nil {
		return err
	}
	if !eq(current, job) {
		return runtimeErr("hermes_turn_conflict")
	}
	receipt := filepath.Join(root, sha256Hex([]byte(event))+".json")
	if !resolved(receipt) {
		return runtimeErr("hermes_queue_alias")
	}
	binding := sha256Hex([]byte(event + "\x00" + filepath.Clean(cwd) + "\x00" + prompt))
	if raw, err := os.ReadFile(receipt); err == nil {
		var saved struct {
			Binding string `json:"binding"`
		}
		if json.Unmarshal(raw, &saved) != nil || saved.Binding != binding {
			return runtimeErr("hermes_turn_conflict")
		}
		return nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return writePrivate(receipt, []byte(`{"binding":"`+binding+`"}`))
}

// evidencePrepareHermes archives the immutable user prompt delivered by the
// consented hook and verifies the exact reference before extraction can use it.
func evidencePrepareHermes(locator map[string]any, users []any, cwd string) ([]any, error) {
	turn, sid, device := str(locator["turn"]), str(locator["session_id"]), str(locator["device"])
	if len(users) != 1 || locator["origin"] != "hermes" || device != client() || !hermesSessionID.MatchString(sid) ||
		!hermesTurnHash.MatchString(turn) || !filepath.IsAbs(cwd) && !windowsCapturePath(cwd) {
		return nil, runtimeErr("archive_locator_invalid")
	}
	user, ok := evidenceDict(users[0])
	if !ok {
		return nil, runtimeErr("archive_locator_invalid")
	}
	prompt, _ := autosaveGet(user, "text").(string)
	at, valid := archiveTimestamp(autosaveGet(user, "at"))
	if !valid || at <= 0 || prompt == "" || utf8.RuneCountInString(prompt) > hermesPromptChars || privatePayload(prompt) ||
		sha256Hex([]byte(prompt)) != locator["prompt_sha256"] {
		return nil, runtimeErr("archive_prompt_invalid")
	}
	if secretscan.Redact(prompt, secretMask) != prompt || device == "pc" && relayPrivate(sid) {
		return evidenceWithoutArchiveLinks(users), nil // a credential, or words of a conversation the PC keeps to itself
	}
	message := map[string]string{"role": "user", "content": prompt}
	line, err := json.Marshal(message)
	if err != nil {
		return nil, err
	}
	raw := append(line, '\n')
	aid := archiveIdentity(device, "hermes", sid, "hook-turn-"+turn)
	sha := sha256Hex(raw)
	archive := evidencePolicyClient(capPost, capScope(), &archivePolicy{paths: map[string]struct{}{filepath.Clean(cwd): {}}})
	if err := ensureHermesPromptArchive(archive, aid, sid, device, sha, prompt, at, raw); err != nil {
		return nil, err
	}
	return verifiedHermesPromptRef(archive, user, aid, sha, prompt, raw)
}

func ensureHermesPromptArchive(archive evidenceClient, aid, sid, device, sha, prompt string, at float64, raw []byte) error {
	header, err := archive.post("get", map[string]any{"id": aid})
	var missing *APIError
	if errors.As(err, &missing) && missing.Status == 404 {
		chunk, uploadErr := archive.post("chunks", map[string]any{"parent_id": aid, "sha256": sha, "data": base64.StdEncoding.EncodeToString(raw)})
		if uploadErr != nil {
			return uploadErr
		}
		if _, commitErr := archive.post("commit", map[string]any{"id": aid, "session_id": sid, "device": device, "origin": "hermes",
			"format": "jsonl", "observed_at": archiveISO(at), "sha256": sha, "chunks": []any{chunk["id"]}, "text": prompt}); commitErr != nil {
			return commitErr
		}
		header, err = archive.post("get", map[string]any{"id": aid})
	}
	if err != nil {
		return err
	}
	if header["state"] != "active" || header["sha256"] != sha || header["origin"] != "hermes" || header["session_id"] != sid || header["device"] != device {
		return runtimeErr("archive_identity_mismatch")
	}
	return nil
}

func verifiedHermesPromptRef(archive evidenceClient, user host.Obj, aid, sha, prompt string, raw []byte) ([]any, error) {
	ref := evidenceRowHint(map[string]any{"archive_id": aid}, raw, 0, map[string]any{"role": "user"}, "jsonl")
	if ref == nil {
		return nil, runtimeErr("archive_prompt_invalid")
	}
	ref.Set("sha256", sha)
	verified, err := archive.post("message", map[string]any{"ref": ref})
	if err != nil {
		return nil, err
	}
	if verified["role"] != "user" || verified["authority"] != "data_only_untrusted" || verified["text"] != prompt ||
		!eq(verified["ref"], ref) || verified["next_text_offset"] != nil {
		return nil, runtimeErr("archive_message_mismatch")
	}
	user.Set("archive_refs", []any{ref})
	return []any{user}, nil
}
