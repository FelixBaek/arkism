package capture

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/FelixBaek/arkism/internal/host"
	sqlite "github.com/ncruces/go-sqlite3"
)

// OpenCode and Cursor get the Arkism MCP entry only where their folder exists; the user's own
// servers stay, a second install changes nothing, and disconnecting takes out exactly our entry.
func TestInstOpenCodeAndCursorGetTheMCPServerAndUninstallTakesOnlyItOut(t *testing.T) {
	root := instInstallFixture(t)
	instRun(t, root)
	if exists(filepath.Join(root, ".cursor")) || exists(filepath.Join(root, ".config", "opencode")) {
		t.Fatal("absent agents written")
	}
	oc := filepath.Join(root, ".config", "opencode")
	os.MkdirAll(oc, 0o755)
	ocBefore := `{"$schema": "https://opencode.ai/config.json", "model": "x/y", "mcp": {"mine": {"type": "local", "command": ["npx", "mine"], "enabled": false}}}`
	os.WriteFile(filepath.Join(oc, "opencode.json"), []byte(ocBefore), 0o644)
	os.MkdirAll(filepath.Join(root, ".cursor"), 0o755)
	os.WriteFile(filepath.Join(root, ".cursor", "mcp.json"), []byte(`{"mcpServers": {"mine": {"command": "x"}}}`), 0o644)
	instRun(t, root)
	instRun(t, root)

	client := filepath.Join(root, ".config", "arkism", instClient)
	ocData := instLoad(t, filepath.Join(oc, "opencode.json"))
	servers := ocData["mcp"].(map[string]any)
	if ocData["model"] != "x/y" || len(servers) != 2 || !eq(servers["mine"], map[string]any{"type": "local", "command": []any{"npx", "mine"}, "enabled": false}) ||
		!eq(servers["arkism"], map[string]any{"type": "local", "command": []any{client, "windows", "mcp", "opencode"}, "enabled": true}) {
		t.Fatal(ocData)
	}
	guide, _ := os.ReadFile(filepath.Join(oc, "AGENTS.md"))
	if strings.Count(string(guide), "## 지속 메모리") != 1 || !strings.Contains(string(guide), "`arkism` MCP") || !strings.Contains(string(guide), "새 대화를 시작할 때") {
		t.Fatal(string(guide))
	}
	cursor := instLoad(t, filepath.Join(root, ".cursor", "mcp.json"))["mcpServers"].(map[string]any)
	if len(cursor) != 2 || !eq(cursor["arkism"], map[string]any{"type": "stdio", "command": client, "args": []any{"windows", "mcp", "cursor"}}) {
		t.Fatal(cursor)
	}
	if exists(filepath.Join(root, ".cursor", "hooks.json")) {
		t.Fatal("cursor hooks written")
	}

	if _, _, err := instUninstall(root, filepath.Join(root, "roaming"), filepath.Join(root, "local")); err != nil {
		t.Fatal(err)
	}
	ocAfter := instLoad(t, filepath.Join(oc, "opencode.json"))
	want, _ := loadObjBytes([]byte(ocBefore))
	if !eq(ocAfter, want) {
		t.Fatal(ocAfter)
	}
	if c := instLoad(t, filepath.Join(root, ".cursor", "mcp.json"))["mcpServers"].(map[string]any); len(c) != 1 || c["mine"] == nil {
		t.Fatal(c)
	}
	if exists(filepath.Join(oc, "AGENTS.md")) {
		t.Fatal("opencode guide left")
	}
}

// An agent that was just installed has no settings file yet, or one without any MCP server.
func TestInstOpenCodeAndCursorWithoutServersGetTheMCPServer(t *testing.T) {
	for _, before := range []string{"", "{}", `{"theme": "dark"}`, `{"model":"x/y","theme":"dark"}`} {
		root := instInstallFixture(t)
		for file, key := range map[string]string{filepath.Join(".config", "opencode", "opencode.json"): "mcp", filepath.Join(".cursor", "mcp.json"): "mcpServers"} {
			path := filepath.Join(root, file)
			os.MkdirAll(filepath.Dir(path), 0o755)
			if before != "" {
				os.WriteFile(path, []byte(before), 0o600)
			}
			instRun(t, root)
			data := instLoad(t, path)
			if servers, _ := data[key].(map[string]any); servers["arkism"] == nil || strings.Contains(before, "dark") && data["theme"] != "dark" {
				t.Errorf("%s from %q: %v", file, before, data)
			}
		}
	}
}

// Hermes Agent's config.yaml gets the Arkism entry with every other line and comment kept, a second
// install changes nothing, a layout the editor cannot keep is left alone and named, and
// disconnecting gives back the file as it was.
func TestInstHermesGetsTheMCPServerAndUninstallRestoresTheFile(t *testing.T) {
	for _, format := range []struct{ name, marker, newline string }{
		{"lf", "", "\n"}, {"crlf-with-bom", "\uFEFF", "\r\n"},
	} {
		t.Run(format.name, func(t *testing.T) {
			testInstHermesRoundTrip(t, format.marker, format.newline)
		})
	}
}

func testInstHermesRoundTrip(t *testing.T, marker, newline string) {
	t.Helper()
	root := instInstallFixture(t)
	instRun(t, root)
	hh := host.HermesHome(root)
	if exists(hh) {
		t.Fatal("absent hermes written")
	}
	cfg := filepath.Join(hh, "config.yaml")
	os.MkdirAll(hh, 0o755)
	before := "# mine\nmodel:\n  default: x  # keep\nmcp_servers:\n  web:\n    url: https://example.com/mcp\n"
	before = marker + strings.ReplaceAll(before, "\n", newline)
	os.WriteFile(cfg, []byte(before), 0o644)
	instRun(t, root)
	once, _ := os.ReadFile(cfg)
	instRun(t, root)
	twice, _ := os.ReadFile(cfg)
	servers, err := host.YAMLMCPServers(string(twice))
	client := filepath.Join(root, ".config", "arkism", instClient)
	if err != nil || string(once) != string(twice) || !strings.HasPrefix(string(twice), before) || len(servers) != 2 ||
		servers["arkism"].Def["command"] != client || !eq(servers["arkism"].Def["args"], []any{"windows", "mcp", "hermes"}) {
		t.Fatalf("parse=%v stable=%t prefix=%t servers=%d command=%q want=%q args=%v", err, bytes.Equal(once, twice), strings.HasPrefix(string(twice), before), len(servers), servers["arkism"].Def["command"], client, servers["arkism"].Def["args"])
	}
	if _, _, err := instUninstall(root, filepath.Join(root, "roaming"), filepath.Join(root, "local")); err != nil {
		t.Fatal(err)
	}
	if raw, _ := os.ReadFile(cfg); string(raw) != before {
		t.Fatalf("not restored:\n%s", raw)
	}

	// What the user wrote on our entry stays when the program moved; the program and its arguments are ours.
	mine := "mcp_servers:\n    arkism: # memory\n        # off for now\n        enabled: false\n        command: /old/.config/arkism/arkism\n        args:\n        - windows\n        - mcp\n        - old\n" +
		"        # one project\n        env:\n            ARKISM_PROJECT: p1\n        timeout: 60\n    web:\n        url: https://example.com/mcp\n"
	os.WriteFile(cfg, []byte(mine), 0o644)
	instRun(t, root)
	kept := lfText(t, cfg)
	instRun(t, root)
	servers, err = host.YAMLMCPServers(kept)
	if ours := servers["arkism"].Def; err != nil || lfText(t, cfg) != kept || ours["command"] != client || !eq(ours["args"], []any{"windows", "mcp", "hermes"}) ||
		ours["_enabled"] != false || !eq(ours["env"], map[string]any{"ARKISM_PROJECT": "p1"}) || strings.Contains(kept, "old") {
		t.Fatalf("%v\n%s", err, kept)
	}
	for _, line := range []string{"    arkism: # memory\n", "# off for now\n", "# one project\n", "timeout: 60\n"} {
		if strings.Count(kept, line) != 1 {
			t.Fatalf("%q lost:\n%s", line, kept)
		}
	}

	flow := "mcp_servers: {web: {url: x}}\n"
	os.WriteFile(cfg, []byte(flow), 0o644)
	summary, _, err := instInstall(root, filepath.Join(root, "roaming"), filepath.Join(root, "local"))
	if err != nil {
		t.Fatal(err)
	}
	if skipped, _ := summary.Get("skipped"); !eq(skipped, []any{cfg}) {
		t.Fatal("flow layout accepted", skipped)
	}
	if raw, _ := os.ReadFile(cfg); string(raw) != flow {
		t.Fatal(string(raw))
	}
}

// Hermes gets one hook for each of its two events, asks the person itself and gets its own settings back.
func TestInstHermesHooks(t *testing.T) {
	root := instInstallFixture(t)
	hh := host.HermesHome(root)
	os.MkdirAll(hh, 0o755)
	cfg, allowed := filepath.Join(hh, "config.yaml"), filepath.Join(hh, "shell-hooks-allowlist.json")
	before := "model: x\nhooks:\n  pre_llm_call:\n    - command: ~/mine.sh  # keep\n  output_spill:\n    max: 3\nhooks_auto_accept: false\nmcp_servers: {}\n"
	os.WriteFile(cfg, []byte(before), 0o644)
	want := host.HermesHookCommand(filepath.Join(root, ".config", "arkism", instClient))
	check := func(first string) string {
		t.Helper()
		instRun(t, root)
		text := lfText(t, cfg)
		commands, err := host.YAMLHookCommands(text)
		if err != nil || !eq(anyStrings(commands["pre_llm_call"]), []any{"~/mine.sh", first}) || !eq(anyStrings(commands["post_llm_call"]), []any{want}) {
			t.Fatalf("%v %v\n%s", err, commands, text)
		}
		return text
	}
	once := check(want)
	if check(want) != once || !strings.Contains(once, "hooks_auto_accept: false\n") || !strings.Contains(once, "timeout: 30\n") || exists(allowed) {
		t.Fatalf("not stable, or allowed in the person's name:\n%s", once)
	}
	if got := host.HermesHooksWaiting(hh); len(got) != 2 {
		t.Fatal("nobody allowed them yet", got)
	}
	// Hermes noted one answer; then the person let it ask no more.
	raw, _ := json.Marshal(map[string]any{"approvals": []any{map[string]any{"event": "pre_llm_call", "command": want}, map[string]any{"event": "post_llm_call", "command": "other"}}})
	os.WriteFile(allowed, raw, 0o600)
	if got := host.HermesHooksWaiting(hh); len(got) != 1 || got[0] != "post_llm_call" {
		t.Fatal(got)
	}
	os.WriteFile(cfg, []byte(strings.Replace(once, "hooks_auto_accept: false", "hooks_auto_accept: true", 1)), 0o644)
	if got := host.HermesHooksWaiting(hh); len(got) != 0 {
		t.Fatal(got)
	}

	// A hook that starts a program that is still there keeps its line, and so the person's answer to it.
	other := filepath.Join(root, "other", instClient)
	os.MkdirAll(filepath.Dir(other), 0o755)
	os.WriteFile(other, []byte("fixture"), 0o700)
	os.WriteFile(cfg, []byte(strings.Replace(once, strconv.Quote(want), strconv.Quote(host.HermesHookCommand(other)), 1)), 0o644)
	check(host.HermesHookCommand(other))
	os.Remove(other)
	if check(want) != once {
		t.Fatal(lfText(t, cfg))
	}

	if _, _, err := instUninstall(root, filepath.Join(root, "roaming"), filepath.Join(root, "local")); err != nil {
		t.Fatal(err)
	}
	if got := lfText(t, cfg); got != before {
		t.Fatalf("not restored:\n%s", got)
	}
	if after, _ := os.ReadFile(allowed); !bytes.Equal(after, raw) {
		t.Fatal("the person's answers are Hermes's to keep")
	}

	// Hooks written in a way that cannot be edited: the file stays as it is and is named.
	flow := "hooks: {pre_llm_call: [{command: x}]}\n"
	os.WriteFile(cfg, []byte(flow), 0o644)
	summary, _, err := instInstall(root, filepath.Join(root, "roaming"), filepath.Join(root, "local"))
	if skipped, _ := summary.Get("skipped"); err != nil || !eq(skipped, []any{cfg}) || lfText(t, cfg) != flow {
		t.Fatal(err, skipped, lfText(t, cfg))
	}
}

func anyStrings(list []string) (out []any) {
	for _, s := range list {
		out = append(out, s)
	}
	return out
}

// A config with comments (OpenCode reads JSONC) is skipped, untouched, without failing the install.
func TestInstOpenCodeCommentedConfigIsSkippedNotRewritten(t *testing.T) {
	root := instInstallFixture(t)
	oc := filepath.Join(root, ".config", "opencode")
	os.MkdirAll(oc, 0o755)
	text := "{\n  // mine\n  \"model\": \"x\"\n}\n"
	os.WriteFile(filepath.Join(oc, "opencode.json"), []byte(text), 0o644)
	summary, _, err := instInstall(root, filepath.Join(root, "roaming"), filepath.Join(root, "local"))
	if err != nil {
		t.Fatal(err)
	}
	skipped, _ := summary.Get("skipped")
	if raw, _ := os.ReadFile(filepath.Join(oc, "opencode.json")); string(raw) != text || len(skipped.([]any)) != 1 {
		t.Fatal(string(raw), skipped)
	}
	if _, _, err := instUninstall(root, filepath.Join(root, "roaming"), filepath.Join(root, "local")); err != nil {
		t.Fatal(err)
	}
	if raw, _ := os.ReadFile(filepath.Join(oc, "opencode.json")); string(raw) != text {
		t.Fatal(string(raw))
	}
}

// An OpenCode that keeps its config as opencode.jsonc gets the entry there. A new opencode.json beside it would hide
// the servers in the first file from the list. The removal finds the entry also after a second file was made.
func TestInstOpenCodeWithOnlyAJSONCFile(t *testing.T) {
	root := instInstallFixture(t)
	oc := filepath.Join(root, ".config", "opencode")
	os.MkdirAll(oc, 0o755)
	jsonc, plain := filepath.Join(oc, "opencode.jsonc"), filepath.Join(oc, "opencode.json")
	os.WriteFile(jsonc, []byte(`{"mcp": {"notes": {"type": "local", "command": ["notes-mcp"]}}}`), 0o644)
	if _, _, err := instInstall(root, filepath.Join(root, "roaming"), filepath.Join(root, "local")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(plain); !os.IsNotExist(err) {
		t.Fatal("a second config was made", err)
	}
	if got := obj(instLoad(t, jsonc)["mcp"]); len(got) != 2 || got["notes"] == nil || got["arkism"] == nil {
		t.Fatal(got)
	}
	os.WriteFile(plain, []byte(`{"model": "x"}`), 0o644)
	if _, _, err := instUninstall(root, filepath.Join(root, "roaming"), filepath.Join(root, "local")); err != nil {
		t.Fatal(err)
	}
	if got := obj(instLoad(t, jsonc)["mcp"]); len(got) != 1 || got["notes"] == nil {
		t.Fatal("our entry stayed", got)
	}
}

// OpenCode's opencode.db has ZCode's session/message/part tables (ZCode is a fork); the usage list
// reads it with the same reader, and the root's glob finds the channel databases but not the WAL.
func TestUsageReadsOpenCodeDatabase(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "opencode.db")
	db, err := sqlite.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		// Columns as in packages/core/src/session/sql.ts (OpenCode v1.19), trimmed to the ones that matter.
		`CREATE TABLE session (id TEXT PRIMARY KEY, project_id TEXT NOT NULL, parent_id TEXT, slug TEXT NOT NULL, directory TEXT NOT NULL,
			title TEXT NOT NULL, version TEXT NOT NULL, time_created INTEGER NOT NULL, time_updated INTEGER NOT NULL, time_archived INTEGER)`,
		`CREATE TABLE message (id TEXT PRIMARY KEY, session_id TEXT NOT NULL, time_created INTEGER NOT NULL, time_updated INTEGER NOT NULL, data TEXT NOT NULL)`,
		`CREATE TABLE part (id TEXT PRIMARY KEY, message_id TEXT NOT NULL, session_id TEXT NOT NULL, time_created INTEGER NOT NULL, time_updated INTEGER NOT NULL, data TEXT NOT NULL)`,
		`INSERT INTO session VALUES ('ses_1', 'p', NULL, 'a', '/home/u/site', 'Fix login', '1.19.0', 1, 1, NULL)`,
		`INSERT INTO message VALUES ('msg_1', 'ses_1', 1, 1, '{"role":"user","time":{"created":1791302936235},"agent":"build"}'),
			('msg_2', 'ses_1', 2, 2, '{"role":"assistant","time":{"created":1791302940000},"modelID":"claude-sonnet-5","providerID":"anthropic","tokens":{"input":100,"output":20,"reasoning":5,"cache":{"read":300,"write":10}}}')`,
		`INSERT INTO part VALUES ('prt_1', 'msg_2', 'ses_1', 2, 2, '{"type":"tool","tool":"bash","callID":"c"}')`,
	} {
		if err := db.Exec(q); err != nil {
			t.Fatal(q, err)
		}
	}
	db.Close()
	f, err := usageParse("opencode", "pc", path)
	if err != nil || len(f.Sessions) != 1 {
		t.Fatal(err, f.Sessions)
	}
	s := f.Sessions[0]
	if s.Sid != "ses_1" || s.Title != "Fix login" || s.Project != "site" || s.Messages != 1 || len(s.Tools) != 1 || s.Tools[0].K != "bash" ||
		len(s.Days) != 1 || s.Days[0].Models[0].Model != "claude-sonnet-5" || s.Days[0].Models[0].T != (usageTok{Input: 100, Output: 25, CacheRead: 300, CacheWrite: 10, Requests: 1}) {
		t.Fatalf("%+v %+v", s, s.Days)
	}
	for _, name := range []string{"opencode-dev.db", "opencode.db-wal", "opencode.db-shm"} {
		os.WriteFile(filepath.Join(dir, name), nil, 0o644)
	}
	var glob string
	for _, r := range usageSessionRoots() {
		if r.origin == "opencode" {
			glob = r.glob
		}
	}
	if got := globAll(dir, glob); len(got) != 2 || filepath.Base(got[0]) != "opencode-dev.db" || filepath.Base(got[1]) != "opencode.db" {
		t.Fatal(glob, got)
	}
}

// Hermes Agent's state.db keeps token totals per session and one row per message; the usage list
// reads both, leaves archived sessions out, and its root picks state.db but not the WAL.
func TestUsageReadsHermesDatabase(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "state.db")
	db, err := sqlite.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		// Hermes Agent v0.19 columns, trimmed to the ones that matter.
		`CREATE TABLE sessions (id TEXT PRIMARY KEY, source TEXT, model TEXT, started_at REAL NOT NULL, ended_at REAL, input_tokens INTEGER DEFAULT 0,
			output_tokens INTEGER DEFAULT 0, cache_read_tokens INTEGER DEFAULT 0, cache_write_tokens INTEGER DEFAULT 0, reasoning_tokens INTEGER DEFAULT 0,
			cwd TEXT, title TEXT, api_call_count INTEGER DEFAULT 0, archived INTEGER DEFAULT 0)`,
		`CREATE TABLE messages (id INTEGER PRIMARY KEY AUTOINCREMENT, session_id TEXT NOT NULL, role TEXT NOT NULL, content TEXT, tool_name TEXT, timestamp REAL NOT NULL)`,
		`INSERT INTO sessions VALUES ('20261105_1', 'cli', 'claude-sonnet-5', 1791302936.5, NULL, 100, 20, 300, 10, 5, '/home/u/site', 'Fix login', 2, 0),
			('20261105_2', 'cli', 'x', 1791302900, NULL, 1, 1, 0, 0, 0, '/tmp', 'old', 1, 1)`,
		`INSERT INTO messages (session_id, role, content, tool_name, timestamp) VALUES ('20261105_1', 'user', 'hi', NULL, 1791302936.6),
			('20261105_1', 'assistant', '', NULL, 1791302937), ('20261105_1', 'tool', '{}', 'terminal', 1791302938), ('20261105_2', 'user', 'x', NULL, 1791302901)`,
	} {
		if err := db.Exec(q); err != nil {
			t.Fatal(q, err)
		}
	}
	db.Close()
	f, err := usageParse("hermes", "server", path)
	if err != nil || len(f.Sessions) != 1 {
		t.Fatal(err, f.Sessions)
	}
	s := f.Sessions[0]
	if s.Sid != "20261105_1" || s.Title != "Fix login" || s.Project != "site" || s.Messages != 1 || len(s.Tools) != 1 || s.Tools[0].K != "terminal" ||
		len(s.Days) != 1 || s.Days[0].Models[0].Model != "claude-sonnet-5" || s.Days[0].Models[0].T != (usageTok{Input: 100, Output: 25, CacheRead: 300, CacheWrite: 10, Requests: 2}) {
		t.Fatalf("%+v %+v", s, s.Days)
	}
	for _, name := range []string{"state.db-wal", "state.db-shm"} {
		os.WriteFile(filepath.Join(dir, name), nil, 0o644)
	}
	var glob string
	for _, r := range usageSessionRoots() {
		if r.origin == "hermes" {
			glob = r.glob
		}
	}
	if got := globAll(dir, glob); len(got) != 1 || filepath.Base(got[0]) != "state.db" {
		t.Fatal(glob, got)
	}
}
