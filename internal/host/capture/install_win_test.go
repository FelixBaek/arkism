package capture

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/FelixBaek/arkism/internal/host"
)

type instGoldenFile struct {
	Exe  string `json:"exe"`
	TOML []struct {
		In     string  `json:"in"`
		Origin string  `json:"origin"`
		Out    *string `json:"out"`
	} `json:"toml"`
	Guidance []struct {
		In     string `json:"in"`
		Server string `json:"server"`
		Out    string `json:"out"`
	} `json:"guidance"`
	Deepseek []struct {
		In  string  `json:"in"`
		Out *string `json:"out"`
	} `json:"deepseek"`
	HooksIn  string `json:"hooks_in"`
	HooksOut string `json:"hooks_out"`
}

func instNoSSHHost(t *testing.T) {
	t.Setenv("ARKISM_SSH_HOST", "")
	os.Unsetenv("ARKISM_SSH_HOST")
}

// Golden: preserve installation contracts and the managed client guidance.
func TestInstGolden(t *testing.T) {
	instNoSSHHost(t)
	var g instGoldenFile
	boundaryGolden(t, "inst_windows.json", &g)
	for _, c := range g.TOML {
		out, err := instCodexConfig(c.In, g.Exe, c.Origin)
		if c.Out == nil {
			if err == nil {
				t.Errorf("toml %q accepted:\n%s", c.In, out)
			}
		} else if err != nil || out != *c.Out {
			t.Errorf("toml %q (%s): %v\n%q\nwant\n%q", c.In, c.Origin, err, out, *c.Out)
		}
	}
	for _, c := range g.Guidance {
		if out := instGuidance(c.In, c.Server); out != c.Out {
			t.Errorf("guidance %q:\n%q\nwant\n%q", c.In, out, c.Out)
		}
	}
	for _, c := range g.Deepseek {
		out, err := instDeepseekPatch(c.In, g.Exe)
		if c.Out == nil {
			if err == nil {
				t.Errorf("deepseek %q accepted", c.In)
			}
		} else if err != nil || out != *c.Out {
			t.Errorf("deepseek %q: %v\n%q\nwant\n%q", c.In, err, out, *c.Out)
		}
	}
	v, _ := loadsOrdered([]byte(g.HooksIn))
	data := pyNorm(v).(host.Obj)
	hooks := instChild(data, "hooks")
	instRemoveHoncho(hooks)
	handler := host.Obj{{Key: "type", Value: "command"}, {Key: "command", Value: "new"}, {Key: "timeout", Value: 45}}
	for _, event := range []string{"SessionStart", "UserPromptSubmit", "Stop", "SessionEnd"} {
		instMergeHooks(&hooks, event, handler)
	}
	instMergeHooks(&hooks, "SessionEnd", nil)
	data.Set("hooks", hooks)
	if out := instDumps(data) + "\n"; out != g.HooksOut {
		t.Errorf("hooks:\n%s\nwant\n%s", out, g.HooksOut)
	}
}

func TestInstMergeHooksRecognisesTheInstalledBinary(t *testing.T) {
	hooks := host.Obj{{Key: "Stop", Value: []any{
		host.Obj{{Key: "hooks", Value: []any{host.Obj{{Key: "command", Value: `"C:/u/.config/arkism/ARKISM.EXE" windows hook claude_code`}}}}},
		host.Obj{{Key: "hooks", Value: []any{host.Obj{{Key: "command", Value: `C:\u\.config\arkism\arkism.exe`}, {Key: "args", Value: []any{"windows", "hook", "zcode"}}}}}},
		host.Obj{{Key: "hooks", Value: []any{host.Obj{{Key: "command", Value: "keep"}}}}},
	}}}
	instMergeHooks(&hooks, "Stop", nil)
	if got := host.MustDumps(hooks, host.DumpOpts{}); got != `{"Stop": [{"hooks": [{"command": "keep"}]}]}` {
		t.Fatal(got)
	}
}

func TestInstDeepseekProfilesPreserveOverlaysAndReinstallWithoutDuplicates(t *testing.T) {
	instNoSSHHost(t)
	root := t.TempDir()
	var patches []string
	for _, name := range []string{"web", "desktop", "headless"} {
		profile := filepath.Join(root, ".dsh", "profiles", name)
		os.MkdirAll(profile, 0o755)
		os.WriteFile(filepath.Join(profile, "cordis.yml"), []byte("[]"), 0o644)
		os.WriteFile(filepath.Join(profile, "package.json"), []byte("{}"), 0o644)
		p := filepath.Join(profile, "cordis.patch.yml")
		os.WriteFile(p, []byte("- id: custom\n  disabled: true\n"), 0o644)
		patches = append(patches, p)
	}
	save := func(path string, data []byte) error { return os.WriteFile(path, data, 0o644) }
	read := func() []string {
		var out []string
		for _, p := range patches {
			raw, _ := os.ReadFile(p)
			out = append(out, string(raw))
		}
		return out
	}
	if err := instInstallDeepseek(save, root, "relay.exe"); err != nil {
		t.Fatal(err)
	}
	before := read()
	if err := instInstallDeepseek(save, root, "relay.exe"); err != nil {
		t.Fatal(err)
	}
	for i, content := range read() {
		if content != before[i] || !strings.HasPrefix(content, "- id: custom\n  disabled: true\n") ||
			strings.Count(content, `"id": "arkism-mcp"`) != 1 || !strings.Contains(content, `"command": "relay.exe", "args": ["windows", "mcp", "deepseek"]`) {
			t.Fatal(content)
		}
	}
	guide, _ := os.ReadFile(filepath.Join(root, ".dsh", "AGENTS.md"))
	if !strings.Contains(string(guide), "새 대화를 시작할 때") {
		t.Fatal(string(guide))
	}
	for _, text := range []string{"# BEGIN ARKISM DEEPSEEK\n", "- id: arkism-mcp\n"} {
		if _, err := instDeepseekPatch(text, "relay"); err == nil {
			t.Fatal(text)
		}
	}
}

func TestInstGuidancePreservesSameLevelAndParentSections(t *testing.T) {
	for _, title := range []string{"스킬 사용", "지속 메모리", "워크플로우 실행"} {
		for _, heading := range []string{"# 보안 지침", "## Other", "##\tOther", "  # Parent", "##"} {
			preserved := heading + "\nKeep this rule.\n"
			before := "# Keep\n\n## " + title + "\nOld rule.\n### Old subsection\nOld details.\n\n" + preserved
			after := instGuidance(before, "skill-router")
			if !strings.Contains(after, preserved) || strings.Contains(after, "Old rule.") || strings.Contains(after, "Old details.") ||
				instGuidance(after, "skill-router") != after {
				t.Fatal(title, heading, after)
			}
		}
	}
}

func TestInstCodexQuotedTablesAreUpdatedAndUnhandledLayoutsFail(t *testing.T) {
	for _, q := range []string{`"%s"`, `'%s'`, `%s`} {
		f := func(s string) string { return strings.Replace(q, "%s", s, 1) }
		before := `  [ "mcp_servers" . ` + f("skill-router") + " ]\ncommand=\"C:/old/arkism_windows.py\"\nargs=[]\n\n[mcp_servers . " + f("honcho") + "]\ncommand=\"legacy\"\n  " + f("enabled") + "=true"
		out, err := instCodexConfig(before, "C:/arkism.exe", "codex")
		if err != nil || !strings.Contains(out, "[mcp_servers.skill-router]\ncommand = \"C:/arkism.exe\"\nargs = [\"windows\", \"mcp\", \"codex\"]\nenabled = true\n") ||
			!strings.Contains(out, "enabled = false\ncommand=\"legacy\"") || strings.Contains(out, "=true") {
			t.Fatal(out, err)
		}
	}
	if _, err := instCodexConfig("[mcp_servers]\nskill-router={command=\"old\",args=[]}\n", "x", "codex"); err != errInstTOML {
		t.Fatal(err)
	}
	for _, own := range []string{"command = \"mine\"", "url = \"https://mine.example/mcp\""} {
		if _, err := instCodexConfig("[mcp_servers.skill-router]\n"+own+"\n", "x", "codex"); err == nil || !strings.Contains(err.Error(), "its own MCP server") {
			t.Fatal(own, err)
		}
	}
	if out, _ := instCodexConfig("[mcp_servers.honcho]", "x", "codex"); !strings.Contains(out, "[mcp_servers.honcho]\nenabled = false\n") {
		t.Fatal(out)
	}
}

// instInstallFixture is a home with Codex, Claude Code and ZCode installed but never configured.
func instInstallFixture(t *testing.T) string {
	instNoSSHHost(t)
	root := t.TempDir()
	for _, agent := range []string{instCodex, ".claude", ".zcode"} {
		if err := os.Mkdir(filepath.Join(root, agent), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func instRun(t *testing.T, root string) {
	if _, _, err := instInstall(root, filepath.Join(root, "roaming"), filepath.Join(root, "local")); err != nil {
		t.Fatal(err)
	}
}

func instLoad(t *testing.T, path string) map[string]any {
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	m, err := loadObjBytes(raw)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestInstInstallIsIdempotentPreservesUnrelatedSettingsAndBacksUpEveryChange(t *testing.T) {
	root := instInstallFixture(t)
	codex := filepath.Join(root, ".codex")
	os.Mkdir(codex, 0o755)
	before := "[mcp_servers.skill-router]\ncommand=\"python\"\nargs=[\"C:/old/arkism_windows.py\"]\n\n[mcp_servers.honcho]\nurl=\"https://old.example/mcp\"\n\n[mcp_servers.other]\ncommand=\"keep\"\nargs=[\"[literal]\"]\n"
	os.WriteFile(filepath.Join(codex, "config.toml"), []byte(before), 0o644)
	os.WriteFile(filepath.Join(codex, "hooks.json"), []byte(`{"hooks": {"Stop": [{"matcher": "", "hooks": [{"type": "command", "command": "honcho writeback"}, {"type": "command", "command": "keep hook"}]}],`+
		`"SessionStart": [{"hooks": [{"type": "command", "command": "python arkism_contract.py"}]}]}}`), 0o644)
	os.WriteFile(filepath.Join(codex, "AGENTS.md"), []byte("# Keep\n\n## Other\nKeep this rule.\n\n## 스킬 사용\nOld rule.\n"), 0o644)
	zcode := filepath.Join(root, ".zcode", "cli", "config.json")
	os.MkdirAll(filepath.Dir(zcode), 0o755)
	os.WriteFile(zcode, []byte(`{"hooks": {"events": {"SessionEnd": [{"hooks": [{"command": "python", "args": ["arkism_windows.py", "hook", "zcode"]}]}], "Stop": [{"hooks": [{"command": "keep"}]}]}}}`), 0o644)
	instRun(t, root)
	instRun(t, root)

	zevents := instLoad(t, zcode)["hooks"].(map[string]any)["events"].(map[string]any)
	if len(zevents) != 3 || zevents["SessionEnd"] != nil || !eq(zevents["Stop"].([]any)[0].(map[string]any)["hooks"], []any{map[string]any{"command": "keep"}}) {
		t.Fatal(zevents)
	}
	config := lfText(t, filepath.Join(codex, "config.toml"))
	if !strings.Contains(config, "[mcp_servers.other]\ncommand=\"keep\"\nargs=[\"[literal]\"]\n") ||
		!strings.Contains(config, "[mcp_servers.honcho]\nenabled = false\n") || strings.Count(config, "[mcp_servers.skill-router]") != 1 {
		t.Fatal(config)
	}
	updated := instLoad(t, filepath.Join(codex, "hooks.json"))["hooks"].(map[string]any)
	stop := updated["Stop"].([]any)
	start := updated["SessionStart"].([]any)
	if !eq(stop[0].(map[string]any)["hooks"], []any{map[string]any{"type": "command", "command": "keep hook"}}) || len(stop) != 2 || len(start) != 2 ||
		start[0].(map[string]any)["hooks"].([]any)[0].(map[string]any)["command"] != "python arkism_contract.py" ||
		len(updated["UserPromptSubmit"].([]any)) != 1 || len(updated["SessionEnd"].([]any)) != 1 {
		t.Fatal(updated)
	}
	folder := filepath.Join(root, ".config", "arkism")
	hook := `"` + filepath.Join(folder, instClient) + `" windows hook codex`
	if runtime.GOOS == "windows" {
		cmd, _ := os.ReadFile(filepath.Join(folder, "hook-codex.cmd"))
		if !strings.Contains(string(cmd), hook) {
			t.Fatal(string(cmd))
		}
	} else {
		ours := updated["SessionEnd"].([]any)[0].(map[string]any)["hooks"].([]any)[0].(map[string]any)["command"]
		if ours != hook || exists(filepath.Join(folder, "hook-codex.cmd")) {
			t.Fatal(ours)
		}
		if fi, err := os.Stat(filepath.Join(folder, instClient)); err != nil || fi.Mode()&0o100 == 0 {
			t.Fatal("installed client is not executable", err)
		}
	}
	if !isFile(filepath.Join(folder, instClient)) {
		t.Fatal("client not installed")
	}
	manifests, _ := filepath.Glob(filepath.Join(folder, "backups", "*", "manifest.json"))
	backedUp := false
	for _, m := range manifests {
		if saved, ok := instLoad(t, m)[filepath.Join(codex, "config.toml")].(string); ok {
			raw, _ := os.ReadFile(saved)
			backedUp = backedUp || string(raw) == before
		}
	}
	if len(manifests) != 2 || !backedUp {
		t.Fatal(manifests, backedUp)
	}
	guide, _ := os.ReadFile(filepath.Join(codex, "AGENTS.md"))
	zguide, _ := os.ReadFile(filepath.Join(root, ".zcode", "AGENTS.md"))
	if !strings.Contains(string(guide), "Keep this rule.") || strings.Contains(string(guide), "Old rule.") || strings.Count(string(guide), "## 스킬 사용") != 1 ||
		!strings.Contains(string(guide), "`skill-router` MCP") || !strings.Contains(string(zguide), "`arkism` MCP") {
		t.Fatal(string(guide))
	}
	claude := instLoad(t, filepath.Join(root, ".claude.json"))["mcpServers"].(map[string]any)["skill-router"]
	if !eq(claude, map[string]any{"command": filepath.Join(folder, instClient), "args": []any{"windows", "mcp", "claude_code"}}) {
		t.Fatal(claude)
	}
	if exists(filepath.Join(root, ".agents", "skills")) {
		t.Fatal("skills folder written")
	}
}

func TestInstInstallPointsInstalledGeminiAndGrokAtTheHubAndSkipsAbsentOnes(t *testing.T) {
	root := instInstallFixture(t)
	instRun(t, root)
	if exists(filepath.Join(root, ".gemini")) || exists(filepath.Join(root, ".grok")) {
		t.Fatal("absent clients written")
	}
	os.Mkdir(filepath.Join(root, ".gemini"), 0o755)
	old := `{"mcpServers": {"skill-router": {"command": "py", "args": ["C:/Users/x/.skill-router/skill_router.py"]}, "pencil": {"command": "pen"}},` +
		` "hooks": {"AfterAgent": [{"hooks": [{"type": "command", "command": "keep"}]}]}}`
	os.WriteFile(filepath.Join(root, ".gemini", "settings.json"), []byte(old), 0o644)
	os.Mkdir(filepath.Join(root, ".grok"), 0o755)
	os.WriteFile(filepath.Join(root, ".grok", "config.toml"), []byte("[cli]\ninstaller = \"npm\"\n\n[[marketplace.sources]]\nname = \"xAI Official\"\n"), 0o644)
	instRun(t, root)
	instRun(t, root)
	gemini := instLoad(t, filepath.Join(root, ".gemini", "settings.json"))
	oldData, _ := loadObjBytes([]byte(old))
	servers := gemini["mcpServers"].(map[string]any)
	if !eq(servers["skill-router"].(map[string]any)["args"], []any{"windows", "mcp", "gemini"}) || !eq(servers["pencil"], map[string]any{"command": "pen"}) ||
		!eq(gemini["hooks"], oldData["hooks"]) {
		t.Fatal(gemini)
	}
	grok := lfText(t, filepath.Join(root, ".grok", "config.toml"))
	if !strings.HasPrefix(grok, "[cli]\ninstaller = \"npm\"\n\n[[marketplace.sources]]\nname = \"xAI Official\"\n") ||
		strings.Count(grok, `args = ["windows", "mcp", "grok"]`) != 1 {
		t.Fatal(grok)
	}
	guide, _ := os.ReadFile(filepath.Join(root, ".gemini", "GEMINI.md"))
	if !strings.Contains(string(guide), "`skill-router` MCP") {
		t.Fatal(string(guide))
	}
}

// A settings file nobody can edit safely leaves that agent exactly as it was and is named with the
// reason; the other agents are connected all the same, and fixing the file is enough to connect it.
func TestInstBrokenConfigSkipsOnlyThatAgent(t *testing.T) {
	for _, c := range []struct{ file, text, reason string }{
		{".claude/settings.json", `{"hooks": {bad`, "not valid JSON"},
		{".claude/settings.json", `{"hooks": `, "ends too early"},
		{".claude/settings.json", "{\n  // mine\n  \"model\": \"x\"\n}\n", "not valid JSON"},
		{".claude/settings.json", `{"theme": "dark",}`, "not valid JSON"},
		{".claude/settings.json", `{"hooks": []}`, "hooks is not an object"},
		{".claude.json", `[1]`, "not a JSON object"},
		{".claude.json", `{`, "ends too early"},
		{".codex/hooks.json", `nonsense`, "not valid JSON"},
		{".codex/hooks.json", "{ // mine\n}", "not valid JSON"},
		{".codex/config.toml", "[mcp_servers]\nskill-router={command=\"old\"}\n", "unsupported MCP TOML layout"},
		{".zcode/cli/config.json", `{"hooks": 1}`, "hooks is not an object"},
		{".zcode/cli/config.json", `{"mcp": 1}`, "mcp is not an object"},
		{".gemini/settings.json", `[]`, "not a JSON object"},
	} {
		root := instInstallFixture(t)
		path := filepath.Join(root, filepath.FromSlash(c.file))
		os.MkdirAll(filepath.Dir(path), 0o755)
		os.WriteFile(path, []byte(c.text), 0o644)
		summary, notes, err := instInstall(root, filepath.Join(root, "roaming"), filepath.Join(root, "local"))
		if err != nil {
			t.Fatal(c.file, err)
		}
		connected := []any{"codex", "claude_code", "zcode"}
		connected = slices.DeleteFunc(connected, func(id any) bool {
			return strings.HasPrefix(c.file, map[any]string{"codex": instCodex, "claude_code": ".claude", "zcode": ".zcode"}[id])
		})
		skipped, _ := summary.Get("skipped")
		agents, _ := summary.Get("agents")
		if !eq(skipped, []any{path}) || len(notes) != 1 || !strings.HasPrefix(notes[0], path+": ") || !strings.Contains(notes[0], c.reason) || !eq(agents, connected) {
			t.Fatal(c.file, skipped, notes, agents)
		}
		if raw, _ := os.ReadFile(path); string(raw) != c.text {
			t.Fatal(c.file, "changed:", string(raw))
		}
		// Nothing else of that agent was touched, and every other agent has its guide and our program.
		for guide, config := range map[string]string{".claude/CLAUDE.md": ".claude/settings.json", ".codex/AGENTS.md": ".codex/config.toml", ".zcode/AGENTS.md": ".zcode/cli/config.json"} {
			broken := strings.HasPrefix(c.file, strings.Split(guide, "/")[0])
			raw, _ := os.ReadFile(filepath.Join(root, filepath.FromSlash(config)))
			if exists(filepath.Join(root, filepath.FromSlash(guide))) == broken || strings.Contains(string(raw), instClient) == broken {
				t.Fatal(c.file, guide, "broken:", broken)
			}
		}
		os.WriteFile(path, nil, 0o644) // an empty file holds nothing to lose
		instRun(t, root)
		if !exists(filepath.Join(root, ".claude", "CLAUDE.md")) || !exists(filepath.Join(root, ".codex", "AGENTS.md")) || !exists(filepath.Join(root, ".zcode", "AGENTS.md")) {
			t.Fatal(c.file, "not connected after the repair")
		}
	}
}

// Settings files can hold API keys: a private one stays private, and a new one starts private. A link
// into a dotfiles folder stays a link, also when Arkism is taken out again.
func TestInstKeepsPermissionsAndLinks(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("links and permission bits need a POSIX file system")
	}
	root := instInstallFixture(t)
	dots := filepath.Join(root, "dots")
	os.Mkdir(dots, 0o755)
	private := filepath.Join(root, ".claude", "settings.json")
	os.WriteFile(private, []byte(`{}`), 0o600)
	os.WriteFile(filepath.Join(root, ".claude.json"), []byte(`{}`), 0o640)
	guide, config := filepath.Join(root, ".claude", "CLAUDE.md"), filepath.Join(root, ".codex", "config.toml")
	os.WriteFile(filepath.Join(dots, "CLAUDE.md"), nil, 0o644)
	os.WriteFile(filepath.Join(dots, "codex.toml"), []byte("model = \"x\"\n"), 0o644)
	os.Symlink("../dots/CLAUDE.md", guide)
	os.Symlink("../dots/codex.toml", config)
	instRun(t, root)
	for path, want := range map[string]os.FileMode{private: 0o600, filepath.Join(root, ".claude.json"): 0o640, filepath.Join(dots, "CLAUDE.md"): 0o644,
		filepath.Join(root, ".codex", "hooks.json"): 0o600, filepath.Join(root, ".config", "arkism", "backups"): 0o700} {
		if fi, err := os.Stat(path); err != nil || fi.Mode().Perm() != want {
			t.Fatal(path, fi.Mode().Perm(), want, err)
		}
	}
	if !isSymlink(guide) || !isSymlink(config) || !strings.Contains(lfText(t, filepath.Join(dots, "CLAUDE.md")), "`skill-router` MCP") ||
		!strings.Contains(lfText(t, filepath.Join(dots, "codex.toml")), "[mcp_servers.skill-router]") {
		t.Fatal("the linked files were replaced or not updated")
	}
	if _, _, err := instUninstall(root, filepath.Join(root, "roaming"), filepath.Join(root, "local")); err != nil {
		t.Fatal(err)
	}
	if !isSymlink(guide) || !isSymlink(config) || lfText(t, filepath.Join(dots, "CLAUDE.md")) != "" || lfText(t, filepath.Join(dots, "codex.toml")) != "model = \"x\"\n" {
		t.Fatal("Arkism's text was left behind the links")
	}
}

// instTree is every file under dir with its content, so that a test can say nothing changed.
func instTree(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		raw, _ := os.ReadFile(path) // a link that leads nowhere reads as nothing
		out[path] = d.Type().String() + " " + string(raw)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// All files of an agent are connected or none: hooks without the MCP server would send the agent to tools
// that are not there. That covers an entry of the user's own and a file that cannot be replaced.
func TestInstSkippedAgentIsLeftAsItWas(t *testing.T) {
	root := instInstallFixture(t)
	mine := filepath.Join(root, ".claude.json")
	os.WriteFile(mine, []byte(`{"mcpServers": {"skill-router": {"command": "mine"}}}`), 0o600)
	os.WriteFile(filepath.Join(root, ".codex", "hooks.json"), []byte(`{}`), 0o600)
	want := []any{mine}
	if runtime.GOOS != "windows" { // a link needs a POSIX file system
		config := filepath.Join(root, ".codex", "config.toml")
		os.Symlink(filepath.Join(root, "not-mounted", "config.toml"), config)
		want = []any{config, mine}
	}
	before := []map[string]string{instTree(t, filepath.Join(root, ".codex")), instTree(t, filepath.Join(root, ".claude"))}
	summary, notes, err := instInstall(root, filepath.Join(root, "roaming"), filepath.Join(root, "local"))
	if err != nil {
		t.Fatal(err)
	}
	if skipped, _ := summary.Get("skipped"); !eq(skipped, want) || !strings.HasSuffix(notes[len(notes)-1], "its own MCP server named skill-router") {
		t.Fatal(skipped, notes)
	}
	if !maps.Equal(before[1], instTree(t, filepath.Join(root, ".claude"))) || len(want) == 2 && !maps.Equal(before[0], instTree(t, filepath.Join(root, ".codex"))) {
		t.Fatal("a skipped agent was changed")
	}
	if !exists(filepath.Join(root, ".zcode", "AGENTS.md")) {
		t.Fatal("the other agent was not connected")
	}
}

// A file that fails after others were replaced (another program holds it) puts those back.
func TestInstCommitRollsBack(t *testing.T) {
	root := t.TempDir()
	old, fresh, last := filepath.Join(root, "old"), filepath.Join(root, "fresh"), filepath.Join(root, "last")
	os.WriteFile(old, []byte("mine"), 0o600)
	os.WriteFile(last, []byte("mine too"), 0o600)
	s := newInstSaver(root, "")
	var files []instWrite
	for _, path := range []string{old, fresh, last} {
		w, err := instStage(path, []byte("arkism"))
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, w)
	}
	files[2].file.Discard()
	if err := s.commit(files); err == nil || !strings.HasPrefix(err.Error(), last+": ") {
		t.Fatal(err)
	}
	if lfText(t, old) != "mine" || exists(fresh) || lfText(t, last) != "mine too" || len(s.manifest) != 0 {
		t.Fatal(instTree(t, root), s.manifest)
	}
}

// An agent that is not there gets no files. One installed later is connected once by the app's minute
// job, but never one whose entries the user took out, and nothing after an uninstall.
func TestInstConnectsOnlyInstalledAgentsAndNewOnesLater(t *testing.T) {
	instNoSSHHost(t)
	root := t.TempDir()
	roaming, local := filepath.Join(root, "roaming"), filepath.Join(root, "local")
	later := func(agents, skipped []any) {
		t.Helper()
		summary, _, err := connectNewAgents(root, roaming, local)
		if err != nil {
			t.Fatal(err)
		}
		if agents == nil {
			if summary != nil {
				t.Fatal("something to do:", summary)
			}
			return
		}
		got, _ := summary.Get("agents")
		left, _ := summary.Get("skipped")
		if !eq(got, agents) || !eq(left, or(skipped, nil)) {
			t.Fatal(got, left)
		}
	}
	later(nil, nil)
	if exists(filepath.Join(root, ".config")) {
		t.Fatal("connected before the first install")
	}
	instRun(t, root)
	for _, path := range []string{".codex", ".claude", ".claude.json", ".zcode", ".gemini", ".grok", "roaming"} {
		if exists(filepath.Join(root, path)) {
			t.Fatal("made settings for an agent that is not here:", path)
		}
	}
	later(nil, nil)
	os.Mkdir(filepath.Join(root, ".codex"), 0o755)
	hooks := filepath.Join(root, ".codex", "hooks.json")
	later([]any{"codex"}, nil)
	if instLoad(t, hooks)["hooks"].(map[string]any)["Stop"] == nil || exists(filepath.Join(root, ".claude")) {
		t.Fatal("a new agent was not connected on its own")
	}
	os.WriteFile(hooks, []byte(`{}`), 0o600) // the user took the hooks out
	later(nil, nil)
	if lfText(t, hooks) != "{}" {
		t.Fatal("connected again against the user's choice")
	}

	// One whose settings are broken is named every time, without a backup folder each, until it is repaired.
	os.Mkdir(filepath.Join(root, ".claude"), 0o755)
	settings := filepath.Join(root, ".claude", "settings.json")
	os.WriteFile(settings, []byte(`{bad`), 0o600)
	backups, _ := filepath.Glob(filepath.Join(root, ".config", "arkism", "backups", "*"))
	later([]any{"codex"}, []any{settings})
	later([]any{"codex"}, []any{settings})
	if now, _ := filepath.Glob(filepath.Join(root, ".config", "arkism", "backups", "*")); len(now) != len(backups) {
		t.Fatal("backups of nothing:", now)
	}
	os.WriteFile(settings, []byte(`{}`), 0o600)
	later([]any{"codex", "claude_code"}, nil)
	later(nil, nil)

	if _, _, err := instUninstall(root, roaming, local); err != nil {
		t.Fatal(err)
	}
	os.Mkdir(filepath.Join(root, ".gemini"), 0o755)
	later(nil, nil)
	if exists(filepath.Join(root, ".gemini", "settings.json")) {
		t.Fatal("connected after an uninstall")
	}
}

// The desktop app runs install-arkism --new every minute and keeps what it prints for the start card.
func TestInstNewCommand(t *testing.T) {
	instNoSSHHost(t)
	home := host.Home
	t.Cleanup(func() { host.Home = home })
	host.Home = t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("APPDATA", filepath.Join(host.Home, "roaming"))
	t.Setenv("LOCALAPPDATA", filepath.Join(host.Home, "local"))
	t.Setenv("PATH", "")
	run := func(args ...string) string {
		t.Helper()
		var out, errOut strings.Builder
		if code := host.Main(append([]string{"install-arkism"}, args...), nil, &out, &errOut); code != 0 {
			t.Fatal(args, code, errOut.String())
		}
		return out.String()
	}
	run()
	if out := run("--new"); out != "" {
		t.Fatal(out)
	}
	os.Mkdir(filepath.Join(host.Home, ".cursor"), 0o755)
	if out := run("--new"); !strings.Contains(out, `"agents": ["cursor"]`) || !strings.Contains(lfText(t, filepath.Join(host.Home, ".cursor", "mcp.json")), "arkism") {
		t.Fatal(out)
	}
	os.Mkdir(filepath.Join(host.Home, ".claude"), 0o755)
	os.WriteFile(filepath.Join(host.Home, ".claude", "settings.json"), []byte(`{bad`), 0o600)
	if out := run("--new"); !strings.Contains(out, `"skipped": [`) {
		t.Fatal(out)
	}
}

func TestInstRemoveAsideDeletesOnlyRenamedCopies(t *testing.T) {
	dir := t.TempDir()
	client := filepath.Join(dir, "arkism.exe")
	for _, name := range []string{"arkism.exe", "arkism.exe.old", "arkism.exe.old-1", "arkism.exe.old-2", "other.old-1"} {
		os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o644)
	}
	instRemoveAside(client)
	left, _ := filepath.Glob(filepath.Join(dir, "*"))
	if len(left) != 2 || !isFile(client) || !isFile(filepath.Join(dir, "other.old-1")) {
		t.Fatal(left)
	}
}

// lfText reads a file the installer wrote; instText writes CRLF on Windows (Path.write_text), so it is read back as LF.
func lfText(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return strings.ReplaceAll(string(raw), "\r\n", "\n")
}

// Installing again must leave the file byte for byte the same (no blank line added at the end).
func TestInstCodexConfigIsStableOnReinstall(t *testing.T) {
	first, err := instCodexConfig("model = \"x\"\n", "C:/arkism.exe", "codex")
	if err != nil {
		t.Fatal(err)
	}
	second, err := instCodexConfig(first, "C:/arkism.exe", "codex")
	if err != nil || second != first {
		t.Fatalf("%v\nfirst:  %q\nsecond: %q", err, first, second)
	}
}

// Installing again changes only the program and its arguments; what the user added to the entry stays.
func TestInstReinstallKeepsUserSettingsOnTheEntry(t *testing.T) {
	root := instInstallFixture(t)
	for _, dir := range []string{".grok", ".gemini", ".cursor", ".config/opencode"} {
		os.MkdirAll(filepath.Join(root, filepath.FromSlash(dir)), 0o755)
	}
	os.WriteFile(filepath.Join(root, ".gemini", "settings.json"), nil, 0o600)
	instRun(t, root)
	for file, keys := range map[string][]string{
		".zcode/cli/config.json":         {"mcp", "servers", "arkism"},
		".gemini/settings.json":          {"mcpServers", "skill-router"},
		".cursor/mcp.json":               {"mcpServers", "arkism"},
		".claude.json":                   {"mcpServers", "skill-router"},
		".config/opencode/opencode.json": {"mcp", "arkism"},
	} {
		path := filepath.Join(root, filepath.FromSlash(file))
		data := instLoad(t, path)
		entry := data
		for _, k := range keys {
			entry = entry[k].(map[string]any)
		}
		entry["enabled"], entry["env"] = false, map[string]any{"ARKISM_PROJECT": "p1"}
		os.WriteFile(path, []byte(dumps(data)), 0o644)
		instRun(t, root)
		entry = instLoad(t, path)
		for _, k := range keys {
			entry = entry[k].(map[string]any)
		}
		if entry["enabled"] != false || !eq(entry["env"], map[string]any{"ARKISM_PROJECT": "p1"}) || entry["command"] == nil {
			t.Errorf("%s: %v", file, entry)
		}
	}
	for _, origin := range []string{"codex", "grok"} {
		before := "[mcp_servers.skill-router]\ncommand = \"C:\\\\old\\\\arkism.exe\"\nenabled = false # off for now\nstartup_timeout_sec = 60\nargs = [\"windows\", \"mcp\", \"codex\"]\n" +
			"env = { ARKISM_PROJECT = \"p1\" }\n\n[other]\nx = 1\n"
		after, err := instCodexConfig(before, `C:\new\arkism.exe`, origin)
		want := "[mcp_servers.skill-router]\ncommand = \"C:\\\\new\\\\arkism.exe\"\nargs = [\"windows\", \"mcp\", \"" + origin + "\"]\n" +
			"enabled = false # off for now\nstartup_timeout_sec = 60\nenv = { ARKISM_PROJECT = \"p1\" }\n\n[other]\nx = 1\n"
		if err != nil || after != want {
			t.Fatalf("%v\n%s", err, after)
		}
		if again, err := instCodexConfig(after, `C:\new\arkism.exe`, origin); err != nil || again != after {
			t.Fatalf("not stable: %v\n%s", err, again)
		}
	}
}

// Every agent keeps a server of the user's own that has our name; only an entry of a retired client is replaced.
func TestInstLeavesAServerOfTheUsersOwn(t *testing.T) {
	hermes, _ := filepath.Rel("/home", host.HermesHome("/home"))
	for file, text := range map[string]string{
		".zcode/cli/config.json":                  `{"mcp": {"servers": {"arkism": {"command": "%s", "args": ["%s"]}}}}`,
		".gemini/settings.json":                   `{"mcpServers": {"skill-router": {"command": "%s", "args": ["%s"]}}}`,
		".cursor/mcp.json":                        `{"mcpServers": {"arkism": {"command": "%s", "args": ["%s"]}}}`,
		".config/opencode/opencode.json":          `{"mcp": {"arkism": {"type": "local", "command": ["%s", "%s"]}}}`,
		filepath.ToSlash(hermes) + "/config.yaml": "mcp_servers:\n  arkism:\n    command: %s\n    args: [%s]\n",
		".codex/config.toml":                      "[mcp_servers.skill-router]\ncommand = \"%s\"\nargs = [\"%s\"]\n",
		".grok/config.toml":                       "[mcp_servers.skill-router]\ncommand = \"%s\"\nargs = [\"%s\"]\n",
	} {
		for _, old := range []bool{false, true} {
			root := instInstallFixture(t)
			path := filepath.Join(root, filepath.FromSlash(file))
			os.MkdirAll(filepath.Dir(path), 0o755)
			before := fmt.Sprintf(text, map[bool]string{false: "mine", true: "python"}[old], map[bool]string{false: "serve", true: "C:/old/arkism_windows.py"}[old])
			os.WriteFile(path, []byte(before), 0o600)
			summary, notes, err := instInstall(root, filepath.Join(root, "roaming"), filepath.Join(root, "local"))
			if err != nil {
				t.Fatal(file, err)
			}
			raw, _ := os.ReadFile(path)
			skipped, _ := summary.Get("skipped")
			if old && (skipped != nil || strings.Contains(string(raw), "arkism_windows.py") || !strings.Contains(string(raw), instClient)) {
				t.Errorf("%s: the retired client was kept: %v\n%s", file, notes, raw)
			}
			if !old && (!eq(skipped, []any{path}) || !strings.Contains(notes[0], "its own MCP server named") || string(raw) != before) {
				t.Errorf("%s: %v\n%s", file, notes, raw)
			}
		}
	}
}
