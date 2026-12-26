//go:build unix

package crew

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/FelixBaek/arkism/internal/host"
)

// fakeCodeGraphServer keeps file hashes and a revision like the API does and
// records every batch.
type fakeCodeGraphServer struct {
	mu       sync.Mutex
	revision int64
	files    map[string]string
	batches  []map[string]any
	finished map[string]any
}

func (f *fakeCodeGraphServer) handler(t *testing.T) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/code_graph/files", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer tok" || r.URL.Query().Get("repo") != "demo" || r.URL.Query().Get("project_id") == "" {
			w.WriteHeader(403)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"repo": "demo", "revision": f.revision, "files": f.files})
	})
	mux.HandleFunc("POST /v1/code_graph/batch", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		var b map[string]any
		_ = json.NewDecoder(r.Body).Decode(&b)
		if int64(b["expected_revision"].(float64)) != f.revision {
			w.WriteHeader(409)
			return
		}
		f.batches = append(f.batches, b)
		for _, p := range b["remove"].([]any) {
			delete(f.files, p.(string))
		}
		for _, file := range b["files"].([]any) {
			m := file.(map[string]any)
			f.files[m["path"].(string)] = m["hash"].(string)
		}
		f.revision++
		_ = json.NewEncoder(w).Encode(map[string]any{"repo": map[string]any{"repo": "demo", "revision": f.revision}, "redacted": 0})
	})
	mux.HandleFunc("POST /v1/code_graph/finish", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		_ = json.NewDecoder(r.Body).Decode(&f.finished)
		f.revision++
		_ = json.NewEncoder(w).Encode(map[string]any{"repo": "demo", "revision": f.revision, "commit": f.finished["commit"], "files": len(f.files)})
	})
	return mux
}

func TestCodegraphIndexMirrorUploadsIncrementally(t *testing.T) {
	t.Setenv("PATH", "/usr/local/bin:/usr/bin:/bin")
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	root := t.TempDir()
	upstream, work := filepath.Join(root, "remote", "ORG", "demo.git"), filepath.Join(root, "work")
	sh(t, "", "git", "init", "--bare", "-q", "-b", "main", upstream)
	sh(t, "", "git", "clone", "-q", upstream, work)
	g := func(args ...string) string {
		return sh(t, work, append([]string{"git", "-c", "user.name=T", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false"}, args...)...)
	}
	write := func(name, text string) {
		_ = os.MkdirAll(filepath.Dir(filepath.Join(work, name)), 0o755)
		_ = os.WriteFile(filepath.Join(work, name), []byte(text), 0o644)
	}
	write("ui/a.js", "import { b } from './b.js';\nexport function a() { return b(); }\n")
	write("ui/b.js", "export function b() { return 1; }\n")
	g("add", ".")
	g("commit", "-qm", "first")
	g("push", "-q", "origin", "main")
	patch(t, &gitState, filepath.Join(root, "state"))
	patch(t, &gitRemote, filepath.Join(root, "remote"))
	patch(t, &gitOrg, "ORG")
	patch(t, &reposFn, func() ([]any, error) {
		return []any{map[string]any{"name": "demo", "default_branch": "main"}}, nil
	})
	server := &fakeCodeGraphServer{files: map[string]string{}}
	api := httptest.NewServer(server.handler(t))
	defer api.Close()
	tokenFile := filepath.Join(root, "token")
	_ = os.WriteFile(tokenFile, []byte("tok\n"), 0o600)
	patch(t, &host.BaseURL, api.URL)
	patch(t, &host.TokenFile, tokenFile)

	var out, errOut strings.Builder
	if code := codegraphMain([]string{"index", "--mirror", "demo"}, nil, &out, &errOut); code != 0 {
		t.Fatalf("exit %d: %s", code, errOut.String())
	}
	var sum cgSummary
	if err := json.Unmarshal([]byte(out.String()), &sum); err != nil {
		t.Fatal(err, out.String())
	}
	head := g("rev-parse", "HEAD")
	if sum.Repo != "demo" || sum.Commit != head || sum.Stats.Mode != "full" || sum.Batches != 1 || len(server.files) != 2 || server.finished["commit"] != head {
		t.Fatalf("first run %+v %+v", sum, server.finished)
	}
	if entries, _ := filepath.Glob(filepath.Join(os.TempDir(), "arkism-codegraph-*")); len(entries) > 0 {
		for _, e := range entries {
			if strings.Contains(sh(t, "", "git", "--git-dir="+filepath.Join(root, "state", "demo.git"), "worktree", "list"), e) {
				t.Fatalf("worktree left behind: %s", e)
			}
		}
	}
	// one file changes, one is deleted: one batch with the changed file and the removal
	write("ui/a.js", "export function a() { return 2; }\n")
	g("rm", "-q", "ui/b.js")
	g("commit", "-qam", "second")
	g("push", "-q", "origin", "main")
	_ = os.Remove(filepath.Join(root, "state", "demo.git", "arkism-fetched")) // fetch now, not in 60 s
	out.Reset()
	if code := codegraphMain([]string{"index", "--mirror", "demo"}, nil, &out, &errOut); code != 0 {
		t.Fatalf("exit %d: %s", code, errOut.String())
	}
	last := server.batches[len(server.batches)-1]
	files := last["files"].([]any)
	if len(server.batches) != 2 || len(files) != 1 || files[0].(map[string]any)["path"] != "ui/a.js" || len(last["remove"].([]any)) != 1 || len(server.files) != 1 {
		t.Fatalf("incremental batch %+v files %v", last, server.files)
	}
	// nothing changed: no batch, finish still records the commit
	out.Reset()
	if code := codegraphMain([]string{"index", "--mirror", "demo"}, nil, &out, &errOut); code != 0 || len(server.batches) != 2 {
		t.Fatalf("unchanged run %d %d", code, len(server.batches))
	}
	if codegraphMain([]string{"index"}, nil, &out, &errOut) != 2 {
		t.Fatal("index without a path or mirror")
	}
}

// A tree without a file the index can read is an error that says what it has
// instead. Before, it ended like a good run: exit 0, "unchanged".
func TestCodegraphIndexRefusesATreeItCannotRead(t *testing.T) {
	server := &fakeCodeGraphServer{files: map[string]string{}}
	api := httptest.NewServer(server.handler(t))
	t.Cleanup(api.Close)
	tokenFile := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(tokenFile, []byte("tok"), 0o600); err != nil {
		t.Fatal(err)
	}
	patch(t, &host.BaseURL, api.URL)
	patch(t, &host.TokenFile, tokenFile)
	root := t.TempDir()
	write := func(name string) {
		if err := os.WriteFile(filepath.Join(root, name), []byte("// text\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	run := func(want int, args ...string) (string, string) {
		t.Helper()
		var out, errOut strings.Builder
		if code := codegraphMain(append([]string{"index", root, "--repo", "demo"}, args...), nil, &out, &errOut); code != want {
			t.Fatalf("exit %d: %s%s", code, out.String(), errOut.String())
		}
		return out.String(), errOut.String()
	}

	write("README.md")
	if out, errOut := run(1); out != "" || !strings.Contains(errOut, "nothing to index in demo: found no Go, JavaScript or TypeScript files\n") {
		t.Fatalf("empty tree: %q %q", out, errOut)
	}
	write("a.py")
	write("b.rs")
	for _, args := range [][]string{nil, {"--dry-run"}, {"--full"}} {
		if out, errOut := run(1, args...); out != "" || !strings.Contains(errOut, "cannot read (.py 1, .rs 1)") {
			t.Fatalf("%v: %q %q", args, out, errOut)
		}
	}
	if len(server.batches) != 0 || server.finished != nil {
		t.Fatalf("a refused tree reached the server: %v %v", server.batches, server.finished)
	}
	// beside a readable file the others are a warning
	write("c.js")
	if out, _ := run(0); !strings.Contains(out, `"unread_files": {`) || !strings.Contains(out, "left out: .py 1, .rs 1 (") || len(server.files) != 1 {
		t.Fatalf("mixed tree: %s %v", out, server.files)
	}
	// the last readable file is gone: this run still takes it off the server
	if err := os.Remove(filepath.Join(root, "c.js")); err != nil {
		t.Fatal(err)
	}
	if run(0); len(server.files) != 0 {
		t.Fatalf("left on the server: %v", server.files)
	}
	run(1)
}
