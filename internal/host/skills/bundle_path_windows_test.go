package skills

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

func TestCaptureBundleWithShortInventoryPath(t *testing.T) {
	root := filepath.Join(t.TempDir(), "Long Inventory Folder")
	if err := os.Mkdir(root, 0755); err != nil {
		t.Fatal(err)
	}
	ptr, err := windows.UTF16PtrFromString(root)
	if err != nil {
		t.Fatal(err)
	}
	buf := make([]uint16, 32768)
	n, err := windows.GetShortPathName(ptr, &buf[0], uint32(len(buf)))
	if err != nil || n >= uint32(len(buf)) {
		t.Fatalf("short path length %d: %v", n, err)
	}
	alias := windows.UTF16ToString(buf[:n])
	if strings.EqualFold(filepath.Base(alias), filepath.Base(root)) {
		t.Skip("volume did not allocate a short inventory name")
	}
	body := []byte("test skill")
	for _, dir := range []string{root, t.TempDir()} {
		skill := filepath.Join(dir, "SKILL.md")
		if err := os.WriteFile(skill, body, 0644); err != nil {
			t.Fatal(err)
		}
		_, err := captureBundle(skill, alias, digest(body))
		if dir == root && err != nil {
			t.Fatalf("inventory alias: %v", err)
		}
		if dir != root && (err == nil || err.Error() != "skill_bundle_outside_root") {
			t.Fatalf("sibling folder: %v", err)
		}
	}
}
