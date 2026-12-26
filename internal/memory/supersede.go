package memory

import (
	"context"
	"slices"
	"strings"
	"time"
)

type SupersedeInput struct {
	Tags                        []string    `json:"tags,omitempty"`
	Scope                       Scope       `json:"scope"`
	ExpectedRevision            int64       `json:"expected_revision"`
	Reason                      string      `json:"reason"`
	ReplacementMemoryID         string      `json:"replacement_memory_id,omitempty"`
	ReplacementExpectedRevision int64       `json:"replacement_expected_revision,omitempty"`
	NewContent                  string      `json:"new_content,omitempty"`
	Sources                     []SourceRef `json:"sources,omitempty"`
	Sensitivity                 string      `json:"sensitivity,omitempty"`
}
type SupersedeOutput struct {
	Old      Record `json:"old"`
	New      Record `json:"new"`
	Relation Record `json:"relation"`
}

func (s *Service) Supersede(ctx context.Context, token, id string, in SupersedeInput) (SupersedeOutput, error) {
	var out SupersedeOutput
	if !validTags(in.Tags) || id == "" || len(id) > 256 || in.ExpectedRevision < 1 || strings.TrimSpace(in.Reason) == "" || len(in.Reason) > 2000 {
		return out, ErrInvalid
	}
	// The new content's limits are checked below on the redacted text; a reason a redaction grew is cut back.
	if e := s.defendSpace(ctx, token, defenseGuard{action: "transition:memories", id: id, human: true}, in.Scope, &in.NewContent, &in.Reason); e != nil {
		return out, e
	}
	in.Reason = cutUTF8(in.Reason, 2000)
	existing := in.ReplacementMemoryID != ""
	var clean CreateInput
	var inspection Inspection
	if existing {
		if len(in.Tags) != 0 || in.ReplacementMemoryID == id || len(in.ReplacementMemoryID) > 256 || in.ReplacementExpectedRevision < 1 || in.NewContent != "" || len(in.Sources) != 0 || in.Sensitivity != "" {
			return out, ErrInvalid
		}
	} else {
		var e error
		clean, inspection, e = inspectSupersedeContent(in)
		if e != nil {
			return out, e
		}
	}
	actor, e := s.authorizeSupersede(ctx, token, id, in, existing)
	if e != nil {
		return out, e
	}
	e = s.Repo.Transaction(s.digestCtx(ctx), func(ctx context.Context, tx Tx) error {
		out = SupersedeOutput{}
		old, e := tx.Get(ctx, "memories", in.Scope, id)
		if e != nil {
			return e
		}
		if old.ConflictID != "" || old.Revision != in.ExpectedRevision || old.Status != "active" && old.Status != "conflicted" {
			return ErrConflict
		}
		now := time.Now().UTC().Truncate(time.Millisecond)
		var next Record
		if existing {
			next, e = loadSupersedeReplacement(ctx, tx, in, old)
		} else {
			next, e = newSupersedeMemory(in, old, clean, inspection, actor, now)
		}
		if e != nil {
			return e
		}
		if e = checkSources(ctx, tx, next); e != nil {
			return e
		}
		if e = memoryProvenance(ctx, tx, next); e != nil {
			return e
		}
		old.Status = "superseded"
		old.Revision++
		old.UpdatedAt = now
		next.UpdatedAt = now
		hadRule := ruleOf(next) != ""
		relation, e := linkSupersession(&old, &next, in.Reason, actor.PrincipalID, now)
		if e != nil {
			return e
		}
		if e = tx.Replace(ctx, "memories", old, in.ExpectedRevision); e != nil {
			return e
		}
		if existing {
			e = tx.Replace(ctx, "memories", next, in.ReplacementExpectedRevision)
		} else {
			e = insertSourceRecord(ctx, tx, "memories", next)
		}
		if e != nil {
			return e
		}
		if e = insertSourceRecord(ctx, tx, "memory_relations", relation); e != nil {
			return e
		}
		if e = adoptKeptRule(ctx, tx, next, hadRule, actor); e != nil {
			return e
		}
		if e = enqueue(ctx, tx, "memories", next); e != nil {
			return e
		}
		if e = staleCascade(ctx, tx, old, next, actor.PrincipalID, now); e != nil {
			return e
		}
		if e = editDecision(ctx, tx, in.Scope, actor.PrincipalID, old.ID, map[bool]string{true: "replaced", false: "text"}[existing]); e != nil {
			return e
		}
		if e = audit(ctx, tx, in.Scope, actor.PrincipalID, "supersede:memories", old.ID); e != nil {
			return e
		}
		out = SupersedeOutput{Old: old, New: next, Relation: relation}
		return nil
	})
	if e != nil {
		return SupersedeOutput{}, e
	}
	// The old memory's mentions left with its status; the edited text gets its own.
	s.afterMemoryApproval(ctx, actor.PrincipalID, &out.New)
	return out, nil
}

func inspectSupersedeContent(in SupersedeInput) (CreateInput, Inspection, error) {
	if in.ReplacementExpectedRevision != 0 {
		return CreateInput{}, Inspection{}, invalidf("replacement_expected_revision: only with replacement_memory_id")
	}
	if len(in.Sources) < 1 || len(in.Sources) > 64 {
		return CreateInput{}, Inspection{}, invalidf("sources: new_content needs 1 to 64 sources, got %d", len(in.Sources))
	}
	for i, ref := range in.Sources {
		if ref.Span == nil {
			return CreateInput{}, Inspection{}, invalidf("sources[%d].span: required for every source of new_content", i)
		}
	}
	return inspectCreate(CreateInput{Tags: in.Tags, Scope: in.Scope, Text: in.NewContent, Sources: in.Sources, Sensitivity: in.Sensitivity})
}

func (s *Service) authorizeSupersede(ctx context.Context, token, id string, in SupersedeInput, existing bool) (Decision, error) {
	if containsSecret(structuredText(in)) || containsSecret(id) {
		return Decision{}, ErrSecretDetected
	}
	actor, e := s.authorize(ctx, token, "transition:memories", in.Scope, id, structuredText(in))
	if e != nil {
		return Decision{}, e
	}
	if actor.Role != "human" || !actor.ContentSafe {
		return Decision{}, ErrDenied
	}
	if existing {
		d, e := s.authorize(ctx, token, "transition:memories", in.Scope, in.ReplacementMemoryID, "")
		if e != nil {
			return Decision{}, e
		}
		if d.Role != "human" || d.PrincipalID != actor.PrincipalID {
			return Decision{}, ErrDenied
		}
	}
	return actor, nil
}

func loadSupersedeReplacement(ctx context.Context, tx Tx, in SupersedeInput, old Record) (Record, error) {
	next, e := tx.Get(ctx, "memories", in.Scope, in.ReplacementMemoryID)
	if e != nil {
		return Record{}, e
	}
	if next.ConflictID != "" || next.Revision != in.ReplacementExpectedRevision || !live(next) || !verifiedMemory(next) {
		return Record{}, ErrConflict
	}
	for _, ref := range next.Relations {
		if ref.Collection == "memories" && ref.ID == old.ID {
			return Record{}, ErrConflict
		}
	}
	if e = checkRelations(ctx, tx, next); e != nil {
		return Record{}, e
	}
	next.Revision++
	return next, nil
}

func newSupersedeMemory(in SupersedeInput, old Record, clean CreateInput, inspection Inspection, actor Decision, now time.Time) (Record, error) {
	if !validCreateKind("memory_candidates", old.Kind) {
		return Record{}, ErrInvalid
	}
	next := Record{Tags: clean.Tags, ID: ID(), Scope: in.Scope, Kind: old.Kind, Status: "active", VerificationStatus: VerificationVerified, Revision: 1, Text: clean.Text, Sources: clean.Sources, SourceEventID: clean.SourceEventID, TraceID: clean.TraceID, Sensitivity: clean.Sensitivity, Inspection: &inspection, CreatedAt: now, UpdatedAt: now, EffectiveAt: &now, CreatedBy: actor.PrincipalID, CreatedByType: "human", ApprovedBy: actor.PrincipalID, TrustLevel: "user_verified", Trust: 1, ContentHash: ContentHash(clean.Text), SavedFrom: []SavedFrom{{Channel: savedFromApp}}}
	if next.SourceEventID == "" && len(next.Sources) > 0 {
		next.SourceEventID = next.Sources[0].SourceID
	}
	carryOver(&old, &next)
	if in.Sensitivity != "" { // named by the person who replaces it
		next.Sensitivity = clean.Sensitivity
	}
	return next, nil
}

// keepReach: a corrected memory is recalled where the old one was, unless a person chose another
// reach for it. Without this a memory kept to one project would come back in every project.
func keepReach(old Record, next *Record) {
	if next.Reach == "" {
		next.Reach, next.ReachProject, next.ReachOrigin = old.Reach, old.ReachProject, old.ReachOrigin
	}
}

// keepRule: a correction of a rule stays a rule. A memory that replaces a procedural one takes its kind when
// it was extracted as a decision or a fact ("pnpm 대신 이제부터 bun을 써" came back as a decision), and its
// always/never rule when it has none, so the next session still gets it as an instruction (E2E round 3, B1).
// It reports whether next gained the rule, so the caller adopts it as the active directive.
func keepRule(old, next *Record) bool {
	if old.Kind != "procedural" || next.Kind != "decision" && next.Kind != "semantic" && next.Kind != "procedural" {
		return false
	}
	next.Kind = "procedural"
	rule := ruleOf(*old)
	if rule == "" || ruleOf(*next) != "" {
		return false
	}
	next.Tags = append(slices.Clip(next.Tags), ruleTagPrefix+rule)
	return true
}

// adoptKeptRule makes a rule next took over from the memory it replaced (keepRule) the active directive, as
// approving a rule does; the replaced memory's directive retires with it.
func adoptKeptRule(ctx context.Context, tx Tx, next Record, hadRule bool, d Decision) error {
	if hadRule || ruleOf(next) == "" {
		return nil
	}
	return ruleDirective(ctx, tx, next, d)
}

// carryOver: a correction changes what a memory says, not where it is recalled, how it is labelled or when it
// ends. What the correction does not state itself comes from the memory it corrects, so a corrected
// project-only memory stays out of other projects. Only for a correction that becomes a memory: an active
// memory that replaces another one keeps its own settings. Relations stay with the old text, because the new
// one may state another; they are still in its history.
func carryOver(old, next *Record) {
	keepReach(*old, next)
	next.Sensitivity = strictestSensitivity([]Record{*old, *next})
	next.Tags = carriedTags(old.Tags, next.Tags)
	// A date that has passed would end the correction at once, or ask for a review of what was just reviewed.
	if next.ExpiresAt == nil && old.ExpiresAt != nil && old.ExpiresAt.After(next.UpdatedAt) {
		next.ExpiresAt = old.ExpiresAt
	}
	if next.ReviewDueAt == nil && old.ReviewDueAt != nil && old.ReviewDueAt.After(next.UpdatedAt) {
		next.ReviewDueAt = old.ReviewDueAt
	}
	if next.Occurred == nil || retypedDate(*old, *next) {
		next.Occurred = old.Occurred
	}
	if len(next.Entities) == 0 {
		next.Entities = slices.DeleteFunc(slices.Clone(old.Entities), func(e EntityInput) bool {
			return mentionsName(old.Text, e.Name) && !mentionsName(next.Text, e.Name) // the correction took this name out
		})
	}
	if c := copyMemoryContext(old.MemoryContext); c != nil && next.MemoryContext == nil {
		c.ObservedAt, c.Uncertainty, c.EvidenceKind = nil, "", "agent_statement" // these describe the old statement
		if statedByUser(*next) || next.CreatedByType == roleHuman {
			c.EvidenceKind = "user_statement"
		}
		next.MemoryContext = c
	}
}

func mentionsName(text, name string) bool {
	return strings.Contains(strings.ToLower(text), strings.ToLower(normalizeEntityName(name)))
}

// retypedDate: next's date was read from words the old text already had, in a text a person retyped (the app's
// edit). "어제" there is still the day before the old event, not the day before the edit.
func retypedDate(old, next Record) bool {
	if next.Generator == nil || next.Generator.Model != "user" || next.Occurred.Phrase == "" {
		return false
	}
	w, ok := firstTimeIntent(old.Text, next.CreatedAt)
	return ok && runeCutString(w.Phrase, 64) == next.Occurred.Phrase
}

// carriedTags adds to next the labels of old: not its capture provenance, its review marks or its rule
// (keepRule), and not another value for a key or a repository next names itself. Plain labels next names replace
// the old plain ones.
func carriedTags(old, own []string) []string {
	next := slices.Clone(own)
	relabelled := slices.ContainsFunc(own, func(o string) bool {
		return IsRecallLabel(o) && tagKey(o) == "" && !tagHasPrefix(o, []string{obsReviewTagPrefix, ruleTagPrefix})
	})
	for _, t := range old {
		stated := slices.ContainsFunc(own, func(o string) bool { return o == t || tagKey(t) != "" && strings.HasPrefix(o, tagKey(t)) }) || relabelled && tagKey(t) == ""
		if IsRecallLabel(t) && !stated && !tagHasPrefix(t, []string{obsReviewTagPrefix, ruleTagPrefix}) && len(next) < tagsMax {
			next = append(next, t)
		}
	}
	return next
}

// tagKey is the part of a system-made label that takes one value ("meta:team=", "repo:"), or "".
func tagKey(tag string) string {
	if strings.HasPrefix(tag, "meta:") {
		key, _, _ := strings.Cut(tag, "=")
		return key + "="
	}
	for _, p := range []string{"repo:", decisionStatusTagPrefix} {
		if strings.HasPrefix(tag, p) {
			return p
		}
	}
	return ""
}

// Both callers set final states/revisions before constructing historical links.
func linkSupersession(old, next *Record, reason, actor string, now time.Time) (Record, error) {
	if old.Scope != next.Scope || old.ID == next.ID || old.Status != "superseded" || next.Status != "active" || len(next.Supersedes) >= 64 {
		return Record{}, ErrInvalid
	}
	if !liveAt(*next, now) {
		return Record{}, ErrConflict
	}
	keepRule(old, next)
	oldRef := Ref{Collection: "memories", ID: old.ID, Revision: old.Revision}
	nextRef := Ref{Collection: "memories", ID: next.ID, Revision: next.Revision}
	old.SupersededBy = &nextRef
	next.Supersedes = append(append([]Ref(nil), next.Supersedes...), oldRef)
	sensitivity := "internal"
	for _, value := range []string{old.Sensitivity, next.Sensitivity} {
		if value == "restricted" {
			sensitivity = "restricted"
		} else if sensitivity != "restricted" && (value == "private" || value == "" || !validSensitivity(value)) {
			sensitivity = "private"
		}
	}
	if personalPattern.MatchString(reason) && sensitivity != "restricted" {
		sensitivity = "private"
	}
	relation := Record{ID: ID(), Scope: old.Scope, Kind: "supersedes", Status: "active", Revision: 1, Text: reason, Sources: next.Sources, Relations: []Ref{nextRef, oldRef}, Sensitivity: sensitivity, CreatedAt: now, UpdatedAt: now, CreatedBy: actor, CreatedByType: "human"}
	return relation, nil
}
