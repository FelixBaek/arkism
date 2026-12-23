//go:build linux || windows

package memory

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"time"
)

// A private, single-host directory shared by the API and worker. Its parent
// directories must also be operator-controlled; never replace .lock while live.
type blobStore struct {
	dir      string
	maxBytes int64 // Zero uses the 200 MiB default.
}
type lockedBlobs struct {
	root     *os.Root
	ctx      context.Context
	maxBytes int64
	// objects, when set, holds the digest files; root keeps the lock, binding and staging.
	objects BlobObjectStore
}

func (s blobStore) locked(ctx context.Context, fn func(*lockedBlobs) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	limit := s.maxBytes
	if limit == 0 {
		limit = 200 << 20
	}
	if limit < 1 || limit > 200<<20 {
		return ErrInvalid
	}
	info, err := os.Lstat(s.dir)
	if errors.Is(err, os.ErrNotExist) {
		return errors.Join(&StoreProblem{"MEMORY_BLOB_DIRECTORY does not exist; create it with mode 0700 for the user that runs memoryd", ErrUnavailable}, err)
	}
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return &StoreProblem{"MEMORY_BLOB_DIRECTORY is not a directory", ErrInvalid}
	}
	root, err := os.OpenRoot(s.dir)
	if err != nil {
		return err
	}
	defer root.Close()
	opened, err := root.Stat(".")
	if err != nil {
		return err
	}
	if !os.SameFile(info, opened) {
		return ErrInvalid
	}
	if err = privateBlobRoot(root, opened); errors.Is(err, ErrInvalid) {
		return &StoreProblem{"MEMORY_BLOB_DIRECTORY must belong to the user that runs memoryd and be closed to everyone else (chmod 700)", ErrInvalid}
	} else if err != nil {
		return err
	}
	lock, err := openPrivateBlob(root, ".lock", os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer lock.Close() // also releases the OS lock
	if err = lockBlobs(ctx, lock); err != nil {
		return err
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	return fn(&lockedBlobs{root: root, ctx: ctx, maxBytes: limit})
}

// One OS lock serializes file and metadata changes across the API and worker.
func lockBlobs(ctx context.Context, lock *os.File) error {
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		acquired, err := tryBlobLock(lock)
		if acquired || err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(10 * time.Millisecond):
		}
	}
}

// os.Root may resolve in-root symlinks itself even with O_NOFOLLOW. Check
// the directory entry too; all legitimate writers serialize on this root.
func openPrivateBlob(root *os.Root, name string, flags int, mode os.FileMode) (*os.File, error) {
	before, err := root.Lstat(name)
	if err != nil && !(errors.Is(err, os.ErrNotExist) && flags&os.O_CREATE != 0) {
		return nil, err
	}
	if err == nil && !before.Mode().IsRegular() {
		return nil, ErrInvalid
	}
	file, err := root.OpenFile(name, flags|blobOpenFlags, mode)
	if err != nil {
		return nil, err
	}
	if err = privateBlobFile(file); err == nil {
		var current, opened os.FileInfo
		current, err = root.Lstat(name)
		if err == nil {
			opened, err = file.Stat()
		}
		if err == nil && (!current.Mode().IsRegular() || !os.SameFile(current, opened)) {
			err = ErrInvalid
		}
	}
	if err != nil {
		file.Close()
		return nil, err
	}
	return file, nil
}

// put is deliberately not a DB operation. The caller must hold locked through
// metadata commit/cleanup; a failed or ambiguous commit must never expose a file
// by digest alone. Only authorized source metadata may make bytes readable.
// input must be a local file or deadline-bounded reader: context cannot interrupt
// an arbitrary Reader blocked inside Read. HTTP staging belongs before this lock.
func (b *lockedBlobs) put(input io.Reader, expected string) (digest string, size int64, err error) {
	if expected != "" && !sourceHashPattern.MatchString(expected) {
		return "", 0, ErrInvalid
	}
	if err = b.ctx.Err(); err != nil {
		return "", 0, err
	}
	name := ".upload-" + ID()
	file, err := openPrivateBlob(b.root, name, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	if err != nil {
		return "", 0, err
	}
	defer func() {
		file.Close()
		if e := b.root.Remove(name); e != nil && !errors.Is(e, os.ErrNotExist) {
			err = errors.Join(err, e)
		}
	}()
	hash := sha256.New()
	size, err = io.Copy(io.MultiWriter(file, hash), io.LimitReader(blobContextReader{b.ctx, input}, b.maxBytes+1))
	if err != nil {
		return "", 0, err
	}
	if size == 0 {
		return "", 0, ErrInvalid
	}
	if size > b.maxBytes {
		return "", 0, errBlobTooLarge
	}
	digest = hex.EncodeToString(hash.Sum(nil))
	if expected != "" && expected != digest {
		return "", 0, errBlobDigestMismatch
	}
	if err = file.Sync(); err != nil {
		return "", 0, err
	}
	if err = file.Close(); err != nil {
		return "", 0, err
	}
	if err = b.verify(name, digest, size); err != nil {
		return "", 0, err
	}
	if err = b.ctx.Err(); err != nil {
		return "", 0, err
	}
	if b.objects != nil {
		return digest, size, b.putObject(name, digest, size)
	}
	return digest, size, b.publishLocal(name, digest, size)
}

// publishLocal renames the verified staged file to its digest name.
func (b *lockedBlobs) publishLocal(name, digest string, size int64) error {
	if _, err := b.root.Lstat(digest); err == nil {
		if err = b.verify(digest, digest, size); err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	} else if err = b.root.Rename(name, digest); err != nil {
		return err
	}
	// Retry also syncs the directory: a prior rename may have succeeded before
	// its fsync failed. A retry must not mistake that for durable publication.
	directory, err := b.root.Open(".")
	if err != nil {
		return err
	}
	defer directory.Close()
	return syncBlobDirectory(directory)
}

// putObject uploads the verified staged file; the caller removes the staging file.
func (b *lockedBlobs) putObject(name, digest string, size int64) error {
	file, err := openPrivateBlob(b.root, name, os.O_RDONLY, 0)
	if err != nil {
		return err
	}
	defer file.Close()
	return b.objects.Put(b.ctx, digest, io.LimitReader(file, size), size)
}

func (b *lockedBlobs) verify(name, digest string, size int64) error {
	file, err := openPrivateBlob(b.root, name, os.O_RDONLY, 0)
	if err != nil {
		return err
	}
	defer file.Close()
	hash := sha256.New()
	count, err := io.Copy(hash, io.LimitReader(blobContextReader{b.ctx, file}, b.maxBytes+1))
	if err != nil {
		return err
	}
	if count != size || hex.EncodeToString(hash.Sum(nil)) != digest {
		return ErrInvalid
	}
	return nil
}

type blobContextReader struct {
	ctx   context.Context
	input io.Reader
}

func (r blobContextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.input.Read(p)
}
