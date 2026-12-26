package capture

import (
	"bufio"
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"

	sqlite "github.com/ncruces/go-sqlite3"

	"github.com/FelixBaek/arkism/internal/host"
)

// Hermes Agent keeps its conversations in state.db of its home folder. It is only ever read, and columns are looked
// up by name: Hermes promises no fixed schema, and older versions lack some of them.

func hermesDB() string { return filepath.Join(host.HermesHome(host.Home), "state.db") }

func hermesOpen() (*sqlite.Conn, error) {
	path := hermesDB()
	if !filepath.IsAbs(path) || strings.HasPrefix(filepath.VolumeName(path), `\`) || !isFile(path) || !resolved(path) {
		return nil, os.ErrNotExist
	}
	return openRO(path)
}

func hermesRow(cols []string, vals []any) map[string]any {
	row := make(map[string]any, len(cols))
	for i, c := range cols {
		row[c] = vals[i]
	}
	return row
}

// hermesSession is the row of exactly this conversation, nil when there is none or it cannot be read within a second.
func hermesSession(id string) map[string]any {
	return hermesOne("SELECT * FROM sessions WHERE id=?", id)
}

// hermesNotice reports that Hermes marked the conversation's last user message, with exactly this text, as its own.
func hermesNotice(sid, text string) bool {
	row := hermesOne("SELECT * FROM messages WHERE session_id=? AND role='user' ORDER BY id DESC LIMIT 1", sid)
	return row != nil && !hermesKindTyped(row) && strings.TrimSpace(hermesText(row["content"])) == strings.TrimSpace(text)
}

func hermesOne(query, id string) (row map[string]any) {
	db, err := hermesOpen()
	if err != nil {
		return nil
	}
	defer db.Close()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	db.SetInterrupt(ctx)
	if eachRow(db, query, []any{id}, func(cols []string, vals []any) error {
		row = hermesRow(cols, vals)
		return nil
	}) != nil {
		return nil
	}
	return row
}

// hermesLocal reports a conversation held on this computer (app, CLI, TUI). One that came from a messenger or went
// on in one, a scheduled run and a subagent's are not. created_source says where a "local" one was opened.
func hermesLocal(row map[string]any) bool {
	here := func(v any) bool {
		s := sstr(v)
		return s == "local" || s == "gui" || slices.Contains(hermesPlatforms, s)
	}
	opened := sstr(row["created_source"])
	return here(row["source"]) && (opened == "" || opened == "unknown" || here(opened))
}

// hermesMessages calls fn with the messages that make up the conversation, in order: without what a rewind took
// back, summaries Hermes wrote of the older part, and words overheard from others in a group.
func hermesMessages(db *sqlite.Conn, sid string, fn func(row map[string]any) error) error {
	return eachRow(db, "SELECT * FROM messages WHERE session_id=? ORDER BY id", []any{sid}, func(cols []string, vals []any) error {
		row := hermesRow(cols, vals)
		active, has := row["active"]
		if has && !truthy(active) && !truthy(row["compacted"]) || truthy(row["_compressed_summary"]) || truthy(row["observed"]) {
			return nil
		}
		return fn(row)
	})
}

// hermesTyped reports a message the person typed.
func hermesTyped(row map[string]any) bool {
	return row["role"] == "user" && hermesKindTyped(row) && hermesPersonText(row["content"]) != ""
}

// hermesKindTyped: Hermes marks its own notices with a display kind.
func hermesKindTyped(row map[string]any) bool {
	kind := sstr(row["display_kind"])
	return kind == "" || kind == "steer"
}

var (
	// hermesPathArgs name a file or a folder in the arguments of Hermes's own tools (an image may be a web address).
	hermesPathArgs = []string{"path", "workdir", "image_url"}
	hermesPatchRE  = regexp.MustCompile(`(?m)^\*\*\* (?:Update|Add|Delete|Move) File: (.+?)(?: -> (.+?))?\s*$`)
	hermesDriveRE  = regexp.MustCompile(`^/(?:(?:cygdrive|mnt)/)?([a-zA-Z])(?:/(.*))?$`) // Git Bash's name of a Windows drive
)

// hermesFolders are the folders that a message's tool calls name. Hermes calls them path and workdir, which the archive's
// rules for excluded folders do not look at, as other programs use these names for anything.
func hermesFolders(calls, cwd string) []any {
	v, err := loads([]byte(calls))
	if err != nil {
		return nil
	}
	found := []any{}
	add := func(p string) {
		if dir := hermesFolder(p, cwd); dir != "" && !slices.Contains(found, any(dir)) {
			found = append(found, dir)
		}
	}
	var walk func(v any)
	walk = func(v any) {
		for _, child := range anyList(v) {
			walk(child)
		}
		args, _ := v.(map[string]any)
		for name, arg := range args {
			text, _ := arg.(string)
			switch {
			case text == "":
				walk(arg)
			case slices.Contains(hermesPathArgs, name):
				add(text)
			case name == "patch":
				for _, m := range hermesPatchRE.FindAllStringSubmatch(text, -1) {
					add(m[1])
					add(m[2])
				}
			case name == "arguments":
				if decoded, err := loads([]byte(text)); err == nil {
					walk(decoded)
				}
			}
		}
	}
	walk(v)
	return found
}

// hermesFolder is the folder a tool's argument names: itself, or for a file the one it is in. "" for no local path.
func hermesFolder(p, cwd string) string {
	if p = strings.TrimSpace(p); p == "" || len(p) > 32<<10 || strings.Contains(p, "://") || strings.HasPrefix(p, "data:") || strings.ContainsRune(p, 0) {
		return ""
	}
	if p == "~" || strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		p = host.Home + p[1:]
	}
	if m := hermesDriveRE.FindStringSubmatch(p); m != nil && (runtime.GOOS == "windows" || windowsCapturePath(cwd)) {
		p = m[1] + ":/" + m[2]
	}
	if !filepath.IsAbs(p) && !windowsCapturePath(p) && !strings.HasPrefix(p, "/") {
		if cwd == "" {
			return ""
		}
		p = cwd + "/" + p
	}
	if isFile(p) {
		return archivePathDir(p)
	}
	return p
}

// hermesKept are the columns of a conversation that go along with it: its title, folder and token counts.
var hermesKept = []string{"id", "title", "source", "created_source", "model", "cwd", "parent_session_id", "started_at", "ended_at", "last_activity_at",
	"api_call_count", "input_tokens", "output_tokens", "reasoning_tokens", "cache_read_tokens", "cache_write_tokens"}

// hermesToolText is how much of one tool's result is kept: a whole result can be many megabytes.
const hermesToolText = 64 << 10

// hermesSnapshot writes one conversation in the archive's line format (a header, then a line per message) and calls
// fn with the temporary file and the time of the last message.
func hermesSnapshot(sid string, fn func(snapshot string, observed float64) error) error {
	db, err := hermesOpen()
	if err != nil {
		return err
	}
	defer db.Close()
	if err := db.Exec("BEGIN"); err != nil {
		return err
	}
	defer func() { _ = db.Exec("ROLLBACK") }() // read-only snapshot: nothing to commit
	var session map[string]any
	if err := eachRow(db, "SELECT * FROM sessions WHERE id=?", []any{sid}, func(cols []string, vals []any) error {
		session = hermesRow(cols, vals)
		return nil
	}); err != nil {
		return err
	}
	if !hermesLocal(session) {
		return runtimeErr("hermes_session_missing")
	}
	temp, err := os.MkdirTemp("", "arkism-session-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(temp)
	target := filepath.Join(temp, "session.jsonl")
	f, err := os.Create(target)
	if err != nil {
		return err
	}
	defer f.Close()
	out := bufio.NewWriter(&archiveBoundedWriter{writer: f, remaining: archiveMaxBytes})
	line := func(v any) error {
		s, err := host.Dumps(v, host.DumpOpts{NoASCII: true})
		if err == nil {
			_, err = out.WriteString(s + "\n")
		}
		return err
	}
	header := host.Obj{}
	for _, name := range hermesKept {
		if v, has := session[name]; has && v != nil {
			header = append(header, host.KV{Key: name, Value: v})
		}
	}
	if err := line(host.Obj{{Key: "session", Value: header}}); err != nil {
		return err
	}
	observed, _ := num(or(session["last_activity_at"], session["started_at"]))
	if err := hermesMessages(db, sid, func(row map[string]any) error {
		at, _ := num(row["timestamp"])
		observed = max(observed, at)
		record := hermesRecord(row, at, sstr(session["cwd"]))
		if record == nil {
			return nil
		}
		return line(record)
	}); err != nil {
		return err
	}
	if err := out.Flush(); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return fn(target, observed)
}

// hermesRecord is one message as an archive line, nil for one without anything to keep. What Hermes wrote in the
// person's place keeps its text under another role; the memories the hook gave are left out.
func hermesRecord(row map[string]any, at float64, cwd string) host.Obj {
	role, text := sstr(row["role"]), hermesText(row["content"])
	switch {
	case hermesTyped(row):
		text = hermesPersonText(row["content"])
	case role == "user":
		role, text = "system", hermesOwn(row["content"])
	case role == "tool":
		text = strings.ToValidUTF8(text[:min(len(text), hermesToolText)], "")
	case role != "user" && role != "assistant":
		return nil
	}
	calls := sstr(row["tool_calls"])
	if text == "" && calls == "" {
		return nil
	}
	message := host.Obj{{Key: "role", Value: role}, {Key: "content", Value: text}}
	if calls != "" {
		message = append(message, host.KV{Key: "tool_calls", Value: calls})
	}
	if name := sstr(row["tool_name"]); name != "" {
		message = append(message, host.KV{Key: "tool_name", Value: name})
	}
	record := host.Obj{{Key: "id", Value: or(row["message_uid"], row["id"])}, {Key: "timestamp", Value: archiveISO(at)}, {Key: "message", Value: message}}
	if dirs := hermesFolders(calls, cwd); len(dirs) > 0 {
		record = append(record, host.KV{Key: "directory", Value: dirs})
	}
	return record
}

// hermesArchiveName is a conversation's file name, on the server and in the archive's identity.
func hermesArchiveName(sid string) string { return sha256Hex([]byte(sid)) + ".jsonl" }

// hermesArchive keeps the conversations the hook saw on this PC, for the built-in Arkism: a server has them sent
// with the end of each turn and collects them itself.
func hermesArchive(client archivePoster) error {
	if capAgentOff("hermes") || captureSkipped("") {
		return nil
	}
	file := filepath.Join(capState, "hermes-archive.json")
	state := host.Obj{}
	if raw, err := os.ReadFile(file); err == nil {
		if v, err := loadsOrdered(raw); err == nil {
			if o, ok := v.(host.Obj); ok {
				state = o
			}
		}
	}
	c := newCollector(client, &state, true)
	for _, mark := range hermesMarks() {
		c.attempt("hermes "+mark.Session, func() error { return c.hermes(mark.Session) })
	}
	if n := c.counts.n["failed"]; n > 0 {
		metric(kv("event", "hermes_archive_failure"), kv("count", n))
	}
	if c.counts.n["committed"] == 0 {
		return nil
	}
	return atomicWrite(file, host.MustDumps(state, host.DumpOpts{}))
}

// hermes uploads one conversation of this computer when it changed since the last time.
func (c *collector) hermes(sid string) error {
	revision, err := hermesRevision(sid)
	if err != nil || revision == nil {
		return err
	}
	name := hermesArchiveName(sid)
	if c.unchanged(archiveIdentity(client(), "hermes", sid, name), revision) {
		return nil
	}
	return hermesSnapshot(sid, func(snapshot string, observed float64) error {
		return c.upload(snapshot, client(), "hermes", sid, name, observed, "jsonl", revision, hermesDB())
	})
}

// hermesRevision changes with a conversation's messages and title; nil when it is not one to keep.
func hermesRevision(sid string) ([]any, error) {
	db, err := hermesOpen()
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	defer db.Close()
	var revision []any
	err = eachRow(db, "SELECT * FROM sessions WHERE id=?", []any{sid}, func(cols []string, vals []any) error {
		if row := hermesRow(cols, vals); hermesLocal(row) {
			revision = []any{str(row["title"]), str(row["cwd"])}
		}
		return nil
	})
	if err != nil || revision == nil {
		return nil, err
	}
	err = eachRow(db, "SELECT COUNT(*), MAX(id) FROM messages WHERE session_id=?", []any{sid}, func(_ []string, vals []any) error {
		revision = append(revision, vals...)
		return nil
	})
	return revision, err
}
