package skills

import (
	"os"
	"path/filepath"
	"testing"
)

func TestHistoricalBundleOutput(t *testing.T) {
	body := "password=" + "synthetic-example"
	makeBundle := func(path string) map[string]any {
		files := []any{map[string]any{"path": path, "sha256": digest([]byte(body)), "content": body}}
		return map[string]any{"sha256": bundleHash(files), "files": files}
	}
	b := makeBundle("sample.md")
	_, err := checkedOutputBundle(b)
	if err != nil {
		t.Fatal(err)
	}
	f := bundleFiles(b)[0]
	if _, ok := f["content"]; ok || f["omitted"] != "secret" || f["sha256"] != digest([]byte(body)) {
		t.Fatal("cache body not withheld")
	}
	local := t.TempDir()
	if err := os.WriteFile(filepath.Join(local, "sample.md"), []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	if err := materializeFile(t.TempDir(), local, f); err == nil {
		t.Fatal("local copy rehydrated protected entry")
	}
	f["omitted"] = "limit"
	if err := materializeFile(t.TempDir(), local, f); err == nil {
		t.Fatal("local copy skipped current check")
	}
	if _, err := checkedOutputBundle(makeBundle("password=" + "synthetic.md")); err == nil {
		t.Fatal("protected path returned")
	}
	damaged := makeBundle("sample.md")
	bundleFiles(damaged)[0]["content"] = "altered"
	if _, err := checkedOutputBundle(damaged); err == nil {
		t.Fatal("invalid original hash accepted")
	}
}
