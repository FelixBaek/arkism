package memory

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/FelixBaek/arkism/internal/secretscan"
)

const importedSkillBaselineKind = "imported_skill_baseline"

type ImportSkillInput struct {
	ZipRepair      *SkillZipRepair `json:"zip_repair,omitempty"`
	repairBase     string
	Bundle         *SkillBundle         `json:"bundle,omitempty"`
	ComparisonPlan *SkillComparisonPlan `json:"comparison_plan,omitempty"`
	Scope          Scope                `json:"scope"`
	SkillID        string               `json:"skill_id"`
	Path           string               `json:"path"`
	Content        string               `json:"content"`
	Analysis       *SkillAnalysis       `json:"analysis"`
	RedactSecrets  bool                 `json:"redact_secrets,omitempty"`
	// Origin and Compatibility are importer-supplied labels; the core only
	// validates their shape and fixed state codes.
	Origin        *SkillOrigin      `json:"origin,omitempty"`
	Compatibility map[string]string `json:"compatibility,omitempty"`
	// SecurityCheck is what the importer's own scan of the folder found (skill_hold.go).
	SecurityCheck *SkillSecurityCheck `json:"security_check,omitempty"`
	// Memories are the approved memories a person wrote this text from (skill_from_memories.go).
	Memories []Ref `json:"memories,omitempty"`
}

type ImportSkillResult struct {
	RepairPreview        *SkillBundle `json:"repair_preview,omitempty"`
	ComparisonPlanSHA256 string       `json:"comparison_plan_sha256,omitempty"`
	Skill                Record       `json:"skill"`
	Record               Record       `json:"record"`
	Reused               bool         `json:"reused"`
	// Version is the public number (skill_id@version).
	Version int `json:"version"`
}

type SkillListItem struct {
	Comparison        *skillComparisonSignature `json:"comparison,omitempty"`
	SkillBundleSHA256 string                    `json:"skill_bundle_sha256,omitempty"` // Recorded manifest fingerprint, not proof that files are available.
	ContentHash       string                    `json:"content_hash,omitempty"`        // Approved SKILL.md body only. Companion files are tracked separately.
	ID                string                    `json:"id"`
	VersionID         string                    `json:"version_id"`
	Version           string                    `json:"version"`
	Name              string                    `json:"name"`
	Description       string                    `json:"description"`
	SourceID          string                    `json:"source_id"`
	SourcePath        string                    `json:"source_path"`
	UpdatedAt         time.Time                 `json:"updated_at"`
	// Which agent runtimes can use this version (supported | requires_adapter | ...); absent until analysed.
	SkillCompatibility map[string]string   `json:"skill_compatibility,omitempty"`
	SkillFileReference *SkillFileReference `json:"skill_file_reference,omitempty"`
	// Present for scan-paused entries (skill_hold.go). An empty list means no person has enabled a runtime.
	EnabledAfterScan   *[]string `json:"enabled_after_scan,omitempty"`
	ownerCompatibility map[string]string
	// ContentChars is the length of the body load_skill would return, so a host can leave out one over its load budget.
	ContentChars int `json:"content_chars,omitempty"`
	// Dependencies are the skills this version declares (requires | recommended); MissingDependencies
	// are those with no active version in this space now.
	Dependencies        []SkillDependency `json:"dependencies,omitempty"`
	MissingDependencies []string          `json:"missing_dependencies,omitempty"`
	// checks are the version's own quality and security marks, kept so sorting by them reads no version again.
	checks *skillVersionChecks
}

type skillVersionChecks struct {
	quality  float64
	security int
}

type SkillPage struct {
	comparison bool
	Items      []SkillListItem `json:"items"`
	NextCursor string          `json:"next_cursor,omitempty"`
	Authority  string          `json:"authority"`
	// Withheld lists skills on this page whose active version cannot be served
	// (resolve answers skill_unavailable); one bad record must not hide the rest.
	Withheld []string `json:"withheld,omitempty"`
}

type skillRecordLister interface {
	ListSkillRecords(context.Context, Scope, int, string) ([]Record, error)
}

type trashedSkillLister interface {
	ListDeprecatedSkillRecords(context.Context, Scope, int, string) ([]Record, error)
}

const actionReadSkills = "read:skills"

// trashedVersion is the skill's last version when nothing about it is erased or held for erasure.
func (s *Service) trashedVersion(ctx context.Context, scope Scope, skill Record) (Record, bool) {
	if skill.PrivacyQuarantined || skill.ContentErased {
		return Record{}, false
	}
	version, err := s.Repo.Get(ctx, colSkillVersions, scope, skill.ActiveVersion)
	if err != nil || version.PrivacyQuarantined || version.ContentErased || version.Analysis == nil {
		return Record{}, false
	}
	for _, ref := range version.Sources {
		source, err := s.Repo.Get(ctx, "sources", scope, ref.SourceID)
		if err != nil || source.PrivacyQuarantined || source.ContentErased {
			return Record{}, false
		}
	}
	return version, true
}

// ListTrashedSkills is 스킬 › 휴지통: retired skills with the name and description of their last version, so
// any device can show and restore them.
func (s *Service) ListTrashedSkills(ctx context.Context, token string, scope Scope, limit int, after string) (SkillPage, error) {
	out := SkillPage{Items: []SkillListItem{}, Authority: AuthorityDataOnly}
	actor, err := s.authorize(ctx, token, actionReadSkills, scope, "", "")
	if err != nil {
		return out, err
	}
	lister, ok := s.Repo.(trashedSkillLister)
	if !ok {
		return out, ErrUnavailable
	}
	rows, err := lister.ListDeprecatedSkillRecords(ctx, scope, limit, after)
	if err != nil {
		return out, err
	}
	if len(rows) > limit {
		rows = rows[:limit]
		out.NextCursor = encodeSkillCursor(scope, rows[len(rows)-1].ID)
	}
	for _, skill := range rows {
		// Same per-skill check as the live list; a skill this principal may not read is left out.
		decision, err := s.authorize(ctx, token, actionReadSkills, scope, skill.ID, "")
		if err != nil || decision.PrincipalID != actor.PrincipalID || decision.Role != actor.Role {
			continue
		}
		version, ok := s.trashedVersion(ctx, scope, skill)
		if !ok {
			continue
		}
		out.Items = append(out.Items, SkillListItem{
			ID: skill.ID, VersionID: version.ID, Version: version.Analysis.Version, SkillFileReference: listedFileReference(skill, version),
			Name: version.Analysis.Name, Description: version.Analysis.Description, SourcePath: version.Analysis.SourcePath,
			UpdatedAt: skill.UpdatedAt, SkillCompatibility: listedCompatibility(version, skill), ownerCompatibility: skill.SkillCompatibility})
	}
	return out, nil
}

type skillCursor struct{ ID, Binding string }

func skillListBinding(scope Scope) string { return ContentHash(structuredText(scope)) }

func decodeSkillCursor(scope Scope, cursor string) (string, error) {
	if cursor == "" {
		return "", nil
	}
	if len(cursor) > 2048 {
		return "", ErrInvalid
	}
	raw, err := base64.RawURLEncoding.Strict().DecodeString(cursor)
	var value skillCursor
	if err != nil || json.Unmarshal(raw, &value) != nil || structuredText(value) != string(raw) || value.Binding != skillListBinding(scope) || !validRunLabel(value.ID, 256) || containsSecret(value.ID) {
		return "", ErrInvalid
	}
	return value.ID, nil
}

func encodeSkillCursor(scope Scope, id string) string {
	return base64.RawURLEncoding.EncodeToString([]byte(structuredText(skillCursor{id, skillListBinding(scope)})))
}

func enqueueImportedSkill(ctx context.Context, tx Tx, r Record) error {
	id := "imported-skill-embedding-" + ContentHash(structuredText(r.Scope) + "\n" + r.ID + "\n" + strconv.FormatInt(r.Revision, 10))[:32]
	if existing, err := tx.Get(ctx, "jobs", r.Scope, id); err == nil {
		if existing.Kind != "embedding" || existing.Target == nil || existing.Target.Collection != colSkillVersions || existing.Target.ID != r.ID || existing.Target.Revision != r.Revision {
			return ErrConflict
		}
		return nil
	} else if !errors.Is(err, ErrNotFound) {
		return err
	}
	now := time.Now().UTC()
	return tx.Insert(ctx, "jobs", Record{ID: id, Scope: r.Scope, Kind: "embedding", Status: JobStatusPending, Revision: 1, CreatedAt: now, UpdatedAt: now, Target: &Ref{Collection: colSkillVersions, ID: r.ID, Revision: r.Revision}})
}

func parseSkillListQuery(raw string) (Scope, int, string, error) {
	q, err := url.ParseQuery(raw)
	if err != nil {
		return Scope{}, 0, "", ErrInvalid
	}
	for key, values := range q {
		if len(values) != 1 || !slices.Contains([]string{"workspace_id", "project_id", "user_id", "agent_id", "limit", "cursor"}, key) {
			return Scope{}, 0, "", ErrInvalid
		}
	}
	scope := Scope{WorkspaceID: q.Get("workspace_id"), ProjectID: q.Get("project_id"), UserID: q.Get("user_id"), AgentID: q.Get("agent_id")}
	limit := 100
	if rawLimit := q.Get("limit"); rawLimit != "" {
		limit, err = strconv.Atoi(rawLimit)
	}
	if !validScope(scope) || err != nil || limit < 1 || limit > 500 {
		return Scope{}, 0, "", ErrInvalid
	}
	after, err := decodeSkillCursor(scope, q.Get("cursor"))
	if err != nil {
		return Scope{}, 0, "", err
	}
	return scope, limit, after, nil
}

func (s *Service) ListSkills(ctx context.Context, token string, scope Scope, limit int, after string) (SkillPage, error) {
	return s.listSkillsMatching(ctx, token, scope, limit, after, "", false)
}

func (s *Service) listSkillsMatching(ctx context.Context, token string, scope Scope, limit int, after, lowerQuery string, comparison bool) (SkillPage, error) {
	out := SkillPage{comparison: comparison, Items: []SkillListItem{}, Authority: AuthorityDataOnly}
	actor, err := s.authorize(ctx, token, actionReadSkills, scope, "", "")
	if err != nil {
		return out, err
	}
	lister, ok := s.Repo.(skillRecordLister)
	if !ok {
		return out, ErrUnavailable
	}
	rows, err := lister.ListSkillRecords(ctx, scope, limit, after)
	if err != nil {
		return out, err
	}
	if len(rows) > limit {
		rows = rows[:limit]
		out.NextCursor = encodeSkillCursor(scope, rows[len(rows)-1].ID)
	}
	authorizeItem := s.itemAuthorizer(ctx, token, actionReadSkills, scope)
	for _, skill := range rows {
		decision, err := authorizeItem(skill.ID, "")
		if err != nil {
			return out, err
		}
		if decision.PrincipalID != actor.PrincipalID || decision.Role != actor.Role {
			return out, ErrDenied
		}
	}
	// One read transaction for every row's checks: each standalone read otherwise paid its own
	// begin/token/commit round trips (about 620 per page of 100).
	err = s.Repo.Transaction(ctx, func(ctx context.Context, tx Tx) error {
		return fillSkillPage(ctx, tx, scope, rows, lowerQuery, &out)
	})
	// Refresh scope-only decisions after the page read so a revocation or
	// actor change during validation cannot expose the assembled page.
	if err == nil && len(rows) > 0 && scopeOnly(s.Auth) {
		_, err = s.authorize(bindRequestActor(ctx, actor), token, actionReadSkills, scope, "", "")
	}
	if err != nil {
		return SkillPage{Items: []SkillListItem{}, Authority: AuthorityDataOnly}, err
	}
	return out, nil
}

func matchingSkillVersion(ctx context.Context, tx Tx, scope Scope, skill Record, lowerQuery string, versions map[string][]byte) (*Record, error) {
	version, err := skillPageVersion(ctx, tx, scope, skill.ActiveVersion, versions)
	if err != nil {
		return nil, err
	}
	// Nonmatches never leave the catalog. Validate the full evidence chain for every returned match.
	if lowerQuery != "" && version.Analysis != nil && !matchesSkillText(version.Analysis.Name, skill.ID, version.Analysis.Description, lowerQuery) {
		return nil, nil
	}
	if err := checkActiveSkill(ctx, tx, version); err != nil {
		return nil, err
	}
	if !validAnalysis(version.Analysis) {
		return nil, ErrConflict
	}
	return &version, nil
}

func fillSkillPage(ctx context.Context, tx Tx, scope Scope, rows []Record, lowerQuery string, out *SkillPage) error {
	out.Items, out.Withheld = out.Items[:0], nil
	// Versions may carry large bundles. Retain only a small group of raw
	// payloads at a time, within this transaction and retry.
	for group := range slices.Chunk(rows, 16) {
		if err := appendSkillGroup(ctx, tx, scope, group, lowerQuery, out); err != nil {
			return err
		}
	}
	return nil
}

func appendSkillGroup(ctx context.Context, tx Tx, scope Scope, rows []Record, lowerQuery string, out *SkillPage) error {
	versions, err := skillPageVersions(ctx, tx, scope, rows)
	if err != nil {
		return err
	}
	done, err := readSkillsAhead(ctx, tx, scope, rows)
	defer done()
	if err != nil {
		return err
	}
	for _, skill := range rows {
		version, err := matchingSkillVersion(ctx, tx, scope, skill, lowerQuery, versions)
		if err != nil {
			if !trialDomainError(err) {
				return err
			}
			out.Withheld = append(out.Withheld, skill.ID)
			continue
		}
		if version == nil {
			continue
		}
		sourceID, bodyHash, bundleHash, chars := "", "", "", 0
		if len(version.Sources) > 0 {
			sourceID = version.Sources[0].SourceID
			source, err := tx.Get(ctx, "sources", scope, sourceID)
			if err != nil && !errors.Is(err, ErrNotFound) {
				return err
			}
			chars = utf8.RuneCountInString(source.Text)
			if err == nil && chars > 0 && ContentHash(source.Text) == version.Analysis.ContentHash {
				bodyHash = version.Analysis.ContentHash
				bundleHash = version.SkillBundleSHA256
			}
		}
		var signature *skillComparisonSignature
		if out.comparison && bodyHash != "" {
			signature = comparisonSignature(*version)
		}
		missing, err := missingSkillDependencies(ctx, tx, scope, version.SkillDependencies)
		if err != nil {
			return err
		}
		quality, security := catalogSkillChecks(*version, nil, "")
		out.Items = append(out.Items, SkillListItem{
			checks:     &skillVersionChecks{quality, security},
			Comparison: signature,
			ID:         skill.ID, VersionID: version.ID, Version: version.Analysis.Version, SkillFileReference: listedFileReference(skill, *version),
			Name: version.Analysis.Name, Description: version.Analysis.Description,
			ContentHash: bodyHash, SkillBundleSHA256: bundleHash, SourceID: sourceID, SourcePath: version.Analysis.SourcePath, UpdatedAt: version.UpdatedAt,
			SkillCompatibility: listedCompatibility(*version, skill), ownerCompatibility: skill.SkillCompatibility, ContentChars: chars,
			EnabledAfterScan: enabledAfterImport(*version, skill),
			Dependencies:     version.SkillDependencies, MissingDependencies: missing,
		})
	}
	return nil
}

// listedCompatibility is what routing uses (the owner's labels over the
// importer's), so a list and the router never disagree; nil when unlabelled.
func listedCompatibility(version, skill Record) map[string]string {
	if c := effectiveCompatibility(version, skill); len(c) > 0 {
		return c
	}
	return nil
}

func (s *Service) ImportSkill(ctx context.Context, token string, in ImportSkillInput) (ImportSkillResult, error) {
	if in.ZipRepair != nil {
		return s.repairSkillZip(ctx, token, in)
	}
	return s.importSkill(ctx, token, in, nil)
}

// Size limits of an imported skill: its SKILL.md, one bundled file, and the bundle's files together.
const (
	maxSkillContentBytes = 64000
	maxSkillFileBytes    = 200000
	maxSkillBundleBytes  = 1 << 20
)

// skillSizeReason says which size limit an import is over, so the caller is not left with a bare invalid_request.
func skillSizeReason(in ImportSkillInput) error {
	if len(in.Content) > maxSkillContentBytes {
		return invalidf("content: SKILL.md is %d bytes, larger than the %d byte limit", len(in.Content), maxSkillContentBytes)
	}
	if in.Bundle == nil {
		return nil
	}
	if len(in.Bundle.Files) > maxSkillBundleEntries {
		return invalidf("bundle.files: %d files, more than the %d file limit", len(in.Bundle.Files), maxSkillBundleEntries)
	}
	total := 0
	for _, f := range in.Bundle.Files {
		if len(f.Content) > maxSkillFileBytes {
			return invalidf("bundle.files: one file is %d bytes, larger than the %d byte limit", len(f.Content), maxSkillFileBytes)
		}
		total += len(f.Content)
	}
	if total > maxSkillBundleBytes {
		return invalidf("bundle.files: %d bytes in all, larger than the %d byte limit", total, maxSkillBundleBytes)
	}
	return nil
}

func invalidImportSkillInput(in ImportSkillInput) bool {
	return in.ZipRepair != nil || !validSkillBundle(in.Bundle) || !validComparisonPlan(in.ComparisonPlan) || !validScope(in.Scope) || !validRunLabel(in.SkillID, 256) || in.Path == "" || len(in.Path) > 4096 || strings.TrimSpace(in.Path) != in.Path || strings.IndexFunc(in.Path, unicode.IsControl) >= 0 || !strings.HasSuffix(in.Path, "SKILL.md") || strings.TrimSpace(in.Content) == "" || len(in.Content) > maxSkillContentBytes || in.Analysis == nil || !validSkillOrigin(in.Origin) || !validSkillCompatibility(in.Compatibility) || !validSkillSecurityCheck(in.SecurityCheck)
}

// Snapshot caller-owned slices; secrets are withheld (hash only), never redacted in place.
func snapshotSkillBundle(bundle *SkillBundle, inspection *Inspection, sensitivity *string) (*SkillBundle, error) {
	if bundle == nil {
		return nil, nil
	}
	clone := *bundle
	clone.Files = slices.Clone(bundle.Files)
	for i, file := range clone.Files {
		// A companion whose text trips the secret scan is pinned by hash only: its bytes are
		// never stored or served, and the bundle hash (paths + file hashes) is unchanged.
		name, protected := secretscan.Companion(file.Path, file.Content)
		if protected {
			if file.Omitted != "" || file.Content == "" || name {
				return nil, ErrSecretDetected
			}
			clone.Files[i] = SkillBundleFile{Path: file.Path, SHA256: file.SHA256, Size: int64(len(file.Content)), Omitted: "secret"}
			continue
		}
		if inspection != nil && personalPattern.MatchString(file.Path+"\n"+file.Content) {
			inspection.PersonalData = true
			if *sensitivity != "restricted" {
				*sensitivity = "private"
			}
		}
	}
	return &clone, nil
}

func (s *Service) authorizeSkillImport(ctx context.Context, token string, in ImportSkillInput, proposal *ProposeSkillInput) (Decision, error) {
	decision, err := s.authorize(ctx, token, "write:sources", in.Scope, in.SkillID, "")
	if err != nil {
		return decision, err
	}
	if proposal == nil && decision.Role != roleHuman || proposal != nil && !slices.Contains([]string{roleHuman, "agent", "service", "pipeline"}, decision.Role) {
		return decision, ErrDenied
	}
	for _, action := range []string{"write:skill_versions", "write:skills"} {
		allowed, e := s.authorize(ctx, token, action, in.Scope, in.SkillID, "")
		if e != nil {
			return decision, e
		}
		if allowed.PrincipalID != decision.PrincipalID || allowed.Role != decision.Role {
			return decision, ErrDenied
		}
	}
	return decision, nil
}

func (s *Service) authorizeSkillProposal(ctx context.Context, token string, in ImportSkillInput, proposal *ProposeSkillInput, decision Decision) (skillLessonEvidence, error) {
	var evidence skillLessonEvidence
	// Authorize before reading any lesson; then authorize every transitive record.
	read := func(ref Ref) error {
		d, e := s.authorize(ctx, token, "read:"+ref.Collection, in.Scope, ref.ID, "")
		if e != nil {
			return e
		}
		if d.PrincipalID != decision.PrincipalID || d.Role != decision.Role {
			return ErrDenied
		}
		return nil
	}
	for _, ref := range []Ref{{Collection: colSkills, ID: in.SkillID}, {Collection: colSkillVersions, ID: in.ComparisonPlan.BaselineVersion}} {
		if err := read(ref); err != nil {
			return evidence, err
		}
	}
	for _, ref := range proposal.Lessons {
		if err := read(ref); err != nil {
			return evidence, err
		}
	}
	evidence, err := proposalEvidence(ctx, s.Repo, in.Scope, proposal)
	if err != nil {
		return evidence, err
	}
	for _, ref := range evidence.Relations {
		if err = read(ref); err != nil {
			return evidence, err
		}
	}
	for _, ref := range evidence.Sources {
		if err = read(Ref{Collection: "sources", ID: ref.SourceID}); err != nil {
			return evidence, err
		}
	}
	for _, action := range []string{"write:sources", "write:skill_versions", "write:skills"} {
		d, e := s.authorize(ctx, token, action, in.Scope, in.SkillID, structuredText(proposal))
		if e != nil {
			return evidence, e
		}
		if d.PrincipalID != decision.PrincipalID || d.Role != decision.Role || !d.ContentSafe {
			return evidence, ErrDenied
		}
	}
	return evidence, nil
}

func skillImportVersionID(in ImportSkillInput, contentHash string, proposal *ProposeSkillInput, evidence skillLessonEvidence, decision Decision) string {
	versionID := "skill-" + ContentHash(structuredText(in.Scope)+"\n"+in.SkillID+"\n"+contentHash)
	if in.Bundle != nil {
		versionID = "skill-" + ContentHash(versionID+"\n"+in.Bundle.SHA256)
	}
	if in.ComparisonPlan != nil {
		versionID = "skill-" + ContentHash(versionID+"\n"+structuredText(in.ComparisonPlan))
	}
	if len(in.Memories) > 0 {
		versionID = "skill-" + ContentHash(versionID+"\n"+structuredText(in.Memories))
	}
	if proposal != nil {
		versionID = "skill-" + ContentHash(versionID+"\n"+structuredText(proposal)+"\n"+decision.PrincipalID+"\n"+decision.Role)
		if evidence.Basis != nil {
			versionID = "skill-" + ContentHash(versionID+"\n"+structuredText(evidence.Basis))
		}
	}
	return versionID
}

func applyProposalEvidence(source, version *Record, skillID string, proposal *ProposeSkillInput, evidence skillLessonEvidence, cleanSensitivity string) {
	source.SkillBasis, version.SkillBasis = evidence.Basis, evidence.Basis
	if evidence.Basis != nil {
		source.SkillID = skillID
	}
	source.TrustLevel, source.Generator, source.Sensitivity = "agent_proposed", proposal.Generator, evidence.Sensitivity
	version.Kind, version.Generator, version.Sensitivity = proposedSkillKind, proposal.Generator, evidence.Sensitivity
	if cleanSensitivity == "private" && evidence.Sensitivity != "restricted" {
		source.Sensitivity, version.Sensitivity = "private", "private"
	}
	version.Sources = append(version.Sources, evidence.Sources...)
	version.Relations = evidence.Relations
	source.Kind = proposedSkillSourceKind
	source.Relations = evidence.Relations
	source.Sources = append(source.Sources, evidence.Sources...)
}

func (s *Service) importSkill(ctx context.Context, token string, in ImportSkillInput, proposal *ProposeSkillInput) (ImportSkillResult, error) {
	var out ImportSkillResult
	if err := skillSizeReason(in); err != nil {
		return out, err
	}
	if invalidImportSkillInput(in) {
		return out, ErrInvalid
	}
	if err := checkSkillMemories(in, proposal != nil); err != nil {
		return out, err
	}
	in.Memories = sortedSkillMemories(in.Memories)
	if in.ComparisonPlan != nil {
		plan := *in.ComparisonPlan
		in.ComparisonPlan = &plan
	}
	onSecret := "block"
	if in.RedactSecrets {
		onSecret = "redact"
	}
	clean, inspection, err := inspectCreateMasked(CreateInput{Scope: in.Scope, Text: in.Content, Sensitivity: "internal", OnSecret: onSecret}, false, s.secretMasker(in.Scope))
	if err != nil {
		return out, err
	}
	in.Content = clean.Text
	if in.Bundle != nil {
		if in.Bundle, err = snapshotSkillBundle(in.Bundle, &inspection, &clean.Sensitivity); err != nil {
			return out, err
		}
	}

	decision, err := s.authorizeSkillImport(ctx, token, in, proposal)
	if err != nil {
		return out, err
	}
	ctx = bindRequestActor(ctx, decision)
	var evidence skillLessonEvidence
	if proposal != nil {
		clone := *proposal
		clone.Skill = in
		proposal = &clone
		if evidence, err = s.authorizeSkillProposal(ctx, token, in, proposal, decision); err != nil {
			return out, err
		}
	} else if evidence, err = s.authorizeSkillMemories(ctx, token, in, decision); err != nil {
		return out, err
	}
	contentHash := ContentHash(in.Content)
	versionID := skillImportVersionID(in, contentHash, proposal, evidence, decision)
	sourceID := "source-" + versionID
	analysis := *in.Analysis
	analysis.SkillID, analysis.Version, analysis.ContentHash = in.SkillID, contentHash[:16], contentHash
	analysis.SourcePath, analysis.SourceFile = in.Path, "SKILL.md"
	analysis.EvaluationStats = map[string]float64{"runs": 0, "passed": 0, "failed": 0}
	if !validAnalysis(&analysis) {
		return out, ErrInvalid
	}
	now := time.Now().UTC()
	source := Record{OriginProduct: "arkism", SourceRef: in.Path, CollectedAt: &now, TrustLevel: "user_authored", Sensitivity: clean.Sensitivity, Inspection: &inspection, ID: sourceID, Scope: in.Scope, Kind: "skill_file", Status: statusActive, Revision: 1, Text: in.Content, ContentHash: contentHash, CreatedAt: now, UpdatedAt: now, CreatedBy: decision.PrincipalID, CreatedByType: decision.Role}
	source.SkillBundle = in.Bundle
	source.Sources = []SourceRef{sourceReference(source, "original")}
	version := Record{SkillZipRepairBase: in.repairBase, ComparisonPlan: in.ComparisonPlan, SkillOrigin: in.Origin, SkillCompatibility: in.Compatibility, SkillSecurityCheck: in.SecurityCheck, Sensitivity: clean.Sensitivity, Inspection: &inspection, ID: versionID, Scope: in.Scope, Kind: importedSkillBaselineKind, Status: statusActive, Revision: 1, Text: structuredText(analysis), Summary: analysis.Description, Analysis: &analysis, SkillID: in.SkillID, Sources: source.Sources, CreatedAt: now, UpdatedAt: now, CreatedBy: decision.PrincipalID, CreatedByType: decision.Role, ApprovedBy: decision.PrincipalID}
	version.SkillDependencies = ParseSkillDependencies(in.Content)
	if in.Bundle != nil {
		version.SkillBundleSHA256 = in.Bundle.SHA256
	}
	if proposal != nil {
		applyProposalEvidence(&source, &version, in.SkillID, proposal, evidence, clean.Sensitivity)
	} else if len(in.Memories) > 0 {
		applyMemoryEvidence(&source, &version, evidence)
	}
	err = s.Repo.Transaction(ctx, func(ctx context.Context, tx Tx) error {
		if proposal != nil {
			if e := checkProposalEvidence(ctx, tx, in.Scope, proposal, evidence); e != nil {
				return e
			}
		}
		if e := checkMemoryEvidence(ctx, tx, in, evidence); e != nil {
			return e
		}
		if e := checkRepairBase(ctx, tx, in, versionID); e != nil {
			return e
		}
		if existing, e := tx.Get(ctx, colSkillVersions, in.Scope, versionID); e == nil {
			if in.repairBase != "" {
				return ErrConflict
			}
			reused, e := reusedImportedSkill(ctx, tx, in, proposal, existing, contentHash, decision)
			if e != nil {
				return e
			}
			out = reused
			return saveSkillGenerationReceipt(ctx, tx, proposal, existing)
		} else if !errors.Is(e, ErrNotFound) {
			return e
		}
		if e := tx.Insert(ctx, "sources", source); e != nil {
			return e
		}
		parent, e := upsertImportedSkillParent(ctx, tx, in, &version, source, decision, now)
		if e != nil {
			return e
		}
		if version.Status == statusActive {
			if e = checkSkillDependencies(ctx, tx, in.Scope, in.SkillID, version.SkillDependencies); e != nil {
				return e
			}
		}
		if e = insertSourceRecord(ctx, tx, colSkillVersions, version); e != nil {
			return e
		}
		if version.Status == statusActive {
			if e = enqueueImportedSkill(ctx, tx, version); e != nil {
				return e
			}
		}
		action := "import:skills"
		if proposal != nil {
			action = "propose:skills"
		}
		if e = audit(ctx, tx, in.Scope, decision.PrincipalID, action, in.SkillID); e != nil {
			return e
		}
		out = ImportSkillResult{ComparisonPlanSHA256: comparisonPlanHash(version.ComparisonPlan), Skill: parent, Record: version, Version: len(skillHistory(parent))}
		return saveSkillGenerationReceipt(ctx, tx, proposal, version)
	})
	return out, err
}

func checkProposalEvidence(ctx context.Context, tx Tx, scope Scope, proposal *ProposeSkillInput, evidence skillLessonEvidence) error {
	for _, ref := range proposal.Lessons {
		if e := tx.FenceRelationMember(ctx, scope, ref.Collection, ref.ID); e != nil {
			return e
		}
	}
	current, e := proposalEvidence(ctx, tx, scope, proposal)
	if e != nil {
		return e
	}
	if structuredText(current) != structuredText(evidence) {
		return ErrConflict
	}
	return nil
}

func reusedImportedSkill(ctx context.Context, tx Tx, in ImportSkillInput, proposal *ProposeSkillInput, existing Record, contentHash string, decision Decision) (ImportSkillResult, error) {
	// The owner asked again for a new version they had discarded: the same draft comes back as a candidate.
	if proposal != nil && decision.Role == roleHuman && existing.Status == "rejected" && existing.Analysis != nil && existing.Analysis.ContentHash == contentHash {
		var e error
		if existing, e = reopenDiscardedDraft(ctx, tx, existing, decision); e != nil {
			return ImportSkillResult{}, e
		}
	}
	if existing.Analysis == nil || existing.Analysis.ContentHash != contentHash || (proposal == nil || existing.Status != "approved") && existing.Status != "candidate" && checkActiveSkill(ctx, tx, existing) != nil {
		return ImportSkillResult{}, ErrConflict
	}
	if proposal != nil {
		if e := checkReusedProposalVersion(ctx, tx, existing); e != nil {
			return ImportSkillResult{}, e
		}
	}
	if existing.Status == statusActive {
		if e := enqueueImportedSkill(ctx, tx, existing); e != nil {
			return ImportSkillResult{}, e
		}
	}
	parent, e := tx.Get(ctx, colSkills, in.Scope, in.SkillID)
	if e != nil {
		return ImportSkillResult{}, e
	}
	return ImportSkillResult{ComparisonPlanSHA256: comparisonPlanHash(existing.ComparisonPlan), Skill: parent, Record: existing, Reused: true, Version: slices.Index(skillHistory(parent), existing.ID) + 1}, nil
}

// checkReusedProposalVersion re-checks a reused proposal's evaluation, sources and relations.
func checkReusedProposalVersion(ctx context.Context, tx Tx, existing Record) error {
	if existing.Status == "approved" {
		if e := validation(ctx, tx, existing, existing.ValidationID, false); e != nil {
			return e
		}
	}
	if e := checkSources(ctx, tx, existing); e != nil {
		return e
	}
	return checkRelations(ctx, tx, existing)
}

func checkImportBaseline(ctx context.Context, tx Tx, scope Scope, activeVersion string) error {
	if activeVersion == "" {
		return nil
	}
	baseline, err := tx.Get(ctx, colSkillVersions, scope, activeVersion)
	if err != nil {
		return err
	}
	return checkActiveSkill(ctx, tx, baseline)
}

func upsertImportedSkillParent(ctx context.Context, tx Tx, in ImportSkillInput, version *Record, source Record, decision Decision, now time.Time) (Record, error) {
	versionID := version.ID
	parent, e := tx.Get(ctx, colSkills, in.Scope, in.SkillID)
	if in.ComparisonPlan != nil {
		if e != nil && !errors.Is(e, ErrNotFound) {
			return parent, e
		}
		if parent.ActiveVersion != in.ComparisonPlan.BaselineVersion {
			return parent, ErrConflict
		}
		if err := checkImportBaseline(ctx, tx, in.Scope, parent.ActiveVersion); err != nil {
			return parent, err
		}
		version.Status, version.ApprovedBy, version.BaseVersion = "candidate", "", parent.ActiveVersion
	}
	if errors.Is(e, ErrNotFound) {
		parent = Record{ID: in.SkillID, Scope: in.Scope, Kind: "skill", Status: statusActive, Revision: 1, ActiveVersion: versionID, VersionHistory: []string{versionID}, Sources: source.Sources, CreatedAt: now, UpdatedAt: now, CreatedBy: decision.PrincipalID, CreatedByType: decision.Role}
		if in.ComparisonPlan != nil {
			parent.ActiveVersion = ""
		}
		if e = insertSourceRecord(ctx, tx, colSkills, parent); errors.Is(e, errDuplicateID) {
			return parent, ErrSkillIDTaken // not in this scope, so another space has it
		} else if e != nil {
			return parent, e
		}
	} else if e != nil {
		return parent, e
	} else if in.ComparisonPlan != nil || parent.ActiveVersion != "" && parent.ActiveVersion != versionID {
		// Changed content never overwrites: it becomes the next immutable
		// version as a candidate based on the active one. Approval and
		// apply stay the existing human + independent-evaluation path.
		version.Status, version.ApprovedBy, version.BaseVersion = "candidate", "", parent.ActiveVersion
		previous := parent.Revision
		parent.VersionHistory, parent.UpdatedAt, parent.Revision = append(skillHistory(parent), versionID), now, previous+1
		if e = tx.Replace(ctx, colSkills, parent, previous); e != nil {
			return parent, e
		}
	} else {
		// The sources stay: a stored record's provenance never changes, and Replace refuses it.
		previous := parent.Revision
		parent.ActiveVersion, parent.UpdatedAt, parent.Revision = versionID, now, previous+1
		if !slices.Contains(parent.VersionHistory, versionID) {
			parent.VersionHistory = append(parent.VersionHistory, versionID)
		}
		if e = tx.Replace(ctx, colSkills, parent, previous); e != nil {
			return parent, e
		}
	}
	return parent, nil
}
