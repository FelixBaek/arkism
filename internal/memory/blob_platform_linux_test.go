package memory

import (
	"os"
	"testing"
)

func blobTestDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	return dir
}

// blobChmod sets who may read a blob path. Windows expresses the same change as an ACL.
func blobChmod(_ *testing.T, path string, mode os.FileMode) error { return os.Chmod(path, mode) }

func blobSymlink(_ *testing.T, target, link string) error { return os.Symlink(target, link) }
