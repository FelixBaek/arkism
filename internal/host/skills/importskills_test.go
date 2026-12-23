package skills

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestImportSkipsSymlinksAndHashesContent(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, "one", "SKILL.md"), "test")
	if err := os.Symlink(filepath.Join(root, "one"), filepath.Join(root, "alias")); err != nil {
		t.Skip("symlinks unavailable:", err)
	}
	rows, err := catalogSkills(root)
	if err != nil || len(rows) != 1 || rows[0].skillID != "one" || len(rows[0].contentHash) != 64 {
		t.Fatal(rows, err)
	}
}

func TestImportPreservesCRLFBytes(t *testing.T) {
	root := t.TempDir()
	raw := "# Skill\r\n\r\nBody\r\n"
	write(t, filepath.Join(root, "one", "SKILL.md"), raw)
	rows, err := catalogSkills(root)
	if err != nil || len(rows) != 1 || rows[0].content != raw || rows[0].contentHash != digest([]byte(raw)) {
		t.Fatal(rows, err)
	}
}

func TestImportDryRunNeedsExactCatalog(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, "a", "SKILL.md"), "a")
	write(t, filepath.Join(root, ".hidden", "SKILL.md"), "hidden")
	cat := filepath.Join(t.TempDir(), "c.jsonl")
	write(t, cat, `{"skill_id": "a", "content_hash": "`+digest([]byte("a"))+`"}`+"\n")
	var out, errOut strings.Builder
	if code := importMain([]string{"--root", root, "--catalog", cat}, nil, &out, &errOut); code != 0 || out.String() != `{"skill_id": "a", "content_hash": "`+digest([]byte("a"))+`", "dry_run": true}`+"\n" {
		t.Fatal(code, out.String(), errOut.String())
	}
	write(t, filepath.Join(root, "b", "SKILL.md"), "b")
	out.Reset()
	if code := importMain([]string{"--root", root, "--catalog", cat}, nil, &out, &errOut); code != 1 || !strings.Contains(errOut.String(), "does not exactly match") {
		t.Fatal(code, errOut.String())
	}
	if code := importMain([]string{"--root", root, "--catalog", cat, "--execute"}, nil, &out, &errOut); code != 2 {
		t.Fatal(code)
	}
}

// A server from before the hold would make a dangerous skill active at once: it is left out, the others go.
func TestImportLeavesOutASkillTheServerCannotHold(t *testing.T) {
	root, cat := t.TempDir(), filepath.Join(t.TempDir(), "c.jsonl")
	lines := ""
	for id, body := range map[string]string{"a": wipeSkill, "b": "Write notes."} {
		write(t, filepath.Join(root, id, "SKILL.md"), body)
		lines += `{"skill_id": "` + id + `", "content_hash": "` + digest([]byte(body)) + `"}` + "\n"
	}
	write(t, cat, lines)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if raw, _ := io.ReadAll(r.Body); strings.Contains(string(raw), `"security_check"`) {
			http.Error(w, `{"code":"invalid_request","detail":"body: unknown field \"security_check\""}`, http.StatusBadRequest)
			return
		}
		io.WriteString(w, `{"reused": false, "record": {"id": "v"}}`)
	}))
	defer srv.Close()
	t.Setenv("ARKISM_API_TOKEN", "secret-token")
	var out, errOut strings.Builder
	code := importMain([]string{"--root", root, "--catalog", cat, "--url", srv.URL, "--limit", "2", "--execute"}, nil, &out, &errOut)
	if code != 1 || !strings.HasPrefix(errOut.String(), "Skill not imported: a: security_check_unsupported: ") || strings.Count(errOut.String(), "\n") != 1 || !strings.Contains(out.String(), `"skill_id": "b"`) || strings.Contains(out.String(), `"skill_id": "a"`) {
		t.Fatal(code, out.String(), errOut.String())
	}
}

func TestImportSaysWhyTheServerRefused(t *testing.T) {
	root, cat := t.TempDir(), filepath.Join(t.TempDir(), "c.jsonl")
	write(t, filepath.Join(root, "a", "SKILL.md"), "a")
	write(t, cat, `{"skill_id": "a", "content_hash": "`+digest([]byte("a"))+`", "colour": "red"}`+"\n")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"code":"invalid_request","detail":"unknown field \"colour\""}`, http.StatusBadRequest)
	}))
	defer srv.Close()
	t.Setenv("ARKISM_API_TOKEN", "secret-token")
	var out, errOut strings.Builder
	code := importMain([]string{"--root", root, "--catalog", cat, "--url", srv.URL, "--limit", "1", "--execute"}, nil, &out, &errOut)
	if code != 1 || errOut.String() != "Skill import failed: a: HTTP Error 400 (invalid_request: unknown field \"colour\")\n" {
		t.Fatal(code, errOut.String())
	}
}
