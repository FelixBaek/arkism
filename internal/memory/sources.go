package memory

import (
	"context"
	"errors"
	"regexp"
	"time"
)

var idempotencyPattern = regexp.MustCompile(`^[a-zA-Z0-9_.-]{1,128}$`)

type sourceArtifact struct {
	Kind string
	Data artifactMetadata
}

func checkSourceArtifact(in CreateInput, proposed Record, decision Decision, file sourceArtifact) error {
	if !validArtifactActor(decision, in.Scope) || proposed.Scope != in.Scope || proposed.CreatedBy != decision.PrincipalID || proposed.CreatedByType != decision.Role {
		return ErrDenied
	}
	if !validArtifact(file.Kind, file.Data) || proposed.Inspection == nil || proposed.Text != in.Text || proposed.Kind != in.Kind || proposed.Sensitivity != in.Sensitivity {
		return ErrInvalid
	}
	return nil
}

// errSourceOtherProvenance: a live source already holds this exact text in the
// scope, saved with other provenance (kind, origin, generator...). Capture reads
// it as a duplicate; every other source conflict stays a plain ErrConflict.
var errSourceOtherProvenance = reasonError{ErrConflict, "text: this scope already holds the same text with other details (source_ref, origin_product, kind, sensitivity, expiry or generator)"}

// errSourceDeleted: the digest still points at a deleted or erased source, so
// the text can never be saved again in this scope (it stays an ErrConflict).
var errSourceDeleted = reasonError{ErrConflict, "text: the source with this text was deleted, so the text cannot be saved here again"}

const sourceDigestKind = "source_digest"

// sourceDigestID is the pointer from a text to the one source that holds it in the scope.
func sourceDigestID(scope Scope, contentHash string) string {
	return "source-digest-" + ContentHash(structuredText(scope)+"\n"+contentHash)
}

// turnDigestID is that pointer for a turn of a conversation: one immutable slot per producer epoch, even when
// neighboring text repeats.
func turnDigestID(scope Scope, r Record) string {
	slot := struct {
		Scope                 Scope
		Origin, Source, Epoch string
		Index                 int
	}{scope, r.OriginProduct, r.SourceRef, r.ConversationOrder.Epoch, r.ConversationOrder.Index}
	return "source-digest-" + ContentHash("conversation-slot-v1\n"+structuredText(slot))
}

// fileDigestID is that pointer for an uploaded file with its text.
func fileDigestID(scope Scope, contentHash, digest string) string {
	return "source-digest-" + ContentHash(structuredText(scope)+"\nsource-file-v1\n"+contentHash+"\n"+digest)
}

// formerNames is a project's record of the names it had before a rename that met pointers to turns or files. They keep
// their ids: once such a source is deleted, nothing holds what its pointer was hashed from (spaceRenamer).
const formerNames = "space-former-names"

// formerDigest finds such a pointer under the names the project had, so that a text is not stored twice and a deleted
// one stays deleted.
func formerDigest(ctx context.Context, tx Tx, scope Scope, id func(Scope) string) (Record, error) {
	names, err := tx.Get(ctx, colJobs, projectScope(scope), scopedSingletonID(formerNames, projectScope(scope)))
	if err != nil {
		return Record{}, err
	}
	for _, name := range names.Tags {
		at := scope
		at.ProjectID = name
		if pointer, err := tx.Get(ctx, colJobs, scope, id(at)); !errors.Is(err, ErrNotFound) {
			return pointer, err
		}
	}
	return Record{}, ErrNotFound
}

// releaseSourceDigest lets the text of a source that is about to be deleted be stored again. It is
// for a text an outside service took away and may bring back, never for one a person deleted here.
func releaseSourceDigest(ctx context.Context, tx Tx, source Record) error {
	pointer, err := tx.Get(ctx, "jobs", source.Scope, sourceDigestID(source.Scope, source.ContentHash))
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	if err != nil || pointer.Kind != sourceDigestKind || pointer.Target == nil || pointer.Target.ID != source.ID {
		return err // another source holds the text: its pointer stays
	}
	return tx.Delete(ctx, "jobs", source.Scope, pointer.ID, pointer.Revision)
}

// Registration pointers contain hashes and references only. Keeping them after
// source deletion prevents the same digest from resurrecting an old source ID.
func (s *Service) createSource(ctx context.Context, token string, in CreateInput, proposed Record, decision Decision, file *sourceArtifact) (Record, error) {
	ctx = bindRequestActor(ctx, decision)
	headers, normalized, err := s.validateArchiveMessageRefs(ctx, token, in.Scope, proposed.ArchiveMessages, "", "")
	if err != nil {
		return Record{}, err
	}
	proposed.ArchiveMessages = normalized
	actor := decision.PrincipalID
	if file != nil {
		if err := checkSourceArtifact(in, proposed, decision, *file); err != nil {
			return Record{}, err
		}
	}
	if proposed.ExpiresAt != nil {
		normalized := proposed.ExpiresAt.UTC().Truncate(time.Millisecond)
		proposed.ExpiresAt = &normalized
	}
	proposed.ContentHash = ContentHash(proposed.Text)
	digestID := sourceDigestID(in.Scope, proposed.ContentHash)
	receiptID := "source-receipt-" + ContentHash(structuredText(in.Scope)+"\n"+actor+"\n"+in.IdempotencyKey)
	requestHash := ContentHash(structuredText(in))
	if proposed.ConversationOrder != nil {
		digestID = turnDigestID(in.Scope, proposed)
	}
	if file != nil {
		digestID = fileDigestID(in.Scope, proposed.ContentHash, file.Data.Digest)
		requestHash = ContentHash(structuredText(in) + "\nsource-file-v1\n" + structuredText(file))
	}
	attach := func(ctx context.Context, tx Tx, source Record, existing bool) error {
		if in.capture != nil {
			if err := in.capture.prepareSource(ctx, tx, source); err != nil {
				return err
			}
		}
		if file == nil {
			return nil
		}
		if existing {
			// A receipt/pointer is not permission to recreate a missing reference.
			if _, err := tx.Get(ctx, colArtifacts, in.Scope, artifactID(in.Scope, source.ID, file.Data.Digest)); err != nil {
				if errors.Is(err, ErrNotFound) {
					return ErrUnavailable
				}
				return err
			}
		}
		_, err := attachArtifactMetadata(ctx, tx, in.Scope, Ref{Collection: "sources", ID: source.ID, Revision: source.Revision}, file.Kind, file.Data, decision)
		return err
	}
	var result Record
	var replay bool
	// A concurrent unique-ID insert surfaces as a conflict (Postgres 23505).
	// Re-read in a fresh transaction once; never ignore conflicts or replace data.
	for attempt := 0; attempt < 2; attempt++ {
		result = Record{}
		replay = false
		err = s.Repo.Transaction(ctx, func(ctx context.Context, tx Tx) error {
			result = Record{}
			replay = false
			if e := s.fenceSourceArchives(ctx, tx, headers); e != nil {
				return e
			}
			if in.IdempotencyKey != "" {
				receipt, e := tx.Get(ctx, "jobs", in.Scope, receiptID)
				if e == nil {
					saved, e := replayedSource(ctx, tx, in.Scope, receipt, requestHash)
					if e != nil {
						return e
					}
					saved.Duplicate = receipt.Duplicate
					result = saved
					replay = true
					if e = attach(ctx, tx, saved, true); e != nil {
						return e
					}
					return audit(ctx, tx, in.Scope, actor, "ingest:replay", saved.ID)
				}
				if !errors.Is(e, ErrNotFound) {
					return e
				}
			}
			pointer, e := tx.Get(ctx, "jobs", in.Scope, digestID)
			if errors.Is(e, ErrNotFound) && (file != nil || proposed.ConversationOrder != nil) {
				pointer, e = formerDigest(ctx, tx, in.Scope, func(at Scope) string {
					if file != nil {
						return fileDigestID(at, proposed.ContentHash, file.Data.Digest)
					}
					return turnDigestID(at, proposed)
				})
			}
			if e == nil {
				saved, e := digestSource(ctx, tx, in.Scope, pointer, proposed, in.anySourceRef)
				if e != nil {
					return e
				}
				saved.Duplicate = true
				result = saved
			} else if errors.Is(e, ErrNotFound) {
				if result, e = insertDigestSource(ctx, tx, in.Scope, proposed, digestID, actor); e != nil {
					return e
				}
				if e = s.enqueueSideLane(ctx, tx, "sources", result); e != nil {
					return e
				}
			} else {
				return e
			}
			if e = attach(ctx, tx, result, result.Duplicate); e != nil {
				return e
			}
			if in.IdempotencyKey != "" {
				receipt := Record{ID: receiptID, Scope: in.Scope, Kind: "source_receipt", Status: "done", Revision: 1, RequestHash: requestHash, Duplicate: result.Duplicate, Target: &Ref{Collection: "sources", ID: result.ID, Revision: result.Revision}, CreatedAt: proposed.CreatedAt, UpdatedAt: proposed.CreatedAt, CreatedBy: actor}
				if e = tx.Insert(ctx, "jobs", receipt); e != nil {
					return e
				}
			}
			if e = auditSourceInspection(ctx, tx, in.Scope, actor, *proposed.Inspection, result); e != nil {
				return e
			}
			action := "create:sources"
			if result.Duplicate {
				action = "ingest:duplicate"
			}
			return audit(ctx, tx, in.Scope, actor, action, result.ID)
		})
		if !errors.Is(err, ErrConflict) {
			break
		}
	}
	if err != nil {
		return Record{}, err
	}
	if result.Duplicate || replay {
		reader, err := s.authorize(ctx, token, "read:sources", in.Scope, result.ID, structuredText(result))
		if err != nil {
			return Record{}, err
		}
		if reader.PrincipalID != decision.PrincipalID || reader.Role != decision.Role {
			return Record{}, ErrDenied
		}
		// The read policy authorized this snapshot, not later source contents.
		// Registration already committed; this transaction only finalizes reuse.
		err = s.Repo.Transaction(ctx, func(ctx context.Context, tx Tx) error {
			current, err := tx.Get(ctx, "sources", in.Scope, result.ID)
			if errors.Is(err, ErrNotFound) {
				return ErrConflict
			}
			if err != nil {
				return err
			}
			current.Duplicate = result.Duplicate // Response-only receipt flag.
			if current.Scope != in.Scope || !live(current) || structuredText(current) != structuredText(result) {
				return ErrConflict
			}
			if err = tx.FenceSource(ctx, in.Scope, result.ID); err != nil {
				return err
			}
			return audit(ctx, tx, in.Scope, actor, "read:sources:reuse", result.ID)
		})
		if err != nil {
			return Record{}, err
		}
	}
	return result, nil
}

func replayedSource(ctx context.Context, tx Tx, scope Scope, receipt Record, requestHash string) (Record, error) {
	if receipt.Kind != "source_receipt" || receipt.Target == nil {
		return Record{}, ErrConflict
	}
	if receipt.RequestHash != requestHash {
		return Record{}, reasonError{ErrConflict, "idempotency_key: already used for another request"}
	}
	saved, e := tx.Get(ctx, "sources", scope, receipt.Target.ID)
	if errors.Is(e, ErrNotFound) {
		return Record{}, ErrConflict
	}
	if e != nil {
		return Record{}, e
	}
	if !live(saved) || saved.Revision != receipt.Target.Revision {
		return Record{}, ErrConflict
	}
	return saved, nil
}

func digestSource(ctx context.Context, tx Tx, scope Scope, pointer, proposed Record, anySourceRef bool) (Record, error) {
	if pointer.Kind != sourceDigestKind || pointer.Target == nil {
		return Record{}, ErrConflict
	}
	saved, e := tx.Get(ctx, "sources", scope, pointer.Target.ID)
	if errors.Is(e, ErrNotFound) {
		return Record{}, errSourceDeleted
	}
	if e != nil {
		return Record{}, e
	}
	if !live(saved) || saved.ContentErased {
		return Record{}, errSourceDeleted
	}
	if saved.Revision != pointer.Target.Revision || saved.ContentHash != proposed.ContentHash {
		return Record{}, ErrConflict
	}
	if anySourceRef {
		proposed.SourceRef = saved.SourceRef
	}
	if structuredText(saved.ConversationOrder) != structuredText(proposed.ConversationOrder) || sourceTrustLevel(saved.TrustLevel) != sourceTrustLevel(proposed.TrustLevel) || saved.Sensitivity != proposed.Sensitivity || saved.Kind != proposed.Kind || saved.OriginProduct != proposed.OriginProduct || saved.SourceRef != proposed.SourceRef || !sameSourceArchiveMessages(saved.ArchiveMessages, proposed.ArchiveMessages) || structuredText(saved.Generator) != structuredText(proposed.Generator) || structuredText(saved.ExpiresAt) != structuredText(proposed.ExpiresAt) || structuredText(saved.Relations) != structuredText(proposed.Relations) {
		return Record{}, errSourceOtherProvenance
	}
	return saved, nil
}

func insertDigestSource(ctx context.Context, tx Tx, scope Scope, proposed Record, digestID, actor string) (Record, error) {
	if e := checkRelations(ctx, tx, proposed); e != nil {
		return Record{}, e
	}
	if e := tx.Insert(ctx, "sources", proposed); e != nil {
		return Record{}, e
	}
	// Return the stored representation (stored timestamps and normalized keywords),
	// so a later retry can return precisely the same JSON without copying bodies.
	result, e := tx.Get(ctx, "sources", scope, proposed.ID)
	if e != nil {
		return Record{}, e
	}
	pointer := Record{ID: digestID, Scope: scope, Kind: sourceDigestKind, Status: "done", Revision: 1, ContentHash: proposed.ContentHash, Target: &Ref{Collection: "sources", ID: result.ID, Revision: result.Revision}, CreatedAt: proposed.CreatedAt, UpdatedAt: proposed.CreatedAt, CreatedBy: actor}
	if e = tx.Insert(ctx, "jobs", pointer); e != nil {
		return Record{}, e
	}
	return result, nil
}

// Server-owned, body-free deletion receipt; no audit-reader DB role is needed.
func sourceDeletionID(scope Scope, id string) string {
	return "source-deletion-" + ContentHash(structuredText(scope)+"\n"+id)
}
func sourceDeletion(ctx context.Context, tx Tx, scope Scope, id string) (time.Time, error) {
	r, err := tx.Get(ctx, "jobs", scope, sourceDeletionID(scope, id))
	if err != nil {
		return time.Time{}, err
	}
	if r.Kind != "source_deletion" || r.Status != "done" || r.Target == nil || r.Target.Collection != "sources" || r.Target.ID != id || r.Target.Revision < 1 || r.CreatedAt.IsZero() || r.CreatedAt.After(time.Now()) {
		return time.Time{}, ErrUnavailable
	}
	return r.CreatedAt, nil
}

// auditSourceInspection records what inspecting a source found, and for a new source the kinds of
// secret it masked (secret_redactions.go).
func auditSourceInspection(ctx context.Context, tx Tx, scope Scope, actor string, inspection Inspection, result Record) error {
	if inspection.Redacted || inspection.PersonalData {
		if err := audit(ctx, tx, scope, actor, "inspection:processed:"+inspectionVersion, result.ID); err != nil {
			return err
		}
	}
	if result.Duplicate {
		return nil
	}
	return auditRedactions(ctx, tx, scope, actor, inspection, result.ID)
}
