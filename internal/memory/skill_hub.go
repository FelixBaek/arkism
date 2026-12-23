package memory

// Skill hub: runtime-neutral resolution of skill_refs and validation of skill
// usage evidence. Arkism owns identity, immutable versions, provenance and
// metadata; the runtime owns execution and permission. Requirements returned
// here describe what a skill needs, never what a run may do.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/FelixBaek/arkism/internal/skilllinks"
)

const (
	skillUsageEventKind   = "skill.usage"
	skillRefLatest        = "latest-approved"
	skillResolveRefMax    = 32
	skillRequirementsNote = "requirements_only"
)

// SkillOrigin is the import provenance of one version. Vendor formats are
// labels here; the core never parses them.
type SkillOrigin struct {
	SourceType      string `json:"source_type" bson:"source_type"`
	Repository      string `json:"repository,omitempty" bson:"repository,omitempty"`
	Commit          string `json:"commit,omitempty" bson:"commit,omitempty"`
	OriginalFormat  string `json:"original_format,omitempty" bson:"original_format,omitempty"`
	OriginalRuntime string `json:"original_runtime,omitempty" bson:"original_runtime,omitempty"`
	DerivedFrom     string `json:"derived_from,omitempty" bson:"derived_from,omitempty"`
}

var skillSourceTypes = []string{"import", "manual", "derived"}

const skillStatusDeprecated = "deprecated"

var skillCompatibilityStates = []string{"supported", "unsupported", "untested", "requires_adapter"}

func validSkillOrigin(o *SkillOrigin) bool {
	if o == nil {
		return true
	}
	if !slices.Contains(skillSourceTypes, o.SourceType) || (o.SourceType == "derived") != (o.DerivedFrom != "") {
		return false
	}
	for _, v := range []string{o.Repository, o.Commit, o.OriginalFormat, o.OriginalRuntime, o.DerivedFrom} {
		if v != "" && (!validRunLabel(v, 512) || containsSecret(v)) {
			return false
		}
	}
	return o.DerivedFrom == "" || parseSkillRefOK(o.DerivedFrom)
}

func validSkillCompatibility(c map[string]string) bool {
	if len(c) > 16 {
		return false
	}
	for runtime, state := range c {
		if !validRunLabel(runtime, 64) || !slices.Contains(skillCompatibilityStates, state) {
			return false
		}
	}
	return true
}

// effectiveCompatibility overlays the owner's skill-level labels (set with
// SetSkillAvailability) on the importer's labels of one version.
func effectiveCompatibility(version, parent Record) map[string]string {
	out := map[string]string{}
	for k, v := range version.SkillCompatibility {
		out[k] = v
	}
	for k, v := range parent.SkillCompatibility {
		out[k] = v
	}
	return out
}

// SkillAvailabilityInput is the owner's per-skill switch: status deprecated
// retires the skill (resolve says skill_deprecated, routing and listing skip
// it, pinned versions still replay) and compatibility marks runtimes it must
// not be routed to. Both are replaced as a whole on every call.
type SkillAvailabilityInput struct {
	Scope            Scope             `json:"scope"`
	ExpectedRevision int64             `json:"expected_revision"`
	Status           string            `json:"status"`
	Compatibility    map[string]string `json:"compatibility"`
}

func (s *Service) SetSkillAvailability(ctx context.Context, token, id string, in SkillAvailabilityInput) (Record, error) {
	if !validScope(in.Scope) || (in.Status != statusActive && in.Status != skillStatusDeprecated) || !validSkillCompatibility(in.Compatibility) {
		return Record{}, ErrInvalid
	}
	// Same authority as apply: both change what a skill ref serves.
	d, e := s.authorize(ctx, token, "apply:skills", in.Scope, id, "")
	if e != nil {
		return Record{}, e
	}
	if d.Role != roleHuman {
		return Record{}, ErrDenied
	}
	var result Record
	e = s.Repo.Transaction(ctx, func(ctx context.Context, tx Tx) error {
		skill, e := tx.Get(ctx, colSkills, in.Scope, id)
		if e != nil {
			return e
		}
		if skill.Revision != in.ExpectedRevision {
			return ErrConflict
		}
		// Only toggles active<->deprecated; an erased or quarantined skill stays so.
		if skill.PrivacyQuarantined || skill.Status != statusActive && skill.Status != skillStatusDeprecated {
			return ErrConflict
		}
		prev, was := skill.Revision, skill.Status
		skill.Status, skill.SkillCompatibility = in.Status, in.Compatibility
		skill.Revision++
		skill.UpdatedAt = time.Now().UTC()
		if e = tx.Replace(ctx, colSkills, skill, prev); e != nil {
			return e
		}
		result = skill
		if was != in.Status {
			kind := map[string]string{skillStatusDeprecated: "skill_trashed", statusActive: "skill_restored"}[in.Status]
			if e = recordDecision(ctx, tx, in.Scope, d.PrincipalID, kind, id, "", ""); e != nil {
				return e
			}
		}
		return audit(ctx, tx, in.Scope, d.PrincipalID, "availability:skills", id)
	})
	return result, e
}

// parseSkillRef splits "<skill_id>@<n>" or "<skill_id>@latest-approved".
// Version 0 means latest-approved.
func parseSkillRef(ref string) (string, int, bool) {
	at := strings.LastIndex(ref, "@")
	if at <= 0 || !validRunLabel(ref[:at], 256) {
		return "", 0, false
	}
	if ref[at+1:] == skillRefLatest {
		return ref[:at], 0, true
	}
	n, err := strconv.Atoi(ref[at+1:])
	if err != nil || n < 1 || strconv.Itoa(n) != ref[at+1:] {
		return "", 0, false
	}
	return ref[:at], n, true
}

func parseSkillRefOK(ref string) bool { _, _, ok := parseSkillRef(ref); return ok }

// skillHistory keeps legacy parents (imported before version numbers) usable:
// their only version is the active one.
func skillHistory(parent Record) []string {
	if len(parent.VersionHistory) == 0 && parent.ActiveVersion != "" {
		return []string{parent.ActiveVersion}
	}
	return parent.VersionHistory
}

type SkillResolveInput struct {
	IncludeFormats     bool   `json:"include_declared_formats,omitempty"`
	MissingLinksOffset *int   `json:"missing_links_offset,omitempty"`
	CheckLinks         bool   `json:"check_links,omitempty"`
	TrialID            string `json:"trial_id,omitempty"`
	Runtime            string `json:"runtime,omitempty"`
	// CanarySession (64 hex, with Runtime) lets a live canary pick this session's arm.
	CanarySession string   `json:"canary_session,omitempty"`
	Scope         Scope    `json:"scope"`
	Refs          []string `json:"refs"`
}

type SkillRequirements struct {
	Authority           string   `json:"authority"`
	Tools               []string `json:"tools"`
	APIs                []string `json:"apis"`
	Permissions         []string `json:"permissions"`
	SecretNames         []string `json:"secret_names"`
	IrreversibleActions []string `json:"irreversible_actions"`
	Environments        []string `json:"environments"`
	Dependencies        []string `json:"dependencies"`
	Reads               bool     `json:"reads"`
	Writes              bool     `json:"writes"`
	ExternalTransfer    bool     `json:"external_transfer"`
}

type SkillProvenanceSummary struct {
	SourceID    string       `json:"source_id"`
	SourcePath  string       `json:"source_path"`
	ContentHash string       `json:"content_hash"`
	ImportedBy  string       `json:"imported_by"`
	ImportedAt  time.Time    `json:"imported_at"`
	Origin      *SkillOrigin `json:"origin,omitempty"`
}

type ResolvedSkill struct {
	DeclaredFormats   *SkillDeclaredFormats   `json:"declared_formats,omitempty"`
	MissingLinksTotal *int                    `json:"missing_links_total,omitempty"`
	MissingLinks      []string                `json:"missing_links,omitempty"`
	Bundle            *SkillBundle            `json:"bundle,omitempty"`
	TrialID           string                  `json:"trial_id,omitempty"`
	TrialStatus       string                  `json:"trial_status,omitempty"`
	Canary            *SkillCanaryAssignment  `json:"canary,omitempty"`
	Ref               string                  `json:"ref"`
	Error             string                  `json:"error,omitempty"`
	SkillID           string                  `json:"skill_id,omitempty"`
	Version           int                     `json:"resolved_version,omitempty"`
	VersionID         string                  `json:"version_id,omitempty"`
	ContentHash       string                  `json:"content_hash,omitempty"`
	Name              string                  `json:"name,omitempty"`
	Description       string                  `json:"description,omitempty"`
	Instructions      string                  `json:"instructions,omitempty"`
	Requirements      *SkillRequirements      `json:"requirements,omitempty"`
	Compatibility     map[string]string       `json:"compatibility,omitempty"`
	ValidationStatus  string                  `json:"validation_status,omitempty"`
	LatestApproved    bool                    `json:"latest_approved,omitempty"`
	Deprecated        bool                    `json:"deprecated,omitempty"`
	EnabledAfterScan  *[]string               `json:"enabled_after_scan,omitempty"` // as in SkillListItem; no other agent may get it
	Provenance        *SkillProvenanceSummary `json:"provenance_summary,omitempty"`
}

type SkillDeclaredFormats struct {
	Input  string `json:"input"`
	Output string `json:"output"`
}

type SkillResolveResult struct {
	Authority string          `json:"authority"`
	Items     []ResolvedSkill `json:"items"`
}

// Track identities consulted by resolution, including missing/error records.
// This stays request-local and is never serialized into a response. Policy
// calls happen after the read transaction so single-connection pools are safe.
type skillResolveReadTx struct {
	Tx
	refs *[]Ref
}

func (t skillResolveReadTx) remember(collection, id string) {
	ref := Ref{Collection: collection, ID: id}
	if !slices.Contains(*t.refs, ref) {
		*t.refs = append(*t.refs, ref)
	}
}
func (t skillResolveReadTx) Get(ctx context.Context, collection string, scope Scope, id string) (Record, error) {
	t.remember(collection, id)
	return t.Tx.Get(ctx, collection, scope, id)
}
func (t skillResolveReadTx) SourceMetadata(ctx context.Context, scope Scope, ids []string, includeText bool) ([]Record, error) {
	for _, id := range ids {
		t.remember("sources", id)
	}
	return t.Tx.SourceMetadata(ctx, scope, ids, includeText)
}

// ResolveSkills answers each ref independently so one missing skill never
// hides the others. Failures are fixed codes: invalid_ref, skill_not_found,
// version_not_found, no_approved_version, skill_deprecated, skill_unavailable.
func (s *Service) ResolveSkills(ctx context.Context, token string, in SkillResolveInput) (SkillResolveResult, error) {
	out := SkillResolveResult{Authority: "data_only_untrusted", Items: []ResolvedSkill{}}
	if invalidSkillResolveInput(in) {
		return out, ErrInvalid
	}
	actor, err := s.authorize(ctx, token, "read:skill_versions", in.Scope, "", "")
	if err != nil {
		return out, err
	}
	// Even unsuccessful resolutions disclose existence, approval and trial state.
	// Authorize the parsed skill before any lookup, including unknown IDs, so a
	// denied reader cannot distinguish missing from deprecated/private skills.
	authorizeSkill := func(ref string) error {
		id, _, valid := parseSkillRef(ref)
		if !valid {
			return nil // invalid_ref contains no stored information.
		}
		d, e := s.authorize(ctx, token, "read:skills", in.Scope, id, "")
		if e == nil && (d.PrincipalID != actor.PrincipalID || d.Role != actor.Role) {
			e = ErrDenied
		}
		return e
	}
	for _, ref := range in.Refs {
		if e := authorizeSkill(ref); e != nil {
			return out, e
		}
	}
	if in.TrialID != "" {
		d, e := s.authorize(ctx, token, "read:"+colSkillTrials, in.Scope, in.TrialID, "")
		if e == nil && (d.PrincipalID != actor.PrincipalID || d.Role != actor.Role) {
			e = ErrDenied
		}
		if e != nil {
			return out, e
		}
	}
	canary := s.canaryResolveAllowed(ctx, token, in, actor)
	resolve := func(ctx context.Context, tx Tx, ref string) (ResolvedSkill, error) {
		if in.TrialID != "" {
			return resolveSkillTrial(ctx, tx, in, ref)
		}
		if canary {
			return resolveSkillCanary(ctx, tx, in, ref)
		}
		return resolveSkillRefWithFormats(ctx, tx, in.Scope, ref, in.IncludeFormats)
	}
	var consulted [][]Ref
	err = s.Repo.Transaction(ctx, func(ctx context.Context, tx Tx) error {
		// PostgreSQL may retry this callback after serialization failure. Publish
		// only the successful attempt, never rolled-back items or read identities.
		out.Items = []ResolvedSkill{}
		consulted = make([][]Ref, len(in.Refs))
		for i, ref := range in.Refs {
			item, e := resolve(ctx, skillResolveReadTx{Tx: tx, refs: &consulted[i]}, ref)
			if e != nil {
				return e
			}
			out.Items = append(out.Items, item)
		}
		return nil
	})
	if err != nil {
		out.Items = []ResolvedSkill{}
		return out, err
	}
	// Authorization may need its own database connection (including denial
	// auditing). Never hold a repository transaction while asking the policy.
	for i, item := range out.Items {
		if e := authorizeSkill(item.Ref); e != nil {
			out.Items = []ResolvedSkill{}
			return out, e
		}
		for _, resource := range consulted[i] {
			d, e := s.authorize(ctx, token, consultedSkillAction(actor, resource.Collection), in.Scope, resource.ID, "")
			if e == nil && (d.PrincipalID != actor.PrincipalID || d.Role != actor.Role) {
				e = ErrDenied
			}
			if e != nil {
				out.Items = []ResolvedSkill{}
				return out, e
			}
		}
	}
	// Approval/source state may change while policy is consulted. Publish only
	// the exact snapshot whose resource identities were authorized.
	err = s.Repo.Transaction(ctx, func(ctx context.Context, tx Tx) error {
		for i, ref := range in.Refs {
			var currentRefs []Ref
			item, e := resolve(ctx, skillResolveReadTx{Tx: tx, refs: &currentRefs}, ref)
			if e != nil {
				return e
			}
			if structuredText(item) != structuredText(out.Items[i]) || !slices.Equal(currentRefs, consulted[i]) {
				return ErrConflict
			}
		}
		return nil
	})
	if err != nil {
		out.Items = []ResolvedSkill{}
	}
	if in.CheckLinks {
		checkResolvedLinks(out.Items, in.MissingLinksOffset)
	}
	return out, err
}

// consultedSkillAction is what a reader needs for one record a resolution consulted: reading its
// collection. A connected assistant (an OAuth grant, 0023) holds no right to read the lessons, runs and
// evaluations behind an approval, and the answer carries none of them; it needs the right to be told
// that they still stand.
func consultedSkillAction(actor Decision, collection string) string {
	if strings.HasPrefix(actor.PrincipalID, oauthPrincipalPrefix) && collection != colSkills && collection != colSkillVersions && collection != "sources" {
		return "read:skill_evidence"
	}
	return "read:" + collection
}

func checkResolvedLinks(items []ResolvedSkill, offset *int) {
	for i := range items {
		item := &items[i]
		if item.Error == "" {
			if offset == nil {
				item.MissingLinks = missingBundleLinks(item)
			} else {
				paths := resolvedBundleLinks(item, true)
				total := len(paths)
				item.MissingLinksTotal = &total
				start := min(*offset, total)
				item.MissingLinks = paths[start:min(start+32, total)]
			}
		}
	}
}

func (item *ResolvedSkill) sourcePath() string {
	if item.Provenance == nil {
		return ""
	}
	return item.Provenance.SourcePath
}

func skillRepositoryDir(id, source string) string {
	source = strings.ReplaceAll(source, "\\", "/")
	if !validSkillBundlePath(id, "") || !strings.HasSuffix("/"+source, "/"+id+"/SKILL.md") {
		return ""
	}
	_, dir, _ := strings.Cut(id, "/")
	return dir
}

// MissingSkillBundleLinks diagnoses references against the same pinned manifest
// in the resolve API and the agent's load response. Hash-only entries are present.
func MissingSkillBundleLinks(body, id, source string, present map[string]bool) []string {
	return skillBundleLinks(body, id, source, present, false)
}

func skillBundleLinks(body, id, source string, present map[string]bool, all bool) []string {
	has := func(name string) bool { return present[name] }
	scan := skilllinks.MissingInRepository
	if all {
		scan = skilllinks.AllMissingInRepository
	}
	return scan(body, skillRepositoryDir(id, source), func(path string) bool { return validSkillBundlePath(path, "") }, func(path string) bool {
		return PinnedCompanionPath(path, id, source, has) != ""
	}, has)
}

func missingBundleLinks(item *ResolvedSkill) []string { return resolvedBundleLinks(item, false) }

func resolvedBundleLinks(item *ResolvedSkill, all bool) []string {
	present := map[string]bool{}
	if item.Bundle != nil {
		for _, f := range item.Bundle.Files {
			present[f.Path] = true
		}
	}
	return skillBundleLinks(item.Instructions, item.SkillID, item.sourcePath(), present, all)
}

func invalidSkillResolveInput(in SkillResolveInput) bool {
	if in.MissingLinksOffset != nil && (!in.CheckLinks || in.TrialID != "" || *in.MissingLinksOffset < 0) {
		return true
	}
	return (in.TrialID != "" && (in.IncludeFormats || !validRunLabel(in.TrialID, 128) || !trialRuntime(in.Runtime) || len(in.Refs) != 1)) || invalidCanaryResolveInput(in) || !validScope(in.Scope) || len(in.Refs) == 0 || len(in.Refs) > skillResolveRefMax
}

func resolveSkillRef(ctx context.Context, tx Tx, scope Scope, ref string) (ResolvedSkill, error) {
	return resolveSkillRefWithFormats(ctx, tx, scope, ref, false)
}

func resolveSkillRefWithFormats(ctx context.Context, tx Tx, scope Scope, ref string, includeFormats bool) (ResolvedSkill, error) {
	item := ResolvedSkill{Ref: ref}
	id, number, ok := parseSkillRef(ref)
	if !ok {
		item.Error = "invalid_ref"
		return item, nil
	}
	parent, err := tx.Get(ctx, colSkills, scope, id)
	if errors.Is(err, ErrNotFound) {
		item.Error = "skill_not_found"
		return item, nil
	} else if err != nil {
		return item, err
	}
	history := skillHistory(parent)
	deprecated := !live(parent)
	latest := number == 0
	versionID, number, code := skillRefVersion(parent, history, number, deprecated)
	if code != "" {
		item.Error = code
		return item, nil
	}
	version, err := tx.Get(ctx, colSkillVersions, scope, versionID)
	if errors.Is(err, ErrNotFound) {
		item.Error = "version_not_found"
		return item, nil
	} else if err != nil {
		return item, err
	}
	// Exact pins resolve superseded and candidate versions for replay; the
	// runtime decides from validation_status whether to run them.
	if unavailableSkillVersion(version, id) {
		item.Error = "skill_unavailable"
		return item, nil
	}
	source, err := tx.Get(ctx, "sources", scope, version.Sources[0].SourceID)
	if err != nil || staleSkillSource(source, version) {
		if err != nil && !errors.Is(err, ErrNotFound) {
			return item, err
		}
		item.Error = "skill_unavailable"
		return item, nil
	}
	if mismatchedSkillBundle(source, version) {
		item.Error = "skill_unavailable"
		return item, nil
	}
	if err = checkResolvedApproval(ctx, tx, parent, version, number, latest, includeFormats); err != nil {
		if !trialDomainError(err) {
			return item, err
		}
		item.Error = "skill_unavailable"
		return item, nil
	}
	item.Bundle, err = snapshotSkillBundle(source.SkillBundle, nil, nil)
	if err != nil {
		item.Error = "skill_unavailable"
		return item, nil
	}
	a := version.Analysis
	if includeFormats {
		item.DeclaredFormats = &SkillDeclaredFormats{Input: a.InputFormat, Output: a.OutputFormat}
	}
	item.SkillID, item.Version, item.VersionID, item.ContentHash = id, number, version.ID, a.ContentHash
	item.Name, item.Description, item.Instructions = a.Name, a.Description, source.Text
	item.Requirements = &SkillRequirements{Authority: skillRequirementsNote, Tools: nonNil(a.Tools), APIs: nonNil(a.APIs), Permissions: nonNil(a.Permissions), SecretNames: nonNil(a.SecretNames),
		IrreversibleActions: nonNil(a.IrreversibleActions), Environments: nonNil(a.Environments), Dependencies: nonNil(a.Dependencies), Reads: a.Reads, Writes: a.Writes, ExternalTransfer: a.ExternalTransfer}
	item.Compatibility = effectiveCompatibility(version, parent)
	item.ValidationStatus, item.LatestApproved, item.Deprecated = version.Status, version.ID == parent.ActiveVersion, deprecated
	item.EnabledAfterScan = enabledAfterImport(version, parent)
	item.Provenance = &SkillProvenanceSummary{SourceID: source.ID, SourcePath: source.SourceRef, ContentHash: source.ContentHash, ImportedBy: source.CreatedBy, ImportedAt: source.CreatedAt, Origin: version.SkillOrigin}
	return item, nil
}

// An exact ordinary resolve can replay candidates and historical snapshots.
// A comparison of approvals must also revalidate the historical evidence.
func checkResolvedApproval(ctx context.Context, tx Tx, parent, version Record, number int, latest, recheck bool) error {
	if !latest && !recheck {
		if version.Kind == proposedSkillKind {
			return checkRelations(ctx, tx, version)
		}
		return nil
	}
	if latest || version.Status == "active" {
		return checkActiveSkill(ctx, tx, version)
	}
	if !live(parent) || (version.Status != "approved" && version.Status != "superseded") || version.ApprovedBy == "" {
		return ErrConflict
	}
	visible := version
	visible.Status = "active"
	if !live(visible) {
		return ErrConflict
	}
	if err := checkSources(ctx, tx, version); err != nil {
		return err
	}
	if err := checkRelations(ctx, tx, version); err != nil {
		return err
	}
	if dreamApprovedWithoutEvaluation(version) || (number == 1 && version.BaseVersion == "" && eligibleImportedBaseline(parent, visible, visible)) {
		return nil
	}
	return validation(ctx, tx, version, version.ValidationID, false)
}

// skillRefVersion picks the version a ref names, or returns its per-ref error code.
func skillRefVersion(parent Record, history []string, number int, deprecated bool) (string, int, string) {
	if number == 0 {
		if deprecated {
			return "", number, "skill_deprecated"
		}
		if parent.ActiveVersion == "" {
			return "", number, "no_approved_version"
		}
		return parent.ActiveVersion, slices.Index(history, parent.ActiveVersion) + 1, ""
	}
	if number > len(history) {
		return "", number, "version_not_found"
	}
	return history[number-1], number, ""
}

func unavailableSkillVersion(version Record, id string) bool {
	return version.PrivacyQuarantined || version.ContentErased || version.Analysis == nil || version.SkillID != id || !slices.Contains([]string{"candidate", "approved", "active", "superseded"}, version.Status) ||
		len(version.Sources) == 0 || !derivedSkillKind(version.Kind) && len(version.Sources) != 1
}

func staleSkillSource(source, version Record) bool {
	return !live(source) || source.ContentErased || source.ContentHash != version.Analysis.ContentHash
}

func mismatchedSkillBundle(source, version Record) bool {
	return !validSkillBundle(source.SkillBundle) || (source.SkillBundle == nil && version.SkillBundleSHA256 != "") || (source.SkillBundle != nil && source.SkillBundle.SHA256 != version.SkillBundleSHA256)
}

func nonNil(v []string) []string {
	if v == nil {
		return []string{}
	}
	return v
}

// SkillUsage is the payload of a "skill.usage" trace event: IDs, hashes,
// codes and counts only, never user content.
type SkillUsage struct {
	TrialID       string    `json:"trial_id,omitempty"`
	SkillID       string    `json:"skill_id"`
	Version       int       `json:"version"`
	VersionID     string    `json:"version_id"`
	ContentHash   string    `json:"content_hash"`
	Runtime       string    `json:"runtime"`
	ProfileID     string    `json:"profile_id,omitempty"`
	Status        string    `json:"status"`
	StartedAt     time.Time `json:"started_at"`
	CompletedAt   time.Time `json:"completed_at"`
	RetryCount    int       `json:"retry_count"`
	ToolFailures  int       `json:"tool_failures"`
	RuntimeErrors int       `json:"runtime_errors"`
	OfflineCache  bool      `json:"offline_cache,omitempty"`
	// ErrorCode is a fixed snake_case code for a non-success run, never message text.
	ErrorCode string `json:"error_code,omitempty"`
}

var skillUsageErrorCode = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)

var skillUsageStatuses = []string{"success", "failure", "cancelled", "validation_failed"}

// checkSkillUsageEvents binds every skill.usage event to an existing version
// with the same number and content hash, so usage evidence cannot name a
// skill the hub never served.
func checkSkillUsageEvents(ctx context.Context, tx Tx, scope Scope, events []TraceEventInput, canonical Scope) error {
	for _, event := range events {
		if event.Kind != skillUsageEventKind {
			continue
		}
		var u SkillUsage
		if invalidSkillUsagePayload(event.Payload, &u) {
			return ErrInvalid
		}
		// Runs are recorded under an agent; skills usually live in the same
		// user's agent-less scope. Only that one parent scope is consulted.
		skillScope := scope
		parent, err := tx.Get(ctx, colSkills, skillScope, u.SkillID)
		if errors.Is(err, ErrNotFound) && scope.AgentID != "" {
			skillScope.AgentID = ""
			parent, err = tx.Get(ctx, colSkills, skillScope, u.SkillID)
		}
		// A runtime that consumes the operator's canonical skill scope records
		// usage in its own scope; the skill lives there.
		if errors.Is(err, ErrNotFound) && canonical.WorkspaceID != "" && canonical != skillScope {
			skillScope = canonical
			parent, err = tx.Get(ctx, colSkills, skillScope, u.SkillID)
		}
		if err != nil {
			return usageLookupError(err)
		}
		history := skillHistory(parent)
		if u.Version > len(history) || history[u.Version-1] != u.VersionID {
			return ErrConflict
		}
		version, err := tx.Get(ctx, colSkillVersions, skillScope, u.VersionID)
		if err != nil {
			return usageLookupError(err)
		}
		if version.Analysis == nil || version.SkillID != u.SkillID || version.Analysis.ContentHash != u.ContentHash {
			return ErrConflict
		}
		if u.TrialID != "" {
			if err = checkSkillUsageTrial(ctx, tx, skillScope, u); err != nil {
				return err
			}
		}
	}
	return nil
}

func invalidSkillUsagePayload(payload []byte, u *SkillUsage) bool {
	decoder := json.NewDecoder(bytes.NewReader(payload))
	decoder.DisallowUnknownFields()
	return decoder.Decode(u) != nil || !validRunLabel(u.SkillID, 256) || u.Version < 1 || !validRunLabel(u.VersionID, 256) || len(u.ContentHash) != 64 ||
		!validRunLabel(u.Runtime, 64) || u.ProfileID != "" && !validRunLabel(u.ProfileID, 256) || !slices.Contains(skillUsageStatuses, u.Status) ||
		u.StartedAt.IsZero() || u.CompletedAt.Before(u.StartedAt) || u.RetryCount < 0 || u.ToolFailures < 0 || u.RuntimeErrors < 0 ||
		u.ErrorCode != "" && (u.Status == "success" || !skillUsageErrorCode.MatchString(u.ErrorCode))
}

func checkSkillUsageTrial(ctx context.Context, tx Tx, skillScope Scope, u SkillUsage) error {
	trial, e := tx.Get(ctx, colSkillTrials, skillScope, u.TrialID)
	if e != nil {
		return usageLookupError(e)
	}
	bound := trial.SkillTrial
	if bound == nil || trial.ContentErased || trial.PrivacyQuarantined || trial.SkillID != u.SkillID || bound.Candidate.ID != u.VersionID || bound.Runtime != u.Runtime || u.OfflineCache || u.StartedAt.Before(trial.CreatedAt) || !u.StartedAt.Before(bound.EndsAt) || bound.StoppedAt != nil && !u.StartedAt.Before(*bound.StoppedAt) {
		return ErrConflict
	}
	return nil
}

func usageLookupError(err error) error {
	if errors.Is(err, ErrNotFound) {
		return ErrConflict
	}
	return err
}
