package memory

import (
	"context"
	"errors"
	"io"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// Memory spaces: one workspace+project seen as a unit a person can name,
// configure, export, import and clone. It holds the level everyone in the project
// shares (user_id and agent_id empty) and each person's own levels; which of them
// an operation reads or writes is one rule (space_levels.go).
//
// Settings live in space_configs, a private collection only these routes
// touch. Export, import and clone are rows in jobs (kinds the job worker never
// claims) run in the background; an export keeps its bundle on the job row.
//
// Bundle: JSON lines (space_stream.go). Line 1 is the manifest, each later
// line one config, record or history row, the last a trailer with the counts and
// the sha256 of every line between. Downloads stream fresh from the store, so
// nothing erased since the export leaves, and no bundle rests on the job row.
// Imported memories go through the ordinary capture path, so privacy and secret
// checks, dedupe and per-event idempotency apply, and they arrive as
// candidates. Only a person may import as approved, and only records the
// bundle marks approved.

const (
	colSpaceConfigs       = "space_configs"
	spaceConfigID         = "space-config"
	spaceJobExport        = "space_export"
	spaceJobImport        = "space_import"
	spaceJobClone         = "space_clone"
	spaceBundleFormat     = "arkism.space.bundle"
	spaceBundleVersion    = 3
	spaceBundleMaxBytes   = 8 << 20
	spaceBundleMaxRecords = 5000
	spaceAliasMax         = 16
	spaceListMax          = 200
	spaceImportChunk      = 32
	spaceExportTTL        = 24 * time.Hour
	spaceSectionConfig    = "config"
	spaceSectionEntities  = "entities"
	// spaceExportDestination: a bundle leaves the server, so the export needs
	// the principal's external:transfer grant, as every other transfer does.
	spaceExportDestination = "external:space_bundle"
)

// spaceJobTimeout bounds one export, import or clone; a test shortens it.
var spaceJobTimeout = 10 * time.Minute

var (
	// spaceExportable: collections a bundle may carry. Names missing from
	// Collections at runtime are skipped and reported, never guessed.
	spaceExportable = []string{colMemories, "memory_candidates", colMentalModels, colDirectives, spaceSectionEntities, colObservations}
	// spaceData is the "data" part (the default with config). Observations are their own
	// part: they arrive as text candidates, since the memory ids they cite stay home.
	spaceData         = []string{colMemories, "memory_candidates", colMentalModels, colDirectives, spaceSectionEntities}
	spaceCaptured     = []string{colMemories, "memory_candidates", colObservations}
	spaceHistory      = []string{"audit_events", colLLMRequests}
	spaceParts        = []string{spaceSectionConfig, "data", colObservations, "history", spaceSectionKnowledge, spaceSectionAttachments, spaceSectionDocuments}
	spaceDefinitions  = []string{colDirectives, colMentalModels}
	spaceListed       = append(slices.Clone(spaceExportable), colSpaceConfigs) // a project with a row of these is a space
	spaceAliasPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_.-]{0,62}$`)
	spaceSchedules    = []string{"off", "daily", "weekly"}
	spaceGenerator    = Generator{Model: "none", PromptVersion: "space-bundle-v1", PipelineVersion: "space-import-v1"}
)

type SpaceConfig struct {
	DisplayName       string   `json:"display_name" bson:"display_name"`
	Aliases           []string `json:"aliases" bson:"aliases"`
	DefaultReach      string   `json:"default_reach" bson:"default_reach"`
	ExtractionEnabled bool     `json:"extraction_enabled" bson:"extraction_enabled"`
	// RerankEnabled is the old advisory switch nothing read; kept so older bundles still import. Rerank replaces it.
	RerankEnabled         bool   `json:"rerank_enabled,omitempty" bson:"rerank_enabled,omitempty"`
	ConsolidationSchedule string `json:"consolidation_schedule" bson:"consolidation_schedule"`
	Notes                 string `json:"notes" bson:"notes"`

	// Behaviour settings (space_settings.go): an empty value inherits the server default.
	ExtractionMode         string             `json:"extraction_mode,omitempty" bson:"extraction_mode,omitempty"`
	ExtractionInstructions string             `json:"extraction_instructions,omitempty" bson:"extraction_instructions,omitempty"`
	Lanes                  *SpaceLanes        `json:"lanes,omitempty" bson:"lanes,omitempty"`
	Rerank                 *bool              `json:"rerank,omitempty" bson:"rerank,omitempty"`
	RerankModel            *bool              `json:"rerank_model,omitempty" bson:"rerank_model,omitempty"`
	DefenseRules           []SpaceDefenseRule `json:"defense_rules,omitempty" bson:"defense_rules,omitempty"`
	MCPTools               []string           `json:"mcp_tools,omitempty" bson:"mcp_tools,omitempty"`
	RecallBudgetTokens     int                `json:"recall_budget_tokens,omitempty" bson:"recall_budget_tokens,omitempty"`
	ReflectMaxTokens       int                `json:"reflect_max_tokens,omitempty" bson:"reflect_max_tokens,omitempty"`
	AutoDerive             *SpaceAutoDerive   `json:"auto_derive,omitempty" bson:"auto_derive,omitempty"`
	// RecallLaneWeights scales each recall lane in fusion (recall_weights.go).
	RecallLaneWeights map[string]float64 `json:"recall_lane_weights,omitempty" bson:"recall_lane_weights,omitempty"`
	// ReflectMission and ReflectDisposition guide reflect answers in this space (reflect.go).
	ReflectMission     string              `json:"reflect_mission" bson:"reflect_mission"`
	ReflectDisposition *ReflectDisposition `json:"reflect_disposition,omitempty" bson:"reflect_disposition,omitempty"`
	// Audit narrows the optional audit events of this space (audit_policy.go); nil records all.
	Audit *SpaceAudit `json:"audit,omitempty" bson:"audit,omitempty"`
	// Entity settings (entities_similar.go, entity_labels.go): resolution exact|propose|similar,
	// free-form names next to labels, types beyond the built-in list, and the label schema.
	EntityResolution      string             `json:"entity_resolution,omitempty" bson:"entity_resolution,omitempty"`
	EntitiesAllowFreeForm *bool              `json:"entities_allow_free_form,omitempty" bson:"entities_allow_free_form,omitempty"`
	EntityFreeTypes       *bool              `json:"entity_free_types,omitempty" bson:"entity_free_types,omitempty"`
	EntityLabels          []EntityLabelGroup `json:"entity_labels,omitempty" bson:"entity_labels,omitempty"`
	// Extraction settings past mode and instructions (space_settings.go): the mission, chunk size,
	// causal candidates, named strategies an item may pick, and the zone dates are read in.
	ExtractionMission         string                     `json:"extraction_mission,omitempty" bson:"extraction_mission,omitempty"`
	ExtractionChunkSize       int                        `json:"extraction_chunk_size,omitempty" bson:"extraction_chunk_size,omitempty"`
	ExtractionBatchSize       int                        `json:"extraction_batch_size,omitempty" bson:"extraction_batch_size,omitempty"`
	ExtractionImagesPerChunk  int                        `json:"extraction_images_per_chunk,omitempty" bson:"extraction_images_per_chunk,omitempty"`
	ExtractCausal             *bool                      `json:"extract_causal,omitempty" bson:"extract_causal,omitempty"`
	ExtractionStrategies      map[string]ExtractStrategy `json:"extraction_strategies,omitempty" bson:"extraction_strategies,omitempty"`
	ExtractionDefaultStrategy string                     `json:"extraction_default_strategy,omitempty" bson:"extraction_default_strategy,omitempty"`
	DefaultTimezone           string                     `json:"default_timezone,omitempty" bson:"default_timezone,omitempty"`
	// MemoryLanguage is the language captured memories are written in: "auto" (the server
	// default) keeps the language of the person's own words, or a language tag such as "ko".
	MemoryLanguage string `json:"memory_language,omitempty" bson:"memory_language,omitempty"`
	// WorkStateCandidates (opt-in) turns a saved work checkpoint or handoff into decision
	// candidates for "where the work stands"; RecallSessionArchives (opt-in) adds a session-archive lane to search.
	WorkStateCandidates   *bool `json:"work_state_candidates,omitempty" bson:"work_state_candidates,omitempty"`
	RecallSessionArchives *bool `json:"recall_session_archives,omitempty" bson:"recall_session_archives,omitempty"`
	// CaptureMode is whose words the capture hook extracts: user (the default) or assistant_results
	// (opt-in: also results the agent confirmed and other speakers' statements, as assistant_result
	// candidates). CaptureDensity (durable, balanced, the default, dense, or conversation for talk between people) is how much it keeps.
	CaptureMode    string `json:"capture_mode,omitempty" bson:"capture_mode,omitempty"`
	CaptureDensity string `json:"capture_density,omitempty" bson:"capture_density,omitempty"`
	// Activation is when a captured claim becomes active: dream (the default) waits for the scope's
	// dream run; instant activates a low-risk claim the user stated at capture, undoable for a window
	// (capture_instant.go).
	Activation string `json:"activation,omitempty" bson:"activation,omitempty"`
	// DecisionModels picks per task the decision engine that settles easy cases before the server
	// model is asked: off (the default) or a server engine (decision_models.go).
	DecisionModels map[string]string `json:"decision_models,omitempty" bson:"decision_models,omitempty"`
	// Reflect, mental-model and consolidation blocks (reflect_models_settings.go).
	ReflectDefaults     *SpaceReflectDefaults     `json:"reflect_default_options,omitempty" bson:"reflect_default_options,omitempty"`
	MentalModelDefaults *SpaceMentalModelDefaults `json:"mental_model_defaults,omitempty" bson:"mental_model_defaults,omitempty"`
	Consolidation       *SpaceConsolidation       `json:"consolidation,omitempty" bson:"consolidation,omitempty"`
	// RecallQuality: relevance gate, pending corrections, provisional candidates, closing corrected facts (recall_quality.go).
	RecallQuality *SpaceRecallQuality `json:"recall_quality,omitempty" bson:"recall_quality,omitempty"`
	// RecallBudget maps reflect and mental-model budget levels to recall sizes (reflect_models_settings.go).
	RecallBudget *SpaceRecallBudget `json:"recall_budget,omitempty" bson:"recall_budget,omitempty"`
	// StoreDocumentText (default on, null inherits): off keeps no extracted document text as
	// evidence once its chunks are extracted, so a document cannot be reprocessed, edited or exported.
	StoreDocumentText *bool `json:"store_document_text,omitempty" bson:"store_document_text,omitempty"`
	// Encryption "on" seals the body text of the space's memories, candidates and work
	// checkpoints at rest (space_encryption.go). Set by a person on an empty space; never inherited,
	// imported or turned off.
	Encryption string `json:"encryption,omitempty" bson:"encryption,omitempty"`
}

func defaultSpaceConfig() SpaceConfig {
	return SpaceConfig{Aliases: []string{}, ExtractionEnabled: true, ConsolidationSchedule: "off"}
}

// SpaceConfigInput is PUT (unset fields take defaults) or PATCH (unset fields stay).
type SpaceConfigInput struct {
	ExpectedRevision      int64   `json:"expected_revision"`
	DisplayName           *string `json:"display_name,omitempty"`
	DefaultReach          *string `json:"default_reach,omitempty"`
	ExtractionEnabled     *bool   `json:"extraction_enabled,omitempty"`
	ConsolidationSchedule *string `json:"consolidation_schedule,omitempty"`
	Notes                 *string `json:"notes,omitempty"`
	ReflectMission        *string `json:"reflect_mission,omitempty"`
	// ReflectDisposition: an all-zero value clears it.
	ReflectDisposition *ReflectDisposition `json:"reflect_disposition,omitempty"`

	// Behaviour settings (space_settings.go).
	ExtractionMode         *string             `json:"extraction_mode,omitempty"`
	ExtractionInstructions *string             `json:"extraction_instructions,omitempty"`
	Lanes                  *SpaceLanes         `json:"lanes,omitempty"`
	Rerank                 *bool               `json:"rerank,omitempty"`
	RerankModel            *bool               `json:"rerank_model,omitempty"`
	DefenseRules           *[]SpaceDefenseRule `json:"defense_rules,omitempty"`
	MCPTools               *[]string           `json:"mcp_tools,omitempty"`
	RecallBudgetTokens     *int                `json:"recall_budget_tokens,omitempty"`
	ReflectMaxTokens       *int                `json:"reflect_max_tokens,omitempty"`
	AutoDerive             *SpaceAutoDerive    `json:"auto_derive,omitempty"`
	// Audit replaces the whole block; {} hands it back to recording everything.
	Audit                 *SpaceAudit `json:"audit,omitempty"`
	EntityResolution      *string     `json:"entity_resolution,omitempty"`
	EntitiesAllowFreeForm *bool       `json:"entities_allow_free_form,omitempty"`
	EntityFreeTypes       *bool       `json:"entity_free_types,omitempty"`
	// EntityLabels: [] hands the schema back to the template or server default.
	EntityLabels      *[]EntityLabelGroup `json:"entity_labels,omitempty"`
	RecallLaneWeights *map[string]float64 `json:"recall_lane_weights,omitempty"`
	// Extraction settings; an extraction_strategies map replaces the stored one ({} clears it).
	ExtractionMission         *string                     `json:"extraction_mission,omitempty"`
	ExtractionChunkSize       *int                        `json:"extraction_chunk_size,omitempty"`
	ExtractionBatchSize       *int                        `json:"extraction_batch_size,omitempty"`
	ExtractionImagesPerChunk  *int                        `json:"extraction_images_per_chunk,omitempty"`
	ExtractCausal             *bool                       `json:"extract_causal,omitempty"`
	ExtractionStrategies      *map[string]ExtractStrategy `json:"extraction_strategies,omitempty"`
	ExtractionDefaultStrategy *string                     `json:"extraction_default_strategy,omitempty"`
	DefaultTimezone           *string                     `json:"default_timezone,omitempty"`
	MemoryLanguage            *string                     `json:"memory_language,omitempty"`
	WorkStateCandidates       *bool                       `json:"work_state_candidates,omitempty"`
	RecallSessionArchives     *bool                       `json:"recall_session_archives,omitempty"`
	CaptureMode               *string                     `json:"capture_mode,omitempty"`
	CaptureDensity            *string                     `json:"capture_density,omitempty"`
	Activation                *string                     `json:"activation,omitempty"`
	// DecisionModels replaces the stored map ({} hands every task back).
	DecisionModels      *map[string]string        `json:"decision_models,omitempty"`
	ReflectDefaults     *SpaceReflectDefaults     `json:"reflect_default_options,omitempty"`
	MentalModelDefaults *SpaceMentalModelDefaults `json:"mental_model_defaults,omitempty"`
	Consolidation       *SpaceConsolidation       `json:"consolidation,omitempty"`
	RecallQuality       *SpaceRecallQuality       `json:"recall_quality,omitempty"`
	RecallBudget        *SpaceRecallBudget        `json:"recall_budget,omitempty"`
	StoreDocumentText   *bool                     `json:"store_document_text,omitempty"`
	// Encryption "on" turns space encryption on; it cannot be turned off.
	Encryption *string `json:"encryption,omitempty"`

	resets spaceResets // keys a PATCH sent as null (UnmarshalJSON)
}

type SpaceView struct {
	WorkspaceID string           `json:"workspace_id"`
	ProjectID   string           `json:"project_id"`
	Revision    int64            `json:"revision"`
	Config      SpaceConfig      `json:"config"`
	Counts      map[string]int64 `json:"counts,omitempty"`
	// Created is the oldest record's creation and LastActivity the newest change, over the counted collections.
	Created      *time.Time `json:"created,omitempty"`
	LastActivity *time.Time `json:"last_activity,omitempty"`
}

type SpacePage struct {
	Items []SpaceView `json:"items"`
	Next  string      `json:"next,omitempty"`
}

type SpaceCount struct {
	ProjectID  string
	Collection string
	Count      int64
	First      time.Time // oldest created_at of the rows
	Last       time.Time // newest updated_at of the rows
}

// spaceStore is the cross-project read a space list and alias lookup need.
// Row-level security still limits both to the caller's permitted projects.
type spaceStore interface {
	SpaceCounts(ctx context.Context, workspace, after string, collections []string, limit int) ([]SpaceCount, error)
	SpaceAliasOwners(ctx context.Context, workspace, alias string) ([]Record, error)
	// SpaceSubScopes lists the scopes (project level and user or agent sub-scopes)
	// of one space that hold rows of the collections, at most limit.
	SpaceSubScopes(ctx context.Context, space Scope, collections []string, limit int) ([]Scope, error)
}

type SpaceSection struct {
	Name  string `json:"name" bson:"name"`
	Count int    `json:"count" bson:"count"`
}

type SpaceSkip struct {
	Section string `json:"section" bson:"section"`
	Reason  string `json:"reason" bson:"reason"`
	Count   int    `json:"count" bson:"count"`
}

type SpaceManifest struct {
	Format        string `json:"format" bson:"format"`
	FormatVersion int    `json:"format_version" bson:"format_version"`
	BundleID      string `json:"bundle_id" bson:"bundle_id"`
	Template      bool   `json:"template" bson:"template"`
	Source        Scope  `json:"source" bson:"source"`
	// ExportedBy is the principal whose own levels are in the bundle: an import gives those lines to
	// the person who imports. Covers says whose own levels were read besides the shared one: everyone's
	// (an administrator's export) or only the exporter's own. Both are new in version 3.
	ExportedBy string         `json:"exported_by,omitempty" bson:"exported_by,omitempty"`
	Covers     string         `json:"covers,omitempty" bson:"covers,omitempty"`
	CreatedAt  time.Time      `json:"created_at" bson:"created_at"`
	Sections   []SpaceSection `json:"sections" bson:"sections"`
	Skipped    []SpaceSkip    `json:"skipped" bson:"skipped"`
	SHA256     string         `json:"sha256" bson:"sha256"`
}

// SpaceBundleRecord is the portable shape of one exported record.
type SpaceBundleRecord struct {
	ID            string         `json:"id"`
	Kind          string         `json:"kind"`
	Status        string         `json:"status"`
	Approved      bool           `json:"approved"`
	Text          string         `json:"text"`
	Summary       string         `json:"summary,omitempty"`
	Keywords      []string       `json:"keywords,omitempty"`
	Tags          []string       `json:"tags,omitempty"`
	Entities      []EntityInput  `json:"entities,omitempty"`
	MemoryContext *MemoryContext `json:"memory_context,omitempty"`
	Directive     *Directive     `json:"directive,omitempty"`
	// MentalModel carries only the definition; a person refreshes and approves the text in the new space.
	MentalModel *MentalModelInput `json:"mental_model,omitempty"`
	CreatedAt   time.Time         `json:"created_at"`
	// EffectiveAt and ExpiresAt keep a memory's own time across the move; without them every
	// imported memory would start at the import time and a temporary one would never expire.
	EffectiveAt *time.Time `json:"effective_at,omitempty"`
	ExpiresAt   *time.Time `json:"expires_at,omitempty"`
	// Occurred is when the event of the memory took place; new in version 3.
	Occurred *RecallTimeWindow `json:"occurred,omitempty"`
}

type spaceBundleLine struct {
	Manifest *SpaceManifest `json:"manifest,omitempty"`
	Section  string         `json:"section,omitempty"`
	// UserID and AgentID are the level the line came from; without them it is the shared level.
	UserID     string               `json:"user_id,omitempty"`
	AgentID    string               `json:"agent_id,omitempty"`
	Config     *SpaceConfig         `json:"config,omitempty"`
	Record     *SpaceBundleRecord   `json:"record,omitempty"`
	Audit      *AuditEventView      `json:"audit,omitempty"`
	LLMRequest *LLMRequestView      `json:"llm_request,omitempty"`
	File       *SpaceBundleFile     `json:"file,omitempty"`
	Document   *SpaceBundleDocument `json:"document,omitempty"`
	Entity     *SpaceBundleEntity   `json:"entity,omitempty"`
	End        *SpaceBundleEnd      `json:"end,omitempty"`
}

// SpaceReport is what an import or clone did, per section.
type SpaceReport struct {
	Imported int `json:"imported" bson:"imported"`
	// Parts of Imported: candidates (Approved of them went on to memories), directives and mental models.
	Candidates   int         `json:"candidates" bson:"candidates"`
	Others       int         `json:"others" bson:"others"` // part of Candidates: other people's own, which only they review
	Directives   int         `json:"directives" bson:"directives"`
	MentalModels int         `json:"mental_models" bson:"mental_models"`
	Approved     int         `json:"approved" bson:"approved"`
	Merged       int         `json:"merged" bson:"merged"`
	Rejected     int         `json:"rejected" bson:"rejected"`
	Config       string      `json:"config,omitempty" bson:"config,omitempty"`
	Skipped      []SpaceSkip `json:"skipped" bson:"skipped"`
	// ApprovalFailed counts the memories that import_as=approved left waiting for review: the approval was refused or failed.
	ApprovalFailed int `json:"approval_failed,omitempty" bson:"approval_failed,omitempty"`
	// UnknownUsers names people whose lines were stored here and who have no access to the space yet.
	UnknownUsers []string `json:"unknown_users,omitempty" bson:"unknown_users,omitempty"`
	// RejectedReasons says why the Rejected memories were not taken (candidate_daily_limit, invalid_claim, ...).
	RejectedReasons []SpaceSkip `json:"rejected_reasons,omitempty" bson:"rejected_reasons,omitempty"`
}

type SpaceJob struct {
	Kind     string   `json:"kind" bson:"kind"`
	State    string   `json:"state" bson:"state"` // queued | done | failed
	Include  []string `json:"include,omitempty" bson:"include,omitempty"`
	Parts    []string `json:"parts,omitempty" bson:"parts,omitempty"`
	Template bool     `json:"template" bson:"template"`
	// DocumentIDs narrows the documents part to these documents.
	DocumentIDs []string `json:"document_ids,omitempty" bson:"document_ids,omitempty"`
	ImportAs    string   `json:"import_as,omitempty" bson:"import_as,omitempty"`
	Target      *Scope   `json:"target,omitempty" bson:"target,omitempty"`
	// NewTarget says that a clone started its target, which then only the caller and the server's own workers may use.
	NewTarget  bool           `json:"new_target,omitempty" bson:"new_target,omitempty"`
	BundleID   string         `json:"bundle_id,omitempty" bson:"bundle_id,omitempty"`
	Manifest   *SpaceManifest `json:"manifest,omitempty" bson:"manifest,omitempty"`
	Report     *SpaceReport   `json:"report,omitempty" bson:"report,omitempty"`
	Error      string         `json:"error,omitempty" bson:"error,omitempty"`
	FinishedAt *time.Time     `json:"finished_at,omitempty" bson:"finished_at,omitempty"`
	// Bundle is the text older exports kept on the row; a download clears it.
	Bundle string `json:"-" bson:"bundle,omitempty"`
}

type SpaceJobView struct {
	ID          string `json:"id"`
	WorkspaceID string `json:"workspace_id"`
	ProjectID   string `json:"project_id"`
	SpaceJob
}

// SpaceExportInput picks sections by Include (collection names) or by Parts
// (config, data, observations, history, knowledge, attachments, documents; default
// config and data), not both.
type SpaceExportInput struct {
	Include  []string `json:"include,omitempty"`
	Parts    []string `json:"parts,omitempty"`
	Template bool     `json:"template,omitempty"`
	// DocumentIDs exports only these documents in the documents part (at most 200).
	DocumentIDs []string `json:"document_ids,omitempty"`
}

type SpaceImportInput struct {
	Bundle   string `json:"bundle"`
	ImportAs string `json:"import_as,omitempty"`
	// DefaultTemplate imports the server's default template (ARKISM_SPACE_DEFAULT_TEMPLATE) instead of Bundle.
	DefaultTemplate bool `json:"default_template,omitempty"`
	// AsTemplate takes only the settings and definitions of any bundle, under the template rule (a space without settings).
	AsTemplate bool `json:"as_template,omitempty"`
	// DocumentConflict says what a bundle document does when one of the same name exists:
	// replace (default), skip or new_id (keep both).
	DocumentConflict string `json:"document_conflict,omitempty"`
}

type SpaceCloneInput struct {
	Target   Scope    `json:"target"`
	Include  []string `json:"include,omitempty"`
	Parts    []string `json:"parts,omitempty"`
	ImportAs string   `json:"import_as,omitempty"`
}

func validImportAs(v string) bool { return v == "" || v == "candidate" || v == "approved" }

// spaceScope is the project-level scope of a space.
func spaceScope(s Scope) Scope { return Scope{WorkspaceID: s.WorkspaceID, ProjectID: s.ProjectID} }

// resolveSpace maps "@alias" in the project position to the space that owns
// the alias; any other project name is taken literally.
func (s *Service) resolveSpace(ctx context.Context, scope Scope) (Scope, error) {
	scope = spaceScope(scope)
	alias, ok := strings.CutPrefix(scope.ProjectID, "@")
	if !ok {
		return scope, nil
	}
	if !spaceAliasPattern.MatchString(alias) {
		return Scope{}, ErrInvalid
	}
	store, ok := s.Repo.(spaceStore)
	if !ok {
		return Scope{}, ErrUnavailable
	}
	owners, err := store.SpaceAliasOwners(ctx, scope.WorkspaceID, alias)
	switch {
	case err != nil:
		return Scope{}, err
	case len(owners) == 0:
		return Scope{}, ErrNotFound
	case len(owners) > 1:
		return Scope{}, ErrConflict
	}
	return spaceScope(owners[0].Scope), nil
}

// ListSpaces pages the spaces of the caller's workspace the caller may read, by project id.
func (s *Service) ListSpaces(ctx context.Context, token string, scope Scope, after string, limit int) (SpacePage, error) {
	if limit < 1 || limit > spaceListMax {
		limit = spaceListMax
	}
	if _, err := s.authorize(ctx, token, "read:memories", spaceScope(scope), "", ""); err != nil {
		return SpacePage{}, err
	}
	store, ok := s.Repo.(spaceStore)
	if !ok {
		return SpacePage{}, ErrUnavailable
	}
	rows, err := store.SpaceCounts(ctx, scope.WorkspaceID, after, spaceListed, limit+1)
	if err != nil {
		return SpacePage{}, err
	}
	counts, order, spans := map[string]map[string]int64{}, []string{}, map[string][2]time.Time{}
	for _, row := range rows {
		if counts[row.ProjectID] == nil {
			counts[row.ProjectID] = map[string]int64{}
			order = append(order, row.ProjectID)
		}
		spans[row.ProjectID] = widenSpan(spans[row.ProjectID], row.First, row.Last)
		if row.Collection != colSpaceConfigs {
			counts[row.ProjectID][row.Collection] = row.Count
		}
	}
	page := SpacePage{Items: []SpaceView{}}
	if len(order) > limit {
		order, page.Next = order[:limit], order[limit-1]
	}
	for _, project := range order {
		// Listed ids are literal projects: a project named "@x" is not the alias x.
		view, err := s.getSpaceConfig(ctx, token, Scope{WorkspaceID: scope.WorkspaceID, ProjectID: project})
		if errors.Is(err, ErrDenied) {
			continue
		}
		if err != nil {
			return SpacePage{}, err
		}
		view.Counts = counts[project]
		if span := spans[project]; !span[0].IsZero() {
			view.Created, view.LastActivity = &span[0], &span[1]
		}
		page.Items = append(page.Items, view)
	}
	return page, nil
}

// widenSpan grows [first, last] to take in another row's times; zero times are left out.
func widenSpan(span [2]time.Time, first, last time.Time) [2]time.Time {
	if !first.IsZero() && (span[0].IsZero() || first.Before(span[0])) {
		span[0] = first
	}
	if last.After(span[1]) {
		span[1] = last
	}
	return span
}

func (s *Service) GetSpaceConfig(ctx context.Context, token string, scope Scope) (SpaceView, error) {
	scope, err := s.resolveSpace(ctx, scope)
	if err != nil {
		return SpaceView{}, err
	}
	return s.getSpaceConfig(ctx, token, scope)
}

func (s *Service) getSpaceConfig(ctx context.Context, token string, scope Scope) (SpaceView, error) {
	d, err := s.authorize(ctx, token, "read:"+colSpaceConfigs, scope, spaceConfigID, "")
	if err != nil {
		return SpaceView{}, err
	}
	rec, err := spaceConfigDoc(ctx, s.Repo, scope)
	view, err := spaceView(scope, rec, err)
	view.Config = shownSpaceConfig(view.Config, d.Role)
	return view, err
}

func spaceView(scope Scope, rec Record, err error) (SpaceView, error) {
	view := SpaceView{WorkspaceID: scope.WorkspaceID, ProjectID: scope.ProjectID, Config: defaultSpaceConfig()}
	if errors.Is(err, ErrNotFound) {
		return view, nil
	}
	if err != nil {
		return SpaceView{}, err
	}
	if rec.SpaceConfig == nil {
		return SpaceView{}, ErrUnavailable
	}
	view.Revision, view.Config = rec.Revision, *rec.SpaceConfig
	return view, nil
}

// PutSpaceConfig replaces (replace) or patches the settings; human principals only.
func (s *Service) PutSpaceConfig(ctx context.Context, token string, scope Scope, in SpaceConfigInput, replace bool) (SpaceView, error) {
	scope, err := s.resolveSpace(ctx, scope)
	if err != nil {
		return SpaceView{}, err
	}
	d, err := s.mergeHuman(ctx, token, "write:"+colSpaceConfigs, scope, spaceConfigID)
	if err != nil {
		return SpaceView{}, err
	}
	out, err := s.changeSpaceConfig(ctx, scope, d, in.ExpectedRevision, func(c *SpaceConfig) error {
		if err := applySpaceConfig(c, in, replace); err != nil {
			return err
		}
		return s.checkSpaceLanes(*c, in)
	})
	if err == nil && out.Revision == 1 {
		s.autoApplySpaceTemplate(ctx, token, d, scope, true)
	}
	if err == nil {
		s.scheduleDerive(ctx, scope) // the consolidation schedule or a mental-model default may have changed
	}
	return out, err
}

func applySpaceConfig(c *SpaceConfig, in SpaceConfigInput, replace bool) error {
	if replace {
		aliases, encryption := c.Aliases, c.Encryption
		*c = defaultSpaceConfig()
		c.Aliases, c.Encryption = aliases, encryption
	}
	set := func(dst *string, v *string) {
		if v != nil {
			*dst = strings.TrimSpace(*v)
		}
	}
	set(&c.DisplayName, in.DisplayName)
	set(&c.DefaultReach, in.DefaultReach)
	set(&c.ConsolidationSchedule, in.ConsolidationSchedule)
	set(&c.Notes, in.Notes)
	set(&c.ReflectMission, in.ReflectMission)
	set(&c.Encryption, in.Encryption)
	if in.ReflectDisposition != nil {
		c.ReflectDisposition = in.ReflectDisposition
		if *in.ReflectDisposition == (ReflectDisposition{}) {
			c.ReflectDisposition = nil
		}
	}
	if in.ExtractionEnabled != nil {
		c.ExtractionEnabled = *in.ExtractionEnabled
	}
	c.RerankEnabled = false
	applySpaceSettingsInput(c, in)
	return validSpaceConfig(*c)
}

func validSpaceConfig(c SpaceConfig) error {
	if len(c.DisplayName) > 256 || len(c.Notes) > 4000 || len(c.Aliases) > spaceAliasMax ||
		!slices.Contains([]string{"", ReachPersonal, ReachGeneral, ReachProject}, c.DefaultReach) || !slices.Contains(spaceSchedules, c.ConsolidationSchedule) ||
		utf8.RuneCountInString(c.ReflectMission) > reflectMissionMax || !utf8.ValidString(c.ReflectMission) || !c.ReflectDisposition.valid() {
		return ErrInvalid
	}
	if containsSecret(c.DisplayName) || containsSecret(c.Notes) || containsSecret(c.ReflectMission) {
		return ErrSecretDetected
	}
	if err := validSpaceEncryption(c.Encryption); err != nil {
		return err
	}
	return validSpaceSettings(c)
}

// spaceConfigDoc reads a space's settings row: its own scoped id, or the legacy
// shared id a space saved before settings were keyed per space.
func spaceConfigDoc(ctx context.Context, repo interface {
	Get(context.Context, string, Scope, string) (Record, error)
}, scope Scope) (Record, error) {
	return scopedSingletonDoc(ctx, repo, colSpaceConfigs, spaceConfigID, scope)
}

// changeSpaceConfig applies change to the stored (or default) config under a revision check.
func (s *Service) changeSpaceConfig(ctx context.Context, scope Scope, d Decision, expected int64, change func(*SpaceConfig) error) (SpaceView, error) {
	var out Record
	err := s.Repo.Transaction(ctx, func(ctx context.Context, tx Tx) error {
		rec, err := spaceConfigDoc(ctx, tx, scope)
		fresh := errors.Is(err, ErrNotFound)
		if err != nil && !fresh {
			return err
		}
		now := time.Now().UTC()
		config := defaultSpaceConfig()
		if !fresh && rec.SpaceConfig != nil {
			config = *rec.SpaceConfig
			config.Aliases = slices.Clone(config.Aliases)
		}
		before := config.Encryption
		if err = change(&config); err != nil {
			return err // a wrong value is reported before a stale revision: fixing it comes first
		}
		if expected >= 0 && rec.Revision != expected {
			return ErrConflict
		}
		if err = changeSpaceEncryption(ctx, tx, scope, before, config.Encryption); err != nil {
			return err
		}
		if fresh {
			rec = Record{ID: scopedSingletonID(spaceConfigID, scope), Scope: scope, Kind: "space_config", Status: statusActive, CreatedAt: now, CreatedBy: d.PrincipalID, CreatedByType: d.Role}
		}
		rec.SpaceConfig, rec.UpdatedAt, rec.Revision = &config, now, rec.Revision+1
		if fresh {
			err = tx.Insert(ctx, colSpaceConfigs, rec)
		} else {
			err = tx.Replace(ctx, colSpaceConfigs, rec, rec.Revision-1)
		}
		if err != nil {
			return err
		}
		out = rec
		return audit(ctx, tx, scope, d.PrincipalID, "write:"+colSpaceConfigs, spaceConfigID)
	})
	return spaceView(scope, out, err)
}

// aliasFree refuses an alias that is an alias or the project id of another space of the caller: "@x" and "x" would
// lead to two different spaces.
func (s *Service) aliasFree(ctx context.Context, scope Scope, alias string) error {
	store, ok := s.Repo.(spaceStore)
	if !ok {
		return ErrUnavailable
	}
	owners, err := store.SpaceAliasOwners(ctx, scope.WorkspaceID, alias)
	if err != nil {
		return err
	}
	if slices.ContainsFunc(owners, func(r Record) bool { return spaceScope(r.Scope) != scope }) {
		return reasonError{ErrHandleTaken, "alias: another space has it as an alias"}
	}
	if alias == scope.ProjectID {
		return nil
	}
	levels, err := store.SpaceSubScopes(ctx, Scope{WorkspaceID: scope.WorkspaceID, ProjectID: alias}, spaceListed, 1)
	if err == nil && len(levels) > 0 {
		err = reasonError{ErrHandleTaken, "alias: another space has it as its project id"}
	}
	return err
}

// SetSpaceAlias adds (add) or removes an alias; an alias names one space per workspace. Adding one the space already
// carries moves it to the end, also one from before that rule: the app makes another alias the first that way.
func (s *Service) SetSpaceAlias(ctx context.Context, token string, scope Scope, alias string, add bool) (SpaceView, error) {
	scope, err := s.resolveSpace(ctx, scope)
	if err != nil {
		return SpaceView{}, err
	}
	if !spaceAliasPattern.MatchString(alias) {
		return SpaceView{}, ErrInvalid
	}
	d, err := s.mergeHuman(ctx, token, "write:"+colSpaceConfigs, scope, spaceConfigID)
	if err != nil {
		return SpaceView{}, err
	}
	rec, err := spaceConfigDoc(ctx, s.Repo, scope)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return SpaceView{}, err
	}
	var aliases []string
	if rec.SpaceConfig != nil {
		aliases = rec.SpaceConfig.Aliases
	}
	at, end := slices.Index(aliases, alias), len(aliases)-1
	if !add && at < 0 || add && at >= 0 && at == end {
		return spaceView(scope, rec, err) // nothing to change: the space as it is stored, with its revision
	}
	if add && at < 0 {
		if err = s.aliasFree(ctx, scope, alias); err != nil {
			return SpaceView{}, err
		}
	}
	return s.changeSpaceConfig(ctx, scope, d, -1, func(c *SpaceConfig) error {
		c.Aliases = slices.DeleteFunc(c.Aliases, func(a string) bool { return a == alias })
		if add {
			c.Aliases = append(c.Aliases, alias)
		}
		return validSpaceConfig(*c)
	})
}

// spaceRecordInactive: expired, or an agent's proposal, which is not a definition a person made.
func spaceRecordInactive(col string, r Record, now time.Time) bool {
	return r.ExpiresAt != nil && !r.ExpiresAt.After(now) || spaceDefinitionCollection(col) && r.Status == obsProposed
}

// spaceRecordSkip says why a stored record stays out of a bundle ("" = it goes in).
func spaceRecordSkip(col string, r Record, now time.Time) string {
	if r.ContentErased || r.PrivacyQuarantined || r.PrivacyDeletion != nil || r.Removal != nil {
		return "erased"
	}
	transferable := transferableContent(r.Sensitivity, recordContent(r))
	if spaceDefinitionCollection(col) && r.Sensitivity == "" {
		// Definitions carry no sensitivity label; a person wrote them and secrets were refused then.
		transferable = (r.Directive != nil || r.MentalModel != nil) && safeTransfer(structuredText([]any{r.Text, r.Directive, mentalModelDefinition(r)}))
	}
	if r.Sensitivity == "private" || !transferable {
		return "privacy_excluded"
	}
	if spaceRecordInactive(col, r, now) {
		return "inactive"
	}
	switch col {
	case colMemories: // one held in a conflict waits for the person, as a candidate does
		if r.Status != "approved" && r.Status != statusActive && r.Status != "conflicted" {
			return "inactive"
		}
	case "memory_candidates":
		if r.Status != "candidate" && r.Status != "conflicted" {
			return "inactive"
		}
	default:
		if slices.Contains([]string{"rejected", "expired", "superseded"}, r.Status) {
			return "inactive"
		}
	}
	return ""
}

func spaceSections(in SpaceExportInput) []string {
	switch {
	case in.Template:
		return append([]string{spaceSectionConfig}, spaceDefinitions...)
	case len(in.Include) > 0:
		return in.Include
	}
	parts := in.Parts
	if len(parts) == 0 {
		parts = []string{spaceSectionConfig, "data"}
	}
	out := []string{}
	for _, p := range spaceParts { // fixed order whatever the request's order
		if !slices.Contains(parts, p) {
			continue
		}
		switch p {
		case "data":
			out = append(out, spaceData...)
		case "history":
			out = append(out, spaceHistory...)
		default:
			out = append(out, p)
		}
	}
	return out
}

func validSpaceInclude(include []string) bool {
	if len(include) > 32 {
		return false
	}
	for i, name := range include {
		if !validRunLabel(name, 64) || slices.Contains(include[:i], name) {
			return false
		}
	}
	return true
}

func validSpaceExport(in SpaceExportInput) bool {
	if !validSpaceInclude(in.Include) || len(in.Parts) > 0 && (len(in.Include) > 0 || in.Template) || !validDocumentPick(in) {
		return false
	}
	for i, p := range in.Parts {
		if !slices.Contains(spaceParts, p) || slices.Contains(in.Parts[:i], p) {
			return false
		}
	}
	return true
}

// ExportSpace starts an export job of one space.
func (s *Service) ExportSpace(ctx context.Context, token string, scope Scope, in SpaceExportInput) (SpaceJobView, error) {
	scope, err := s.resolveSpace(ctx, scope)
	if err != nil {
		return SpaceJobView{}, err
	}
	if !validSpaceExport(in) {
		return SpaceJobView{}, ErrInvalid
	}
	d, err := s.authorizeSpaceExport(ctx, token, scope, "")
	if err != nil {
		return SpaceJobView{}, err
	}
	job := SpaceJob{Kind: spaceJobExport, Include: in.Include, Parts: in.Parts, Template: in.Template, DocumentIDs: in.DocumentIDs, BundleID: "sb_" + ID()}
	// The job counts what the bundle holds now; the download streams it fresh.
	return s.startSpaceJob(ctx, scope, d, job, func(ctx context.Context, job *SpaceJob, _ func(context.Context) error) error {
		manifest, err := s.writeSpaceBundle(ctx, token, d, scope, in, job.BundleID, time.Now().UTC().Truncate(time.Millisecond), io.Discard)
		job.Manifest = &manifest
		return err
	})
}

// ImportSpace verifies a bundle sent as a string and starts its import into a space; human principals only.
func (s *Service) ImportSpace(ctx context.Context, token string, scope Scope, in SpaceImportInput) (SpaceJobView, error) {
	return s.importSpace(ctx, token, scope, in, nil)
}

// ImportSpaceStream is ImportSpace for a bundle of any size sent as the raw body:
// it is spooled to a temp file and verified before any line is applied.
func (s *Service) ImportSpaceStream(ctx context.Context, token string, scope Scope, in SpaceImportInput, body io.Reader) (SpaceJobView, error) {
	if in.Bundle != "" || in.DefaultTemplate || body == nil {
		return SpaceJobView{}, ErrInvalid
	}
	return s.importSpace(ctx, token, scope, in, body)
}

func (s *Service) importSpace(ctx context.Context, token string, scope Scope, in SpaceImportInput, body io.Reader) (SpaceJobView, error) {
	scope, err := s.resolveSpace(ctx, scope)
	if err != nil {
		return SpaceJobView{}, err
	}
	if !validImportAs(in.ImportAs) || !validDocConflict(in.DocumentConflict) {
		return SpaceJobView{}, ErrInvalid
	}
	d, err := s.mergeHuman(ctx, token, "write:memory_candidates", scope, "")
	if err != nil {
		return SpaceJobView{}, err
	}
	src, err := s.importSource(in, body)
	if err != nil {
		return SpaceJobView{}, err
	}
	manifest, err := s.checkSpaceImport(ctx, scope, in, src)
	if err != nil {
		src.done()
		return SpaceJobView{}, err
	}
	template := manifest.Template || in.AsTemplate
	job := SpaceJob{Kind: spaceJobImport, ImportAs: in.ImportAs, Template: template, BundleID: manifest.BundleID, Manifest: &manifest}
	view, err := s.startSpaceJob(ctx, scope, d, job, func(ctx context.Context, job *SpaceJob, alive func(context.Context) error) error {
		defer src.done()
		imp := &spaceImporter{s: s, token: token, d: d, scope: scope, m: manifest, approved: in.ImportAs == "approved", template: in.AsTemplate, conflict: in.DocumentConflict, alive: alive}
		report, err := s.runSpaceImport(ctx, imp, src.lines())
		job.Report = &report
		return err
	})
	if err != nil {
		src.done()
	}
	return view, err
}

func (s *Service) importSource(in SpaceImportInput, body io.Reader) (spaceSource, error) {
	switch {
	case body != nil:
		return spoolSpaceBundle(body)
	case !in.DefaultTemplate:
		return stringSpaceSource(in.Bundle), nil
	case s.SpaceTemplate == nil:
		return spaceSource{}, ErrNotFound
	case in.Bundle != "":
		return spaceSource{}, ErrInvalid
	}
	return stringSpaceSource(s.SpaceTemplate.Bundle), nil
}

// checkSpaceImport verifies the whole bundle before the job starts. A template
// (or a bundle taken as one) sets up a new space: it goes only into a space
// without stored settings, so applying it twice cannot duplicate its definitions.
func (s *Service) checkSpaceImport(ctx context.Context, scope Scope, in SpaceImportInput, src spaceSource) (SpaceManifest, error) {
	manifest, err := src.verify()
	if err != nil || !manifest.Template && !in.AsTemplate {
		return manifest, err
	}
	_, err = spaceConfigDoc(ctx, s.Repo, scope)
	if err == nil {
		return SpaceManifest{}, ErrConflict
	}
	if !errors.Is(err, ErrNotFound) {
		return SpaceManifest{}, err
	}
	return manifest, nil
}

// CloneSpace copies one space into another (export then import, inside the server).
// Copies arrive as candidates; approved stays approved only for a human caller who asks.
// The administrator of the space may also copy it to a project name nobody uses.
func (s *Service) CloneSpace(ctx context.Context, token string, scope Scope, in SpaceCloneInput) (SpaceJobView, error) {
	scope, err := s.resolveSpace(ctx, scope)
	if err != nil {
		return SpaceJobView{}, err
	}
	export := SpaceExportInput{Include: in.Include, Parts: in.Parts}
	if !validScope(in.Target) || !validSpaceExport(export) || !validImportAs(in.ImportAs) {
		return SpaceJobView{}, ErrInvalid
	}
	target, err := s.resolveSpace(ctx, in.Target)
	if err != nil {
		return SpaceJobView{}, err
	}
	if target == scope {
		return SpaceJobView{}, ErrInvalid
	}
	d, err := s.authorize(ctx, token, "read:memories", scope, "", "")
	if err != nil {
		return SpaceJobView{}, err
	}
	td, err := s.authorize(ctx, token, "write:memory_candidates", target, "", "")
	fresh := errors.Is(err, ErrDenied)
	if fresh {
		td, err = d, s.freeSpaceName(ctx, scope, target)
	}
	if err != nil {
		return SpaceJobView{}, err
	}
	approved := in.ImportAs == "approved"
	history := slices.Contains(spaceSections(export), colLLMRequests) || slices.Contains(spaceSections(export), "audit_events")
	if (approved || history) && (d.Role != roleHuman || td.Role != roleHuman) {
		return SpaceJobView{}, ErrDenied
	}
	job := SpaceJob{Kind: spaceJobClone, Include: in.Include, Parts: in.Parts, ImportAs: in.ImportAs, Target: &target, NewTarget: fresh, BundleID: "sb_" + ID()}
	// Lines go straight from the source pages into the target: no bundle is built or held.
	return s.startSpaceJob(ctx, scope, d, job, func(ctx context.Context, job *SpaceJob, alive func(context.Context) error) error {
		now := time.Now().UTC().Truncate(time.Millisecond)
		// Read everything once before the first write: a space that cannot be read leaves no half copy behind.
		check := s.newSpaceReader(token, d, scope, nil, now)
		check.dry = true
		if _, _, err := check.lines(ctx, spaceSections(export), func(spaceBundleLine) error { return nil }); err != nil {
			return err
		}
		if fresh {
			var err error
			if td, err = s.openSpace(ctx, token, d, scope, target); err != nil {
				return err
			}
		}
		r := s.newSpaceReader(token, d, scope, nil, now)
		manifest := SpaceManifest{Format: spaceBundleFormat, FormatVersion: spaceBundleVersion, BundleID: job.BundleID, Source: scope, ExportedBy: d.PrincipalID, Covers: r.covers(ctx), CreatedAt: now}
		imp := &spaceImporter{s: s, token: token, d: td, scope: target, m: manifest, approved: approved, history: true, alive: alive}
		report, err := s.runSpaceImport(ctx, imp, func(yield func(spaceBundleLine) error) error {
			var err error
			manifest.Sections, manifest.Skipped, err = r.lines(ctx, spaceSections(export), yield)
			return err
		})
		job.Manifest, job.Report = &manifest, &report
		return err
	})
}

// spaceNameStore is the store that can start a space under a project name nobody has a grant for (space_rename_postgres.go).
type spaceNameStore interface {
	SpaceNameFree(ctx context.Context, source, target Scope) (bool, error)
	OpenSpace(ctx context.Context, source, target Scope) error
}

// freeSpaceName is nil when the caller administers source and nobody uses or used the name of target.
func (s *Service) freeSpaceName(ctx context.Context, source, target Scope) error {
	store, ok := s.Repo.(spaceNameStore)
	if !ok {
		return ErrDenied
	}
	free, err := store.SpaceNameFree(ctx, source, target)
	if err == nil && !free {
		err = ErrHandleTaken
	}
	return err
}

// openSpace starts target for a copy of source and returns the caller's grant there.
func (s *Service) openSpace(ctx context.Context, token string, d Decision, source, target Scope) (Decision, error) {
	err := s.Repo.Transaction(ctx, func(ctx context.Context, tx Tx) error {
		store, ok := tx.(spaceNameStore)
		if !ok {
			return ErrUnavailable
		}
		if err := store.OpenSpace(ctx, source, target); err != nil {
			return err
		}
		return audit(ctx, tx, target, d.PrincipalID, "open:space", source.ProjectID)
	})
	if err != nil {
		return Decision{}, err
	}
	return s.authorize(ctx, token, "write:memory_candidates", target, "", "")
}

// startSpaceJob stores a queued job and runs it in the background with the caller's request values. alive ends with
// ErrNotFound when the job's row is gone, which only the deletion of its space does.
func (s *Service) startSpaceJob(ctx context.Context, scope Scope, d Decision, job SpaceJob, run func(ctx context.Context, job *SpaceJob, alive func(context.Context) error) error) (SpaceJobView, error) {
	now := time.Now().UTC()
	job.State = "queued"
	rec := Record{ID: "spj_" + ID(), Scope: scope, Kind: job.Kind, Status: JobStatusDone, Revision: 1, CreatedAt: now, UpdatedAt: now, CreatedBy: d.PrincipalID, CreatedByType: d.Role, SpaceJob: &job}
	err := s.Repo.Transaction(ctx, func(ctx context.Context, tx Tx) error {
		if err := tx.Insert(ctx, colJobs, rec); err != nil {
			return err
		}
		return audit(ctx, tx, scope, d.PrincipalID, "start:"+job.Kind, rec.ID)
	})
	if err != nil {
		return SpaceJobView{}, err
	}
	go func() {
		runCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), spaceJobTimeout)
		defer cancel()
		result := job
		err := run(runCtx, &result, func(ctx context.Context) error {
			_, err := s.Repo.Get(ctx, colJobs, scope, rec.ID)
			return err
		})
		finished := time.Now().UTC()
		result.State, result.FinishedAt = "done", &finished
		if err != nil {
			result.State, result.Error, result.Bundle = "failed", captureErrorCode(err), ""
		}
		// The time for the work may be up; how far it got is still written down.
		endCtx, done := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
		defer done()
		_ = s.Repo.Transaction(endCtx, func(ctx context.Context, tx Tx) error {
			cur, err := tx.Get(ctx, colJobs, scope, rec.ID)
			if err != nil {
				return err
			}
			cur.SpaceJob, cur.UpdatedAt, cur.Revision = &result, finished, cur.Revision+1
			return tx.Replace(ctx, colJobs, cur, cur.Revision-1)
		})
	}()
	return SpaceJobView{ID: rec.ID, WorkspaceID: scope.WorkspaceID, ProjectID: scope.ProjectID, SpaceJob: job}, nil
}

// authorizeSpaceExport is the read of a space whose content leaves the server.
func (s *Service) authorizeSpaceExport(ctx context.Context, token string, scope Scope, id string) (Decision, error) {
	d, err := s.authorizeAt(ctx, token, "read:memories", scope, id, "", spaceExportDestination)
	if err != nil {
		return Decision{}, err
	}
	if !d.ExternalTransfer || !d.ContentSafe {
		return Decision{}, ErrDenied
	}
	return d, nil
}

func (s *Service) spaceJob(ctx context.Context, token string, scope Scope, id string) (Record, error) {
	scope, err := s.resolveSpace(ctx, scope)
	if err != nil {
		return Record{}, err
	}
	if _, err = s.authorize(ctx, token, "read:memories", scope, id, ""); err != nil {
		return Record{}, err
	}
	rec, err := s.Repo.Get(ctx, colJobs, scope, id)
	if err != nil {
		return Record{}, err
	}
	if rec.SpaceJob == nil || !strings.HasPrefix(rec.Kind, "space_") {
		return Record{}, ErrNotFound
	}
	return rec, nil
}

func (s *Service) GetSpaceJob(ctx context.Context, token string, scope Scope, id string) (SpaceJobView, error) {
	rec, err := s.spaceJob(ctx, token, scope, id)
	if err != nil {
		return SpaceJobView{}, err
	}
	view := SpaceJobView{ID: rec.ID, WorkspaceID: rec.Scope.WorkspaceID, ProjectID: rec.Scope.ProjectID, SpaceJob: *rec.SpaceJob}
	// Jobs run in-process: one still queued past its timeout died with a restart.
	if view.State == "queued" && time.Since(rec.CreatedAt) > spaceJobTimeout+time.Minute {
		view.State, view.Error = "failed", "interrupted"
	}
	return view, nil
}

// DownloadSpaceExport checks a finished export and returns the writer that
// streams its bundle, read fresh from the store with the caller's role: a record
// erased, made private or retired since the export is simply not in it.
func (s *Service) DownloadSpaceExport(ctx context.Context, token string, scope Scope, id string) (func(io.Writer) error, error) {
	rec, err := s.spaceJob(ctx, token, scope, id)
	if err != nil {
		return nil, err
	}
	job := rec.SpaceJob
	if rec.Kind != spaceJobExport || job.State != "done" || job.Manifest == nil {
		return nil, ErrNotFound
	}
	if job.Bundle != "" {
		s.dropSpaceBundle(ctx, rec)
	}
	if time.Since(rec.CreatedAt) > spaceExportTTL {
		return nil, ErrNotFound
	}
	d, err := s.authorizeSpaceExport(ctx, token, rec.Scope, id)
	if err != nil {
		return nil, err
	}
	in := SpaceExportInput{Include: job.Include, Parts: job.Parts, Template: job.Template, DocumentIDs: job.DocumentIDs}
	return func(w io.Writer) error {
		_, err := s.writeSpaceBundle(ctx, token, d, rec.Scope, in, job.BundleID, job.Manifest.CreatedAt, w)
		return err
	}, nil
}

// dropSpaceBundle clears the bundle an older export kept on its job row, so
// erased or retired text does not stay at rest there. Best effort: a caller who
// may only read cannot write.
// Bundles nobody downloads again are cleared by RepairSpace (memoryd --space-repair).
func (s *Service) dropSpaceBundle(ctx context.Context, rec Record) {
	_ = s.Repo.Transaction(ctx, func(ctx context.Context, tx Tx) error {
		cur, err := tx.Get(ctx, colJobs, rec.Scope, rec.ID)
		if err != nil || cur.SpaceJob == nil {
			return err
		}
		job := *cur.SpaceJob
		job.Bundle = ""
		cur.SpaceJob, cur.UpdatedAt, cur.Revision = &job, time.Now().UTC(), cur.Revision+1
		return tx.Replace(ctx, colJobs, cur, cur.Revision-1)
	})
}

// restoredKind is the kind a record of a bundle gets here.
func restoredKind(kind string) string {
	if !slices.Contains(captureKinds, kind) {
		return "semantic"
	}
	return kind
}

// spaceClaim keeps the provenance: the bundle id rides on the capture event and
// source, the original collection and id in the candidate's summary.
func spaceClaim(m SpaceManifest, section string, r SpaceBundleRecord) CaptureClaim {
	bundleID, kind := m.BundleID, restoredKind(r.Kind)
	subject := "import"
	if len(r.Keywords) > 0 && validRunLabel(r.Keywords[0], 128) {
		subject = r.Keywords[0]
	}
	c := CaptureClaim{Subject: subject, Text: r.Text, Kind: kind, Basis: "inferred", MemoryContext: copyMemoryContext(r.MemoryContext),
		Reason: cutUTF8("space bundle "+bundleID+" original "+section+"/"+r.ID, 500), restored: true}
	// A memory with no time of its own began when it was made, so that is the time it keeps.
	from := r.EffectiveAt
	if from == nil && !r.CreatedAt.IsZero() {
		from = &r.CreatedAt
	}
	if from != nil && storableTime(*from) && (r.ExpiresAt == nil || r.ExpiresAt.After(*from) && storableTime(*r.ExpiresAt)) {
		c.effectiveAt, c.expiresAt = from, r.ExpiresAt
	}
	// The text of a memory names no day of the export, so only an older bundle, which has no date, is read for one.
	if c.dated = m.FormatVersion > spaceBundleVersionV2; c.dated && validOccurred(r.Occurred, time.Now()) {
		c.occurred = r.Occurred
	}
	if c.MemoryContext != nil && !validCaptureClaim(c) {
		// A bundle proves nobody's words, so where and when the memory applies stays, as an inference.
		if c.MemoryContext.EvidenceKind = "inference"; !validCaptureClaim(c) {
			c.MemoryContext = nil
		}
	}
	// The person's own labels, entities and keywords move too; the system's tags are made again here.
	// A label this server would refuse is left behind rather than failing the memory.
	for _, label := range []func(*CaptureClaim){
		func(l *CaptureClaim) { l.Tags, l.Metadata = spaceClaimLabels(r.Tags) },
		func(l *CaptureClaim) {
			if i := slices.IndexFunc(r.Tags, func(t string) bool { return strings.HasPrefix(t, "repo:") }); i >= 0 {
				l.Repo = strings.TrimPrefix(r.Tags[i], "repo:")
			}
		},
		func(l *CaptureClaim) { l.Entities = r.Entities },
		func(l *CaptureClaim) { l.Keywords = r.Keywords[:min(len(r.Keywords), 20)] },
	} {
		labelled := c
		if label(&labelled); validCaptureClaim(labelled) {
			c = labelled
		}
	}
	return c
}

// spaceClaimLabels splits exported tags back into plain tags and "meta:key=value" metadata.
func spaceClaimLabels(tags []string) ([]string, map[string]string) {
	var plain []string
	meta := map[string]string{}
	for _, t := range tags {
		if k, v, ok := strings.Cut(strings.TrimPrefix(t, "meta:"), "="); ok && strings.HasPrefix(t, "meta:") {
			meta[k] = v
		} else if !strings.Contains(t, ":") {
			plain = append(plain, t)
		}
	}
	return plain, meta
}

func (s *Service) importSpaceChunk(ctx context.Context, token string, scope Scope, m SpaceManifest, n int, claims []CaptureClaim, origin []bool, approved bool, report *SpaceReport) error {
	at := m.CreatedAt.UTC().Truncate(time.Millisecond)
	if at.After(time.Now()) || at.IsZero() {
		at = time.Now().UTC().Truncate(time.Millisecond)
	}
	gen := spaceGenerator
	out, err := s.Capture(ctx, token, CaptureInput{Scope: scope, Claims: claims, Generator: &gen, noReceipt: true,
		Event: CaptureEvent{ID: "space-import:" + m.BundleID + ":" + strconv.Itoa(n), Type: "backfill", OriginProduct: "space_import", SessionID: m.BundleID, OccurredAt: &at}})
	if err != nil {
		return err
	}
	for i, item := range out.Items {
		switch item.Status {
		case "candidate":
			report.Imported++
			report.Candidates++
			if approved && origin[i] && item.Reason == "review_required" {
				s.approveImported(ctx, token, scope, item.CandidateID, report)
			}
		case "accepted": // the server settled it on arrival, so it is a memory already
			report.Imported++
			report.Approved++
		case "merged":
			report.Merged++
			if approved && origin[i] && item.CandidateID != "" { // an import that stopped before its approvals
				s.approveImported(ctx, token, scope, item.CandidateID, report)
			}
		default:
			report.Rejected++
			report.RejectedReasons = countSpaceSkip(report.RejectedReasons, colMemories, item.Reason, 1)
		}
	}
	return nil
}

// approveImported is the person's own approval, through the candidate review path. A candidate that is decided already,
// or that a person has to look at first, stays as it is.
func (s *Service) approveImported(ctx context.Context, token string, scope Scope, id string, report *SpaceReport) {
	cand, err := s.Repo.Get(ctx, "memory_candidates", scope, id)
	if err == nil && (cand.Status != "candidate" || slices.Contains(cand.Tags, instructionLikeTag)) {
		return
	}
	if err == nil {
		_, err = s.ReviewCandidate(ctx, token, id, CandidateReviewInput{Scope: scope, ExpectedRevision: cand.Revision, Action: "approve", counted: countedImported})
	}
	if err != nil {
		report.ApprovalFailed++
		return
	}
	report.Approved++
}

// importSpaceConfig sets a bundle's settings only on a space that has none; aliases stay with their source space.
func (s *Service) importSpaceConfig(ctx context.Context, d Decision, scope Scope, c SpaceConfig) string {
	if d.Role != roleHuman {
		return "skipped_not_human"
	}
	c.Aliases, c.Encryption = []string{}, "" // encryption is a person's choice for this space, never a bundle's
	if validSpaceConfig(c) != nil {
		return "invalid"
	}
	if _, err := s.changeSpaceConfig(ctx, scope, d, 0, func(dst *SpaceConfig) error { *dst = c; return nil }); err != nil {
		return "kept_existing"
	}
	return "applied"
}

// addDefinition hands a definition to its own collection's create path and rules. One the space
// already has is left as it is. A directive binds every agent, so it arrives switched off until a
// person turns it on here; only import_as=approved, a person's own request, keeps an active one active.
func (imp *spaceImporter) addDefinition(ctx context.Context, at Scope, line spaceBundleLine) {
	s, r, report := imp.s, line.Record, &imp.report
	// Both are human-written: an agent importer would only turn them into its own proposals.
	err, added := ErrInvalid, &report.Directives
	switch {
	case imp.d.Role != roleHuman:
		err = ErrDenied
	case line.Section == colDirectives && r.Directive != nil:
		if err = imp.newDefinition(ctx, imp.scope, line.Section, r.Directive.Title, r.Text); err != nil {
			break
		}
		active := imp.approved && r.Status == statusActive
		_, err = s.CreateDirective(ctx, imp.token, DirectiveInput{Scope: imp.scope, Title: r.Directive.Title, Rule: r.Text,
			Priority: r.Directive.Priority, AppliesTo: r.Directive.AppliesTo, Active: &active, Tags: r.Tags})
	case line.Section == colMentalModels && r.MentalModel != nil:
		added = &report.MentalModels
		if err = imp.newDefinition(ctx, at, line.Section, r.MentalModel.Title, r.MentalModel.Query); err != nil {
			break
		}
		in := *r.MentalModel
		in.Scope, in.ExpectedRevision = at, 0
		_, err = s.CreateMentalModel(ctx, imp.token, in)
	}
	switch {
	case errors.Is(err, errSpaceDefinitionExists):
		report.Merged++
	case err != nil:
		report.skip(line.Section, captureErrorCode(err), 1)
	default:
		report.Imported++
		*added++
	}
}

var errSpaceDefinitionExists = errors.New("the space already has this definition")

// newDefinition answers errSpaceDefinitionExists when the level holds a definition of this title and
// text, whatever its state, priority or refresh is now: those are the person's choices since.
func (imp *spaceImporter) newDefinition(ctx context.Context, level Scope, collection, title, text string) error {
	title, text = strings.TrimSpace(title), strings.TrimSpace(text)
	scope := level
	if collection == colDirectives {
		scope = projectScope(level) // where a rule is kept
	}
	return eachCatalogRecord(ctx, imp.s.Repo, scope, collection, func(r Record) error {
		if d := r.Directive; d != nil && d.Title == title && r.Text == text {
			return errSpaceDefinitionExists
		}
		if m := r.MentalModel; m != nil && m.Title == title && m.Query == text {
			return errSpaceDefinitionExists
		}
		return nil
	})
}

func spaceDefinitionCollection(col string) bool { return slices.Contains(spaceDefinitions, col) }

// mentalModelDefinition is the part of a mental model a bundle carries: no model-written text.
func mentalModelDefinition(r Record) *MentalModelInput {
	if r.MentalModel == nil {
		return nil
	}
	return &MentalModelInput{Title: r.MentalModel.Title, Query: r.MentalModel.Query, Refresh: r.MentalModel.Refresh, Folder: r.MentalModel.Folder}
}

// SpaceRepairReport is what RepairSpace found (preview) or fixed (execute) in one space.
type SpaceRepairReport struct {
	WorkspaceID string `json:"workspace_id"`
	ProjectID   string `json:"project_id"`
	Execute     bool   `json:"execute"`
	// StaleObservations: active or proposed observations whose cited memories are gone or retired.
	StaleObservations int `json:"stale_observations"`
	// LegacyBundles: export job rows still holding bundle text at rest from before streamed bundles.
	LegacyBundles int `json:"legacy_bundles"`
	// ErasedRules: rules copied from a memory that was permanently deleted before the deletion erased them too.
	ErasedRules int `json:"erased_rules"`
}

// RepairSpace is the offline administrator repair of one space's derived state
// (memoryd --space-repair). Preview counts; execute marks orphan observations
// stale through the ordinary sweep, deletes rules whose memory was permanently
// deleted and clears bundle text left on job rows.
// It runs with the server's database credentials, not a principal's token.
func (s *Service) RepairSpace(ctx context.Context, scope Scope, execute bool) (SpaceRepairReport, error) {
	scope = spaceScope(scope)
	out := SpaceRepairReport{WorkspaceID: scope.WorkspaceID, ProjectID: scope.ProjectID, Execute: execute}
	if !validScope(scope) {
		return out, ErrInvalid
	}
	var err error
	if out.StaleObservations, err = s.sweepObservationsAt(ctx, scope, "space-repair", execute); err != nil {
		return out, err
	}
	err = s.Repo.Transaction(s.digestCtx(ctx), func(ctx context.Context, tx Tx) error {
		var e error
		out.ErasedRules, e = eraseOrphanDirectives(ctx, tx, scope, "space-repair", execute)
		return e
	})
	if err != nil {
		return out, err
	}
	err = eachCatalogRecord(ctx, s.Repo, scope, colJobs, func(r Record) error {
		if r.SpaceJob == nil || r.SpaceJob.Bundle == "" {
			return nil
		}
		out.LegacyBundles++
		if execute {
			s.dropSpaceBundle(ctx, r)
		}
		return nil
	})
	return out, err
}
