package capture

// Undoing install-arkism-windows: every hook, MCP entry and guidance section the installer wrote
// is taken out again, and nothing else is touched. Each changed file is backed up first, in the
// same backups/<time>/manifest.json layout the installer uses.

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"

	"github.com/FelixBaek/arkism/internal/host"
)

// instGuideHeader is the first line the installer writes into a guide file it creates.
const instGuideHeader = "# Arkism 중앙 연결"

// remove backs a file up and deletes it. A linked file is emptied instead: deleting the link would
// leave our text in the file it points to.
func (s *instSaver) remove(path string) (err error) {
	if !exists(path) {
		return nil
	}
	if isSymlink(path) {
		return s.write(path, nil)
	}
	defer instNamed(path, &err)
	if err := s.keep(path); err != nil {
		return err
	}
	return os.Remove(path)
}

// instOursCommand reports whether an MCP entry starts the installed Arkism client.
func instOursCommand(entry any) bool {
	o, ok := entry.(host.Obj)
	if !ok {
		return false
	}
	command, _ := o.Get("command")
	// JSON command is one executable, unlike a hook command line.
	executable, ok := command.(string)
	if !ok {
		return false
	}
	executable = strings.ReplaceAll(executable, "\\", "/")
	return strings.EqualFold(filepath.Base(executable), "arkism.exe") || strings.HasSuffix(executable, instUnixClient)
}

// instClientIn reports whether text runs the installed client (Windows, macOS or Linux).
func instClientIn(text string) bool {
	text = filepath.ToSlash(strings.ToLower(text))
	return strings.Contains(text, "arkism.exe") || strings.Contains(text, instUnixClient)
}

// instGuidanceRemove drops the sections instGuidance adds and keeps every other line.
func instGuidanceRemove(text, server string) string {
	for _, kv := range instSections(server) {
		header := regexp.MustCompile(`^## ` + regexp.QuoteMeta(kv.Key) + `[ \t]*$`)
		var out strings.Builder
		skipping := false
		for _, line := range strings.SplitAfter(text, "\n") {
			body := strings.TrimSuffix(line, "\n")
			if skipping && instHeadingStop.MatchString(body) {
				skipping = false
			}
			if !skipping && strings.HasSuffix(line, "\n") && header.MatchString(body) {
				skipping = true
				continue
			}
			if !skipping {
				out.WriteString(line)
			}
		}
		text = out.String()
	}
	if t := pyRstrip(text); t != "" {
		return t + "\n"
	}
	return ""
}

// instCodexRemove takes out the [mcp_servers.skill-router] table the installer wrote; a table of
// that name that starts something else is left alone.
func instCodexRemove(text string) (string, error) {
	sections, named, err := instServers(text)
	if err != nil {
		return "", err
	}
	if !named["skill-router"] {
		return text, nil
	}
	span, ok := sections["skill-router"]
	if !ok {
		return "", errInstTOML
	}
	if !instClientIn(text[span[0]:span[1]]) {
		return text, nil
	}
	text = pyRstrip(text[:span[0]]) + "\n" + strings.TrimLeft(text[span[1]:], "\n")
	if t := pyRstrip(text); t != "" {
		return t + "\n", nil
	}
	return "", nil
}

// instDropOurHooks removes the installer's handlers from every event of a hooks object.
func instDropOurHooks(hooks *host.Obj) {
	events := make([]string, 0, len(*hooks))
	for _, kv := range *hooks {
		events = append(events, kv.Key)
	}
	for _, event := range events {
		instMergeHooks(hooks, event, nil)
	}
}

func instUninstall(userRoot, roaming, local string) (summary host.Obj, notes []string, err error) {
	defer recovered(&err)
	if userRoot == "" {
		userRoot = host.Home
	}
	if roaming == "" {
		roaming = instRoaming(userRoot)
	}
	if local == "" && runtime.GOOS == "windows" {
		local = os.Getenv("LOCALAPPDATA")
	}
	folder := filepath.Join(userRoot, ".config", "arkism")
	s := newInstSaver(folder, "-remove")

	// JSON files: only write the ones that change.
	editJSON := func(path string, edit func(data host.Obj) host.Obj) (err error) {
		defer instNamed(path, &err)
		if !exists(path) {
			return nil
		}
		data, err := instJSON(path)
		if err != nil {
			return err
		}
		before := instDumps(data)
		data = edit(data)
		if instDumps(data) == before {
			return nil
		}
		return s.json(path, data)
	}
	editText := func(path string, edit func(string) (string, error)) (err error) {
		defer instNamed(path, &err)
		if !exists(path) {
			return nil
		}
		before, err := instRead(path)
		if err != nil {
			return err
		}
		after, err := edit(before)
		if err != nil || after == before {
			return err
		}
		if strings.TrimSpace(after) == "" || strings.TrimSpace(after) == instGuideHeader {
			return s.remove(path)
		}
		return s.editedText(path, after)
	}
	dropHooks := func(data host.Obj) host.Obj {
		if _, has := data.Get("hooks"); !has {
			return data
		}
		hooks := instChild(data, "hooks")
		instDropOurHooks(&hooks)
		if len(hooks) == 0 {
			data.Del("hooks")
		} else {
			data.Set("hooks", hooks)
		}
		return data
	}
	dropServer := func(key, name string) func(host.Obj) host.Obj {
		return func(data host.Obj) host.Obj {
			if _, has := data.Get(key); !has {
				return data
			}
			servers := instChild(data, key)
			if entry, ok := servers.Get(name); ok && instOursCommand(entry) {
				servers.Del(name)
				data.Set(key, servers)
			}
			return data
		}
	}

	codex := filepath.Join(userRoot, instCodex)
	steps := []func() error{
		func() error { return editJSON(filepath.Join(codex, "hooks.json"), dropHooks) },
		func() error { return editText(filepath.Join(codex, "config.toml"), instCodexRemove) },
		func() error { return editJSON(filepath.Join(userRoot, ".claude", "settings.json"), dropHooks) },
		func() error {
			return editJSON(filepath.Join(userRoot, ".claude.json"), dropServer("mcpServers", "skill-router"))
		},
		func() error {
			return editJSON(filepath.Join(userRoot, instGemini, "settings.json"), dropServer("mcpServers", "skill-router"))
		},
		func() error {
			return editJSON(instAgyFile(userRoot, "hooks.json"), func(data host.Obj) host.Obj { return instAgyHooks(data, nil) })
		},
		func() error {
			return editJSON(instAgyFile(userRoot, "mcp_config.json"), dropServer("mcpServers", "skill-router"))
		},
		func() error { return editText(filepath.Join(userRoot, ".grok", "config.toml"), instCodexRemove) },
		func() error {
			return editJSON(filepath.Join(userRoot, ".zcode", "cli", "config.json"), func(data host.Obj) host.Obj {
				if _, has := data.Get("mcp"); has {
					mcp := instChild(data, "mcp")
					if _, has := mcp.Get("servers"); has {
						servers := instChild(mcp, "servers")
						if entry, ok := servers.Get("arkism"); ok && instOursCommand(entry) {
							servers.Del("arkism")
							mcp.Set("servers", servers)
							data.Set("mcp", mcp)
						}
					}
				}
				if _, has := data.Get("hooks"); has {
					hooks := instChild(data, "hooks")
					if _, has := hooks.Get("events"); has {
						events := instChild(hooks, "events")
						instDropOurHooks(&events)
						hooks.Set("events", events)
						data.Set("hooks", hooks)
					}
				}
				return data
			})
		},
	}
	steps = append(steps, instUninstallMore(userRoot, editJSON, editText)...)
	desktops, err := instClaudeDesktopConfigs(roaming, local)
	if err != nil {
		return nil, nil, err
	}
	for _, path := range desktops {
		path := path
		steps = append(steps, func() error { return editJSON(path, dropServer("mcpServers", "arkism")) })
	}
	// Guidance: the same files the installer may have written, including an AGENTS.override.md.
	guides := [][2]string{{filepath.Join(codex, "AGENTS.md"), "skill-router"}, {filepath.Join(codex, "AGENTS.override.md"), "skill-router"},
		{filepath.Join(userRoot, ".claude", "CLAUDE.md"), "skill-router"}, {filepath.Join(userRoot, ".zcode", "AGENTS.md"), "arkism"},
		{filepath.Join(userRoot, instGemini, "GEMINI.md"), "skill-router"}, {filepath.Join(userRoot, ".dsh", "AGENTS.md"), "arkism"}}
	for _, g := range guides {
		g := g
		steps = append(steps, func() error {
			return editText(g[0], func(text string) (string, error) { return instGuidanceRemove(text, g[1]), nil })
		})
	}
	profiles, _ := filepath.Glob(filepath.Join(globEscape(filepath.Join(userRoot, ".dsh", "profiles")), "*", "cordis.patch.yml"))
	for _, path := range profiles {
		path := path
		steps = append(steps, func() error {
			return editText(path, func(text string) (string, error) {
				out := pyRstrip(instDeepseekBlock.ReplaceAllString(text, ""))
				if out == "" {
					return "[]\n", nil
				}
				return out + "\n", nil
			})
		})
	}
	steps = append(steps, func() error { return s.remove(filepath.Join(folder, "hook-codex.cmd")) },
		func() error { return s.remove(filepath.Join(folder, instAgyWrapper)) },
		func() error {
			if err := os.Remove(instRecord(userRoot)); !os.IsNotExist(err) {
				return err
			}
			return nil
		})
	for _, name := range instSupport {
		steps = append(steps, func() error { return s.remove(filepath.Join(folder, name)) })
	}
	// Remove the known tasks as well as their registration helpers; unrelated tasks stay intact.
	var tasks []string
	steps = append(steps, func() error { tasks = instRemoveTasks(); return nil })
	for _, step := range steps {
		// A file that cannot be edited stays as it is; the rest is still taken out.
		var file *instFileError
		if err := step(); errors.As(err, &file) {
			if raw, err := os.ReadFile(file.path); err != nil || instClientIn(string(raw)) { // else nothing of ours is in it
				s.skip(file.path, file.err.Error())
			}
		} else if err != nil {
			return nil, nil, err
		}
	}
	files := make([]any, len(s.manifest))
	for i, kv := range s.manifest {
		files[i] = kv.Key
	}
	summary = host.Obj{{Key: "removed", Value: true}, {Key: "backup", Value: s.backup}, {Key: "files", Value: files},
		{Key: "scheduled_tasks", Value: stringsAnyCapture(tasks)}}
	if len(s.skipped) > 0 {
		summary.Set("skipped", s.skipped)
	}
	return summary, s.notes, nil
}

// instTaskNames are the scheduled tasks the PC scripts register.
var instTaskNames = []string{"Arkism-Work-Drain-claude_code", "Arkism-Work-Drain-codex", "Arkism-Work-Drain-zcode", "Arkism-Zcode-Export"}

// instRemoveTasks deletes those tasks; tests replace it. Off Windows there are none.
var instRemoveTasks = func() []string {
	if runtime.GOOS != "windows" {
		return nil
	}
	var removed []string
	for _, name := range instTaskNames {
		cmd := exec.Command("schtasks", "/Delete", "/TN", name, "/F")
		detach(cmd)
		if cmd.Run() == nil {
			removed = append(removed, name)
		}
	}
	return removed
}

func stringsAnyCapture(in []string) []any {
	out := make([]any, len(in))
	for i, v := range in {
		out[i] = v
	}
	return out
}

func uninstMain(args []string, _ io.Reader, stdout, stderr io.Writer) int {
	if len(args) > 0 { // --help used to uninstall
		fmt.Fprintln(stderr, "usage: arkism uninstall-arkism")
		return 2
	}
	summary, notes, err := instUninstall("", "", "")
	if err != nil {
		fmt.Fprintln(stderr, "arkism uninstall-arkism:", err)
		return 1
	}
	fmt.Fprintln(stdout, host.MustDumps(summary, host.DumpOpts{NoASCII: true}))
	for _, note := range notes {
		fmt.Fprintln(stderr, "arkism uninstall-arkism: skipped", note)
	}
	if len(notes) > 0 {
		fmt.Fprintln(stderr, "arkism uninstall-arkism: the files above may still name Arkism. Fix them and run it again.")
		return 1
	}
	return 0
}

func init() {
	host.Register("uninstall-arkism", uninstMain)
	host.Register("uninstall-arkism-windows", uninstMain)
}
