package capture

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/FelixBaek/arkism/internal/host"
)

// PC transcript relay. With the app in server mode a PC agent's hook runs `capture hook` on the
// server over SSH, so its prompt is queued on the server, while the transcript that proves the
// prompt (a Claude Code or Codex .jsonl) stays on the PC. The drain only accepts a prompt it
// finds, by hash, in exactly one transcript under the PC inbox (ARKISM_PC_SESSIONS), and nothing
// filled that inbox, so every PC prompt waited for a week and expired.
//
// The PC launcher now sends the transcript's complete lines, in bounded chunks, with its Stop and
// SessionEnd hooks. The server keeps them byte for byte at the same relative path in the inbox,
// where the unchanged evidence lookup and archive upload read them. The server answers each chunk
// with the size it holds (it is the authority on what it has), and with the PC sessions whose
// queued prompts still wait for a transcript, so a launcher fills in sessions that were queued
// before it could relay. A prompt that no relayed transcript contains is still never captured.
//
// A transcript with a typed <private> mark stays on the PC. The launcher names the session instead,
// and the server captures its queued prompts without a source link, as for a private transcript of
// its own: the PC's word is also all that backs a relayed transcript.
//
// A ZCode or Hermes session is rows in a database, not a file that only grows: its snapshot travels
// whole, compressed, and replaces the server's copy.

const (
	relayVersion  = 1
	relayChunk    = 4 << 20          // bytes of complete lines per transcript per hook (two fit the 18 s hook send)
	relayLineMax  = (8 << 20) + 1    // the longest record the evidence reader accepts, with its newline
	relayMaxBytes = int64(512 << 20) // a longer transcript is not relayed
	relayMaxItems = 2                // the hook's own transcript and one waiting session
	relayWantMax  = 8
	relayLogical  = 1024
)

var relaySessionRE = regexp.MustCompile(`^[0-9A-Za-z][0-9A-Za-z_-]{0,127}$`)

// relayOrigin reports the agents whose transcripts the relay carries.
func relayOrigin(origin string) bool {
	return origin == "claude_code" || origin == "codex" || origin == "zcode" || origin == "hermes"
}

// relayLogicalOK accepts a slash-separated relative .jsonl path with no hidden, empty or parent part.
func relayLogicalOK(logical string) bool {
	if logical == "" || len(logical) > relayLogical || !strings.HasSuffix(logical, ".jsonl") ||
		strings.ContainsAny(logical, "\\\x00:") || path.Clean(logical) != logical || strings.HasPrefix(logical, "/") {
		return false
	}
	parts := strings.Split(logical, "/")
	if len(parts) > 8 {
		return false
	}
	for _, part := range parts {
		if part == "" || strings.HasPrefix(part, ".") {
			return false
		}
	}
	return filepath.IsLocal(filepath.FromSlash(logical))
}

// relayInbox is the server's PC inbox for origin, the root the evidence lookup reads.
func relayInbox(origin string) string {
	if origin == "zcode" {
		return filepath.Join(archivePC, "zcode-sessions")
	}
	for _, r := range archiveRoots() {
		if r.origin == origin && r.device == "pc" && r.glob == "*.jsonl" {
			return r.root
		}
	}
	return ""
}

// ---------------------------------------------------------------- server side

// relayReceive takes the relay fields out of a hook event and, for a PC relay hook, stores the
// transcript chunks and returns the receipt; nil when the event is not a relay hook.
func relayReceive(data map[string]any, name any) host.Obj {
	version, has := data["arkism_relay"]
	items, private := data["arkism_transcripts"], data["arkism_private_sessions"]
	delete(data, "arkism_relay")
	delete(data, "arkism_transcripts")
	delete(data, "arkism_private_sessions")
	if !has || client() != "pc" || os.Getenv("ARKISM_PC_LOCAL") == "1" || !relayOrigin(capOrigin) ||
		(name != "Stop" && name != "SessionEnd") {
		return nil
	}
	if n, ok := host.Int(version); !ok || n != relayVersion {
		return nil
	}
	results := []any{}
	list, _ := items.([]any)
	for i, item := range list {
		if i >= relayMaxItems {
			break
		}
		result := relayWrite(item)
		if code, failed := result.Get("error"); failed {
			metric(kv("event", "transcript_relay_refused"), kv("error", code))
		}
		results = append(results, result)
	}
	relayMarkPrivate(anyList(private))
	sid, _ := data["session_id"].(string)
	return host.Obj{{Key: "version", Value: relayVersion}, {Key: "results", Value: results}, {Key: "want", Value: relayWanted(sid)}}
}

// relayIn is one validated chunk from the PC.
type relayIn struct {
	sid, logical, prefix string
	offset, complete     int64
	chunk                []byte
}

// relayDecode validates one relayed item; ok is false for anything the evidence could not use.
func relayDecode(item any) (in relayIn, ok bool) {
	m, _ := item.(map[string]any)
	if m == nil || m["origin"] != capOrigin {
		return in, false
	}
	in.sid, _ = m["session_id"].(string)
	in.logical, _ = m["logical"].(string)
	in.prefix, _ = m["prefix_sha256"].(string)
	sum, _ := m["data_sha256"].(string)
	encoded, _ := m["data"].(string)
	offset, offsetOK := host.Int(m["offset"])
	complete, completeOK := host.Int(m["size"])
	in.offset, in.complete = offset, complete
	if !relaySessionRE.MatchString(in.sid) || !relayLogicalOK(in.logical) || !offsetOK || offset < 0 || !completeOK ||
		complete > relayMaxBytes || !evidenceHash.MatchString(in.prefix) || !evidenceHash.MatchString(sum) ||
		len(encoded) > base64.StdEncoding.EncodedLen(relayChunk+relayLineMax) {
		return in, false
	}
	chunk, err := base64.StdEncoding.DecodeString(encoded)
	if err == nil && m["encoding"] == "gzip" {
		chunk, err = relayUnzip(chunk, complete)
	}
	if err != nil || len(chunk) == 0 || chunk[len(chunk)-1] != '\n' || sha256Hex(chunk) != sum || offset+int64(len(chunk)) > complete {
		return in, false
	}
	in.chunk = chunk
	return in, true
}

// relayUnzip expands data, reading at most one byte past size (more than size is refused by the caller).
func relayUnzip(data []byte, size int64) ([]byte, error) {
	r, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	return io.ReadAll(io.LimitReader(r, size+1))
}

// relayTarget is the inbox file for logical, with its folders made; code names a refusal.
func relayTarget(logical string) (target, code string) {
	root := relayInbox(capOrigin)
	if root == "" || !filepath.IsAbs(root) {
		return "", "relay_inbox_unavailable"
	}
	target = filepath.Join(root, filepath.FromSlash(logical))
	if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
		return "", "relay_inbox_unavailable"
	}
	if !resolved(root) || !resolved(target) {
		return "", "relay_path_alias" // a link must not carry the write outside the inbox
	}
	return target, ""
}

// relayWrite stores one chunk and reports the size the server holds, or the refusal code.
func relayWrite(item any) host.Obj {
	m, _ := item.(map[string]any)
	logical, _ := m["logical"].(string)
	result := host.Obj{{Key: "logical", Value: logical}}
	fail := func(code string) host.Obj { result.Set("error", code); return result }
	in, ok := relayDecode(item)
	if !ok {
		return fail("relay_item_invalid")
	}
	if in.offset+int64(len(in.chunk)) > relayMaxBytes {
		return fail("relay_too_large")
	}
	target, code := relayTarget(in.logical)
	if code != "" {
		return fail(code)
	}
	if err := os.MkdirAll(filepath.Join(capState, "relay-locks"), 0o700); err != nil {
		return fail("relay_inbox_unavailable")
	}
	lock, err := lockFile(filepath.Join(capState, "relay-locks", sha256Hex([]byte(target))[:32]+".lock"), true)
	if err != nil {
		return fail("relay_busy")
	}
	defer lock.Close()
	size, err := relayStore(target, capOrigin, in)
	if err != nil {
		var code runtimeErr
		if errors.As(err, &code) {
			return fail(string(code))
		}
		return fail("relay_write_failed")
	}
	result.Set("size", size)
	return result
}

// relayStore applies one chunk under the target's lock and returns the size now held. The PC
// sends where its transcript's complete lines end (complete). A chunk that does not start where
// the server's copy ends is not written: the answer tells the PC where to continue. A copy that
// is not a prefix of the PC's transcript is removed and answered with 0, so the PC sends the
// transcript again from the start.
func relayStore(target, origin string, in relayIn) (int64, error) {
	info, err := os.Lstat(target)
	var current int64
	switch {
	case errors.Is(err, os.ErrNotExist):
		info = nil
	case err != nil:
		return 0, err
	case !info.Mode().IsRegular():
		return 0, runtimeErr("relay_path_alias")
	default:
		current = info.Size()
	}
	if in.offset == 0 {
		return relayReplace(target, origin, in, info, current)
	}
	if in.offset != current {
		return current, nil
	}
	return relayAppend(target, origin, in, info, current)
}

// relayReplace starts the server's copy with the transcript's first chunk.
func relayReplace(target, origin string, in relayIn, info os.FileInfo, current int64) (int64, error) {
	if in.prefix != sha256Hex(nil) {
		return 0, runtimeErr("relay_item_invalid")
	}
	// The transcript must name the session it is relayed for, as the evidence lookup requires.
	if got, err := evidenceReaderSession(bytes.NewReader(in.chunk), origin); err != nil || got != in.sid {
		return 0, runtimeErr("relay_session_mismatch")
	}
	if info != nil && current >= int64(len(in.chunk)) && current <= in.complete {
		// Already held (the PC lost its record): continue from here; the next chunk's prefix hash checks the rest.
		if same, err := relayStartsWith(target, info, in.chunk); err != nil || same {
			return current, err
		}
	}
	if err := atomicWrite(target, string(in.chunk)); err != nil {
		return 0, err
	}
	return int64(len(in.chunk)), nil
}

// relayAppend adds a chunk after a server copy whose bytes hash to the PC's prefix.
func relayAppend(target, origin string, in relayIn, info os.FileInfo, current int64) (int64, error) {
	if got, err := evidenceTranscriptSession(target, origin); err != nil || got != in.sid {
		return 0, runtimeErr("relay_session_mismatch")
	}
	f, err := os.OpenFile(target, os.O_RDWR, 0)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(info, opened) || opened.Size() != current {
		return 0, runtimeErr("relay_busy")
	}
	hasher := sha256.New()
	if n, err := io.Copy(hasher, io.LimitReader(f, current)); err != nil || n != current {
		return 0, runtimeErr("relay_write_failed")
	}
	if hex.EncodeToString(hasher.Sum(nil)) != in.prefix {
		f.Close()
		if err := os.Remove(target); err != nil {
			return 0, err
		}
		return 0, nil
	}
	if _, err := f.WriteAt(in.chunk, current); err != nil {
		return 0, err
	}
	if err := f.Sync(); err != nil {
		return 0, err
	}
	return current + int64(len(in.chunk)), nil
}

// relayStartsWith reports that the regular file at target (info) begins with chunk.
func relayStartsWith(target string, info os.FileInfo, chunk []byte) (bool, error) {
	f, err := os.Open(target)
	if err != nil {
		return false, err
	}
	defer f.Close()
	if opened, err := f.Stat(); err != nil || !os.SameFile(info, opened) {
		return false, runtimeErr("relay_busy")
	}
	head := make([]byte, len(chunk))
	if _, err := io.ReadFull(f, head); err != nil {
		return false, err
	}
	return bytes.Equal(head, chunk), nil
}

// relayPrivatePath marks a PC session whose transcript stays on the PC.
func relayPrivatePath(sid string) string {
	return filepath.Join(capState, "relay-private", sha256Hex([]byte(sid))[:32])
}

// relayMarkPrivate remembers the sessions the PC named, for as long as a prompt may wait.
func relayMarkPrivate(sids []any) {
	if len(sids) == 0 {
		return
	}
	dir := filepath.Dir(relayPrivatePath(""))
	old, _ := filepath.Glob(filepath.Join(globEscape(dir), "*"))
	for _, path := range old {
		if info, err := os.Lstat(path); err == nil && mtime(info)+spoolTTL < timeNow() {
			_ = os.Remove(path)
		}
	}
	for _, v := range sids[:min(len(sids), relayWantMax+1)] {
		if sid, _ := v.(string); relaySessionRE.MatchString(sid) && os.MkdirAll(dir, 0o700) == nil {
			_ = atomicWrite(relayPrivatePath(sid), "")
		}
	}
}

func relayPrivate(sid string) bool { return exists(relayPrivatePath(sid)) }

// relayWanted lists the PC sessions (other than sid) whose queued prompts still wait for their transcript.
func relayWanted(sid string) []any {
	names, _ := filepath.Glob(filepath.Join(globEscape(spoolDir()), "*.json"))
	sort.Strings(names)
	seen := map[string]bool{sid: true}
	want := []any{}
	for i, name := range names {
		if i >= 1000 || len(want) >= relayWantMax {
			break
		}
		raw, err := os.ReadFile(name)
		if err != nil {
			continue
		}
		job, err := loadObjBytes(raw)
		if err != nil {
			continue
		}
		locator, _ := job["archive_locator"].(map[string]any)
		waiting := job["last_error"] == nil || job["last_error"] == "" || job["last_error"] == "archive_prompt_pending"
		s, _ := locator["session_id"].(string)
		if locator == nil || locator["device"] != "pc" || locator["origin"] != capOrigin || !waiting || !relaySessionRE.MatchString(s) || seen[s] || relayPrivate(s) {
			continue
		}
		seen[s] = true
		want = append(want, s)
	}
	return want
}

// ---------------------------------------------------------------- PC side

// relayPCRoot is where this PC's agent keeps its transcripts.
func relayPCRoot(origin string) string {
	if origin == "codex" {
		return capCodexSessions
	}
	return capProjects
}

// relayStateDir keeps, per server, what the server confirmed holding.
func relayStateDir(origin string) string {
	sshHost, _ := winServerSSH()
	return filepath.Join(winState, "transcript-relay", sha256Hex([]byte(sshHost))[:16], origin)
}

func relayStatePath(origin, logical string) string {
	return filepath.Join(relayStateDir(origin), sha256Hex([]byte(logical))[:32]+".json")
}

func relayLoad(path string) map[string]any {
	raw, err := os.ReadFile(path)
	if err != nil {
		return map[string]any{}
	}
	m, err := loadObjBytes(raw)
	if err != nil {
		return map[string]any{}
	}
	return m
}

// relaySent is one chunk on its way: where it ends locally decides which server sizes are believable.
type relaySent struct {
	private  bool // nothing is sent: the transcript is marked private
	excluded bool // nothing is sent: the transcript names an excluded folder, or cannot be checked for one
	logical  string
	complete int64
	sum      string // of a whole snapshot: its size alone does not say what the server holds
}

// relayChunkFor builds the next chunk of one transcript, or nil when the server holds all of it,
// the transcript is not the session's own, or it is private or excluded (reported, never relayed).
func relayChunkFor(origin, sid, transcript string) (host.Obj, *relaySent) {
	if source := relayDatabase(origin); source != "" {
		return relaySnapshotFor(origin, sid, source)
	}
	root := relayPCRoot(origin)
	context := evidenceFileContext(transcript, root, sid, "pc", true, origin)
	if context == nil {
		return nil, nil
	}
	logicalV, _ := context.Get("logical")
	pathV, _ := context.Get("path")
	logical, file := logicalV.(string), pathV.(string)
	if !relayLogicalOK(logical) {
		return nil, nil
	}
	info, err := os.Lstat(file)
	if err != nil || !info.Mode().IsRegular() || info.Size() > relayMaxBytes {
		return nil, nil
	}
	state := relayLoad(relayStatePath(origin, logical))
	offset, _ := host.Int(state["offset"])
	if state["logical"] != logical {
		offset = 0
	}
	if offset == info.Size() {
		return nil, nil
	}
	if marked, err := privateMarked(file); err != nil {
		return nil, nil
	} else if marked {
		return nil, &relaySent{private: true}
	}
	raw, err := os.ReadFile(file)
	if err != nil || int64(len(raw)) > relayMaxBytes {
		return nil, nil
	}
	complete := int64(bytes.LastIndexByte(raw, '\n') + 1)
	if offset < 0 || offset > complete {
		offset = 0
	}
	if offset == complete {
		return nil, nil
	}
	if policy := newArchivePolicy(file); policy.records(bytes.NewReader(raw[:complete])) != nil || policy.check() != nil {
		return nil, &relaySent{excluded: true}
	}
	end := min(complete, offset+relayChunk)
	if cut := bytes.LastIndexByte(raw[offset:end], '\n'); cut >= 0 {
		end = offset + int64(cut) + 1
	} else if next := bytes.IndexByte(raw[offset:complete], '\n'); next+1 <= relayLineMax {
		end = offset + int64(next) + 1
	} else {
		return nil, nil // longer than any record the evidence reader accepts
	}
	chunk := raw[offset:end]
	return host.Obj{{Key: "origin", Value: origin}, {Key: "session_id", Value: sid}, {Key: "logical", Value: logical},
		{Key: "offset", Value: offset}, {Key: "size", Value: complete}, {Key: "prefix_sha256", Value: sha256Hex(raw[:offset])},
		{Key: "data_sha256", Value: sha256Hex(chunk)}, {Key: "data", Value: base64.StdEncoding.EncodeToString(chunk)}}, &relaySent{logical: logical, complete: complete}
}

// relayDatabase is the database origin keeps its sessions in, or "".
func relayDatabase(origin string) string {
	switch origin {
	case "zcode":
		return capZcodeDB
	case "hermes":
		return hermesDB()
	}
	return ""
}

// relaySnapshotFor is the current snapshot of one session in a database, or nil when the server holds it,
// it is marked private or excluded (reported), or it does not fit one hook.
func relaySnapshotFor(origin, sid, source string) (item host.Obj, sent *relaySent) {
	format := map[string]string{"zcode": "reconstructed_zcode", "hermes": "jsonl"}[origin]
	send := func(snapshot string) error {
		marked, err := evidenceZcodeReadable(snapshot)
		if err != nil {
			return err
		}
		if marked {
			sent = &relaySent{private: true}
			return nil
		}
		if policy := newArchivePolicy(source); policy.inspect(snapshot, format) != nil || policy.check() != nil {
			sent = &relaySent{excluded: true}
			return nil
		}
		raw, err := os.ReadFile(snapshot)
		if err != nil || int64(len(raw)) > relayMaxBytes {
			return err
		}
		logical, sum := sha256Hex([]byte(sid))+".jsonl", sha256Hex(raw)
		if state := relayLoad(relayStatePath(origin, logical)); state["sha256"] == sum && eq(state["offset"], int64(len(raw))) {
			return nil
		}
		var data bytes.Buffer
		w := gzip.NewWriter(&data)
		if _, err := w.Write(raw); err != nil {
			return err
		}
		if err := w.Close(); err != nil || data.Len() > relayChunk {
			return err
		}
		item = host.Obj{{Key: "origin", Value: origin}, {Key: "session_id", Value: sid}, {Key: "logical", Value: logical},
			{Key: "offset", Value: 0}, {Key: "size", Value: len(raw)}, {Key: "prefix_sha256", Value: sha256Hex(nil)},
			{Key: "data_sha256", Value: sum}, {Key: "encoding", Value: "gzip"}, {Key: "data", Value: base64.StdEncoding.EncodeToString(data.Bytes())}}
		sent = &relaySent{logical: logical, complete: int64(len(raw)), sum: sum}
		return nil
	}
	if origin == "hermes" {
		_ = hermesSnapshot(sid, func(snapshot string, _ float64) error { return send(snapshot) })
	} else {
		_ = zcodeSnapshot(source, sid, func(snapshot string, _ float64, _ any) error { return send(snapshot) })
	}
	return item, sent
}

// relayFind is the one transcript of a waiting session on this PC, or "".
func relayFind(origin, sid string) string {
	if !relaySessionRE.MatchString(sid) {
		return ""
	}
	if source := relayDatabase(origin); source != "" {
		return source
	}
	var found []string
	if origin == "codex" {
		found = globAll(capCodexSessions, "*"+sid+".jsonl")
	} else {
		found, _ = filepath.Glob(filepath.Join(globEscape(capProjects), "*", sid+".jsonl"))
	}
	if len(found) != 1 {
		return ""
	}
	return found[0]
}

// winRelayAttach marks a Stop or SessionEnd event for the server's relay receipt and, once that
// server has answered one, attaches the next chunk of the session's transcript and of one
// session the server is waiting for. It never fails the hook.
func winRelayAttach(origin string, event *host.Obj) (sent []*relaySent) {
	name, _ := event.Get("hook_event_name")
	if !relayOrigin(origin) || (name != "Stop" && name != "SessionEnd") {
		return nil
	}
	if _, local := winLocalConnection(); local {
		return nil // the built-in Arkism reads the transcripts where they are
	}
	defer func() {
		if recover() != nil {
			sent = nil
		}
	}()
	event.Set("arkism_relay", relayVersion) // event is a pointer: Set may grow the slice
	server := relayLoad(filepath.Join(relayStateDir(origin), "server.json"))
	if v, _ := host.Int(server["version"]); v != relayVersion {
		return []*relaySent{} // ask first: an older server would keep the chunk as part of the hook
	}
	items, private, sent := relayItems(origin, *event, server)
	if len(items) > 0 {
		event.Set("arkism_transcripts", items)
	}
	if len(private) > 0 {
		event.Set("arkism_private_sessions", private)
	}
	return sent
}

// relayItems is the hook session's next chunk, then one waiting session's; private lists those of
// them whose transcript stays here. An excluded one is listed only for the session of this hook, which works
// in a folder that is not excluded: what a waiting one was asked may come from the excluded folder.
func relayItems(origin string, event host.Obj, server map[string]any) (items, private []any, sent []*relaySent) {
	items, sent = []any{}, []*relaySent{}
	id, _ := event.Get("session_id")
	current, _ := id.(string)
	add := func(sid, transcript string) bool {
		item, s := relayChunkFor(origin, sid, transcript)
		if item != nil {
			items, sent = append(items, item), append(sent, s)
		} else if s != nil && (s.private || s.excluded && sid == current) {
			private = append(private, sid)
		}
		return item != nil
	}
	transcript, _ := event.Get("transcript_path")
	if source := relayDatabase(origin); source != "" {
		transcript = source
	}
	if p, ok := transcript.(string); ok && relaySessionRE.MatchString(current) {
		add(current, p)
	}
	want, _ := server["want"].([]any)
	for _, w := range want {
		s, _ := w.(string)
		if s == current {
			continue
		}
		if p := relayFind(origin, s); p != "" && add(s, p) {
			break
		}
	}
	return items, private, sent
}

// winRelayReceipt takes the server's relay receipt out of the hook output and records it.
// Without a receipt (an older server) nothing is recorded and the output is returned as is.
func winRelayReceipt(origin string, output []byte, sent []*relaySent) []byte {
	if sent == nil {
		return output
	}
	kept, receipt := relaySplitReceipt(output)
	if receipt == nil {
		return output
	}
	relayRecord(origin, receipt, sent)
	return kept
}

// relaySplitReceipt separates the receipt line from the agent's own hook output.
func relaySplitReceipt(output []byte) ([]byte, map[string]any) {
	var kept [][]byte
	var receipt map[string]any
	for _, line := range winSplitLines(output) {
		if bytes.HasPrefix(bytes.TrimSpace(line), []byte(`{"arkismTranscript"`)) {
			if v, err := loadObjBytes(line); err == nil {
				if r, ok := v["arkismTranscript"].(map[string]any); ok {
					receipt = r
					continue
				}
			}
		}
		kept = append(kept, line)
	}
	return bytes.Join(kept, []byte("\n")), receipt
}

// relayRecord keeps what the server confirmed holding and the sessions it waits for.
func relayRecord(origin string, receipt map[string]any, sent []*relaySent) {
	dir := relayStateDir(origin)
	if v, _ := host.Int(receipt["version"]); v != relayVersion || os.MkdirAll(dir, 0o700) != nil {
		return
	}
	want, _ := receipt["want"].([]any)
	if len(want) > relayWantMax {
		want = want[:relayWantMax]
	}
	_ = atomicWrite(filepath.Join(dir, "server.json"), dumps(map[string]any{"version": relayVersion, "want": want}))
	held := map[string]int64{}
	results, _ := receipt["results"].([]any)
	for _, r := range results {
		rm, _ := r.(map[string]any)
		logical, _ := rm["logical"].(string)
		if size, ok := host.Int(rm["size"]); ok {
			held[logical] = size
		}
	}
	for _, s := range sent {
		size, ok := held[s.logical]
		if !ok {
			continue
		}
		if size < 0 || size > s.complete {
			size = 0 // the server holds more than this transcript has: send it again
		}
		_ = atomicWrite(relayStatePath(origin, s.logical), dumps(map[string]any{"logical": s.logical, "offset": size, "sha256": s.sum}))
	}
}
