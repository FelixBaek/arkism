//go:build linux || windows

package memory

import (
	"context"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"strings"
)

func (s *Service) withBlobs(ctx context.Context, fn func(*lockedBlobs) error) error {
	if s.Repo == nil || s.BlobDirectory == "" {
		return ErrUnavailable
	}
	return (blobStore{dir: s.BlobDirectory}).locked(ctx, func(b *lockedBlobs) error {
		if _, err := b.root.Lstat(".restore-pending"); err == nil {
			return ErrRestoredBlobsPending
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		identity, err := s.Repo.BlobStorageIdentity(ctx)
		if err != nil {
			return err
		}
		rootID, err := b.bind(identity)
		if err != nil {
			return err
		}
		if err = bindBlobRoot(ctx, s.Repo, identity, rootID); err != nil {
			return err
		}
		b.objects = s.BlobObjects
		return fn(b)
	})
}

func (s *Service) CheckBlobStorage(ctx context.Context) error {
	if s.BlobDirectory == "" {
		return nil
	}
	return s.withBlobs(ctx, func(*lockedBlobs) error { return nil })
}

// Bind only an empty root. A matching marker still gets a write/fsync probe so
// readiness detects a read-only filesystem before destructive work is attempted.
func (b *lockedBlobs) bind(identity string) (string, error) {
	rootID := ContentHash(ID())
	if !sourceHashPattern.MatchString(identity) {
		return "", ErrInvalid
	}
	marker, err := openPrivateBlob(b.root, ".database", os.O_RDONLY, 0)
	fresh := errors.Is(err, os.ErrNotExist)
	if !fresh {
		if err != nil {
			return "", err
		}
		if rootID, err = readBindingMarker(marker, identity); err != nil {
			return "", err
		}
	}
	directory, err := b.root.Open(".")
	if err != nil {
		return "", err
	}
	defer directory.Close()
	if fresh {
		if err = b.removeStaleBinding(directory); err != nil {
			return "", err
		}
	}

	if err = b.publishBinding(identity, rootID, fresh); err != nil {
		return "", err
	}
	return rootID, nil
}

// readBindingMarker returns the root ID a marker binds to identity. A valid
// marker of another database is ErrBlobStoreOtherDatabase.
func readBindingMarker(marker *os.File, identity string) (string, error) {
	bound, rootID, err := parseBindingMarker(marker)
	if err != nil {
		return "", err
	}
	if bound != identity {
		return "", ErrBlobStoreOtherDatabase
	}
	return rootID, nil
}

// parseBindingMarker reads and closes a .database marker: the database
// identity and root ID it binds.
func parseBindingMarker(marker *os.File) (string, string, error) {
	data, err := io.ReadAll(io.LimitReader(marker, 131))
	marker.Close()
	if err != nil {
		return "", "", err
	}
	parts := strings.Split(string(data), "\n")
	if len(parts) != 3 || !sourceHashPattern.MatchString(parts[0]) || !sourceHashPattern.MatchString(parts[1]) || parts[2] != "" {
		return "", "", ErrUnavailable
	}
	return parts[0], parts[1], nil
}

func (b *lockedBlobs) removeStaleBinding(directory *os.File) error {
	entries, e := directory.ReadDir(3)
	if e != nil && !errors.Is(e, io.EOF) {
		return e
	}
	// A first-bind crash can leave one private temporary marker, never file data.
	if len(entries) > 2 {
		return ErrUnavailable
	}
	var stale string
	for _, entry := range entries {
		if entry.Name() == ".lock" {
			continue
		}
		suffix, ok := strings.CutPrefix(entry.Name(), ".binding-")
		raw, e := hex.DecodeString(suffix)
		if !ok || e != nil || len(raw) != 16 || hex.EncodeToString(raw) != suffix {
			return ErrUnavailable
		}
		stale = entry.Name()
	}
	if stale == "" {
		return nil
	}
	file, e := openPrivateBlob(b.root, stale, os.O_RDONLY, 0)
	if e != nil {
		return e
	}
	info, statErr := file.Stat()
	file.Close()
	if statErr != nil {
		return statErr
	}
	if info.Size() > 130 {
		return ErrUnavailable
	}
	return b.root.Remove(stale)
}

func (b *lockedBlobs) publishBinding(identity, rootID string, fresh bool) error {
	directory, err := b.root.Open(".")
	if err != nil {
		return err
	}
	defer directory.Close()

	name := ".binding-" + ID()
	probe, err := openPrivateBlob(b.root, name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer func() { _ = b.root.Remove(name) }() // gone once renamed
	_, err = probe.WriteString(identity + "\n" + rootID + "\n")
	if err == nil {
		err = probe.Sync()
	}
	closeErr := probe.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if err = b.ctx.Err(); err != nil {
		return err
	}
	if fresh {
		err = b.root.Rename(name, ".database")
	} else {
		err = b.root.Remove(name)
	}
	if err != nil {
		return err
	}
	if err = syncBlobDirectory(directory); err != nil {
		return err
	}
	return nil
}
