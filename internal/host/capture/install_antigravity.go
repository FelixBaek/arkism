package capture

import (
	"path/filepath"
	"strings"

	"github.com/FelixBaek/arkism/internal/host"
)

// Antigravity's app, CLI and IDE share ~/.gemini/config: named hooks in hooks.json and the MCP servers in
// mcp_config.json. Its rules for every project are ~/.gemini/GEMINI.md, the file Gemini CLI reads too.

const (
	instAgyHook    = "arkism"               // our hook's name in hooks.json
	instAgyWrapper = "hook-antigravity.cmd" // Windows
)

func instAgyFile(userRoot, name string) string {
	return filepath.Join(userRoot, instGemini, "config", name)
}

// instAntigravity prepares the hooks, the MCP server and the rules.
func instAntigravity(s *instSaver, userRoot, client string, windows bool) error {
	command, wrapper := instAgyCommand(client, windows)
	if wrapper != "" {
		// %~dp0 is the wrapper's own folder, whatever letters the user's name has.
		if err := s.text(wrapper, "@echo off\n\"%~dp0"+filepath.Base(client)+"\" windows hook antigravity\n"); err != nil {
			return err
		}
	}
	if err := instAgyHooksFile(s, instAgyFile(userRoot, "hooks.json"), command); err != nil {
		return err
	}
	if err := instSetServer(s, instAgyFile(userRoot, "mcp_config.json"), "skill-router", instMCP(client, "antigravity")); err != nil {
		return err
	}
	return instGuide(s, filepath.Join(userRoot, instGemini, "GEMINI.md"), "skill-router")
}

// instAgyCommand is the line Antigravity hands to sh. On Windows it hands it to cmd.exe, which mangles a quoted
// program followed by arguments: there it is a wrapper that needs no quotes, named from the folder of hooks.json,
// where hooks are run, when its full path would need them.
func instAgyCommand(client string, windows bool) (command, wrapper string) {
	if !windows {
		return `"` + client + `" windows hook antigravity`, ""
	}
	wrapper = filepath.Join(filepath.Dir(client), instAgyWrapper)
	if strings.ContainsAny(wrapper, " \t&()[]{}^=;!'+,`~%") {
		return `..\..\.config\arkism\` + instAgyWrapper, wrapper
	}
	return wrapper, wrapper
}

func instAgyHooksFile(s *instSaver, path, command string) (err error) {
	defer instNamed(path, &err)
	data, err := instJSON(path)
	if err != nil {
		return err
	}
	return s.json(path, instAgyHooks(data, host.Obj{{Key: "type", Value: "command"}, {Key: "command", Value: command}, {Key: "timeout", Value: 45}}))
}

// instAgyHooks puts handler where our handlers were, or takes ours out when it is nil. Handlers of the person's own
// stay, and so does the choice to switch the hook off.
func instAgyHooks(data, handler host.Obj) host.Obj {
	hook, handlers := host.Obj{}, 0
	for _, kv := range instChild(data, instAgyHook) {
		list, isList := kv.Value.([]any)
		var keep []any
		for _, h := range list {
			if !instOurs(instHandler(h)) {
				keep = append(keep, h)
			}
		}
		handlers += len(keep)
		if !isList {
			hook.Set(kv.Key, kv.Value) // "enabled"
		} else if len(keep) > 0 {
			hook.Set(kv.Key, keep)
		}
	}
	if handler != nil {
		for _, event := range []string{"SessionStart", "PreInvocation"} { // the two agyHook answers
			current, _ := hook.Get(event)
			list, _ := current.([]any)
			hook.Set(event, append(list, handler))
			handlers++
		}
	}
	if handlers == 0 {
		data.Del(instAgyHook)
	} else {
		data.Set(instAgyHook, hook)
	}
	return data
}
