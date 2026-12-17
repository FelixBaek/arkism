package skills

import (
	"archive/zip"
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/FelixBaek/arkism/internal/host"
)

// fakeGit stands in for git and gh: a remote with one branch tree, draft branches and pull requests.
type fakeGit struct {
	t        *testing.T
	head     string
	tree     map[string]string // path below the checkout -> content
	branches map[string]string // arkism/... -> commit message
	prs      map[string]string // branch -> URL
	message  string
	pushes   int
	creates  int
	calls    []string
}

func (g *fakeGit) run(dir string, _ map[string]string, args ...string) (string, error) {
	g.calls = append(g.calls, strings.Join(args, " "))
	co := gitopsCheckout()
	switch {
	case args[0] == "gh":
		return g.gh(args)
	case args[1] == "clone":
		return "", os.MkdirAll(filepath.Join(args[len(args)-1], ".git"), 0o755)
	case args[1] == "checkout":
		return "", g.checkout(co)
	case args[1] == "rev-parse":
		return g.head, nil
	case args[1] == "for-each-ref":
		var b strings.Builder
		for name, msg := range g.branches {
			b.WriteString("refs/remotes/origin/" + name + "\x1f" + msg + "\x1e\n")
		}
		return b.String(), nil
	case args[1] == "-c" && args[3] == "commit":
		g.message = args[len(args)-1]
	case args[1] == "push":
		branch := strings.TrimPrefix(args[len(args)-1], "HEAD:refs/heads/")
		if _, ok := g.branches[branch]; ok {
			return "", errors.New("git push failed") // a branch is never overwritten
		}
		g.branches[branch] = g.message
		g.pushes++
	}
	return "", nil
}

func (g *fakeGit) checkout(co string) error {
	entries, _ := os.ReadDir(co)
	for _, e := range entries {
		if e.Name() != ".git" {
			_ = os.RemoveAll(filepath.Join(co, e.Name()))
		}
	}
	for p, body := range g.tree {
		write(g.t, filepath.Join(co, filepath.FromSlash(p)), body)
	}
	return nil
}

func (g *fakeGit) gh(args []string) (string, error) {
	branch := args[slices.Index(args, "--head")+1]
	if args[2] == "list" {
		return g.prs[branch], nil
	}
	g.creates++
	g.prs[branch] = "https://github.com/acme/skills/pull/" + string(rune('0'+g.creates))
	return g.prs[branch] + "\n", nil
}

// fakeHub answers the server calls skill-gitops makes.
type fakeHub struct {
	pending  []any
	drafts   []any
	recorded map[string]map[string]any
	failPR   bool
	applied  []map[string]any
	imported []string
	gets     int
	// deprecated mirrors the server: retire deprecates, availability switches, and
	// an import into a deprecated skill is refused.
	deprecated   map[string]bool
	availability []string
	refuseImport bool
}

func (h *fakeHub) get(_, _, path string) (map[string]any, error) {
	h.gets++
	switch {
	case strings.HasPrefix(path, "/v1/skill-gitops/status"):
		return map[string]any{"configured": true, "pending": h.pending}, nil
	case strings.HasPrefix(path, "/v1/skill-gitops/drafts"):
		var open []any
		for _, d := range h.drafts {
			if h.recorded[str(asMap(d)["version_id"])] == nil {
				open = append(open, d)
			}
		}
		return map[string]any{"items": open}, nil
	case strings.HasPrefix(path, "/v1/skill_versions/"):
		return map[string]any{"filename": "x.zip", "content_base64": draftZip()}, nil
	case strings.HasPrefix(path, "/v1/skills/"):
		sid, status := strings.SplitN(strings.TrimPrefix(path, "/v1/skills/"), "?", 2)[0], "active"
		if h.deprecated[sid] {
			status = "deprecated"
		}
		return map[string]any{"skill_id": sid, "status": status, "revision": 3, "skill_compatibility": map[string]any{"codex": "unsupported"}}, nil
	}
	return nil, errors.New("unexpected GET " + path)
}

func (h *fakeHub) post(_, _, path string, payload any) (map[string]any, error) {
	body := asMap(roundTrip(payload))
	switch {
	case path == "/v1/skills/resolve":
		items := []any{}
		for _, ref := range asList(body["refs"]) {
			code := "skill_not_found"
			if h.deprecated[strings.TrimSuffix(str(ref), "@latest-approved")] {
				code = "skill_deprecated"
			}
			items = append(items, map[string]any{"ref": ref, "error": code})
		}
		return map[string]any{"items": items}, nil
	case path == "/v1/skills/import":
		sid := str(body["skill_id"])
		if h.deprecated[sid] || h.refuseImport {
			return nil, &host.HTTPError{Code: 409}
		}
		h.imported = append(h.imported, sid)
		return map[string]any{"reused": false, "record": map[string]any{"id": "v-" + strings.ReplaceAll(sid, "/", "-"), "status": "candidate"}}, nil
	case path == "/v1/skill-gitops/apply":
		h.applied = append(h.applied, body)
		items := []any{}
		for _, a := range asList(body["activate"]) {
			items = append(items, map[string]any{"skill_id": asMap(a)["skill_id"], "state": "activated"})
		}
		for _, id := range asList(body["retire"]) {
			if h.deprecated != nil {
				h.deprecated[str(id)] = true
			}
			items = append(items, map[string]any{"skill_id": id, "state": "retired"})
		}
		return map[string]any{"approver": "git merge " + str(body["commit_sha"]), "items": items}, nil
	case strings.HasPrefix(path, "/v1/skills/") && strings.HasSuffix(path, "/availability"):
		sid := strings.TrimSuffix(strings.TrimPrefix(path, "/v1/skills/"), "/availability")
		if fmt.Sprint(body["expected_revision"]) != "3" || !reflect.DeepEqual(body["compatibility"], map[string]any{"codex": "unsupported"}) {
			return nil, errors.New("availability lost the revision or the compatibility")
		}
		h.deprecated[sid] = body["status"] == "deprecated"
		h.availability = append(h.availability, sid+":"+str(body["status"]))
		return map[string]any{"skill_id": sid, "status": body["status"]}, nil
	case strings.HasPrefix(path, "/v1/skill-gitops/drafts/"):
		if h.failPR {
			return nil, &host.HTTPError{Code: 503}
		}
		vid := strings.TrimSuffix(strings.TrimPrefix(path, "/v1/skill-gitops/drafts/"), "/pr")
		if prev := h.recorded[vid]; prev != nil && !reflect.DeepEqual(prev, body) {
			return nil, &host.HTTPError{Code: 409}
		}
		h.recorded[vid] = body
		return map[string]any{"id": vid}, nil
	}
	return nil, errors.New("unexpected POST " + path)
}

func roundTrip(v any) any {
	out, _ := host.Loads(host.MustDumps(v, host.DumpOpts{}))
	return out
}

func draftZip() string {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, body := range map[string]string{"dream-one/SKILL.md": "---\nname: one\ndescription: drafted\n---\n1. step\n", "dream-one/references/notes.md": "notes", "dream-one/OMITTED.txt": "x"} {
		w, _ := zw.Create(name)
		_, _ = w.Write([]byte(body))
	}
	_ = zw.Close()
	return base64.StdEncoding.EncodeToString(buf.Bytes())
}

func gitopsFixture(t *testing.T) (*fakeGit, *fakeHub, string) {
	t.Helper()
	state := t.TempDir()
	t.Setenv("ARKISM_SKILLS_GITOPS_STATE", state)
	t.Setenv("ARKISM_SKILLS_REPO", "acme/skills")
	t.Setenv("ARKISM_SKILLS_REPO_BRANCH", "main")
	t.Setenv("ARKISM_SKILLS_REPO_DIR", "skills")
	token := filepath.Join(state, "owner.token")
	write(t, token, "owner-token")
	g := &fakeGit{t: t, head: strings.Repeat("a", 40), tree: map[string]string{}, branches: map[string]string{}, prs: map[string]string{}}
	h := &fakeHub{recorded: map[string]map[string]any{}}
	oldRun, oldGet, oldPost, oldBasic := gitopsRun, gitopsGet, syncPost, summaryBasic
	gitopsRun, gitopsGet, syncPost, summaryBasic = g.run, h.get, h.post, true
	t.Cleanup(func() { gitopsRun, gitopsGet, syncPost, summaryBasic = oldRun, oldGet, oldPost, oldBasic })
	return g, h, token
}

var gitopsScope = map[string]any{"workspace_id": "default", "project_id": "default", "user_id": "management:owner", "agent_id": ""}

func runGitopsCmd(t *testing.T, command, token string, force bool) host.Obj {
	t.Helper()
	out, err := gitopsCommand(command, "http://hub", token, gitopsScope, force, 20)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func objValue(o host.Obj, key string) any { v, _ := o.Get(key); return v }

func TestSkillGitopsOffWithoutConfig(t *testing.T) {
	g, h, token := gitopsFixture(t)
	t.Setenv("ARKISM_SKILLS_REPO", "")
	for _, command := range []string{"push", "pull"} {
		if out := runGitopsCmd(t, command, token, true); objValue(out, "state") != "off" {
			t.Fatal(command, out)
		}
	}
	if len(g.calls) != 0 || h.gets != 0 {
		t.Fatal("an unconfigured run reached git or the server", g.calls, h.gets)
	}
}

func TestSkillGitopsPushOpensOnePullRequestPerDraft(t *testing.T) {
	g, h, token := gitopsFixture(t)
	gitopsNow = func() time.Time { return time.Date(2026, 12, 17, 1, 2, 3, 0, time.UTC) }
	t.Cleanup(func() { gitopsNow = func() time.Time { return time.Now().UTC() } })
	h.drafts = []any{map[string]any{"version_id": "skill-v1", "skill_id": "dream/one", "status": "candidate", "description": "drafted",
		"generator": map[string]any{"model": "m"}, "evidence": []any{map[string]any{"collection": "memory_relations", "id": "rel-1"}}}}
	// The record fails after the push: the next run must find the branch, not push a second one.
	h.failPR = true
	out := runGitopsCmd(t, "push", token, false)
	if len(objValue(out, "failed").(host.Obj)) != 1 || g.pushes != 1 || g.creates != 1 {
		t.Fatal(out, g.pushes, g.creates)
	}
	branch := "arkism/skill-dream-one-20261217T010203Z"
	if !strings.Contains(g.branches[branch], "Arkism-Skill-Version: skill-v1") {
		t.Fatal(g.branches)
	}
	skill, err := os.ReadFile(filepath.Join(gitopsCheckout(), "skills", "dream", "one", "SKILL.md"))
	if err != nil || !strings.Contains(string(skill), "name: one") {
		t.Fatal(string(skill), err)
	}
	if _, err := os.Stat(filepath.Join(gitopsCheckout(), "skills", "dream", "one", "OMITTED.txt")); err == nil {
		t.Fatal("the export note was committed as a bundle file")
	}
	h.failPR = false
	gitopsNow = func() time.Time { return time.Date(2026, 12, 17, 9, 0, 0, 0, time.UTC) }
	runGitopsCmd(t, "push", token, false)
	if g.pushes != 1 || g.creates != 1 {
		t.Fatal("a retried draft was pushed or opened again", g.pushes, g.creates)
	}
	rec := h.recorded["skill-v1"]
	if rec["branch"] != branch || rec["url"] != "https://github.com/acme/skills/pull/1" {
		t.Fatal(rec)
	}
	if out := runGitopsCmd(t, "push", token, false); objValue(out, "state") != "idle" || g.pushes != 1 {
		t.Fatal("a recorded draft was pushed again", out)
	}
}

func TestSkillGitopsPullActivatesMergedSkillsAndRetiresDeleted(t *testing.T) {
	g, h, token := gitopsFixture(t)
	secret := "AK" + "IA" + "ABCDEFGHIJKLMNOP"
	g.tree = map[string]string{
		"skills/alpha/SKILL.md":   "---\nname: alpha\ndescription: first skill\n---\n1. do\n2. check\n",
		"skills/leaky/SKILL.md":   "---\nname: leaky\ndescription: has a key\n---\nkey " + secret + "\n",
		"skills/plain/SKILL.md":   "no front matter\n",
		"docs/elsewhere/SKILL.md": "---\nname: other\ndescription: not in skills\n---\n",
	}
	h.pending = []any{map[string]any{"commit": g.head}}
	out := runGitopsCmd(t, "pull", token, false)
	if objValue(out, "state") != "synced" || !reflect.DeepEqual(h.imported, []string{"alpha"}) {
		t.Fatal(out, h.imported)
	}
	refused := objValue(out, "refused").(host.Obj)
	if v, _ := refused.Get("leaky"); v != "secret_detected" {
		t.Fatal("a skill with a secret was not refused", refused)
	}
	if v, _ := refused.Get("plain"); v != "invalid_skill" {
		t.Fatal(refused)
	}
	apply := h.applied[0]
	if apply["commit_sha"] != g.head || apply["repository"] != "acme/skills" || len(asList(apply["activate"])) != 1 || len(asList(apply["retire"])) != 0 {
		t.Fatal(apply)
	}
	if !reflect.DeepEqual(objValue(out, "activated"), []any{"alpha"}) {
		t.Fatal(out)
	}
	// No queued push and a fresh fetch: nothing to do.
	h.pending = nil
	if out := runGitopsCmd(t, "pull", token, false); objValue(out, "state") != "idle" {
		t.Fatal(out)
	}
	// A merge that deletes the folder retires the skill.
	delete(g.tree, "skills/alpha/SKILL.md")
	g.head = strings.Repeat("b", 40)
	out = runGitopsCmd(t, "pull", token, true)
	if last := h.applied[len(h.applied)-1]; !reflect.DeepEqual(asList(last["retire"]), []any{"alpha"}) || !reflect.DeepEqual(objValue(out, "retired"), []any{"alpha"}) {
		t.Fatal(last, out)
	}
	if st := loadGitopsState(); st.Head != g.head || slices.Contains(st.Skills, "alpha") {
		t.Fatal(st)
	}
}

// A folder deleted and then merged back (a revert, or new content) is switched back on, imported and
// activated; a refused one goes back to deprecated and is tried again on the next pull.
func TestSkillGitopsPullRestoresAReaddedSkill(t *testing.T) {
	g, h, token := gitopsFixture(t)
	h.deprecated = map[string]bool{}
	alpha := "---\nname: alpha\ndescription: first skill\n---\n1. do\n"
	g.tree = map[string]string{"skills/alpha/SKILL.md": alpha}
	runGitopsCmd(t, "pull", token, true)
	delete(g.tree, "skills/alpha/SKILL.md")
	g.head = strings.Repeat("b", 40)
	runGitopsCmd(t, "pull", token, true)
	if !h.deprecated["alpha"] {
		t.Fatal("the deleted folder was not retired")
	}
	// Merged back, but the import is refused: back to deprecated, and not recorded as settled.
	g.tree["skills/alpha/SKILL.md"] = alpha
	g.head = strings.Repeat("c", 40)
	h.refuseImport = true
	out := runGitopsCmd(t, "pull", token, true)
	if v, _ := objValue(out, "refused").(host.Obj).Get("alpha"); v == nil || !h.deprecated["alpha"] || slices.Contains(loadGitopsState().Skills, "alpha") {
		t.Fatal("a refused re-added skill", out, h.deprecated, loadGitopsState().Skills)
	}
	if !reflect.DeepEqual(h.availability, []string{"alpha:active", "alpha:deprecated"}) {
		t.Fatal(h.availability)
	}
	// The next pull tries again and the skill comes back.
	h.refuseImport = false
	out = runGitopsCmd(t, "pull", token, true)
	if !reflect.DeepEqual(objValue(out, "activated"), []any{"alpha"}) || h.deprecated["alpha"] || !slices.Contains(loadGitopsState().Skills, "alpha") {
		t.Fatal("the re-added skill was not restored", out, h.deprecated)
	}
	if n := len(h.imported); n != 2 || h.imported[1] != "alpha" {
		t.Fatal(h.imported)
	}
	// A retired skill whose folder is still gone stays retired without a server call.
	delete(g.tree, "skills/alpha/SKILL.md")
	g.head = strings.Repeat("d", 40)
	runGitopsCmd(t, "pull", token, true)
	g.head = strings.Repeat("e", 40)
	before := len(h.availability)
	runGitopsCmd(t, "pull", token, true)
	if len(h.availability) != before || !h.deprecated["alpha"] {
		t.Fatal("a retired skill was switched", h.availability)
	}
}

func zipOf(t *testing.T, names ...string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, name := range names {
		w, err := zw.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Store})
		if err != nil {
			t.Fatal(err)
		}
		_, _ = w.Write([]byte("body"))
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestDraftZipRefusesEntriesOutsideTheSkillFolder(t *testing.T) {
	for _, evil := range []string{"x/../../etc/passwd", "../SKILL.md", "/abs/SKILL.md", "x/refs/../../../escape.md", "x/a/..", "C:/Windows/x.md"} {
		if _, err := draftZipFiles(zipOf(t, "x/SKILL.md", evil)); err == nil {
			t.Fatalf("entry %q was accepted", evil)
		}
	}
	files, err := draftZipFiles(zipOf(t, "x/SKILL.md", "x/references/notes.md", "x/.git/config", "top.md", "x/OMITTED.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 2 || files["SKILL.md"] == nil || files["references/notes.md"] == nil {
		t.Fatalf("files = %d entries: %q", len(files), files)
	}
}

func TestContainedPathStaysBelowBase(t *testing.T) {
	base := t.TempDir()
	if p, err := containedPath(base, "references/notes.md"); err != nil || !strings.HasPrefix(p, base) {
		t.Fatalf("p=%q err=%v", p, err)
	}
	for _, rel := range []string{"../x", "a/../../x", "..", "."} {
		if _, err := containedPath(base, rel); err == nil {
			t.Fatalf("%q was accepted", rel)
		}
	}
}
