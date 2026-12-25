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

// blobPermit checks that token may clean up the file store. The returned check runs before every
// removal: it asks again and writes the audit row.
func (s *Service) blobPermit(ctx context.Context, token string) (func() error, error) {
	actor, err := s.authorize(ctx, token, "maintain:blobs", blobScope(), "storage", "")
	if err != nil {
		return nil, err
	}
	if actor.Role != "service" {
		return nil, ErrDenied
	}
	runID := "blob-gc-" + ID()
	return func() error {
		d, e := s.authorize(ctx, token, "maintain:blobs", blobScope(), "storage", "")
		if e != nil {
			return e
		}
		if d.Role != "service" || d.PrincipalID != actor.PrincipalID {
			return ErrDenied
		}
		return s.Repo.Transaction(ctx, func(ctx context.Context, tx Tx) error {
			return audit(ctx, tx, blobScope(), actor.PrincipalID, "maintain:blobs", runID)
		})
	}, nil
}

// CollectReleasedBlobs removes one page of the files that no attachment uses any more, as a deleted space
// leaves them, and returns where the next page starts ("" after the last). The worker runs it. It asks the
// database and not the folder, and locks the folder for one file at a time, so an upload never waits long.
// A file on legal hold stays, and one that fails does not keep the others.
func (s *Service) CollectReleasedBlobs(ctx context.Context, token, after string) (string, error) {
	if s.BlobDirectory == "" { // this server keeps no files
		return "", nil
	}
	digests, err := s.Repo.BlobGCBatch(ctx, after)
	if err != nil || len(digests) == 0 {
		return "", err
	}
	permit, err := s.blobPermit(ctx, token)
	if err != nil {
		return "", err
	}
	var failed error
	for _, digest := range digests {
		if err = permit(); err == nil {
			err = s.withBlobs(ctx, func(b *lockedBlobs) error { return b.collect(s.Repo, digest) })
		}
		if ctx.Err() != nil {
			return after, ctx.Err()
		}
		if err != nil && !errors.Is(err, ErrConflict) && failed == nil {
			failed = err
		}
		after = digest
	}
	return after, failed
}

// CollectBlobGarbage never detaches artifacts: live references always win.
// CollectBlobGarbage is internal, global storage housekeeping only. Never
// exposed by scoped CRUD.
func (s *Service) CollectBlobGarbage(ctx context.Context, token string) (BlobGCResult, error) {
	var result BlobGCResult
	permit, err := s.blobPermit(ctx, token)
	if err != nil {
		return result, err
	}
	err = s.withBlobs(ctx, func(b *lockedBlobs) error {
		// shortcut: one streaming pass under the shared flock; schedule off-peak.
		// Shorter lock batches need a measured inventory/resume contract first.
		directory, e := b.root.Open(".")
		if e != nil {
			return e
		}
		defer directory.Close()
		checkFile := func(name string, limit int64) error {
			file, e := openPrivateBlob(b.root, name, os.O_RDONLY, 0)
			if e != nil {
				return e
			}
			defer file.Close()
			info, e := file.Stat()
			if e != nil {
				return e
			}
			if info.Size() > limit {
				return ErrUnavailable
			}
			return nil
		}
		collect := func(digest string) error {
			count, e := s.Repo.BlobReferences(ctx, digest)
			if e != nil {
				return e
			}
			blob, e := s.Repo.Get(ctx, colBlobs, blobScope(), digest)
			if e != nil && !errors.Is(e, ErrNotFound) {
				return e
			}
			// The count kept with the file includes spaces that this worker has no right to see.
			if count > 0 || blob.Blob != nil && blob.Blob.References > 0 {
				if blob.Kind != "blob" || blob.Status != statusActive || blob.Blob == nil || blob.Blob.References < count {
					return ErrUnavailable
				}
				result.ReferencedFiles++
				return nil
			}
			if e = permit(); e != nil {
				return e
			}
			if e = b.collect(s.Repo, digest); errors.Is(e, ErrConflict) {
				return nil // on legal hold: the file stays
			} else if e != nil {
				return e
			}
			result.CollectedBlobs++
			return nil
		}
		for {
			if e = ctx.Err(); e != nil {
				return e
			}
			entries, readErr := directory.ReadDir(64)
			if readErr != nil && !errors.Is(readErr, io.EOF) {
				return readErr
			}
			for _, entry := range entries {
				name := entry.Name()
				if name == ".lock" || name == ".database" {
					continue
				}
				result.ScannedFiles++
				if sourceHashPattern.MatchString(name) {
					if b.objects != nil {
						return ErrUnavailable // bytes in both places: move them before switching storage
					}
					if e = checkFile(name, b.maxBytes); e != nil {
						return e
					}
					if e = collect(name); e != nil {
						return e
					}
					continue
				}
				limit := temporaryBlobLimit(name, b.maxBytes)
				if limit == 0 {
					return ErrUnavailable
				}
				if e = checkFile(name, limit); e != nil {
					return e
				}
				if e = permit(); e != nil {
					return e
				}
				if e = b.root.Remove(name); e != nil {
					return e
				}
				if e = syncBlobDirectory(directory); e != nil {
					return e
				}
				result.TemporaryFilesRemoved++
			}
			if errors.Is(readErr, io.EOF) {
				break
			}
		}
		if e = b.collectObjects(&result, collect); e != nil {
			return e
		}
		return collectPendingBlobs(ctx, s.Repo, collect)
	})
	return result, err
}

// collectObjects passes every stored object through collect, like a directory entry.
// shortcut: the listing is read while collect deletes; a skipped page entry waits for the next run.
func (b *lockedBlobs) collectObjects(result *BlobGCResult, collect func(string) error) error {
	if b.objects == nil {
		return nil
	}
	return b.objects.List(b.ctx, func(digest string, size int64) error {
		result.ScannedFiles++
		if size > b.maxBytes {
			return ErrUnavailable
		}
		return collect(digest)
	})
}

// temporaryBlobLimit is the size bound of an upload or binding probe name, or 0 for any other name.
func temporaryBlobLimit(name string, maxBytes int64) int64 {
	limit := int64(0)
	suffix, upload := strings.CutPrefix(name, ".upload-")
	if upload {
		limit = maxBytes + 1
	} else {
		var binding bool
		suffix, binding = strings.CutPrefix(name, ".binding-")
		if binding {
			limit = 130
		}
	}
	raw, decodeErr := hex.DecodeString(suffix)
	if limit == 0 || decodeErr != nil || len(raw) != 16 || hex.EncodeToString(raw) != suffix {
		return 0
	}
	return limit
}

// A crash after unlink can leave no directory entry but a pending DB row.
func collectPendingBlobs(ctx context.Context, repo Repository, collect func(string) error) error {
	after := ""
	for {
		if e := ctx.Err(); e != nil {
			return e
		}
		ids, e := repo.BlobGCBatch(ctx, after)
		if e != nil {
			return e
		}
		if len(ids) == 0 {
			return nil
		}
		for _, id := range ids {
			if !sourceHashPattern.MatchString(id) || id <= after {
				return ErrUnavailable
			}
			if e = collect(id); e != nil {
				return e
			}
			after = id
		}
	}
}
