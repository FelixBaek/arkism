package capture

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/FelixBaek/arkism/internal/host"
)

// OpenCode, Cursor and Hermes Agent get the Arkism MCP server (as "arkism") where they are installed. Hermes gets
// its shell hooks as well. The other two have no command hooks the capture hook can answer: OpenCode's are
// JavaScript plugins, and Cursor's own hooks (~/.cursor/hooks.json) use other event names and outputs. Cursor already runs
// the Claude Code hooks in ~/.claude/settings.json by default ("Third-party hooks").

// instOpenCodeDir is OpenCode's global config folder: $XDG_CONFIG_HOME/opencode or ~/.config/opencode
// on every system (it uses xdg-basedir, Windows included).
func instOpenCodeDir(userRoot string) string {
	if xdg := os.Getenv("XDG_CONFIG_HOME"); xdg != "" && userRoot == host.Home {
		return filepath.Join(xdg, "opencode")
	}
	return filepath.Join(userRoot, ".config", "opencode")
}

// instOpenCodeFile is the config OpenCode keeps: opencode.json, or opencode.jsonc when only that one is there. A second
// file beside it would be the only one the server list reads, and the servers in the first would look switched off.
func instOpenCodeFile(dir string) string {
	path := filepath.Join(dir, "opencode.json")
	if !isFile(path) && isFile(path+"c") {
		return path + "c"
	}
	return path
}

// instMoreTarget is one more agent's MCP file and how our entry goes in and comes out.
type instMoreTarget struct {
	id, home, file string
	set            func(data host.Obj, client string) (host.Obj, error)
	drop           func(data host.Obj) host.Obj
}

func instMoreTargets(userRoot string) []instMoreTarget {
	oc := instOpenCodeDir(userRoot)
	return []instMoreTarget{
		{id: "opencode", home: oc, file: instOpenCodeFile(oc),
			set: func(data host.Obj, client string) (host.Obj, error) {
				servers := instChild(data, "mcp")
				prior, _ := servers.Get("arkism")
				entry, err := instKeep(prior, instOursOpenCode, "arkism", host.Obj{{Key: "type", Value: "local"},
					{Key: "command", Value: []any{client, "windows", "mcp", "opencode"}}, {Key: "enabled", Value: true}})
				servers.Set("arkism", entry)
				data.Set("mcp", servers)
				return data, err
			},
			drop: func(data host.Obj) host.Obj {
				if _, has := data.Get("mcp"); !has {
					return data
				}
				servers := instChild(data, "mcp")
				if entry, ok := servers.Get("arkism"); ok && instOursOpenCode(entry) {
					servers.Del("arkism")
					data.Set("mcp", servers)
				}
				return data
			}},
		{id: "cursor", home: filepath.Join(userRoot, ".cursor"), file: filepath.Join(userRoot, ".cursor", "mcp.json"),
			set: func(data host.Obj, client string) (host.Obj, error) {
				servers := instChild(data, "mcpServers")
				prior, _ := servers.Get("arkism")
				entry, err := instKeep(prior, instOursCommand, "arkism", append(host.Obj{{Key: "type", Value: "stdio"}}, instMCP(client, "cursor")...))
				servers.Set("arkism", entry)
				data.Set("mcpServers", servers)
				return data, err
			},
			drop: func(data host.Obj) host.Obj {
				if _, has := data.Get("mcpServers"); !has {
					return data
				}
				servers := instChild(data, "mcpServers")
				if entry, ok := servers.Get("arkism"); ok && instOursCommand(entry) {
					servers.Del("arkism")
					data.Set("mcpServers", servers)
				}
				return data
			}},
	}
}

// instOursOpenCode reports whether an OpenCode entry starts the installed client (command is a list).
func instOursOpenCode(entry any) bool {
	o, ok := entry.(host.Obj)
	if !ok {
		return false
	}
	command, _ := o.Get("command")
	list, _ := command.([]any)
	return len(list) > 0 && instClientIn(str(list[0]))
}

// instMoreAgents connects OpenCode and Cursor where their folder exists; OpenCode also gets its global
// AGENTS.md guidance. OpenCode allows comments in its file: such a file is skipped, not rewritten.
func instMoreAgents(userRoot, client string) []instAgent {
	var agents []instAgent
	for _, t := range instMoreTargets(userRoot) {
		agents = append(agents, instAgent{t.id, isDir(t.home), func(s *instSaver) (err error) {
			defer instNamed(t.file, &err)
			data, err := instJSON(t.file)
			if err != nil {
				return err
			}
			if data, err = t.set(data, client); err != nil {
				return err
			}
			if err := s.json(t.file, data); err != nil || t.id != "opencode" {
				return err
			}
			guide := filepath.Join(t.home, "AGENTS.md")
			before, err := instReadOr(guide, instGuideHeader+"\n")
			if err != nil {
				return &instFileError{guide, err}
			}
			return s.text(guide, instNoHookGuidance(before))
		}})
	}
	return agents
}

// instNoHookGuidance is the guidance for an agent without session hooks: it looks memories up itself.
func instNoHookGuidance(text string) string {
	return strings.ReplaceAll(instGuidance(text, "arkism"), "세션 훅이 넣은 기억으로 부족할 때만", "새 대화를 시작할 때 관련 기억을 먼저 조회하고, 추가 기억이 필요할 때")
}

// instHermesConfig is Hermes Agent's config.yaml under its own home.
func instHermesConfig(userRoot string) string {
	return filepath.Join(host.HermesHome(userRoot), "config.yaml")
}

// instHermes sets the Arkism server and hooks in Hermes Agent's config.yaml. A layout the YAML editor cannot
// keep intact is refused.
func instHermes(s *instSaver, userRoot, client string) (err error) {
	path := instHermesConfig(userRoot)
	defer instNamed(path, &err)
	text, err := instReadOr(path, "")
	if err != nil {
		return err
	}
	servers, err := host.YAMLMCPServers(text)
	if err != nil {
		return err
	}
	args := []any{"windows", "mcp", "hermes"}
	existing, has := servers["arkism"]
	prior := str(existing.Def["command"])
	declared := has && eq(existing.Def["args"], args)
	if has && !declared && !instClientIn(prior) && !instRetired(host.Obj{{Key: "command", Value: prior}, {Key: "args", Value: existing.Def["args"]}}) {
		return errors.New("it has its own MCP server named arkism")
	}
	installed := client
	// A working, explicitly selected Arkism executable can serve Hermes independently.
	// Keep it only for its declared transport. A transport change needs the new installer's client.
	if declared && filepath.IsAbs(prior) && strings.EqualFold(filepath.Base(prior), instClient) {
		if info, statErr := os.Stat(prior); statErr == nil && info.Mode().IsRegular() {
			client = prior
		}
	}
	entry := host.YAMLMCPEntry("arkism", map[string]any{"type": "stdio", "command": client, "args": args})
	if has {
		if declared || instClientIn(prior) {
			entry = host.YAMLMCPKeep(existing.Raw, entry)
		}
		if text, err = host.YAMLMCPRemove(text, "arkism"); err != nil {
			return err
		}
	}
	if text, err = host.YAMLMCPAdd(text, "arkism", entry); err != nil {
		return err
	}
	if text, err = instHermesHooks(text, installed); err != nil {
		return err
	}
	return s.editedText(path, text)
}

// instHermesHooks sets Arkism's two shell hooks. Hermes asks the person to allow each one and remembers the exact
// command, so one that still starts a program that is there stays as it is; the allowing itself is never done here.
func instHermesHooks(text, client string) (string, error) {
	commands, err := host.YAMLHookCommands(text)
	if err != nil {
		return "", err
	}
	want := host.HermesHookCommand(client)
	for _, event := range host.HermesHookEvents {
		if slices.ContainsFunc(commands[event], func(c string) bool {
			return instHermesHook(c) && (c == want || isFile(host.HermesHookClient(c)))
		}) {
			continue
		}
		if text, err = host.YAMLHookRemove(text, event, instHermesHook); err != nil {
			return "", err
		}
		if text, err = host.YAMLHookAdd(text, event, want, instHermesHookSeconds); err != nil {
			return "", err
		}
	}
	return text, nil
}

const instHermesHookSeconds = 30 // Hermes stops a hook there in any case

// instHermesHook reports a hook that starts an Arkism program, wherever it lies.
func instHermesHook(command string) bool {
	return strings.TrimSuffix(strings.ToLower(filepath.Base(host.HermesHookClient(command))), ".exe") == "arkism"
}

// instHermesRemove drops Arkism's hooks from config.yaml, and its server entry when that starts the installed client.
func instHermesRemove(text string) (string, error) {
	for _, event := range host.HermesHookEvents {
		if out, err := host.YAMLHookRemove(text, event, instHermesHook); err == nil { // a layout the installer refused holds no hook of ours
			text = out
		}
	}
	servers, err := host.YAMLMCPServers(text)
	if err != nil {
		return text, nil // nor a server
	}
	if s, ok := servers["arkism"]; !ok || !instClientIn(str(s.Def["command"])) {
		return text, nil
	}
	return host.YAMLMCPRemove(text, "arkism")
}

// instUninstallMore takes out what instInstallMore wrote.
func instUninstallMore(userRoot string, editJSON func(string, func(host.Obj) host.Obj) error,
	editText func(string, func(string) (string, error)) error) []func() error {
	var steps []func() error
	for _, t := range instMoreTargets(userRoot) {
		steps = append(steps, func() error { return editJSON(t.file, t.drop) })
		if other := t.file + "c"; t.id == "opencode" && isFile(other) { // the entry went there while it was the only file
			steps = append(steps, func() error { return editJSON(other, t.drop) })
		}
	}
	steps = append(steps, func() error { return editText(instHermesConfig(userRoot), instHermesRemove) })
	guide := filepath.Join(instOpenCodeDir(userRoot), "AGENTS.md")
	steps = append(steps, func() error {
		return editText(guide, func(text string) (string, error) { return instGuidanceRemove(text, "arkism"), nil })
	})
	return steps
}
