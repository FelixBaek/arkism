//go:build linux || windows

package memory

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"slices"
	"strings"
)

// PrepareRestoredBlobs writes the .restore-pending manifest for a file
// directory copied from the old server next to a database loaded from
// dumpPath, so AdoptRestoredBlobs can bind it without a backup bundle. The
// directory's .database marker must name a binding the restored database
// itself recorded (same source identity and root ID): a file directory of any
// other database is refused. An existing manifest is left as it is. Adoption
// still verifies every file's digest and size and every reference before it
// opens the directory.
func (s *Service) PrepareRestoredBlobs(ctx context.Context, token, dumpPath string) error {
	actor, err := s.authorize(ctx, token, "restore:blobs", blobScope(), "storage", "")
	if err != nil {
		return err
	}
	if actor.Role != "service" {
		return ErrDenied
	}
	if s.Repo == nil || s.BlobDirectory == "" {
		return ErrUnavailable
	}
	if dumpPath == "" {
		return ErrInvalid
	}
	database, err := hashRestoredDump(dumpPath)
	if err != nil {
		return err
	}
	return (blobStore{dir: s.BlobDirectory}).locked(ctx, func(b *lockedBlobs) error {
		return s.prepareRestoredBlobs(ctx, b, database)
	})
}

// hashRestoredDump is the manifest's database row: the SHA-256 and size of
// the dump the restored database was loaded from.
func hashRestoredDump(path string) (backupFile, error) {
	file, err := os.Open(path)
	if err != nil {
		return backupFile{}, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return backupFile{}, err
	}
	if !info.Mode().IsRegular() || info.Size() < 1 {
		return backupFile{}, ErrInvalid
	}
	h := sha256.New()
	n, err := io.Copy(h, file)
	if err != nil {
		return backupFile{}, err
	}
	return backupFile{Digest: hex.EncodeToString(h.Sum(nil)), Bytes: n}, nil
}

func (s *Service) prepareRestoredBlobs(ctx context.Context, b *lockedBlobs, database backupFile) error {
	if _, err := b.root.Lstat(".restore-pending"); err == nil {
		return nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	marker, err := openPrivateBlob(b.root, ".database", os.O_RDONLY, 0)
	if err != nil {
		return err
	}
	source, rootID, err := parseBindingMarker(marker)
	if err != nil {
		return err
	}
	m := blobBackupManifest{Version: 1, SourceIdentity: source, SourceRootID: rootID, Database: database, Files: []backupFile{}}
	// Refuses a directory already bound to this database and one whose
	// binding the restored database does not hold as active.
	if _, err = s.restoreTargetIdentity(ctx, m); err != nil {
		return err
	}
	if m.Files, err = restoredDirectoryFiles(ctx, b); err != nil {
		return err
	}
	if s.BlobObjects != nil {
		if err = s.BlobObjects.List(b.ctx, func(digest string, size int64) error {
			m.Objects = append(m.Objects, backupFile{Digest: digest, Bytes: size})
			return nil
		}); err != nil {
			return err
		}
		slices.SortFunc(m.Objects, func(a, b backupFile) int { return strings.Compare(a.Digest, b.Digest) })
	}
	if !validRestoreManifest(m) {
		return ErrInvalid
	}
	raw, err := json.Marshal(m)
	if err != nil || len(raw) > maxBackupManifest {
		return ErrInvalid
	}
	return b.writeRestoreManifest(raw)
}

// restoredDirectoryFiles lists the digest files with their sizes. Anything
// but the lock, the binding marker, a binding probe or a digest file is refused.
func restoredDirectoryFiles(ctx context.Context, b *lockedBlobs) ([]backupFile, error) {
	directory, err := b.root.Open(".")
	if err != nil {
		return nil, err
	}
	defer directory.Close()
	entries, err := directory.ReadDir(-1)
	if err != nil {
		return nil, err
	}
	if len(entries) > maxBackupFiles+3 {
		return nil, ErrInvalid
	}
	files := []backupFile{}
	for _, entry := range entries {
		if err = ctx.Err(); err != nil {
			return nil, err
		}
		file, ok, err := restoredDirectoryEntry(b, entry.Name())
		if err != nil {
			return nil, err
		}
		if ok {
			files = append(files, file)
		}
	}
	slices.SortFunc(files, func(a, b backupFile) int { return strings.Compare(a.Digest, b.Digest) })
	return files, nil
}

// restoredDirectoryEntry is one digest file's manifest row; ok is false for
// the lock, the binding marker and a binding probe (adoption checks a probe).
func restoredDirectoryEntry(b *lockedBlobs, name string) (backupFile, bool, error) {
	if name == ".lock" || name == ".database" || strings.HasPrefix(name, ".binding-") {
		return backupFile{}, false, nil
	}
	if !sourceHashPattern.MatchString(name) {
		return backupFile{}, false, ErrInvalid
	}
	info, err := b.root.Lstat(name)
	if err != nil {
		return backupFile{}, false, err
	}
	if !info.Mode().IsRegular() || info.Size() < 1 {
		return backupFile{}, false, ErrInvalid
	}
	return backupFile{Digest: name, Bytes: info.Size()}, true, nil
}

func (b *lockedBlobs) writeRestoreManifest(raw []byte) error {
	pending, err := openPrivateBlob(b.root, ".restore-pending", os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, err = pending.Write(raw)
	if err == nil {
		err = pending.Sync()
	}
	if closeErr := pending.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		_ = b.root.Remove(".restore-pending")
		return err
	}
	directory, err := b.root.Open(".")
	if err != nil {
		return err
	}
	defer directory.Close()
	return syncBlobDirectory(directory)
}

// dropSourceBinding removes the copied directory's .database marker once the
// manifest that names it is verified, so the directory can bind to the
// restored database. A marker of any other binding stays and fails binding.
func (b *lockedBlobs) dropSourceBinding(m blobBackupManifest) error {
	marker, err := openPrivateBlob(b.root, ".database", os.O_RDONLY, 0)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	source, rootID, err := parseBindingMarker(marker)
	if err != nil {
		return err
	}
	if source != m.SourceIdentity || rootID != m.SourceRootID {
		return nil
	}
	return b.root.Remove(".database")
}
