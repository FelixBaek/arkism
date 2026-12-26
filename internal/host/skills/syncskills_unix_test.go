//go:build unix

package skills

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/FelixBaek/arkism/internal/host"
)

func TestSyncDetectsBundleOnlyChangeAndDoesNotRepeatCandidate(t *testing.T) {
	f := newBundleFixture(t)
	d := swapSync(t)
	sid := "pack/skills/demo"
	first, err := f.capture(t)
	if err != nil {
		t.Fatal(err)
	}
	active := map[string]any{"ref": sid + "@latest-approved", "resolved_version": 1, "content_hash": f.hash, "bundle": first}
	token := filepath.Join(d, "token")
	os.WriteFile(token, []byte("synthetic-local-token"), 0o600)
	os.WriteFile(syncCatalog, []byte(host.MustDumps(map[string]any{"skill_id": sid, "content_hash": f.hash, "name": "demo"}, host.DumpOpts{})+"\n"), 0o644)
	var imports []map[string]any
	syncPost = func(url, token, path string, payload any) (map[string]any, error) {
		if strings.HasSuffix(path, "resolve") {
			return map[string]any{"items": []any{active}}, nil
		}
		imports = append(imports, payload.(map[string]any))
		return map[string]any{"reused": false}, nil
	}
	syncRoots = func() []skillRoot { return []skillRoot{{"agent-skills", f.root, "generic"}} }
	run := func() host.Obj {
		t.Helper()
		var out, errOut strings.Builder
		if code := syncMain([]string{"--execute", "--token-file", token}, nil, &out, &errOut); code != 0 {
			t.Fatal(code, out.String(), errOut.String())
		}
		v, _ := loadsOrdered(out.String())
		return v.(host.Obj)
	}
	if n := objGet(run(), "up_to_date"); canon(t, n) != "1" {
		t.Fatal(n)
	}
	os.WriteFile(f.script, []byte("print('second')"), 0o644)
	if n := objGet(run(), "changed_candidates"); canon(t, n) != "1" || len(imports) != 1 {
		t.Fatal(n, len(imports))
	}
	if imports[0]["bundle"].(map[string]any)["sha256"] == first["sha256"] {
		t.Fatal("bundle change not imported")
	}
	if n := objGet(run(), "changed_candidates"); canon(t, n) != "0" || len(imports) != 1 {
		t.Fatal("candidate repeated")
	}
	// A legacy body-only state must not suppress migration to pinned companions.
	states, _ := filepath.Glob(strings.TrimSuffix(syncState, ".json") + "-*.json")
	if len(states) != 1 || os.Remove(states[0]) != nil {
		t.Fatal(states)
	}
	os.WriteFile(syncState, []byte(host.MustDumps(map[string]any{sid: f.hash}, host.DumpOpts{})), 0o644)
	if n := objGet(run(), "changed_candidates"); canon(t, n) != "1" {
		t.Fatal(n)
	}
}

// What one space already has says nothing about another space, or about a server that lost the skill.
func TestSyncSendsASkillTheServerDoesNotHave(t *testing.T) {
	f := newBundleFixture(t)
	d := swapSync(t)
	sid := "pack/skills/demo"
	token := filepath.Join(d, "token")
	os.WriteFile(token, []byte("synthetic-local-token"), 0o600)
	os.WriteFile(syncCatalog, []byte(host.MustDumps(map[string]any{"skill_id": sid, "content_hash": f.hash, "name": "demo"}, host.DumpOpts{})+"\n"), 0o644)
	// The server keeps a masked copy, so its hash never equals the file's.
	has, rejects := map[string]bool{}, ""
	syncPost = func(url, token, path string, payload any) (map[string]any, error) {
		space := strings.TrimRight(url, "/") + str(asMap(payload.(map[string]any)["scope"])["project_id"])
		if strings.HasSuffix(path, "import") {
			if url == rejects {
				return nil, &host.HTTPError{Code: 409, Body: []byte(`{"code":"conflict"}`)}
			}
			has[space] = true
			return map[string]any{"reused": false}, nil
		}
		item := map[string]any{"ref": sid + "@latest-approved", "error": "skill_not_found"}
		if has[space] {
			item = map[string]any{"ref": sid + "@latest-approved", "resolved_version": 1, "content_hash": "masked"}
		}
		return map[string]any{"items": []any{item}}, nil
	}
	syncRoots = func() []skillRoot { return []skillRoot{{"agent-skills", f.root, "generic"}} }
	run := func(url, project, key string) {
		t.Helper()
		var out, errOut strings.Builder
		if code := syncMain([]string{"--execute", "--token-file", token, "--url", url, "--project", project}, nil, &out, &errOut); code != 0 {
			t.Fatal(code, out.String(), errOut.String())
		}
		v, _ := loadsOrdered(out.String())
		if n := objGet(v.(host.Obj), key); canon(t, n) != "1" {
			t.Fatalf("%s %s: want one %s: %s", url, project, key, out.String())
		}
	}
	run("http://a", "one", "new")
	run("http://a", "one", "up_to_date")
	run("http://a/", "one", "up_to_date")
	run("http://a", "two", "new")
	run("http://b", "one", "new")
	run("http://a", "one", "up_to_date")
	clear(has)
	run("http://a", "one", "new")

	// The note older versions kept for every server says nothing about one that holds an older version of the skill.
	// It only tells a version a person rejected, which the server refuses, from one that failed.
	bundle, _ := f.capture(t)
	os.WriteFile(syncState, []byte(host.MustDumps(map[string]any{sid: fingerprint(f.hash, bundle)}, host.DumpOpts{})), 0o644)
	has["http://cone"], has["http://done"] = true, true
	run("http://c", "one", "changed_candidates")
	run("http://c", "one", "up_to_date")
	rejects = "http://d"
	run("http://d", "one", "up_to_date")
	rejects = ""
	run("http://d", "one", "up_to_date")
}

func TestOldVersionComparisonIncludesBundle(t *testing.T) {
	f := newBundleFixture(t)
	swapSync(t)
	first, _ := f.capture(t)
	previous := map[string]any{"content_hash": f.hash, "bundle": first}
	os.WriteFile(f.script, []byte("new"), 0o644)
	syncPost = func(string, string, string, any) (map[string]any, error) {
		return map[string]any{"items": []any{previous}}, nil
	}
	now, _ := f.capture(t)
	current := map[string]any{"resolved_version": 2}
	if rowMatchesOldVersion("url", "token", map[string]any{}, "demo", f.hash, current, now) {
		t.Fatal("changed bundle matched")
	}
	if !rowMatchesOldVersion("url", "token", map[string]any{}, "demo", f.hash, current, first) {
		t.Fatal("old bundle not matched")
	}
}

// A person went back to version 1 and the sync state is gone: the folder still holds version 34, which the server keeps
// and does not take again.
func TestSyncAfterGoingBackWithoutState(t *testing.T) {
	f := newBundleFixture(t)
	swapSync(t)
	bundle, _ := f.capture(t)
	status, asked := "superseded", 0
	syncPost = func(_, _, _ string, payload any) (map[string]any, error) {
		if asked++; asked > 4 {
			t.Fatal("asks without end")
		}
		var items []any
		for _, ref := range payload.(map[string]any)["refs"].([]any) {
			item := map[string]any{"ref": ref, "content_hash": "other", "validation_status": "superseded"}
			switch n, _ := strconv.Atoi(strings.TrimPrefix(str(ref), "demo@")); {
			case n == 34:
				item["content_hash"], item["bundle"], item["validation_status"] = f.hash, bundle, status
			case n == 20:
				item = map[string]any{"ref": ref, "error": "skill_unavailable"}
			case n > 34:
				item = map[string]any{"ref": ref, "error": "version_not_found"}
			}
			items = append(items, item)
		}
		return map[string]any{"items": items}, nil
	}
	current := map[string]any{"resolved_version": 1}
	if !rowMatchesOldVersion("url", "token", map[string]any{}, "demo", f.hash, current, bundle) {
		t.Fatal("the version a person went back from is sent again")
	}
	status, asked = "candidate", 0
	if rowMatchesOldVersion("url", "token", map[string]any{}, "demo", f.hash, current, bundle) {
		t.Fatal("a version that waits for a person counts as an old one")
	}
}

// A refused scope names the scope and the flags, not just the status.
func TestSyncRefusedScopeNamesTheFlags(t *testing.T) {
	f := newBundleFixture(t)
	d := swapSync(t)
	token := filepath.Join(d, "token")
	os.WriteFile(token, []byte("synthetic-local-token"), 0o600)
	syncPost = func(url, token, path string, payload any) (map[string]any, error) {
		return nil, &host.HTTPError{Code: 403}
	}
	syncRoots = func() []skillRoot { return []skillRoot{{"agent-skills", f.root, "generic"}} }
	var out, errOut strings.Builder
	if code := syncMain([]string{"--token-file", token}, nil, &out, &errOut); code != 1 || !strings.Contains(errOut.String(), `workspace "default", project "default"; pass --workspace and --project`) {
		t.Fatal(code, errOut.String())
	}
}
