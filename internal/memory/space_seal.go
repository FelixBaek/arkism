package memory

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"sync/atomic"
)

// Sealed record bodies of encrypted spaces.
//
// In a space with a data key (space_keys.go) the store seals the free text of the rows of
// spaceEncryptedCollections (memories, candidates, sources, observations, reflections and work
// checkpoints) before it writes the row: text, summary, keywords, the
// reflection's lesson, failure reason and verification method, the memory context's
// applicability and uncertainty, the stated entities and relations, and a checkpoint's title,
// goal, decisions, completed steps, next steps, constraints and handoff open issues, and the title
// and link of the conversation a source came from. They are
// stored as one AES-256-GCM box (random nonce) whose associated data is the record id and key id,
// and the plain fields are left empty, so the doc, the full-text index, search_tokens and
// keywords_lower hold no plaintext. The store opens the box again when an authorized read
// returns the row.
//
// What stays readable in the row: ids, scope, kind, status, dates, trust, tags, reach, the
// embedding vector (computed from the plaintext before sealing; a vector leaks some of what the
// text is about to whoever reads the database), content_hash and normalized_key (hashes of the
// text: equal texts have equal hashes), and every other field this file does not list.

const spaceBodyLabel = "arkism/space-body/v1\x00"

// errSpaceNotEmpty refuses turning encryption on for a space that already holds data.
var errSpaceNotEmpty = reasonError{ErrConflict, "encryption: this space already holds memories, candidates, sources, observations, reflections or work checkpoints; turn encryption on for a new, empty space"}

// errSpaceCiphertext: a sealed body that does not open (tampered, moved or wrong key).
var errSpaceCiphertext = errSpaceKey

// SpaceSealed is the sealed body of a record in an encrypted space.
type SpaceSealed struct {
	KeyID string `bson:"key_id"`
	Box   string `bson:"box"`
}

// spaceSealedBody is the plaintext inside the box.
type spaceSealedBody struct {
	Text               string                `json:"text,omitempty"`
	Summary            string                `json:"summary,omitempty"`
	Keywords           []string              `json:"keywords,omitempty"`
	Lesson             string                `json:"lesson,omitempty"`
	FailureReason      string                `json:"failure_reason,omitempty"`
	VerificationMethod string                `json:"verification_method,omitempty"`
	Applicability      string                `json:"applicability,omitempty"`
	Uncertainty        string                `json:"uncertainty,omitempty"`
	Entities           []EntityInput         `json:"entities,omitempty"`
	EntityRelations    []EntityRelationInput `json:"entity_relations,omitempty"`
	Title              string                `json:"title,omitempty"`
	Goal               string                `json:"goal,omitempty"`
	Decisions          []string              `json:"decisions,omitempty"`
	Completed          []string              `json:"completed,omitempty"`
	NextSteps          []string              `json:"next_steps,omitempty"`
	Constraints        []string              `json:"constraints,omitempty"`
	OpenIssues         []string              `json:"open_issues,omitempty"`
	SourceTitle        string                `json:"source_title,omitempty"`
	SourceURL          string                `json:"source_url,omitempty"`
}

func spaceBodyAAD(recordID, keyID string) []byte {
	return []byte(spaceBodyLabel + recordID + "\x00" + keyID)
}

// sealRecord returns r with its body moved into a sealed box under dek. Nested values the
// body touches are copied first, so the caller's record keeps its plaintext.
func sealRecord(r Record, keyID string, dek []byte) (Record, error) {
	body := takeSpaceBody(&r)
	if r.SpaceSealed != nil && body.empty() {
		return r, nil // already sealed and nothing new to seal
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return Record{}, ErrInvalid
	}
	box, err := sealAEAD(dek, raw, spaceBodyAAD(r.ID, keyID))
	if err != nil {
		return Record{}, err
	}
	r.SpaceSealed = &SpaceSealed{KeyID: keyID, Box: box}
	return r, nil
}

func (b spaceSealedBody) empty() bool {
	raw, _ := json.Marshal(b)
	return string(raw) == "{}"
}

// takeSpaceBody moves the body fields out of r (on copies of its nested values).
func takeSpaceBody(r *Record) spaceSealedBody {
	b := spaceSealedBody{Text: r.Text, Summary: r.Summary, Keywords: r.Keywords, Entities: r.Entities, EntityRelations: r.EntityRelations}
	r.Text, r.Summary, r.Keywords, r.KeywordsLower, r.Entities, r.EntityRelations = "", "", nil, nil, nil, nil
	if r.Reflection != nil {
		c := *r.Reflection
		b.Lesson, b.FailureReason, b.VerificationMethod = c.Lesson, c.FailureReason, c.VerificationMethod
		c.Lesson, c.FailureReason, c.VerificationMethod = "", "", ""
		r.Reflection = &c
	}
	if r.MemoryContext != nil {
		c := *r.MemoryContext
		b.Applicability, b.Uncertainty = c.Applicability, c.Uncertainty
		c.Applicability, c.Uncertainty = "", ""
		r.MemoryContext = &c
	}
	if r.Conversation != nil {
		c := *r.Conversation
		b.SourceTitle, b.SourceURL, c.Title, c.URL = c.Title, c.URL, "", ""
		r.Conversation = &c
	}
	takeCheckpointBody(r, &b)
	return b
}

func takeCheckpointBody(r *Record, b *spaceSealedBody) {
	if r.WorkCheckpoint == nil || r.WorkCheckpoint.Package == nil {
		return
	}
	wc, pkg := *r.WorkCheckpoint, *r.WorkCheckpoint.Package
	b.Title, b.Goal, b.Decisions, b.Completed, b.NextSteps, b.Constraints = pkg.Title, pkg.Goal, pkg.Decisions, pkg.Completed, pkg.NextSteps, pkg.Constraints
	pkg.Title, pkg.Goal, pkg.Decisions, pkg.Completed, pkg.NextSteps, pkg.Constraints = "", "", nil, nil, nil, nil
	if pkg.Handoff != nil {
		h := *pkg.Handoff
		b.OpenIssues, h.OpenIssues = h.OpenIssues, nil
		pkg.Handoff = &h
	}
	wc.Package = &pkg
	r.WorkCheckpoint = &wc
}

// openRecord puts a sealed body back into r.
func openRecord(r *Record, dek []byte) error {
	raw, err := openAEAD(dek, r.SpaceSealed.Box, spaceBodyAAD(r.ID, r.SpaceSealed.KeyID), errSpaceCiphertext)
	if err != nil {
		return err
	}
	var b spaceSealedBody
	if json.Unmarshal(raw, &b) != nil {
		return errSpaceCiphertext
	}
	r.SpaceSealed = nil
	r.Text, r.Summary, r.Keywords, r.Entities, r.EntityRelations = b.Text, b.Summary, b.Keywords, b.Entities, b.EntityRelations
	r.KeywordsLower = nil
	for _, k := range b.Keywords {
		r.KeywordsLower = append(r.KeywordsLower, strings.ToLower(k))
	}
	if r.Reflection != nil {
		r.Reflection.Lesson, r.Reflection.FailureReason, r.Reflection.VerificationMethod = b.Lesson, b.FailureReason, b.VerificationMethod
	}
	if r.MemoryContext != nil {
		r.MemoryContext.Applicability, r.MemoryContext.Uncertainty = b.Applicability, b.Uncertainty
	}
	if r.Conversation != nil {
		r.Conversation.Title, r.Conversation.URL = b.SourceTitle, b.SourceURL
	}
	if r.WorkCheckpoint != nil && r.WorkCheckpoint.Package != nil {
		pkg := r.WorkCheckpoint.Package
		pkg.Title, pkg.Goal, pkg.Decisions, pkg.Completed, pkg.NextSteps, pkg.Constraints = b.Title, b.Goal, b.Decisions, b.Completed, b.NextSteps, b.Constraints
		if pkg.Handoff != nil {
			pkg.Handoff.OpenIssues = b.OpenIssues
		}
	}
	return nil
}

// sealForWrite seals r when its collection is sealed and its space is encrypted.
func (p *Postgres) sealForWrite(ctx context.Context, c string, r Record) (Record, error) {
	if !slices.Contains(spaceEncryptedCollections, c) {
		return r, nil
	}
	if p.spaceKeys == nil {
		return r, p.refuseKeylessWrite(ctx, r)
	}
	keyID, dek, err := p.spaceWriteKey(ctx, r.Scope)
	if err != nil || keyID == "" {
		return r, err
	}
	return sealRecord(r, keyID, dek)
}

// errSpaceKEKMissing refuses a write into an encrypted space by a process that holds no KEK:
// it could not seal the row, and a plaintext row there would defeat the encryption.
var errSpaceKEKMissing = reasonError{ErrUnavailable, "encryption: this space is encrypted and this server holds no key-encryption key; start memoryd with MEMORY_KEK or MEMORY_SESSION_ARCHIVE_KEY"}

// spaceWriteGuard remembers that the store's role can read namespace_keys. Only that answer is
// cached: an older schema or a role without the grant is asked again, since a migration or a
// grant may come later, and whether a given space is encrypted is never cached, since another
// process may turn it on at any time.
type spaceWriteGuard struct{ readable atomic.Bool }

// refuseKeylessWrite fails closed for a store without a KEK. It cannot have opened a sealed row,
// and it refuses a new plaintext row in a space that has a data key. The lookup runs in the
// writer's serializable transaction, so turning encryption on at the same moment makes one of
// the two retry rather than leave the row in plaintext.
func (p *Postgres) refuseKeylessWrite(ctx context.Context, r Record) error {
	if r.SpaceSealed != nil {
		return errSpaceKey
	}
	readable, err := p.namespaceKeysReadable(ctx)
	if err != nil || !readable {
		return err // no table or no grant: no space this role writes can be encrypted
	}
	on, err := p.SpaceEncrypted(ctx, r.Scope)
	if err != nil {
		return err
	}
	if on {
		return errSpaceKEKMissing
	}
	return nil
}

// namespaceKeysReadable asks the catalog whether namespace_keys exists and the role may read it.
// The probe itself never fails on an older schema or a restricted role, so it cannot abort the
// writer's transaction the way a query of a missing or ungranted table would.
func (p *Postgres) namespaceKeysReadable(ctx context.Context) (bool, error) {
	if p.spaceGuard != nil && p.spaceGuard.readable.Load() {
		return true, nil
	}
	var ok bool
	if err := p.q().QueryRow(ctx, `SELECT COALESCE(has_table_privilege(to_regclass('namespace_keys'),'SELECT'),false)`).Scan(&ok); err != nil {
		return false, pgErr(err)
	}
	if ok && p.spaceGuard != nil {
		p.spaceGuard.readable.Store(true)
	}
	return ok, nil
}

// decode is pgDecode for reads that answer an authorized request: a sealed body is opened
// with the key the caller may read. Store-internal passes (erasure, rename, search-token
// backfill) keep pgDecode and never see the plaintext.
func (p *Postgres) decode(ctx context.Context, b []byte) (Record, error) {
	r, err := pgDecode(b)
	if err != nil || r.SpaceSealed == nil {
		return r, err
	}
	dek, err := p.spaceReadKey(ctx, r.SpaceSealed.KeyID)
	if err != nil {
		return Record{}, err
	}
	if err = openRecord(&r, dek); err != nil {
		return Record{}, err
	}
	return r, nil
}

// resealMoved re-seals a record whose id a space rename changed: the box is bound to the id.
func (p *Postgres) resealMoved(ctx context.Context, oldID string, r Record) (*SpaceSealed, error) {
	dek, err := p.spaceReadKey(ctx, r.SpaceSealed.KeyID)
	if err != nil {
		return nil, err
	}
	keyID, newID := r.SpaceSealed.KeyID, r.ID
	r.ID = oldID
	if err = openRecord(&r, dek); err != nil {
		return nil, err
	}
	r.ID = newID
	sealed, err := sealRecord(r, keyID, dek)
	if err != nil {
		return nil, err
	}
	return sealed.SpaceSealed, nil
}
