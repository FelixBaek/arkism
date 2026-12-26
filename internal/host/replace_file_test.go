package host

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestReplaceFileKeepsLinksAndPermissions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("links and permission bits need a POSIX file system")
	}
	root := t.TempDir()
	write := func(path string, mode os.FileMode) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("old"), mode); err != nil {
			t.Fatal(err)
		}
	}
	link := func(target, path string) {
		t.Helper()
		if err := os.Symlink(target, path); err != nil {
			t.Fatal(err)
		}
	}
	check := func(path string, mode os.FileMode) {
		t.Helper()
		raw, err := os.ReadFile(path)
		if err != nil || string(raw) != "new" {
			t.Fatal(path, string(raw), err)
		}
		if st, _ := os.Stat(path); st.Mode().Perm() != mode {
			t.Fatalf("%s mode %o, want %o", path, st.Mode().Perm(), mode)
		}
	}
	private, shared, fresh := filepath.Join(root, "private"), filepath.Join(root, "shared"), filepath.Join(root, "fresh")
	write(private, 0o600)
	write(shared, 0o644)
	// ~/.agent is itself a link into the dotfiles folder, and the file in it links to a file that is not there yet.
	dots := filepath.Join(root, "dots", "agent")
	write(filepath.Join(dots, "settings.json"), 0o640)
	link(dots, filepath.Join(root, "agent"))
	linked := filepath.Join(root, "linked.json")
	link("agent/settings.json", linked)
	missing := filepath.Join(root, "agent", "missing.json")
	link("../missing.json", missing)
	for _, path := range []string{private, shared, fresh, linked, missing} {
		if err := ReplaceFile(path, []byte("new")); err != nil {
			t.Fatal(path, err)
		}
	}
	check(private, 0o600)
	check(shared, 0o644)
	check(fresh, 0o600)
	check(filepath.Join(dots, "settings.json"), 0o640)
	check(filepath.Join(root, "dots", "missing.json"), 0o600)
	for _, path := range []string{linked, missing} {
		if st, err := os.Lstat(path); err != nil || st.Mode()&os.ModeSymlink == 0 {
			t.Fatal(path, "is not a link any more", err)
		}
	}
	// Content with a key closes a file that others could read, through a link as well.
	for _, path := range []string{shared, linked} {
		if err := ReplacePrivateFile(path, []byte("new")); err != nil {
			t.Fatal(path, err)
		}
	}
	check(shared, 0o600)
	check(filepath.Join(dots, "settings.json"), 0o600)
	if st, err := os.Lstat(linked); err != nil || st.Mode()&os.ModeSymlink == 0 {
		t.Fatal(linked, "is not a link any more", err)
	}
	if left, _ := filepath.Glob(filepath.Join(root, ".*.arkism-*")); len(left) != 0 {
		t.Fatal(left)
	}
}
