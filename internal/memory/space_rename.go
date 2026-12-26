package memory

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
)

// Space rename (POST /v1/spaces/{workspace}/{project}/rename and memoryd --space-rename):
// every row of one project moves to a new project id of the same workspace in
// one transaction (space_rename_postgres.go).
// A project id lives in the scope columns that row-level security reads, in
// each stored document's scope objects, inside ids the service derives from
// the scope, and in what it seals for a scope. An id is recomputed when the
// row keeps what it was hashed from (derivedIDs) or when it carries the scope
// hash itself (per-space settings rows and queues); every reference to a
// remapped id in any document of the space, and the evidence id of a graph
// relation, is rewritten with it. Kept conversations, webhook secrets and
// connector grants are sealed again for the new scope (Service.resealed).
// Captured claims and events, imports, registered sources and knowledge have ids
// hashed from more than the row keeps (space_former_names.go): they get new
// ones too, so that a later space of the old name starts free, and are found
// under the names the space had. Other receipts of a request (consultations,
// checkpoints, archives, crew runs), a dream's marks on the lessons and versions
// it used, and the request hash of every other idempotent write keep their old
// value: a repeat of that request under the new name does not replay them.
// Skill versions keep their ids because other programs hold on to them; the id of
// a skill is one for the whole server anyway. Stored
// files are keyed by digest, so nothing moves in the file store. Messenger
// destinations live in a file of the server's host (messengers.go) and stay
// under the old name.

// SpaceRenameReport counts what a rename moves; a preview counts the same rows and changes nothing.
type SpaceRenameReport struct {
	From        Scope            `json:"from"`
	To          Scope            `json:"to"`
	Executed    bool             `json:"executed"`
	SubScopes   int              `json:"sub_scopes"`
	Records     map[string]int64 `json:"records"`
	Tables      map[string]int64 `json:"tables"`
	IDsRemapped int              `json:"ids_remapped"`
}

// The most a rename moves while the server runs, since every write of every space waits for it, some ten seconds at
// these sizes: more is a job for memoryd --space-rename. A memory is indexed again for the search by meaning, which
// takes as long as ten other records.
const (
	spaceRenameOnlineRecords = 30_000
	spaceRenameMemoryRecords = 10
	spaceRenameOnlineBytes   = 64 << 20
)

var (
	// errSpaceTooLarge refuses the rename of a space beyond those limits through the running server.
	errSpaceTooLarge = fmt.Errorf("space_too_large: %w", ErrConflict)
	// errSpaceSealed refuses the rename of a space with encrypted content that the server's keys do not open.
	errSpaceSealed = fmt.Errorf("space_sealed: %w", ErrUnavailable)
)

// spaceMove is one rename.
type spaceMove struct {
	from, to Scope
	// actor asks through a running server; memoryd --space-rename has none.
	actor string
	// reseal is what a record holds sealed for its scope, mapped to the same sealed for another scope.
	reseal func(col string, r Record, to Scope) (map[string]string, error)
}

type spaceRenamer struct {
	spaceMove
	ids map[string]string
	// texts maps stored strings that are not row ids (request hashes, report references, document ids).
	texts map[string]string
	// hashes holds the old and new scope hash of each sub-scope.
	hashes [][2]string
	// owners are the people whose documents a connector of the space keeps.
	owners []string
	// kept says whether a row got an id that only the space's former names lead to (formerNames).
	kept bool
}

func newSpaceRenamer(mv spaceMove, subs []Scope) *spaceRenamer {
	m := &spaceRenamer{spaceMove: mv, ids: map[string]string{}, texts: map[string]string{}}
	for _, s := range subs {
		m.hashes = append(m.hashes, [2]string{ContentHash(structuredText(s)), ContentHash(structuredText(m.moved(s)))})
	}
	return m
}

func (m *spaceRenamer) moved(s Scope) Scope {
	if spaceScope(s) == m.from {
		s.ProjectID = m.to.ProjectID
	}
	return s
}

func (m *spaceRenamer) id(old string) string {
	if v, ok := m.ids[old]; ok {
		return v
	}
	if v, ok := m.texts[old]; ok {
		return v
	}
	return old
}

// scopeHashID maps an id that carries a sub-scope hash: whole (singletons,
// queue entries) or its first 32 or 16 characters as the suffix.
func (m *spaceRenamer) scopeHashID(id string) string {
	for _, h := range m.hashes {
		if strings.Contains(id, h[0]) {
			return strings.ReplaceAll(id, h[0], h[1])
		}
		for _, n := range []int{32, 16} {
			if base, ok := strings.CutSuffix(id, h[0][:n]); ok {
				return base + h[1][:n]
			}
		}
	}
	return id
}

// renamePayloads are the collections whose rows are read in full to plan a rename: their ids come from more than the
// scope, or they are in sealedForScope.
var renamePayloads = map[string]bool{colWikiPages: true, colWikiLinks: true, colArtifacts: true, colJobs: true, colMemoryRelations: true, colSkillTrials: true,
	colSessionArchiveChunks: true, colWebhooks: true, colConnectors: true, colUsageSessions: true, colKnowledgeDocuments: true}

// renameOrder puts a collection after those whose ids its own are hashed from.
func renameOrder(collections []string) []string {
	rank := map[string]int{colKnowledgeSources: -1, colWikiLinks: 1, colJobs: 2}
	return slices.SortedFunc(slices.Values(collections), func(a, b string) int { return cmp.Or(rank[a]-rank[b], strings.Compare(a, b)) })
}

// planPage maps the ids of one page of rows and checks that what they hold sealed can move.
func (m *spaceRenamer) planPage(col string, page []spaceRow) error {
	for _, row := range page {
		r := Record{ID: row.id, Scope: row.scope}
		if renamePayloads[col] {
			var err error
			if r, err = pgDecode(row.payload); err != nil {
				return err
			}
		}
		if sealedForScope[col] {
			if _, err := m.reseal(col, r, m.moved(r.Scope)); err != nil {
				return err
			}
		}
		m.plan(col, r)
	}
	return nil
}

// plan maps the row's own id and the other names the space has for it.
func (m *spaceRenamer) plan(col string, r Record) {
	to, id := m.moved(r.Scope), m.scopeHashID(r.ID)
	if i := slices.Index(derivedIDs(col, r, r.Scope, func(id string) string { return id }), r.ID); i >= 0 {
		id = derivedIDs(col, r, to, m.id)[i]
	}
	if id == r.ID && m.ids[id] == "" && isKeptID(id) {
		id, m.kept = renamedID(to, id), true
	}
	if id != r.ID {
		m.ids[r.ID] = id
	}
	if col == colKnowledgeSources && id != r.ID {
		m.ids[knowledgeAnchorID(r.ID)] = knowledgeAnchorID(id)
		for _, ref := range []string{"knowledge:", "knowledge/", "synthetic/knowledge/"} { // as a document's name, and as the source of its anchor
			m.texts[ref+r.ID] = ref + id
		}
	}
	switch {
	case r.Connector != nil:
		m.owners = append(m.owners, r.Connector.Owner)
	case r.FileExtract != nil:
		doc, ref := r.FileExtract.Document, r.FileExtract.Ref
		for _, who := range append([]string{r.CreatedBy, r.FileExtract.RequestedBy}, m.owners...) {
			if doc == extractDocID(r.Scope, who, ref) {
				m.texts[doc] = extractDocID(to, who, m.id(ref))
			}
		}
	case r.PrivacyDeletion != nil && id != r.ID:
		m.planPrivacy(r, to, id)
	case r.SourceMemoryErasure != nil && r.Target != nil:
		for _, a := range r.SourceMemoryErasure.PendingArtifacts { // their own rows may be gone already
			m.texts[a.ID] = artifactID(to, m.id(r.Target.ID), a.Digest)
		}
	}
}

// derivedIDs are the ids the service may have hashed for this row from a scope and what the row keeps, in a fixed order.
// id gives the ids of other rows that such a hash takes.
func derivedIDs(col string, r Record, s Scope, id func(string) string) []string {
	switch {
	case (col == colWikiPages || col == colWikiLinks) && r.Wiki != nil:
		return derivedWikiIDs(r, s, id)
	case col == colArtifacts && r.Target != nil && r.Artifact != nil:
		return []string{artifactID(s, id(r.Target.ID), r.Artifact.Digest)}
	case col == colKnowledgeDocuments && r.Knowledge != nil:
		return []string{knowledgeDocumentID(id(r.Knowledge.KnowledgeSourceID), r.Knowledge.SourceVersion)}
	case col == colMemoryRelations && isCausal(r):
		return []string{causalLinkID(s, r.Relations[0].ID, r.Relations[1].ID)}
	case col == colSessionArchiveChunks && r.SessionArchive != nil:
		return []string{sessionArchiveChunkID(s, r.SessionArchive.ParentID, r.ContentHash)}
	case col == colSkillTrials:
		return []string{skillCanaryPointerID(s, r.SkillID)}
	case col == colUsageSessions && r.UsageSession != nil:
		return []string{usageSessionID(s, *r.UsageSession)}
	case col == colJobs:
		return derivedJobIDs(r, s, id)
	}
	return nil
}

func derivedWikiIDs(r Record, s Scope, id func(string) string) []string {
	switch w := r.Wiki; {
	case w.Page != nil:
		return []string{wikiPageID(s, w.Page.Slug)}
	case w.Folder != nil:
		return []string{wikiFolderID(s, w.Folder.Path)}
	case w.Link != nil:
		return []string{wikiLinkID(s, id(w.Link.FromID), id(w.Link.ToID))}
	}
	return nil
}

func derivedJobIDs(r Record, s Scope, id func(string) string) []string {
	month, day := r.CreatedAt.UTC().Format("2006-01"), r.CreatedAt.UTC().Format("2006-01-02")
	switch {
	case r.MemorySignal != nil:
		return []string{memorySignalID(s, r.MemorySignal.Memory.ID)}
	case r.PrivacyDeletion != nil:
		return []string{privacyJobID(s, r.PrivacyDeletion.RequesterID, r.PrivacyDeletion.IdempotencyKey)}
	case r.Kind == skillWatchKind:
		return []string{skillWatchID(s, r.SkillID)}
	case strings.HasPrefix(r.ID, budgetCounterPrefix):
		return []string{budgetCounterID(s, month), budgetCounterID(s, day), subscriptionCounterID(s, month)}
	case r.Target != nil: // receipts and work of a deletion, a source's text, what a memory or a skill trial waits for
		of := *r.Target
		of.ID = id(of.ID)
		return []string{deletionJobID(of.Collection, s, of.ID), sourceDeletionID(s, of.ID), workDeletionID(s, of.ID), usageSessionDeletionID(s, of.ID),
			sourceDigestID(s, r.ContentHash), memoryEvaluationID(s, of), skillTrialCheckID(s, of.ID), skillCanaryEvalID(s, of.ID)}
	}
	return nil
}

// sealedForScope are the collections that keep something sealed for their scope.
var sealedForScope = map[string]bool{colSessionArchiveChunks: true, colWebhooks: true, colConnectors: true}

// resealed opens what a record holds sealed for its scope and seals it for another: the old text to the new one.
// A key that opens nothing here stops the rename, which would lose the content for good.
func (s *Service) resealed(col string, r Record, to Scope) (map[string]string, error) {
	out := map[string]string{}
	move := func(setting string, key, before []byte, sealed string, aad func(Scope) []byte) error {
		if sealed == "" {
			return nil
		}
		plain, err := openAEADEither(key, before, sealed, aad(r.Scope), ErrUnavailable)
		if err == nil {
			out[sealed], err = sealAEAD(key, plain, aad(to))
		}
		if err != nil {
			return reasonError{errSpaceSealed, setting + " does not open what this space keeps encrypted; nothing was renamed"}
		}
		return nil
	}
	switch {
	case col == colSessionArchiveChunks && r.SessionArchive != nil:
		return out, move("MEMORY_SESSION_ARCHIVE_KEY", s.SessionArchiveKey, nil, r.SessionArchive.Cipher, func(at Scope) []byte {
			return sessionArchiveAAD(at, r.SessionArchive.ParentID, r.ContentHash)
		})
	case col == colWebhooks && r.Webhook != nil:
		err := move("MEMORY_WEBHOOK_KEY or MEMORY_SESSION_ARCHIVE_KEY", s.WebhookKey, s.WebhookKeyBefore, r.Webhook.SealedKey, func(at Scope) []byte { return webhookSecretAAD(at, r.ID) })
		if err == nil {
			err = move("MEMORY_WEBHOOK_KEY or MEMORY_SESSION_ARCHIVE_KEY", s.WebhookKey, s.WebhookKeyBefore, r.Webhook.SealedHTTP, func(at Scope) []byte { return webhookHTTPAAD(at, r.ID) })
		}
		return out, err
	case col == colConnectors && r.Connector != nil:
		return out, move("MEMORY_CONNECTOR_KEY or MEMORY_SESSION_ARCHIVE_KEY", s.ConnectorKey, s.ConnectorKeyBefore, r.Connector.SealedToken, func(at Scope) []byte {
			return connectorGrantAAD(at, r.Connector.Provider)
		})
	}
	return out, nil
}

// planPrivacy maps the report reference and, when the row's own fields
// reproduce its request hash, the hash under the new scope; a request that
// carried an expected revision the row does not keep keeps its old hash.
func (m *spaceRenamer) planPrivacy(r Record, scope Scope, id string) {
	pd := r.PrivacyDeletion
	m.texts["jobs/"+r.ID+"#privacy_deletion.report"] = "jobs/" + id + "#privacy_deletion.report"
	for _, hold := range []string{"", privacyHoldNone} {
		req := PrivacyDeletionRequest{Scope: r.Scope, IdempotencyKey: pd.IdempotencyKey, TargetType: pd.TargetType, TargetIDs: pd.TargetIDs, Reason: pd.Reason, RetentionPolicyRef: pd.RetentionPolicyRef, LegalHoldStatus: hold}
		if ContentHash(structuredText(req)) == pd.RequestHash {
			req.Scope = scope
			m.texts[pd.RequestHash] = ContentHash(structuredText(req))
			return
		}
	}
}

// move rewrites one stored document, with what it holds sealed for its scope sealed for the new one.
func (m *spaceRenamer) move(col string, raw []byte) ([]byte, error) {
	if sealedForScope[col] {
		r, err := pgDecode(raw)
		if err != nil {
			return nil, err
		}
		sealed, err := m.reseal(col, r, m.moved(r.Scope))
		if err != nil {
			return nil, err
		}
		maps.Copy(m.texts, sealed)
		defer func() {
			for old := range sealed {
				delete(m.texts, old)
			}
		}()
	}
	return m.rewrite(raw)
}

// rewrite moves the scope objects of a stored document and replaces every
// remapped id, as a value or as a map key. Numbers keep their text.
func (m *spaceRenamer) rewrite(raw []byte) ([]byte, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, ErrInvalid
	}
	var out bytes.Buffer
	enc := json.NewEncoder(&out)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(m.walk(v)); err != nil {
		return nil, ErrInvalid
	}
	return bytes.TrimSuffix(out.Bytes(), []byte{'\n'}), nil
}

func (m *spaceRenamer) walk(v any) any {
	switch x := v.(type) {
	case string:
		return m.id(x)
	case []any:
		for i := range x {
			x[i] = m.walk(x[i])
		}
	case map[string]any:
		if x["workspace_id"] == m.from.WorkspaceID && x["project_id"] == m.from.ProjectID {
			x["project_id"] = m.to.ProjectID
		}
		out := make(map[string]any, len(x))
		for k, val := range x {
			out[m.id(k)] = m.walk(val)
		}
		return out
	}
	return v
}
