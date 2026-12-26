package doctor

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/FelixBaek/arkism/internal/host"
	"github.com/FelixBaek/arkism/internal/processlock"
)

const fixInstall = "arkism doctor --fix (install-arkism 재실행)"

// installFix is how to repair a missing client or agent setting on this computer.
func (e *env) installFix() string {
	if e.serverClient != "" {
		return "에이전트 설정의 명령이 " + e.serverClient + " 를 실행하게 하세요(서버에서는 자동으로 바꾸지 않음)"
	}
	return fixInstall
}

// readSmall reads a settings file of at most 4MB (Claude's .claude.json grows).
func readSmall(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, 4<<20+1))
	if err != nil {
		return nil, err
	}
	if len(data) > 4<<20 {
		return nil, errors.New("too large")
	}
	return data, nil
}

// readJSON is the file's top-level object; a BOM is dropped and a blank file holds nothing, as the installer reads them.
func readJSON(path string) (map[string]any, error) {
	data, err := readSmall(path)
	if err != nil {
		return nil, err
	}
	data = []byte(strings.TrimPrefix(string(data), "\ufeff"))
	if len(bytes.TrimSpace(data)) == 0 {
		return map[string]any{}, nil
	}
	var obj map[string]any
	if err := json.Unmarshal(data, &obj); err != nil {
		return nil, err
	}
	return obj, nil
}

func isDir(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && fi.IsDir()
}

func isFile(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && fi.Mode().IsRegular()
}

// ---- 1. app connection ----

type conn struct {
	Mode      string `json:"mode"`
	URL       string `json:"url"`
	TokenFile string `json:"token_file"`
}

func (e *env) checkConnection() []Check {
	data, err := readSmall(e.connPath)
	if os.IsNotExist(err) {
		out := []Check{{ID: "app.connection", Status: OK, Message: "앱 연결 파일 없음: 서버(SSH) 모드로 동작",
			Details: map[string]any{"mode": "server"}}}
		if e.serverClient != "" || isFile(e.client()) { // else no agent here uses a server
			out = append(out, e.checkServer(Warn)...)
		}
		return out
	}
	var c conn
	if err == nil {
		err = json.Unmarshal(data, &c)
	}
	if err != nil {
		return []Check{{ID: "app.connection", Status: Fail, Message: "앱 연결 파일(agents.json)을 읽을 수 없음",
			Fix: "Arkism 앱을 다시 시작해 연결 파일을 새로 쓰게 하세요"}}
	}
	if c.Mode != "local" {
		return append([]Check{{ID: "app.connection", Status: OK, Message: "서버 모드: 에이전트가 SSH로 서버 Arkism에 연결",
			Details: map[string]any{"mode": "server"}}}, e.checkServer(Fail)...)
	}
	port := strings.TrimPrefix(c.URL, "http://127.0.0.1:")
	if !strings.HasPrefix(c.URL, "http://127.0.0.1:") || port == "" || strings.ContainsAny(port, "/?#@") {
		return []Check{{ID: "app.connection", Status: Fail, Message: "로컬 모드인데 주소가 이 PC(127.0.0.1)가 아님: 연결 파일이 무시됨",
			Fix: "Arkism 앱을 다시 시작하세요", Details: map[string]any{"mode": "local"}}}
	}
	out := []Check{{ID: "app.connection", Status: OK, Message: "로컬 모드: 앱 내장 Arkism (포트 " + port + ")",
		Details: map[string]any{"mode": "local", "port": port}}}
	if c.TokenFile == "" || !isFile(c.TokenFile) {
		out = append(out, Check{ID: "app.token", Status: Fail, Message: "토큰 파일이 없음: 에이전트가 SSH로 우회",
			Fix: "Arkism 앱을 다시 시작해 토큰 파일을 만들게 하세요"})
	} else {
		out = append(out, Check{ID: "app.token", Status: OK, Message: "토큰 파일 있음"})
	}
	return append(out, e.checkReady("app.readyz", "내장 Arkism", c.URL,
		"Arkism 앱이 켜져 있는지 확인하고 다시 시작하세요", "잠시 뒤 다시 확인하고, 계속되면 앱을 다시 시작하세요"))
}

// checkReady asks the API at url whether it is ready; down and notReady are how to repair each case.
func (e *env) checkReady(id, name, url, down, notReady string) Check {
	resp, err := e.http.Get(url + "/readyz")
	if err != nil {
		return Check{ID: id, Status: Fail, Message: name + "이 응답하지 않음(2초)", Fix: down}
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
	if resp.StatusCode/100 != 2 {
		return Check{ID: id, Status: Fail, Message: fmt.Sprintf("%s이 준비되지 않음(HTTP %d)", name, resp.StatusCode),
			Fix: notReady, Details: map[string]any{"http_status": resp.StatusCode}}
	}
	return Check{ID: id, Status: OK, Message: name + " 준비됨(readyz)"}
}

// ---- 2. client and agents ----

func (e *env) checkClient() Check {
	path, name := e.client(), "설치된 클라이언트"
	fi, err := os.Stat(path)
	if os.IsNotExist(err) && e.serverClient != "" {
		path, name = e.serverClient, "서버 클라이언트"
		fi, err = os.Stat(path)
	}
	if err != nil || !fi.Mode().IsRegular() {
		return Check{ID: "client", Status: Fail, Message: "설치된 클라이언트(~/.config/arkism/" + filepath.Base(path) + ")가 없음", Fix: e.installFix()}
	}
	if e.goos != "windows" && fi.Mode().Perm()&0o111 == 0 {
		return Check{ID: "client", Status: Fail, Message: name + "에 실행 권한이 없음", Fix: e.installFix()}
	}
	return Check{ID: "client", Status: OK, Message: name + " 있음"}
}

// norm lower-cases a path and writes it with forward slashes, undoing JSON/TOML \\ escapes.
func norm(s string) string {
	return strings.ToLower(strings.ReplaceAll(strings.ReplaceAll(s, `\\`, `\`), `\`, "/"))
}

// ours reports whether s names the installed client, a Windows hook wrapper, a managed desktop's
// MCP client (its MCP settings name that one; its hooks still name the installed one), or a server's client.
// Antigravity's wrapper can be named from the folder of its hooks.
func (e *env) ours(s string) bool {
	s = norm(s)
	names := []string{e.client(), filepath.Join(e.folder(), "hook-codex.cmd"), "/.config/arkism/hook-antigravity.cmd", e.managedClient, e.serverClient}
	for _, m := range append(names, e.serverNames...) {
		if m != "" && strings.Contains(s, norm(m)) {
			return true
		}
	}
	return false
}

// mentions reports whether any string inside v names the client.
func (e *env) mentions(v any) bool {
	switch x := v.(type) {
	case string:
		return e.ours(x)
	case []any:
		for _, it := range x {
			if e.mentions(it) {
				return true
			}
		}
	case map[string]any:
		for _, it := range x {
			if e.mentions(it) {
				return true
			}
		}
	}
	return false
}

func child(obj map[string]any, keys ...string) any {
	var v any = obj
	for _, k := range keys {
		m, ok := v.(map[string]any)
		if !ok {
			return nil
		}
		v = m[k]
	}
	return v
}

// hookEvents are the events missing a client handler under obj[keys...].
func (e *env) hookEvents(path string, events []string, keys ...string) ([]string, error) {
	obj, err := readJSON(path)
	if err != nil {
		return events, err
	}
	var missing []string
	for _, ev := range events {
		if !e.mentions(child(obj, append(keys, ev)...)) {
			missing = append(missing, ev)
		}
	}
	return missing, nil
}

// namedHooks are the events for which none of Antigravity's named hooks starts the client. One the person switched
// off is still connected.
func (e *env) namedHooks(path string, events ...string) (missing []string) {
	hooks, _ := readJSON(path) // one that cannot be read is named on its own
	for _, ev := range events {
		found := false
		for name := range hooks {
			found = found || e.mentions(child(hooks, name, ev))
		}
		if !found {
			missing = append(missing, ev)
		}
	}
	return missing
}

// starts reports whether an MCP entry runs the client, itself or through another program (env NAME=value arkism ...).
func (e *env) starts(entry map[string]any) bool {
	return e.mentions(entry["command"]) || e.mentions(entry["args"])
}

// jsonServer reports whether obj[keys...] is a server entry that runs the client.
func (e *env) jsonServer(path string, keys ...string) bool {
	obj, err := readJSON(path)
	if err != nil {
		return false
	}
	entry, ok := child(obj, keys...).(map[string]any)
	return ok && e.starts(entry)
}

var tomlKey = regexp.MustCompile(`^([A-Za-z0-9_-]+)\s*=\s*(.*)`)

// tomlServer reports whether [mcp_servers.skill-router] exists and runs the client, and whether it is switched off.
func (e *env) tomlServer(path string) (ok, off bool) {
	data, err := readSmall(path)
	if err != nil {
		return false, false
	}
	in, key := false, ""
	for _, line := range strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n") {
		t := strings.TrimSpace(line)
		if strings.HasPrefix(t, "[") {
			in, key = t == "[mcp_servers.skill-router]" || t == `[mcp_servers."skill-router"]`, ""
			continue
		}
		if !in || strings.HasPrefix(t, "#") {
			continue
		}
		if m := tomlKey.FindStringSubmatch(t); m != nil { // else a further line of the last key's list
			key = m[1]
			off = off || key == "enabled" && strings.HasPrefix(m[2], "false")
		}
		ok = ok || (key == "command" || key == "args") && e.ours(t)
	}
	return ok, off
}

// yamlServer reports whether Hermes Agent's config.yaml has the named MCP entry starting our client, and whether it
// is switched off.
func (e *env) yamlServer(path, name string) (ok, off bool) {
	data, err := readSmall(path)
	if err != nil {
		return false, false
	}
	servers, err := host.YAMLMCPServers(string(data))
	s := servers[name]
	return err == nil && e.starts(s.Def), s.Def["_enabled"] == false
}

// hermesHooks are the events for which Hermes Agent's config.yaml starts no Arkism program that is there.
func hermesHooks(path string) (missing []string) {
	data, _ := readSmall(path)
	commands, _ := host.YAMLHookCommands(strings.ReplaceAll(string(data), "\r\n", "\n"))
	for _, event := range host.HermesHookEvents {
		if !slices.ContainsFunc(commands[event], func(c string) bool { return isFile(host.HermesHookClient(c)) }) {
			missing = append(missing, event)
		}
	}
	return missing
}

// anyNamesClient reports whether any settings file the checks read for this agent names the client.
func (e *env) anyNamesClient(dir string) bool {
	paths := []string{filepath.Join(dir, "settings.json"), filepath.Join(dir, "hooks.json"), filepath.Join(dir, "config.toml"),
		filepath.Join(dir, "config.yaml"), filepath.Join(dir, "cli", "config.json"), filepath.Join(dir, "mcp_config.json")}
	if filepath.Base(dir) == ".claude" {
		paths = append(paths, dir+".json")
	}
	for _, p := range paths {
		if data, err := readSmall(p); err == nil && e.ours(string(data)) {
			return true
		}
	}
	return false
}

// unreadableJSON are the names of the settings files that exist but do not hold a readable JSON object.
func unreadableJSON(paths []string) (names []string) {
	for _, p := range paths {
		if _, err := readJSON(p); err != nil && !os.IsNotExist(err) {
			names = append(names, filepath.Base(p))
		}
	}
	return names
}

var hookEvents4 = []string{"SessionStart", "UserPromptSubmit", "Stop", "SessionEnd"}

func (e *env) checkAgents() []Check {
	h := e.home
	type agent struct {
		name, dir string
		links     string          // what connects it: hooks and MCP, or MCP alone
		json      []string        // the JSON settings the installer edits; one it cannot read has to be repaired by hand
		probe     func() []string // what is missing
	}
	const hooksAndMCP, onlyMCP = "훅·MCP 연결됨", "MCP 연결됨(훅 없음)"
	agy := filepath.Join(h, ".gemini", "config")
	noHooks := func(label string, missing []string) []string {
		if len(missing) > 0 {
			return []string{label + " 훅 없음(" + strings.Join(missing, ",") + ")"}
		}
		return nil
	}
	hooksProblem := func(file, label string, events []string, keys ...string) []string {
		missing, _ := e.hookEvents(file, events, keys...)
		return noHooks(label, missing)
	}
	off := map[string]string{} // the file in which the person switched the MCP entry off
	tomlMCP := func(name, file string) []string {
		ok, disabled := e.tomlServer(file)
		if !ok {
			return []string{"config.toml [mcp_servers.skill-router] 없음"}
		}
		if disabled {
			off[name] = file
		}
		return nil
	}
	hermesLinks := hooksAndMCP
	if e.serverClient != "" {
		hermesLinks = onlyMCP // the hooks are a PC's
	}
	agents := []agent{
		{"claude", filepath.Join(h, ".claude"), hooksAndMCP, []string{filepath.Join(h, ".claude", "settings.json"), filepath.Join(h, ".claude.json")}, func() (p []string) {
			p = hooksProblem(filepath.Join(h, ".claude", "settings.json"), "settings.json", hookEvents4, "hooks")
			if !e.jsonServer(filepath.Join(h, ".claude.json"), "mcpServers", "skill-router") {
				p = append(p, ".claude.json MCP(skill-router) 없음")
			}
			return p
		}},
		{"codex", filepath.Join(h, ".codex"), hooksAndMCP, []string{filepath.Join(h, ".codex", "hooks.json")}, func() (p []string) {
			p = hooksProblem(filepath.Join(h, ".codex", "hooks.json"), "hooks.json", hookEvents4, "hooks")
			return append(p, tomlMCP("codex", filepath.Join(h, ".codex", "config.toml"))...)
		}},
		{"zcode", filepath.Join(h, ".zcode"), hooksAndMCP, []string{filepath.Join(h, ".zcode", "cli", "config.json")}, func() (p []string) {
			file := filepath.Join(h, ".zcode", "cli", "config.json")
			p = hooksProblem(file, "config.json", []string{"SessionStart", "UserPromptSubmit", "Stop"}, "hooks", "events")
			if !e.jsonServer(file, "mcp", "servers", "arkism") {
				p = append(p, "config.json MCP(arkism) 없음")
			}
			return p
		}},
		{"gemini", filepath.Join(h, ".gemini"), onlyMCP, []string{filepath.Join(h, ".gemini", "settings.json")}, func() (p []string) {
			if !e.jsonServer(filepath.Join(h, ".gemini", "settings.json"), "mcpServers", "skill-router") {
				p = append(p, "settings.json MCP(skill-router) 없음")
			}
			return p
		}},
		{"antigravity", agy, hooksAndMCP, []string{filepath.Join(agy, "hooks.json"), filepath.Join(agy, "mcp_config.json")}, func() (p []string) {
			p = noHooks("hooks.json", e.namedHooks(filepath.Join(agy, "hooks.json"), "SessionStart", "PreInvocation"))
			if !e.jsonServer(filepath.Join(agy, "mcp_config.json"), "mcpServers", "skill-router") {
				p = append(p, "mcp_config.json MCP(skill-router) 없음")
			}
			return p
		}},
		{"grok", filepath.Join(h, ".grok"), onlyMCP, nil, func() []string {
			return tomlMCP("grok", filepath.Join(h, ".grok", "config.toml"))
		}},
		{"hermes", host.HermesHome(h), hermesLinks, nil, func() (p []string) {
			file := filepath.Join(host.HermesHome(h), "config.yaml")
			if hermesLinks == hooksAndMCP {
				p = noHooks("config.yaml", hermesHooks(file))
			}
			ok, disabled := e.yamlServer(file, "arkism")
			if !ok {
				p = append(p, "config.yaml MCP(arkism) 없음")
			}
			if disabled {
				off["hermes"] = file
			}
			return p
		}},
	}
	var out []Check
	for _, a := range agents {
		if !agentHere(h, a.name, a.dir) {
			continue
		}
		id := "agent." + a.name
		problems, fix := a.probe(), e.installFix()
		if broken := unreadableJSON(a.json); len(broken) > 0 {
			names := strings.Join(broken, ", ")
			problems, fix = []string{names + " 읽기 실패"}, names+"의 JSON 문법이나 읽기 권한을 고친 뒤 "+fix
		}
		if len(problems) > 0 && e.serverClient != "" && !e.anyNamesClient(a.dir) {
			// A server's agents are connected by hand, one by one: a folder that never named Arkism is not broken.
			out = append(out, Check{ID: id, Status: Warn, Message: a.name + "는 Arkism에 연결하지 않음",
				Fix: "쓰지 않으면 그대로 두세요. 쓰려면 " + fix, Details: map[string]any{"missing": problems}})
		} else if len(problems) > 0 {
			out = append(out, Check{ID: id, Status: Fail, Message: a.name + " 연결 빠짐: " + strings.Join(problems, "; "),
				Fix: fix, Details: map[string]any{"missing": problems}})
		} else if waiting := host.HermesHooksWaiting(a.dir); a.name == "hermes" && len(waiting) > 0 {
			out = append(out, Check{ID: id, Status: Warn, Message: "hermes가 Arkism 훅을 아직 허용하지 않음(" + strings.Join(waiting, ",") + "): 대화가 남지 않음",
				Fix:     "이 PC의 터미널에서 hermes chat을 실행하고, 훅을 허용할지 물으면 y로 답한 뒤 새 대화를 여세요",
				Details: map[string]any{"waiting": waiting}})
		} else if file := off[a.name]; file != "" {
			out = append(out, Check{ID: id, Status: Warn, Message: a.name + "의 Arkism MCP가 꺼져 있음",
				Fix: "일부러 껐으면 그대로 두세요. 쓰려면 " + filepath.Base(file) + "의 그 항목에서 enabled를 true로 바꾸세요", Details: map[string]any{"disabled": true}})
		} else {
			out = append(out, Check{ID: id, Status: OK, Message: a.name + " " + a.links})
		}
	}
	if len(out) == 0 {
		out = append(out, Check{ID: "agents", Status: Warn, Message: "설치된 에이전트 폴더(~/.claude, ~/.codex 등)가 없음",
			Fix: "Claude Code나 Codex를 설치한 뒤 arkism doctor --fix"})
	}
	return out
}

// agentHere reports whether the agent is on this computer. Gemini CLI and Antigravity share ~/.gemini.
func agentHere(home, name, dir string) bool {
	switch name {
	case "gemini":
		return host.GeminiCLIHere(home)
	case "antigravity":
		return host.AntigravityHere(home)
	}
	return isDir(dir)
}

// ---- 3. model CLIs ----

func (e *env) checkCLIs() []Check {
	var out []Check
	for _, name := range []string{"claude", "codex"} {
		id := "cli." + name
		path, err := e.lookPath(name)
		if err != nil {
			for _, p := range []string{filepath.Join(e.home, ".local", "bin", name), filepath.Join(e.home, "."+name, "bin", name)} {
				if isFile(p) {
					path, err = p, nil
					break
				}
			}
		}
		if err != nil {
			out = append(out, Check{ID: id, Status: Warn, Message: name + " CLI가 PATH에 없음",
				Fix: name + " CLI를 설치하고 PATH에 넣으세요"})
			continue
		}
		c := Check{ID: id, Status: OK, Message: name + " CLI 있음"}
		ext := strings.ToLower(filepath.Ext(path))
		if e.goos == "windows" && (ext == ".cmd" || ext == ".bat" || ext == ".ps1") {
			c.Details = map[string]any{"npm_shim": true}
			c.Message = name + " CLI 있음(npm " + ext + " 셈)"
			if name == "claude" {
				native := false
				for _, exe := range []string{
					filepath.Join(filepath.Dir(path), "node_modules", "@anthropic-ai", "claude-code", "bin", "claude.exe"),
					filepath.Join(e.home, ".local", "bin", "claude.exe"),
				} {
					native = native || isFile(exe)
				}
				c.Details["native_exe"] = native
				if native {
					c.Message += " → claude.exe 사용"
				} else {
					c.Message += ", claude.exe를 찾지 못해 셈으로 실행"
				}
			}
		}
		out = append(out, c)
	}
	return append(out, e.checkAgy()...)
}

// checkAgy looks at Antigravity's CLI only where it is installed: Arkism works without it.
func (e *env) checkAgy() []Check {
	if e.agy == nil {
		return nil
	}
	c := Check{ID: "cli.agy", Status: OK, Message: "agy CLI 로그인됨"}
	switch installed, signedIn, refused := e.agy(); {
	case !installed:
		return nil
	case refused:
		c.Status, c.Message = Warn, "agy CLI: "+host.GeminiRefused
		c.Fix = "기억 작업은 그 전에 쓰던 모델이 이어서 해요. 설정 › 더 보기 › 역할별 모델에서 다른 회사 모델을 고르세요"
	case !signedIn:
		c.Status, c.Message = Warn, "agy CLI에 로그인되어 있지 않음"
		c.Fix = "쓰지 않으면 그대로 두세요. 쓰려면 터미널에서 agy login(서버에서는 agy login --no-browser)"
	}
	return []Check{c}
}

// ---- 4. capture queues ----

type queue struct{ origin, dir string }

func (e *env) queues() []queue {
	var out []queue
	add := func(pattern string, origin func(name string) string) {
		found, _ := filepath.Glob(pattern)
		sort.Strings(found)
		for _, d := range found {
			if isDir(d) {
				out = append(out, queue{origin(filepath.Base(d)), d})
			}
		}
	}
	add(filepath.Join(e.folder(), "local-capture-*"), func(n string) string { return strings.TrimPrefix(n, "local-capture-") })
	if e.serverClient != "" { // this computer's own hooks, then those of each PC agent that arrive over SSH
		add(filepath.Join(e.stateDir, "arkism-capture"), func(string) string { return "server" })
		add(filepath.Join(e.stateDir, "arkism-capture-pc-*"), func(n string) string { return strings.TrimPrefix(n, "arkism-capture-") })
	}
	return out
}

func jobFiles(dir string) []string {
	paths, _ := filepath.Glob(filepath.Join(dir, "*.json"))
	return paths
}

var codeRe = regexp.MustCompile(`^[A-Za-z0-9_.:-]{1,80}$`)

// lastError is the newest failure's error code: a short code only, never free text.
func lastError(paths []string) (code string, at time.Time) {
	var newest string
	for _, p := range paths {
		if fi, err := os.Stat(p); err == nil && (newest == "" || fi.ModTime().After(at)) {
			newest, at = p, fi.ModTime()
		}
	}
	if newest == "" {
		return "", at
	}
	obj, err := readJSON(newest)
	if err != nil {
		return "unreadable", at
	}
	s, _ := obj["last_error"].(string)
	if !codeRe.MatchString(s) {
		return "unknown", at
	}
	return s, at
}

// waitingLong is how long a job may wait for its transcript before it counts as stuck.
const waitingLong = time.Hour

// plannedWaits are the codes of jobs the drain itself puts off: until the conversation rests, or until the model's
// budget is free again. They count as stuck after a day.
var plannedWaits = []string{"429", "session_batch_wait", "session_model_budget_wait", "session_batch_parent_pending"}

// stuckJobs are the waiting jobs that did not get through when they were last tried, and the time the oldest of
// them was queued.
func stuckJobs(spool []string) (stuck []string, oldest time.Time) {
	for _, p := range spool {
		fi, err := os.Stat(p)
		if err != nil {
			continue // sent meanwhile
		}
		job, _ := readJSON(p)
		if job["last_error"] == nil {
			continue
		}
		at := fi.ModTime()
		text, _ := job["queued_at"].(string)
		if queued, err := time.Parse(time.RFC3339, text); err == nil {
			at = queued
		}
		limit := waitingLong
		if code, _ := job["last_error"].(string); slices.Contains(plannedWaits, code) {
			limit = 24 * time.Hour
		}
		if attempts, _ := job["attempts"].(float64); attempts == 0 && job["outage_waits"] == nil && time.Since(at) < limit {
			continue
		}
		if stuck = append(stuck, p); oldest.IsZero() || at.Before(oldest) {
			oldest = at
		}
	}
	return stuck, oldest
}

// expiredCopies are the receipts of what was deleted unsent from these folders in the last seven days.
func expiredCopies(dirs ...string) (gone []string) {
	for _, dir := range dirs {
		for _, p := range jobFiles(filepath.Join(dir, ".expiry-receipts")) {
			if fi, err := os.Stat(p); err == nil && time.Since(fi.ModTime()) < 7*24*time.Hour {
				gone = append(gone, p)
			}
		}
	}
	return gone
}

func (e *env) checkQueues() []Check {
	qs := e.queues()
	if len(qs) == 0 {
		return []Check{{ID: "queue", Status: OK, Message: "수집 대기열 없음"}}
	}
	var out []Check
	for _, q := range qs {
		out = append(out, checkQueue(q))
	}
	return out
}

func checkQueue(q queue) Check {
	spool, failed := jobFiles(filepath.Join(q.dir, "spool")), jobFiles(filepath.Join(q.dir, "failed"))
	c := Check{ID: "queue." + q.origin, Status: OK,
		Message: fmt.Sprintf("%s 대기 %d건, 실패 %d건", q.origin, len(spool), len(failed)),
		Details: map[string]any{"spool": len(spool), "failed": len(failed)}}
	stuck, since := stuckJobs(spool)
	gone := expiredCopies(filepath.Join(q.dir, "spool"), filepath.Join(q.dir, "failed"))
	switch {
	case len(failed) > 0:
		code, at := lastError(failed)
		c.Message += ", 최근 오류 " + code
		c.Fix = "arkism doctor --fix 로 실패 건을 다시 대기열에 넣습니다"
		c.Details["last_error"] = code
		c.Details["last_failed_at"] = at.UTC().Format(time.RFC3339)
	case len(stuck) > 0:
		code, _ := lastError(stuck)
		c.Message += ", 최근 오류 " + code
		c.Details["last_error"] = code
		c.Fix = "원인을 고치면 저절로 전송됩니다. arkism doctor --fix 는 기다리지 않고 바로 다시 보냅니다"
	case len(gone) > 0:
		code, _ := lastError(gone)
		c.Fix = "지워진 대화는 arkism import-sessions --run 으로 다시 읽을 수 있습니다"
		c.Details["last_error"] = code
	case oldest(spool) >= 24*time.Hour: // nobody has even tried them
		c.Message += ", 가장 오래된 대기 건은 " + ago(oldest(spool))
		c.Fix = "수집 작업(arkism capture drain)이 돌고 있는지 확인하세요"
	case len(spool) >= 100:
		c.Message += ": 대기 건이 쌓여 있음"
		c.Fix = "에이전트를 한 번 실행해 전송을 다시 시작하세요"
	default:
		return c
	}
	c.Status = Warn
	if len(stuck) > 0 {
		c.Message += ", 가장 오래된 대기 건은 " + ago(time.Since(since)) + "(7일이 지나면 지워짐)"
		c.Details["stuck"], c.Details["oldest_queued_at"] = len(stuck), since.UTC().Format(time.RFC3339)
	}
	if len(gone) > 0 {
		c.Message += fmt.Sprintf(", 지난 7일 동안 %d건을 보내지 못하고 지움", len(gone))
		c.Details["expired"] = len(gone)
	}
	return c
}

// resetJob forgets the failed tries of a queued job, so the next drain sends it at once.
func resetJob(path string) ([]byte, error) {
	data, err := readSmall(path)
	if err != nil {
		return nil, err
	}
	dec := json.NewDecoder(strings.NewReader(string(data)))
	dec.UseNumber()
	var job map[string]any
	if err := dec.Decode(&job); err != nil || job == nil {
		return nil, errors.New("unreadable job")
	}
	job["attempts"] = 0
	for _, key := range []string{"last_error", "archive_retry_after", "outage_waits"} {
		delete(job, key)
	}
	return json.Marshal(job)
}

// replaceJob writes a job into the spool in one step.
func replaceJob(dst string, text []byte) error {
	tmp := filepath.Join(filepath.Dir(dst), "."+filepath.Base(dst)+".tmp") // drain's *.json glob skips it
	if err := os.WriteFile(tmp, text, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, dst); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}

// resend ends the wait of the jobs in spool/ whose last try failed. A running drain owns them, and is trying them.
func resend(dir string) (n int, err error) {
	stuck, _ := stuckJobs(jobFiles(filepath.Join(dir, "spool")))
	if len(stuck) == 0 {
		return 0, nil
	}
	unlock, err := processlock.Acquire(filepath.Join(dir, "drain.lock"))
	if err != nil {
		return 0, nil
	}
	defer unlock()
	for _, p := range stuck {
		text, rerr := resetJob(p)
		if os.IsNotExist(rerr) {
			continue // sent meanwhile
		}
		if rerr == nil {
			rerr = replaceJob(p, text)
		}
		if rerr != nil {
			err = rerr
			continue
		}
		n++
	}
	return n, err
}

// requeue moves failed/*.json back into spool/ with the attempt count reset.
func requeue(dir string) (moved, skipped int, err error) {
	failedDir, spoolDir := filepath.Join(dir, "failed"), filepath.Join(dir, "spool")
	paths := jobFiles(failedDir)
	if len(paths) == 0 {
		return 0, 0, nil
	}
	if err := os.MkdirAll(spoolDir, 0o700); err != nil {
		return 0, 0, err
	}
	for _, p := range paths {
		dst := filepath.Join(spoolDir, filepath.Base(p))
		if _, statErr := os.Lstat(dst); statErr == nil {
			skipped++
			continue
		}
		text, rerr := resetJob(p)
		if rerr == nil {
			rerr = replaceJob(dst, text)
		}
		if rerr != nil {
			err = rerr
			continue
		}
		if rerr := os.Remove(p); rerr != nil {
			err = rerr
			continue
		}
		moved++
	}
	return moved, skipped, err
}

// ---- 5. capture settings ----

type captureStatus struct {
	Paused       bool     `json:"paused"`
	Exclude      []string `json:"exclude"`
	Instructions string   `json:"instructions"`
}

// Match the host's bounded, fail-closed interpretation. A diagnostic must not
// report capture as enabled when its settings could not be checked.
func readCaptureStatus(path string) (captureStatus, error) {
	info, err := os.Stat(path)
	if os.IsNotExist(err) {
		if _, linkErr := os.Lstat(path); os.IsNotExist(linkErr) {
			return captureStatus{}, nil
		}
	}
	if err != nil || !info.Mode().IsRegular() {
		return captureStatus{}, errors.New("capture settings unavailable")
	}
	file, err := os.Open(path)
	if err != nil {
		return captureStatus{}, err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, (1<<20)+1))
	if err != nil {
		return captureStatus{}, err
	}
	if len(data) > 1<<20 {
		return captureStatus{}, errors.New("capture settings too large")
	}
	var fields map[string]any
	if !utf8.Valid(data) || json.Unmarshal(data, &fields) != nil || fields == nil {
		return captureStatus{}, errors.New("capture settings invalid")
	}
	for key, value := range fields {
		if !captureStatusFieldValid(key, value) {
			return captureStatus{}, errors.New("capture settings invalid")
		}
	}
	var settings captureStatus
	if err := json.Unmarshal(data, &settings); err != nil {
		return captureStatus{}, err
	}
	return settings, nil
}

func captureStatusFieldValid(key string, value any) bool {
	switch {
	case strings.EqualFold(key, "paused"):
		_, ok := value.(bool)
		return ok
	case strings.EqualFold(key, "instructions"):
		_, ok := value.(string)
		return ok
	case strings.EqualFold(key, "exclude"):
		folders, ok := value.([]any)
		if !ok {
			return false
		}
		for _, folder := range folders {
			if _, ok := folder.(string); !ok {
				return false
			}
		}
	}
	return true
}

func (e *env) checkSettings() Check {
	s, err := readCaptureStatus(filepath.Join(e.folder(), "capture.json"))
	if err != nil {
		return Check{ID: "capture.settings", Status: Warn, Message: "수집 설정(capture.json)을 확인할 수 없어 수집이 중단됨",
			Fix:     fmt.Sprintf("파일의 읽기 권한·JSON 형식·크기(1MiB 이하)를 복구한 뒤 앱 설정을 다시 여세요: %s", filepath.Join(e.folder(), "capture.json")),
			Details: map[string]any{"paused": true, "settings_path": filepath.Join(e.folder(), "capture.json")}}
	}
	n := 0
	for _, f := range s.Exclude {
		if strings.TrimSpace(f) != "" {
			n++
		}
	}
	c := Check{ID: "capture.settings", Status: OK, Message: fmt.Sprintf("수집 켜짐, 제외 폴더 %d개", n),
		Details: map[string]any{"paused": s.Paused, "excluded": n}}
	if s.Paused {
		c.Status, c.Message = Warn, fmt.Sprintf("수집 일시정지됨, 제외 폴더 %d개", n)
		c.Fix = "앱의 설정 › 화면 › 수집에서 다시 켜세요"
	}
	return c
}

// ---- 6. disk ----

func (e *env) checkDisk() Check {
	dir := filepath.Dir(filepath.Dir(e.connPath)) // the app's data folder
	for !isDir(dir) {
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	free, err := e.freeBytes(dir)
	if err != nil {
		return Check{ID: "disk", Status: Warn, Message: "앱 데이터 볼륨의 여유 공간을 알 수 없음"}
	}
	gb := float64(free) / (1 << 30)
	c := Check{ID: "disk", Status: OK, Message: fmt.Sprintf("앱 데이터 볼륨 여유 %.1fGB", gb),
		Details: map[string]any{"free_bytes": free}}
	if free < diskWarnBytes {
		c.Status, c.Message = Warn, fmt.Sprintf("앱 데이터 볼륨 여유 %.1fGB: 2GB 미만", gb)
		c.Fix = "디스크 공간을 확보하세요"
	}
	return c
}
