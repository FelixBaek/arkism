//go:build linux || windows

package memory

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// copiedRestoreFixture turns blobRestoreFixture into a file directory copied
// from the old server: its own binding marker and no manifest.
func copiedRestoreFixture(t *testing.T, root string) (*fixture, string, string) {
	t.Helper()
	f, digest := blobRestoreFixture(t)
	if err := os.Remove(filepath.Join(f.svc.BlobDirectory, ".restore-pending")); err != nil {
		t.Fatal(err)
	}
	marker := ContentHash("old-db") + "\n" + ContentHash(root) + "\n"
	if err := os.WriteFile(filepath.Join(f.svc.BlobDirectory, ".database"), []byte(marker), 0600); err != nil {
		t.Fatal(err)
	}
	dump := filepath.Join(t.TempDir(), "database.archive")
	if err := os.WriteFile(dump, []byte("dump"), 0600); err != nil {
		t.Fatal(err)
	}
	return f, digest, dump
}

func TestBlobRestorePreparesCopiedDirectory(t *testing.T) {
	f, digest, dump := copiedRestoreFixture(t, "old-root")
	if e := f.svc.CheckBlobStorage(testCtx); !errors.Is(e, ErrBlobStoreOtherDatabase) {
		t.Fatal("copied directory not reported", e)
	}
	if e := f.svc.PrepareRestoredBlobs(testCtx, f.work, dump); e != nil {
		t.Fatal(e)
	}
	// A second call keeps the written manifest.
	if e := f.svc.PrepareRestoredBlobs(testCtx, f.work, dump); e != nil {
		t.Fatal(e)
	}
	if e := f.svc.CheckBlobStorage(testCtx); !errors.Is(e, ErrRestoredBlobsPending) {
		t.Fatal("prepared directory opened before adoption", e)
	}
	if e := f.svc.AdoptRestoredBlobs(testCtx, f.work); e != nil {
		t.Fatal(e)
	}
	if e := f.svc.CheckBlobStorage(testCtx); e != nil {
		t.Fatal("adopted root unavailable", e)
	}
	data, e := os.ReadFile(filepath.Join(f.svc.BlobDirectory, digest))
	if e != nil || string(data) != "restored bytes" {
		t.Fatal("bytes changed", e)
	}
}

func TestBlobRestorePrepareRefuses(t *testing.T) {
	for _, scenario := range []string{"other_root", "human", "no_marker", "unexpected", "no_dump"} {
		t.Run(scenario, func(t *testing.T) {
			f, dump := breakCopiedRestore(t, scenario)
			if f.svc.PrepareRestoredBlobs(testCtx, f.work, dump) == nil {
				t.Fatal("invalid directory prepared")
			}
			if _, e := os.Stat(filepath.Join(f.svc.BlobDirectory, ".restore-pending")); !os.IsNotExist(e) {
				t.Fatal("manifest written for a refused directory", e)
			}
			if f.svc.CheckBlobStorage(testCtx) == nil {
				t.Fatal("refused directory became ready")
			}
		})
	}
}

// breakCopiedRestore makes one copied directory that preparation must refuse.
func breakCopiedRestore(t *testing.T, scenario string) (*fixture, string) {
	t.Helper()
	root := "old-root"
	if scenario == "other_root" {
		root = "foreign-root" // a directory the restored database never bound
	}
	f, _, dump := copiedRestoreFixture(t, root)
	var err error
	switch scenario {
	case "human":
		f.auth.actors[f.work] = actor("human", "human", false, "restore")
	case "no_marker":
		err = os.Remove(filepath.Join(f.svc.BlobDirectory, ".database"))
	case "unexpected":
		err = os.WriteFile(filepath.Join(f.svc.BlobDirectory, "extra"), []byte("x"), 0600)
	case "no_dump":
		dump = filepath.Join(t.TempDir(), "absent")
	}
	if err != nil {
		t.Fatal(err)
	}
	return f, dump
}

// Preparation lists sizes as found; adoption still checks every digest.
func TestBlobRestorePreparedCorruptFileRefused(t *testing.T) {
	f, digest, dump := copiedRestoreFixture(t, "old-root")
	if e := os.WriteFile(filepath.Join(f.svc.BlobDirectory, digest), []byte("wrong bytes!!!"), 0600); e != nil {
		t.Fatal(e)
	}
	if e := f.svc.PrepareRestoredBlobs(testCtx, f.work, dump); e != nil {
		t.Fatal(e)
	}
	if f.svc.AdoptRestoredBlobs(testCtx, f.work) == nil {
		t.Fatal("corrupt file adopted")
	}
	if f.svc.CheckBlobStorage(testCtx) == nil {
		t.Fatal("corrupt directory became ready")
	}
}
