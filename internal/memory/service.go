package memory

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"golang.org/x/sync/singleflight"
	"math"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

type Service struct {
	// SyncCacheable, when set, says whether a space may be cached on an offline
	// client (GET /v1/sync/pull); nil asks the store, which refuses an encrypted space.
	SyncCacheable func(context.Context, Scope) (bool, error)
	// CaptureRuntimeID identifies the local database targeted by capture clients.
	CaptureRuntimeID   string
	DynamicsLoad       *DynamicsLoadRuntime
	NativeSearchShadow *NativeSearchShadowRuntime
	NativeDynamics     *NativeDynamicsRuntime
	// usageWindows runs one memory-usage scan per scope at a time; the app asks for it up to three times at once.
	usageWindows singleflight.Group
	// skillGitSyncs are the skills repository pushes the webhook queued for the host (skill_gitops.go).
	skillGitSyncs           skillGitQueue
	ModelBudgetPolicy       *ModelBudgetPolicy
	MemoryReviewPolicies    []MemoryReviewPolicy
	SkillAutomationPolicies []SkillAutomationPolicy
	// Public, when set, hardens the listener for the internet (public_mode.go).
	Public *PublicMode
	// GoogleLogin, when set, lets the desktop app trade a Google sign-in for its token
	// (the Google preset of OIDCLogin, POST /v1/auth/google).
	GoogleLogin *OIDCLogin
	// OIDCLogin, when set, signs people in with a generic OpenID Connect provider
	// (/v1/auth/oidc); without it those routes serve GoogleLogin.
	OIDCLogin *OIDCLogin
	// SignInAuditToken and SignInAuditScope are the principal and space person
	// sign-in audit events are written as and to (oidc_http.go).
	SignInAuditToken string
	SignInAuditScope Scope
	// OAuth, when set, is the authorization server for the remote MCP endpoint (oauth_server.go).
	OAuth *OAuthServer
	// Unsplash, when set, searches card background photos for teams and automations.
	Unsplash *Unsplash
	// ReadinessToken binds /readyz's blob-root check to the service principal
	// on Postgres, the same binding startup uses. Empty elsewhere.
	ReadinessToken string
	// WebUIDir, when set, is the built desktop UI served at /app/ to browsers (ARKISM_WEB_UI_DIR).
	WebUIDir string
	// ReflectionToken is the service principal that evaluates failed
	// skill.usage traces and records their lessons. Empty disables it.
	ReflectionToken string
	// ActivationToken is the service principal that makes an instant activation (capture_instant.go)
	// when the capturing caller holds only write access, such as an API key or an OAuth write grant.
	// The server's fixed low-risk rules decide; the caller gains no transition grant. Empty: only a
	// caller that holds the transition grants itself activates instantly.
	ActivationToken string
	// SkillScope is the operator's canonical skill scope, consulted last when
	// validating skill.usage events recorded in another runtime's scope.
	SkillScope Scope
	// SessionArchiveKey is the 32-byte AES-256-GCM key for session-archive
	// chunks. Unset or wrong-length keys make chunk writes and raw reads
	// unavailable. Nothing else uses this key directly; secretMasker derives
	// its per-space mask keys from it by HMAC under a separate label.
	SessionArchiveKey []byte
	// WebhookKey is the 32-byte AES-256-GCM key sealing webhook signing secrets:
	// MEMORY_WEBHOOK_KEY, else DeriveWebhookKey of the session-archive key. Unset:
	// webhooks cannot be created or signed.
	WebhookKey []byte
	// WebhookKeyBefore still opens what the derived key sealed before
	// MEMORY_WEBHOOK_KEY was set. Nothing new is sealed under it.
	WebhookKeyBefore []byte
	// WebhookAllowPrivate lets webhooks reach loopback and private addresses
	// (ARKISM_WEBHOOK_ALLOW_PRIVATE=1, development and tests). Link-local and
	// metadata addresses stay refused.
	WebhookAllowPrivate bool
	// URLAllowPrivate lets URL import fetch loopback and private addresses
	// (ARKISM_URL_ALLOW_PRIVATE=1, development and tests). Link-local and
	// metadata addresses stay refused.
	URLAllowPrivate bool
	// ConnectorKey is the 32-byte AES-256-GCM key sealing connector grants:
	// MEMORY_CONNECTOR_KEY, else DeriveConnectorKey of the session-archive key.
	// Unset: no connector can be connected.
	ConnectorKey []byte
	// ConnectorKeyBefore still opens the grants the derived key sealed before
	// MEMORY_CONNECTOR_KEY was set. Nothing new is sealed under it.
	ConnectorKeyBefore []byte
	// ConnectorApps are the operator's OAuth clients by app (google, notion), from
	// ARKISM_<APP>_CLIENT_ID and ARKISM_<APP>_CLIENT_SECRET.
	ConnectorApps map[string]ConnectorApp
	// ConnectorRedirectURL is the OAuth callback every provider app registers
	// (ARKISM_CONNECTOR_REDIRECT_URL, ending in /v1/connectors/oauth/callback).
	ConnectorRedirectURL string
	// ConnectorSchedule lets the worker run connectors whose schedule is on (MEMORY_CONNECTOR_SYNC=on).
	ConnectorSchedule bool
	// connectorURLs replaces provider URLs in tests (a fake provider server); nil in production.
	connectorURLs   map[string]string
	connectorStates connectorStateHold
	// connectorRuns holds the runs that go on after their request; connectorTimes is shorter in tests.
	connectorRuns  sync.Map
	connectorTimes connectorTimes
	// SessionArchiveNow replaces the service clock in tests so expiry
	// boundaries are exact. Nil means time.Now.
	SessionArchiveNow func() time.Time
	SyntheticHandoff  bool
	BlobDirectory     string
	// BlobObjects, when set, stores blob bytes there instead of in BlobDirectory.
	BlobObjects BlobObjectStore
	// Transcriber, when set, turns uploaded audio into text for memory extraction.
	Transcriber Transcriber
	// Files are the upload limits and the reader order (MEMORY_FILE_*); zero is the defaults.
	Files               FileSettings
	CandidateDailyLimit int
	// CaptureMergeSimilarity is the cosine similarity at or above which a captured
	// claim gets a merge proposal toward the closest approved memory instead of a
	// plain review entry; 0 means defaultCaptureMergeSimilarity.
	CaptureMergeSimilarity float64
	// CaptureGateBudget bounds how long one capture request waits on the embedder for the
	// merge gate; 0 means defaultCaptureGateBudget.
	CaptureGateBudget time.Duration
	Analyzer          SkillAnalyzer
	Drafter           SkillDrafter
	Router            SkillJudge
	// SkillCandidates is how many skills the search hands the judge (1–8); 0 means 8.
	SkillCandidates int
	// ModelPicker picks a model for 라우팅 (Clef-flash); nil sends every task to the fixed or first model.
	ModelPicker ModelPicker
	// Judges and Pickers are the engines 설정 › 역할별 모델 may pick per scope ("clef", "jev", "chat");
	// Router and ModelPicker stay the default (role_models.go).
	Judges  map[string]SkillJudge
	Pickers map[string]ModelPicker
	// ReviewPrescorer is the decision engine the host's AI reviewer may ask before its model (candidate_prescore.go):
	// Cloudflare Clef-flash when CLOUDFLARE_ACCOUNT_ID and CLOUDFLARE_AI_TOKEN are set, else nil.
	ReviewPrescorer *JevJudge
	searchCommits   searchCommitGate
	analysisMu      sync.Mutex
	// ledgerMu serializes capped provider-call reservations in this process (reserveProviderCalls).
	ledgerMu     sync.Mutex
	draftMu      sync.Mutex
	providerKeys providerKeyHold
	// agentToolSecrets holds a new MCP server's keys until the host collects them (agent_tool_secrets.go).
	agentToolSecrets providerKeyHold
	// discordTokens holds typed Discord bot tokens until the host collects them, like providerKeys.
	discordTokens providerKeyHold
	Repo          Repository
	Auth          Authorizer
	Embedder      Embedder
	// EmbedderSelection is how memoryd chose Embedder (configured, none, auto_*), shown by GET /metrics/health.
	EmbedderSelection string
	// Reranker, when set, reorders the fused recall candidates (recall_lanes.go).
	Reranker *TEIReranker
	// RecallGraph adds the relations-graph lane to memory recall.
	RecallGraph bool
	// skillHistories keeps the slow half of the skill use list for a few minutes (skill_usage.go).
	skillHistories skillHistoryHold
	// SpaceTemplate is the default template every space inherits settings from (space_settings.go); nil means none.
	SpaceTemplate *SpaceTemplate
	// RecallNow replaces the clock recall resolves "yesterday" against. Nil means time.Now.
	RecallNow func() time.Time
	CostRates CostRates
	// Wiki, when set, is the model the optional LLM-Wiki jobs call.
	Wiki WikiLLM
	// ModelDailyLimit caps its wiki_ calls (operationCap) per scope and UTC day; 0 keeps the default of 40.
	ModelDailyLimit int
	// ExtractModel is the configured model for file extraction alone, set where Wiki is off.
	ExtractModel WikiLLM
	// DreamModel, when configured, is the model the dream's generative stages call (dream_model.go).
	DreamModel LLMConfig
	// ReflectReread, when set, is the model that copies source lines for a reflect answer (reflect_reread.go).
	ReflectReread WikiLLM
	// ReflectRereadDailyLimit caps those calls per project and day; 0 keeps the default of 1000.
	ReflectRereadDailyLimit int
	// ReflectPassages is how many matched conversation turns a reflect answer is also given, as said; 0 is off.
	ReflectPassages int
	// LLMTraceContent keeps redacted, clipped prompt and answer text in model
	// call traces (llm_requests.go); off stores sizes and hashes only.
	LLMTraceContent bool
	// LLMTraceInclude and LLMTraceExclude limit which operations get an
	// llm_requests row (memoryd: ARKISM_LLM_TRACE_OPERATIONS and
	// ARKISM_LLM_TRACE_EXCLUDE_OPERATIONS); a trailing * matches a prefix.
	// Empty include records every operation; the cost ledger is unaffected.
	LLMTraceInclude, LLMTraceExclude []string
	// Prometheus turns on GET /metrics/prometheus (off: 404).
	Prometheus PrometheusConfig
	// Extensions are an embedding program's own checks and reactions (extensions.go).
	Extensions Extensions
	// ExtData raises the extension data store's per-space limits (ARKISM_EXT_DATA_*); zero keeps the defaults.
	ExtData ExtDataLimits
	// AuditBodies keeps the first 4 KiB of each JSON request body, redacted, on its audit events (ARKISM_AUDIT_BODIES=1).
	AuditBodies bool
	// MCPTools is the server-wide MCP tool allowlist (ARKISM_MCP_TOOLS); empty allows every tool.
	MCPTools []string

	// SignalRankingOff keeps judged outcomes (memory_signal) out of recall ranking (ARKISM_RANK_SIGNAL=off).
	SignalRankingOff bool
	// ReviewClassifier orders pending candidates by likely rejection; nil leaves the queue order alone.
	ReviewClassifier *ReviewClassifier
	reviewScores     reviewScoreCache
}
type CreateInput struct {
	ConversationOrder *ConversationOrder  `json:"conversation_order,omitempty" bson:"conversation_order,omitempty"`
	capture           *captureWrite       // Server-owned; omitted from all JSON/BSON input.
	MemoryContext     *MemoryContext      `json:"memory_context,omitempty" bson:"memory_context,omitempty"`
	ArchiveMessages   []ArchiveMessageRef `json:"archive_messages,omitempty" bson:"archive_messages,omitempty"`
	// Entities: memory candidates only; the names apply when the memory is approved.
	Entities []EntityInput `json:"entities,omitempty"`
	// entityRelations: server-owned, set by capture only (capture_labels.go).
	entityRelations []EntityRelationInput
	// derivedFrom: server-owned, the memories a dream run merged or derived this candidate from.
	derivedFrom []string
	// savedFrom: server-owned, the saved-from label a capture or dream run claims (savedFromFor decides).
	savedFrom []SavedFrom
	// conversation: server-owned, the conversation a capture says it comes from; sources only.
	conversation *SourceConversation
	// anySourceRef reuses a live source with the same text whatever document it was stored for.
	anySourceRef bool

	TrustLevel     string      `json:"trust_level,omitempty"`
	Confidence     *float64    `json:"confidence,omitempty"`
	Tags           []string    `json:"tags,omitempty"`
	Run            *RunDetails `json:"run,omitempty"`
	ToolCall       *ToolCall   `json:"tool_call,omitempty"`
	OriginProduct  string      `json:"origin_product,omitempty" bson:"origin_product,omitempty"`
	SourceRef      string      `json:"source_ref,omitempty" bson:"source_ref,omitempty"`
	SourceEventID  string      `json:"source_event_id,omitempty"`
	TraceID        string      `json:"trace_id,omitempty"`
	CollectedAt    *time.Time  `json:"collected_at,omitempty" bson:"collected_at,omitempty"`
	Generator      *Generator  `json:"generator,omitempty"`
	Generated      bool        `json:"generated,omitempty"`
	IdempotencyKey string      `json:"idempotency_key,omitempty"`
	OnSecret       string      `json:"on_secret,omitempty"`
	Sensitivity    string      `json:"sensitivity,omitempty"`
	Reflection     *Reflection `json:"reflection,omitempty"`
	// Classification is the extractor's risk call; kept on memory candidates only.
	Classification *CandidateClassification `json:"classification,omitempty"`
	Scope          Scope                    `json:"scope"`
	Kind           string                   `json:"kind"`
	Text           string                   `json:"text"`
	Summary        string                   `json:"summary"`
	Keywords       []string                 `json:"keywords"`
	Sources        []SourceRef              `json:"sources"`
	Relations      []Ref                    `json:"relations"`
	EffectiveAt    *time.Time               `json:"effective_at,omitempty"`
	Occurred       *RecallTimeWindow        `json:"occurred,omitempty"`
	ExpiresAt      *time.Time               `json:"expires_at"`
	SkillID        string                   `json:"skill_id"`
	BaseVersion    string                   `json:"base_version"`
	Target         *Ref                     `json:"target"`
	Evaluation     *Evaluation              `json:"evaluation,omitempty"`
	Passed         bool                     `json:"passed"`
}
type ChangeInput struct {
	ScopedTrialEvidence []ScopedTrialEvidence `json:"scoped_trial_evidence,omitempty"`
	TrialID             string                `json:"trial_id,omitempty"`
	TrialEvidence       []Ref                 `json:"trial_evidence,omitempty"`
	Scope               Scope                 `json:"scope"`
	ExpectedRevision    int64                 `json:"expected_revision"`
	Status              string                `json:"status"`
	ValidationID        string                `json:"validation_id"`
	VersionID           string                `json:"version_id"`
	// ReasonCode and Reason say why a person moves a memory to rejected (see Removal).
	ReasonCode string `json:"reason_code,omitempty"`
	Reason     string `json:"reason,omitempty"`
}

func ID() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}
func ContentHash(text string) string {
	h := sha256.Sum256([]byte(text))
	return hex.EncodeToString(h[:])
}
func validScope(s Scope) bool {
	return scopeName(s.WorkspaceID) && scopeName(s.ProjectID) && len(s.UserID) < 256 && len(s.AgentID) < 256
}

// Workspace and project names are plain labels, never path segments.
func scopeName(v string) bool {
	return v != "" && len(v) < 256 && v != "." && v != ".." && !strings.ContainsAny(v, "/\\") && strings.IndexFunc(v, unicode.IsControl) < 0
}
func knownCollection(c string) bool {
	// Session archive and work checkpoint collections are private: only their
	// dedicated endpoints touch them, generic CRUD never does.
	if c == colBlobs || c == colArtifacts || c == colSessionArchives || c == colSessionArchiveChunks ||
		c == colWorkCheckpoints || c == colWorkCheckpointReceipts {
		return false
	}
	for _, v := range Collections {
		if c == v {
			return true
		}
	}
	return false
}
func live(r Record) bool {
	return liveAt(r, time.Now())
}
func liveAt(r Record, now time.Time) bool {
	return !r.PrivacyQuarantined && r.Status == "active" && (r.EffectiveAt == nil || !r.EffectiveAt.After(now)) && (r.ExpiresAt == nil || r.ExpiresAt.After(now))
}
func (s *Service) authorize(ctx context.Context, token, action string, scope Scope, id, content string) (Decision, error) {
	destination := "internal"
	switch action {
	case "search:memories", "search:skill_versions", "search:reflections":
		destination = "external:embedding"
	case "route:skills", "route:models":
		destination = "external:jev"
	case "analyze:skills":
		destination = "external:skill-analysis"
	}
	return s.authorizeAt(ctx, token, action, scope, id, content, destination)
}

// authorizeHost is authorize for what only the person's own host tools do: collect a secret the
// person typed, or report what the host saw and did. Installs register agent tokens with every
// action, so the role decides, not the grant.
func (s *Service) authorizeHost(ctx context.Context, token, action string, scope Scope, id string) (Decision, error) {
	d, err := s.authorize(ctx, token, action, scope, id, "")
	if err != nil {
		return d, err
	}
	if !humanOrService(d.Role) {
		return Decision{}, ErrDenied
	}
	return d, nil
}

// An immutable, request-local constraint; each nested action still needs its
// own authorization. Only callers with an already validated decision bind it.
type requestActorKey struct{}

func bindRequestActor(ctx context.Context, actor Decision) context.Context {
	return context.WithValue(ctx, requestActorKey{}, actor)
}

func (s *Service) authorizeAt(ctx context.Context, token, action string, scope Scope, id, content, destination string) (Decision, error) {

	if s.Auth == nil || token == "" || !validScope(scope) || containsSecret(structuredText(scope)) || containsSecret(id) {
		if s.Auth != nil {
			s.auditDeniedInput(ctx, action, scope, id)
		}
		return Decision{}, ErrDenied
	}
	request := Authorization{Action: action, Scope: scope, ResourceID: id, Content: content, Context: NewContextScope(scope, action, destination)}
	if requestID, ok := ctx.Value(auditRequestKey{}).(string); ok {
		request.Context.RequestID = requestID
	}
	d, e := s.Auth.Authorize(ctx, token, request)
	if errors.Is(e, ErrDenied) {
		// An unknown or revoked token has no principal, so FORCE RLS may refuse
		// its audit row; the denial stays a denial and the write is best effort.
		s.auditDeniedInput(ctx, action, scope, id)
		return Decision{}, e
	}
	if e != nil {
		// A provider failure is recorded without trusting any answer field.
		_ = s.auditDenial(ctx, auditClassPolicyError, request, boundAuditRequestID(ctx), "", "", "", "")
		return Decision{}, ErrUnavailable
	}
	if !d.Allowed || d.PrincipalID == "" || d.Scope != scope {
		if !d.Allowed && verifiedDenial(request, d) {
			if err := s.auditPolicyDenial(ctx, request, d); denialAuditFailed(err) {
				return Decision{}, ErrUnavailable
			}
		} else if !d.Allowed {
			// The provider answered deny but the answer failed verification
			// (mismatched context or malformed fields); keep the fact of the
			// denial while storing none of the unverified answer fields.
			if err := s.auditDenial(ctx, auditClassPolicyInvalid, request, boundAuditRequestID(ctx), "", d.PrincipalID, d.Role, ""); denialAuditFailed(err) {
				return Decision{}, ErrUnavailable
			}
		}
		return Decision{}, ErrDenied
	}
	if !sameRequestActor(ctx, d) {
		s.auditDeniedInput(ctx, action, scope, id)
		return Decision{}, ErrDenied
	}
	if err := s.Extensions.checkTenant(ctx, d, action); err != nil {
		s.auditDeniedInput(ctx, action, scope, id)
		return Decision{}, err
	}
	return d, nil
}

// Row-level security refuses a denial row in a scope the caller cannot write;
// that refusal confirms the denial, so only other storage failures become 503.
func denialAuditFailed(err error) bool {
	var refused rlsRefusal
	var classifierRefused classifierWriteRefusal
	return err != nil && !errors.As(err, &refused) && !errors.As(err, &classifierRefused)
}

func sameRequestActor(ctx context.Context, d Decision) bool {
	match := true
	if actor, ok := ctx.Value(requestActorKey{}).(Decision); ok {
		match = d.PrincipalID == actor.PrincipalID && d.Role == actor.Role && d.Scope == actor.Scope
	}
	if actor, ok := ctx.Value(httpActorKey{}).(*httpActor); ok {
		match = match && !actor.changed.Load() && d.PrincipalID == actor.principal && d.Role == actor.role
		if !match {
			actor.changed.Store(true)
		}
	}
	return match
}
func audit(ctx context.Context, tx Tx, scope Scope, actor, action, id string) error {
	if containsSecret(structuredText(scope)) || containsSecret(actor) || containsSecret(action) || containsSecret(id) {
		return ErrSecretDetected
	}
	recorded, err := auditRecorded(ctx, tx, scope, action)
	if err != nil {
		return err
	}
	if !recorded {
		return nil // an optional event this space switched off
	}
	now, eventID := time.Now().UTC(), ID()
	if err := tx.Insert(ctx, "audit_events", Record{Audit: auditMeta(ctx, "", AuditMetadata{RequestID: auditRequestID(ctx), Decision: "allow"}), ID: eventID, Scope: scope, Kind: action, Status: "active", Revision: 1, CreatedAt: now, UpdatedAt: now, CreatedBy: actor, CreatedByType: auditActorType(ctx, actor), Target: &Ref{ID: id}}); err != nil {
		return err
	}
	noteAuditEvent(ctx, scope, eventID, actor, action)
	return nil
}

// Match the Create source-reference limit; bound even legacy/direct DB inputs.
func sourceMetadata(ctx context.Context, tx Tx, scope Scope, refs []SourceRef) ([]Record, error) {
	if len(refs) == 0 || len(refs) > 64 {
		return nil, invalidf("sources: %d given, need 1 to 64", len(refs))
	}
	return sourceMetadataBatch(ctx, tx, scope, refs)
}

// sourceMetadataBatch is sourceMetadata for the refs of many records, read 64 sources at a time.
func sourceMetadataBatch(ctx context.Context, tx Tx, scope Scope, refs []SourceRef) ([]Record, error) {
	ids := []string{}
	wanted := map[string]bool{}
	spans := map[string][]SourceSpan{}
	for _, ref := range refs {
		if ref.SourceID == "" || ref.Locator == "" {
			return nil, invalidf("sources: each entry needs source_id and locator")
		}
		if ref.Span != nil {
			if ref.Span.Start < 0 || ref.Span.End <= ref.Span.Start || ref.Span.End > 64000 || !sourceHashPattern.MatchString(ref.Span.ContentHash) {
				return nil, invalidf("sources: span of %s needs start < end <= 64000 and a content_hash", ref.SourceID)
			}
			spans[ref.SourceID] = append(spans[ref.SourceID], *ref.Span)
		}
		if !wanted[ref.SourceID] {
			wanted[ref.SourceID] = true
			ids = append(ids, ref.SourceID)
		}
	}
	rows, e := readSourceGroups(ctx, tx, scope, ids, spans)
	if e != nil {
		return nil, e
	}
	if len(rows) != len(ids) {
		return nil, ErrDenied
	}
	for i, r := range rows {
		if !wanted[r.ID] || r.Scope != scope || !live(r) || r.ContentErased {
			return nil, ErrDenied
		}
		if len(spans[r.ID]) > 0 {
			hash, length := ContentHash(r.Text), utf8.RuneCountInString(r.Text)
			for _, span := range spans[r.ID] {
				if err := validateSourceSpan(&span, hash, length); err != nil {
					return nil, err
				}
			}
		}
		rows[i] = Record{TrustLevel: r.TrustLevel, ID: r.ID, Scope: r.Scope, Status: r.Status, ExpiresAt: r.ExpiresAt, Sensitivity: r.Sensitivity}
		delete(wanted, r.ID)
	}
	return rows, nil
}

// readSourceGroups reads text only for sources with spans to check, 64 sources per read.
func readSourceGroups(ctx context.Context, tx Tx, scope Scope, ids []string, spans map[string][]SourceSpan) ([]Record, error) {
	var rows []Record
	for _, includeText := range []bool{false, true} {
		var group []string
		for _, id := range ids {
			if (len(spans[id]) > 0) == includeText {
				group = append(group, id)
			}
		}
		for start := 0; start < len(group); start += 64 {
			batch, e := tx.SourceMetadata(ctx, scope, group[start:min(start+64, len(group))], includeText)
			if e != nil {
				return nil, e
			}
			rows = append(rows, batch...)
		}
	}
	return rows, nil
}
func checkSources(ctx context.Context, tx Tx, r Record) error {
	_, err := sourceMetadata(ctx, tx, r.Scope, r.Sources)
	return err
}

type canonicalEvidenceStore interface {
	CanonicalEvidence(context.Context, Scope, string, string) error
}

func memoryProvenance(ctx context.Context, tx Tx, r Record) error {
	sourceEventID := effectiveSourceEventID(r)
	if sourceEventID == "" && r.TraceID == "" {
		return ErrInvalid
	}
	if sourceEventID != "" {
		found := false
		for _, source := range r.Sources {
			found = found || source.SourceID == sourceEventID
		}
		if !found {
			return ErrDenied
		}
	}
	if fenced, ok := tx.(searchReadTx); ok {
		tx = fenced.Tx
	}
	if r.TraceID == "" {
		if evidence, ok := tx.(canonicalEvidenceStore); ok {
			return evidence.CanonicalEvidence(ctx, r.Scope, sourceEventID, "")
		}
		return nil
	}
	linked := false
	for _, relation := range r.Relations {
		linked = linked || relation.ID == r.TraceID && (relation.Collection == "execution_traces" || relation.Collection == "agent_runs")
	}
	if !linked {
		return ErrDenied
	}
	if evidence, ok := tx.(canonicalEvidenceStore); ok {
		return evidence.CanonicalEvidence(ctx, r.Scope, sourceEventID, r.TraceID)
	}
	trace, err := tx.Get(ctx, "agent_runs", r.Scope, r.TraceID)
	if err != nil {
		return err
	}
	if !live(trace) || trace.Scope != r.Scope {
		return ErrDenied
	}
	if !sharesSource(r.Sources, trace.Sources) {
		return ErrDenied
	}
	return nil
}

func sharesSource(a, b []SourceRef) bool {
	shared := false
	for _, x := range a {
		for _, y := range b {
			shared = shared || x.SourceID == y.SourceID
		}
	}
	return shared
}

func effectiveSourceEventID(r Record) string {
	if r.SourceEventID != "" {
		return r.SourceEventID
	}
	if len(r.Sources) > 0 {
		return r.Sources[0].SourceID
	}
	return ""
}

func normalizeMemoryProvenance(r *Record) {
	if r.SourceEventID == "" {
		r.SourceEventID = effectiveSourceEventID(*r)
	}
	if r.VerificationStatus == "" {
		if r.ApprovedBy != "" {
			r.VerificationStatus = VerificationVerified
		} else {
			r.VerificationStatus = VerificationCandidate
		}
	}
}
func checkRelations(ctx context.Context, tx Tx, r Record) error {
	if err := checkSkillBasis(ctx, tx, r); err != nil {
		return err
	}
	return checkDirectRelations(ctx, tx, r)
}

func checkDirectRelations(ctx context.Context, tx Tx, r Record) error {
	if r.Kind == proposedSkillKind {
		if e := checkProposedSkillLessons(ctx, tx, r); e != nil {
			return e
		}
	}
	if r.Kind == memorySkillKind && (r.Status == statusActive || r.Status == "superseded") {
		return checkAppliedSkillMemories(ctx, tx, r)
	}
	for _, ref := range r.Relations {
		if r.Kind == proposedSkillKind && ref.Collection == "memory_candidates" {
			continue
		} // Checked above, including candidate state and exact revision.
		if !knownCollection(ref.Collection) || ref.Collection == "jobs" || ref.Collection == "audit_events" || ref.Revision < 1 {
			return ErrInvalid
		}
		v, e := tx.Get(ctx, ref.Collection, r.Scope, ref.ID)
		if e != nil && !errors.Is(e, ErrNotFound) {
			return e // keep store outages (and transient retries) distinct from a stale relation
		}
		if e != nil || v.Revision != ref.Revision || !live(v) {
			return ErrConflict
		}
		if ref.Collection != "sources" {
			if e = checkSources(ctx, tx, v); e != nil {
				return e
			}
		}
	}
	return nil
}
func checkProposedSkillLessons(ctx context.Context, tx Tx, r Record) error {
	if r.ComparisonPlan == nil || !validComparisonPlan(r.ComparisonPlan) || !validGenerator(r.Generator) {
		return ErrInvalid
	}
	evidence, e := skillLessons(ctx, tx, r.Scope, proposedLessons(r))
	if e != nil {
		return e
	}
	for _, ref := range evidence.Relations {
		if !slices.Contains(r.Relations, ref) {
			return ErrConflict
		}
	}
	return nil
}

// tagsMax is how many tags one record holds.
const tagsMax = 32

func validTags(tags []string) bool {
	if len(tags) > tagsMax {
		return false
	}
	for i, tag := range tags {
		if !utf8.ValidString(tag) || !validRunLabel(tag, 128) || slices.Contains(tags[:i], tag) {
			return false
		}
	}
	return true
}

// memoryKinds are the kinds a memory candidate, and so a reviewed memory, can have.
var memoryKinds = []string{"raw", "semantic", "episodic", "procedural", "user", "decision", "lesson"}

func validCreateKind(collection, kind string) bool {
	switch collection {
	case "sources":
		return slices.Contains([]string{"conversation", "message", "note", "document", "url", "image", "tool_result", "design_page"}, kind)
	case "memory_candidates":
		return slices.Contains(memoryKinds, kind)
	case colMemoryRelations:
		return kind != causalKind // causal links go through /v1/causal-links and human review
	default:
		return true
	}
}
func (s *Service) Create(ctx context.Context, token, col string, in CreateInput) (Record, error) {
	if ownRoutesOnly(col) {
		return Record{}, ErrInvalid
	}
	r, err := s.create(ctx, token, col, in, nil)
	if err == nil && col == "memory_candidates" {
		s.noteDreamActivity(ctx, r.Scope)
	}
	return r, err
}

func (s *Service) create(ctx context.Context, token, col string, in CreateInput, file *textArtifact) (Record, error) {
	if err := checkCreateRequest(col, &in, file); err != nil {
		return Record{}, err
	}
	if containsSecret(structuredText(in.Scope)) {
		return Record{}, ErrSecretDetected
	}
	if err := s.defendCreate(ctx, token, col, &in, file); err != nil {
		return Record{}, err
	}
	clean, inspection, err := s.inspectCreateRequest(ctx, token, col, in, file)
	if err != nil {
		return Record{}, err
	}
	clean.capture = in.capture
	clean.entityRelations = in.entityRelations // names were defended with the claim; a redacted end stops matching its entity
	clean.derivedFrom = in.derivedFrom
	clean.savedFrom, clean.conversation = in.savedFrom, in.conversation
	clean.anySourceRef = in.anySourceRef
	in = clean
	d, e := s.authorizeCreate(ctx, token, col, in, file)
	if e != nil {
		return Record{}, e
	}
	now := time.Now().UTC()
	if e = normalizeCreateTimes(col, &in, now); e != nil {
		return Record{}, e
	}
	r := Record{ConversationOrder: in.ConversationOrder, MemoryContext: copyMemoryContext(in.MemoryContext), ArchiveMessages: append([]ArchiveMessageRef(nil), in.ArchiveMessages...), Confidence: in.Confidence, Evaluation: in.Evaluation, Run: in.Run, ToolCall: in.ToolCall, OriginProduct: in.OriginProduct, SourceRef: in.SourceRef, SourceEventID: in.SourceEventID, TraceID: in.TraceID, CollectedAt: in.CollectedAt, Generator: in.Generator, CreatedByType: d.Role, Sensitivity: in.Sensitivity, Inspection: &inspection, ID: ID(), Scope: in.Scope, Kind: in.Kind, Status: "active", Revision: 1, Text: in.Text, Summary: in.Summary, Keywords: in.Keywords, Tags: in.Tags, Entities: in.Entities, EntityRelations: in.entityRelations, Sources: in.Sources, Relations: in.Relations, CreatedAt: now, UpdatedAt: now, CreatedBy: d.PrincipalID, Trust: 0.5, EffectiveAt: in.EffectiveAt, Occurred: in.Occurred, ExpiresAt: in.ExpiresAt, SkillID: in.SkillID, BaseVersion: in.BaseVersion, Target: in.Target, Passed: in.Passed, Reflection: in.Reflection, DreamDerivedFrom: in.derivedFrom}
	if r.ExpiresAt != nil && !r.ExpiresAt.After(now) {
		return Record{}, ErrInvalid
	}
	if col == "memory_candidates" || col == colMemories {
		sg := suggestReach(r)
		r.ReachSuggestion = &sg
	}
	if col == "memory_candidates" || col == colMemories || col == "sources" {
		r.SavedFrom = s.savedFromFor(ctx, token, d, in.savedFrom)
	}
	if e = classifyCreatedCandidate(col, &r, in, d, now); e != nil {
		return Record{}, e
	}
	if col == "sources" {
		r.Conversation = in.conversation
		r.TrustLevel = sourceTrustLevel(in.TrustLevel)
		r.Sources = []SourceRef{sourceReference(r, "original")}
		if file != nil {
			return s.persistTextArtifact(ctx, token, in, r, d, *file)
		}
		return s.createSource(ctx, token, in, r, d, nil)
	}
	if e = s.prepareCreateRecord(ctx, token, col, &r, in, d, now); e != nil {
		return Record{}, e
	}
	contextHeaders, contextErr := s.validateMemoryContextEvidence(ctx, token, r.Scope, r.Sources, r.MemoryContext)
	if contextErr != nil {
		return Record{}, contextErr
	}
	e = s.Repo.Transaction(ctx, func(ctx context.Context, tx Tx) error {
		if err := s.fenceSourceArchives(ctx, tx, contextHeaders); err != nil {
			return err
		}
		if col != "sources" {
			sources, err := sourceMetadata(ctx, tx, r.Scope, r.Sources)
			if err != nil {
				return err
			}
			if col == "memory_candidates" {
				r.TrustLevel = candidateTrustLevel(r, sources)
			}
		}
		if e := checkRelations(ctx, tx, r); e != nil {
			return e
		}
		if e := s.checkCreateTx(ctx, tx, col, in, r, d, now); e != nil {
			return e
		}
		if e := writeCreateTx(ctx, tx, col, in, r, d, inspection); e != nil {
			return e
		}
		return queueMemoryEvent(ctx, tx, createdEvent(col), col, r)
	})
	if e != nil {
		return Record{}, e
	}
	return r, nil
}

func checkCreateRequest(col string, in *CreateInput, file *textArtifact) error {
	if len(in.ArchiveMessages) > 0 && col != "sources" {
		return invalidf("archive_messages: only sources take them")
	}
	if in.TrustLevel != "" && (col != "sources" || in.TrustLevel != "external_untrusted" && in.TrustLevel != "user_authored") {
		return invalidf("trust_level: only sources take it, as external_untrusted or user_authored")
	}
	if err := normalizeCreateConfidence(col, in); err != nil {
		return err
	}
	if col == "sources" && !validScope(in.Scope) {
		return invalidf("scope: workspace_id and project_id are required")
	}
	if in.IdempotencyKey != "" && (col != "sources" || !idempotencyPattern.MatchString(in.IdempotencyKey)) {
		return invalidf("idempotency_key: only sources take it, and it must match the key pattern")
	}
	switch {
	case !validCandidateTime(col, in):
		return invalidf("effective_at, occurred, expires_at: a time is out of range or not allowed in %s", col)
	case !validTags(in.Tags):
		return invalidf("tags: too many, too long or empty")
	case !validEntityInputs(in.Entities):
		return invalidf("entities: a name or type is missing or too long")
	case createFieldsMisplaced(col, *in, file):
		return invalidf("%s does not take one of the fields sent (tags, entities, evaluation, run, tool_call, reflection, file), or is not a collection to create in", col)
	case createLabelsInvalid(col, *in):
		return invalidf("source_event_id, trace_id: not allowed in %s, or not a short label", col)
	case createFieldsOversized(*in, file):
		return invalidf("text is empty or over 64000 bytes, or summary, sources, relations, keywords, skill_id or base_version is over its limit")
	}
	return nil
}

func normalizeCreateConfidence(col string, in *CreateInput) error {
	if in.Confidence != nil {
		confidence := *in.Confidence
		if col != "memory_candidates" || math.IsNaN(confidence) || math.IsInf(confidence, 0) || confidence < 0 || confidence > 1 {
			return invalidf("confidence: only memory_candidates take it, from 0 to 1")
		}
		in.Confidence = &confidence
	}
	return nil
}

func createFieldsMisplaced(col string, in CreateInput, file *textArtifact) bool {
	allowed := map[string]bool{"sources": true, "memory_candidates": true, "agent_runs": true, "tool_calls": true, "evaluations": true, "reflections": true, "memory_relations": true}
	return (len(in.Tags) > 0 || len(in.Entities) > 0) && col != "memory_candidates" || !allowed[col] && !isEvalRecordCollection(col) || (file != nil && col != "sources") || (in.Evaluation != nil && col != "evaluations") || (in.Run != nil && col != "agent_runs") || (in.ToolCall != nil && col != "tool_calls") || (in.Reflection != nil && col != colReflections)
}

func createLabelsInvalid(col string, in CreateInput) bool {
	return (in.SourceEventID != "" || in.TraceID != "") && col != "memory_candidates" && col != colReflections || in.SourceEventID != "" && !validRunLabel(in.SourceEventID, 256) || in.TraceID != "" && !validRunLabel(in.TraceID, 256)
}

func createFieldsOversized(in CreateInput, file *textArtifact) bool {
	if (file == nil && strings.TrimSpace(in.Text) == "") || len(in.Text) > 64000 || len(in.Summary) > 8000 || len(in.Sources) > 64 || len(in.Relations) > 64 || len(in.Keywords) > 128 || len(in.SkillID) > 256 || len(in.BaseVersion) > 256 {
		return true
	}
	for _, k := range in.Keywords {
		if len(k) > 256 {
			return true
		}
	}
	return false
}

func (s *Service) inspectCreateRequest(ctx context.Context, token, col string, in CreateInput, file *textArtifact) (CreateInput, Inspection, error) {
	clean, inspection, inspectionErr := inspectCreateMasked(in, file != nil, s.secretMasker(in.Scope))
	if file != nil {
		fileInspection, err := inspectArtifactText(file.content, file.metadata.Data.MIME)
		if err != nil && (inspectionErr == nil || err == ErrSecretDetected) {
			inspectionErr = err
		}
		inspection.PersonalData = inspection.PersonalData || fileInspection.PersonalData
		inspection.Redacted = inspection.Redacted || file.redacted
		if inspection.PersonalData && clean.Sensitivity != "restricted" {
			clean.Sensitivity = "private"
		}
	}
	if inspectionErr != nil {
		if inspectionErr != ErrSecretDetected {
			return CreateInput{}, Inspection{}, inspectionErr
		}
		// Never send rejected content to policy or record its value/hash in audit.
		d, err := s.authorize(ctx, token, "write:"+col, in.Scope, "", "")
		if err != nil {
			return CreateInput{}, Inspection{}, err
		}
		err = s.Repo.Transaction(ctx, func(ctx context.Context, tx Tx) error {
			return audit(ctx, tx, in.Scope, d.PrincipalID, "inspection:blocked:"+inspectionVersion, "")
		})
		if err != nil {
			return CreateInput{}, Inspection{}, err
		}
		return CreateInput{}, Inspection{}, ErrSecretDetected
	}
	return clean, inspection, nil
}

func (s *Service) authorizeCreate(ctx context.Context, token, col string, in CreateInput, file *textArtifact) (Decision, error) {
	// Policy inspects the sanitized complete payload, including secondary fields.
	raw, _ := json.Marshal(in)
	if file != nil {
		raw, _ = json.Marshal(struct {
			Source   CreateInput        `json:"source"`
			Artifact FileArtifactResult `json:"artifact"`
			Content  string             `json:"file_content"`
		}{in, file.descriptor(), string(file.content)})
	}
	d, e := s.authorize(ctx, token, "write:"+col, in.Scope, "", string(raw))
	if e != nil {
		return Decision{}, e
	}
	if file != nil {
		if e = s.authorizeArtifactCreate(ctx, token, in.Scope, string(raw), d); e != nil {
			return Decision{}, e
		}
	}
	if (in.Generated || in.Generator != nil || requiresGenerator(d.Role, col)) && !validGenerator(in.Generator) {
		return Decision{}, invalidf("generator: model, prompt_version and pipeline_version are required for this caller")
	}
	if d.Role != "human" && d.Role != "agent" && d.Role != "service" && d.Role != "pipeline" {
		return Decision{}, ErrDenied
	}
	if in.TrustLevel == "user_authored" && (d.Role != "human" || in.Generated || in.Generator != nil) {
		return Decision{}, ErrDenied
	}
	if !validCreateKind(col, in.Kind) {
		return Decision{}, invalidf("kind: %q is not a kind %s takes", in.Kind, col)
	}
	return d, nil
}

func (s *Service) authorizeArtifactCreate(ctx context.Context, token string, scope Scope, raw string, d Decision) error {
	if !d.ContentSafe || !validArtifactActor(d, scope) {
		return ErrDenied
	}
	artifactDecision, err := s.authorize(ctx, token, "write:artifacts", scope, "", raw)
	if err != nil {
		return err
	}
	if !artifactDecision.ContentSafe || artifactDecision.PrincipalID != d.PrincipalID || artifactDecision.Role != d.Role {
		return ErrDenied
	}
	return nil
}

func normalizeCreateTimes(col string, in *CreateInput, now time.Time) error {
	if !validConversationOrder(in.ConversationOrder) || in.ConversationOrder != nil && (col != "sources" || in.Kind != conversationSourceKind) {
		return invalidf("conversation_order: only a conversation source can carry one")
	}
	if col == "memory_candidates" {
		effective := now.Truncate(time.Millisecond)
		if in.EffectiveAt != nil {
			effective = in.EffectiveAt.UTC().Truncate(time.Millisecond)
			if !storableTime(effective) {
				return invalidf("effective_at: outside the storable range")
			}
		}
		in.EffectiveAt = &effective
		if in.ExpiresAt != nil {
			expires := in.ExpiresAt.UTC().Truncate(time.Millisecond)
			if !expires.After(effective) || !storableTime(expires) {
				return invalidf("expires_at: must be after effective_at")
			}
			in.ExpiresAt = &expires
		}
	} else if in.EffectiveAt != nil {
		return invalidf("effective_at: only memory_candidates accept it")
	}
	if col == "sources" {
		if !validSourceOrigin(in.OriginProduct, in.SourceRef, in.CollectedAt, now) {
			return invalidf("origin_product, source_ref and collected_at are required for a source, and collected_at cannot be in the future")
		}
		normalized := in.CollectedAt.UTC().Truncate(time.Millisecond)
		in.CollectedAt = &normalized
	} else if in.OriginProduct != "" || in.SourceRef != "" || in.CollectedAt != nil {
		return invalidf("origin_product, source_ref, collected_at: only sources accept them")
	}
	return nil
}

func classifyCreatedCandidate(col string, r *Record, in CreateInput, d Decision, now time.Time) error {
	if col == "memory_candidates" {
		r.Status = "candidate"
		if in.Classification != nil {
			c := *in.Classification
			if !validClassification(c) {
				return invalidf("classification: unknown value")
			}
			c.By, c.At = d.PrincipalID, &now
			r.Classification = &c
		}
	} else if in.Classification != nil {
		return invalidf("classification: only memory_candidates accept it")
	}
	return nil
}

func (s *Service) prepareCreateRecord(ctx context.Context, token, col string, r *Record, in CreateInput, d Decision, now time.Time) error {
	if col == "memory_candidates" {
		if r.SourceEventID == "" && len(r.Sources) > 0 {
			r.SourceEventID = r.Sources[0].SourceID
		}
		r.VerificationStatus = VerificationCandidate
		r.NormalizedKey = candidateNormalizedKey(*r)
		for _, ref := range r.Sources {
			if ref.Span == nil {
				return invalidf("sources: each source reference needs a span")
			}
		}
	}
	if col == "reflections" && r.Reflection == nil {
		return invalidf("reflection: required")
	}
	if col == "reflections" && r.Reflection != nil {
		if err := prepareReflection(r, d); err != nil {
			return err
		}
	}
	if col == "reflections" && len(r.Relations) == 0 {
		return invalidf("relations: a reflection needs at least one")
	}
	if col == "agent_runs" {
		if err := prepareAgentRun(r, now); err != nil {
			return err
		}
	}
	if col == "tool_calls" {
		if err := s.prepareToolCall(ctx, token, r, d, now); err != nil {
			return err
		}
	}
	if col == "evaluations" {
		return s.prepareEvaluation(ctx, token, r, in, d)
	}
	if isEvalRecordCollection(col) && !validEvalRecord(col, *r) {
		return ErrInvalid
	}
	return nil
}

func prepareReflection(r *Record, d Decision) error {
	x := *r.Reflection
	x.SecretChecked = false
	if x.Outcome != "success" && x.Outcome != "partial" && x.Outcome != "failed" {
		return ErrInvalid
	}
	if x.TaskType == "" || x.Lesson == "" || x.VerificationMethod == "" || !safeTransfer(structuredText(x)) {
		return ErrInvalid
	}
	if x.Verified && d.Role != "human" && d.Role != "service" {
		return ErrDenied
	}
	x.SecretChecked = d.ContentSafe && d.ExternalTransfer
	r.Reflection = &x
	// Ignore raw conversation/tool copies: only structured summary is stored.
	r.Text = structuredText(x)
	r.Summary = x.Lesson
	r.Keywords = []string{x.TaskType, x.Outcome, x.SkillID}
	return nil
}

func prepareAgentRun(r *Record, now time.Time) error {
	if !validRun(r.Run, r.Scope, now) {
		return ErrInvalid
	}
	details := *r.Run
	details.StartedAt = details.StartedAt.UTC().Truncate(time.Millisecond)
	if details.FinishedAt != nil {
		finished := details.FinishedAt.UTC().Truncate(time.Millisecond)
		details.FinishedAt = &finished
	}
	r.Run = &details
	return nil
}

func (s *Service) prepareToolCall(ctx context.Context, token string, r *Record, d Decision, now time.Time) error {
	if !validToolCall(r.ToolCall, r.Target, now) {
		return ErrInvalid
	}
	details := *r.ToolCall
	details.StartedAt = details.StartedAt.UTC().Truncate(time.Millisecond)
	details.FinishedAt = details.FinishedAt.UTC().Truncate(time.Millisecond)
	r.ToolCall = &details
	parent, err := s.authorize(ctx, token, "read:agent_runs", r.Scope, r.Target.ID, "")
	if err != nil {
		return err
	}
	if parent.PrincipalID != d.PrincipalID || parent.Role != d.Role {
		return ErrDenied
	}
	return nil
}

func (s *Service) prepareEvaluation(ctx context.Context, token string, r *Record, in CreateInput, d Decision) error {
	if r.Kind == baselineQualificationKind {
		return ErrDenied
	}
	if r.Target == nil || !knownCollection(r.Target.Collection) || r.Target.Collection == "jobs" || r.Target.Collection == "audit_events" || !validRunLabel(r.Target.ID, 256) || r.Target.Revision < 1 || !validEvaluation(r.Evaluation) {
		return ErrInvalid
	}
	if !evaluationRole(r.Evaluation.EvalType, d.Role) {
		return ErrDenied
	}
	passed := r.Evaluation.Passed != nil && *r.Evaluation.Passed
	if in.Passed && !passed {
		return ErrInvalid
	}
	r.Passed = passed
	parent, err := s.authorize(ctx, token, "read:"+r.Target.Collection, r.Scope, r.Target.ID, "")
	if err != nil {
		return err
	}
	if parent.PrincipalID != d.PrincipalID || parent.Role != d.Role {
		return ErrDenied
	}
	for _, ref := range evaluationRefs(r.Evaluation) {
		ok, err := s.authorize(ctx, token, "read:"+ref.Collection, r.Scope, ref.ID, "")
		if err != nil {
			return err
		}
		if ok.PrincipalID != d.PrincipalID || ok.Role != d.Role {
			return ErrDenied
		}
	}
	return nil
}

func (s *Service) checkCreateTx(ctx context.Context, tx Tx, col string, in CreateInput, r Record, d Decision, now time.Time) error {
	if col == "memory_candidates" || col == colReflections && (r.SourceEventID != "" || r.TraceID != "") {
		if e := memoryProvenance(ctx, tx, r); e != nil {
			return e
		}
	}
	if col == "tool_calls" {
		if err := checkToolCallRun(ctx, tx, r, now); err != nil {
			return err
		}
	}
	if col == "evaluations" {
		if e := checkEvaluationTarget(ctx, tx, r, d, now); e != nil {
			return e
		}
	}
	if col == "reflections" && r.Reflection != nil && r.Reflection.Verified {
		if e := checkReflection(ctx, tx, r); e != nil {
			return e
		}
		if e := enqueue(ctx, tx, col, r); e != nil {
			return e
		}
	}
	if col == "memory_candidates" && aiWritten(d.Role, in) {
		if e := reserveCandidate(ctx, tx, r.Scope, now, candidateLimit(s.CandidateDailyLimit, r)); e != nil {
			return e
		}
	}
	return s.enqueueSideLane(ctx, tx, col, r)
}

func checkToolCallRun(ctx context.Context, tx Tx, r Record, now time.Time) error {
	run, err := tx.Get(ctx, "agent_runs", r.Scope, r.Target.ID)
	if err != nil {
		return err
	}
	if run.Revision != r.Target.Revision || !live(run) {
		return ErrConflict
	}
	if run.Run != nil && (!validRun(run.Run, run.Scope, now) || r.ToolCall.StartedAt.Before(run.Run.StartedAt) || run.Run.FinishedAt != nil && r.ToolCall.FinishedAt.After(*run.Run.FinishedAt)) {
		return ErrInvalid
	}
	if err = checkSources(ctx, tx, run); err != nil {
		return err
	}
	return tx.FenceRunCall(ctx, r.Scope, run.ID, run.Revision)
}

func checkEvaluationTarget(ctx context.Context, tx Tx, r Record, d Decision, now time.Time) error {
	if !knownCollection(r.Target.Collection) || r.Target.Collection == "jobs" || r.Target.Collection == "audit_events" {
		return ErrInvalid
	}
	v, e := tx.Get(ctx, r.Target.Collection, r.Scope, r.Target.ID)
	if e != nil {
		return e
	}
	if v.Revision != r.Target.Revision {
		return ErrConflict
	}
	if (r.Evaluation.EvalType == "model_self") != (v.CreatedBy == d.PrincipalID) {
		return ErrDenied
	}
	if r.Target.Collection == colMemories && r.Evaluation.EvalType == "automated_check" && v.ApprovedBy == d.PrincipalID {
		return ErrDenied
	}
	if e = checkSources(ctx, tx, v); e != nil {
		return e
	}
	if r.Target.Collection == "agent_runs" && v.Run != nil && (!validRun(v.Run, v.Scope, now) || !terminalOutcome(v.Run.Outcome)) {
		return ErrConflict
	}
	return checkDirectRelations(ctx, tx, Record{Scope: r.Scope, Relations: evaluationRefs(r.Evaluation)})
}

func writeCreateTx(ctx context.Context, tx Tx, col string, in CreateInput, r Record, d Decision, inspection Inspection) error {
	var insertErr error
	if col != "sources" {
		insertErr = insertSourceRecord(ctx, tx, col, r)
	} else {
		insertErr = tx.Insert(ctx, col, r)
	}
	if e := insertErr; e != nil {
		return e
	}
	if in.capture != nil {
		if col != "memory_candidates" {
			return ErrInvalid
		}
		if err := in.capture.complete(ctx, tx, r); err != nil {
			return err
		}
	}
	if col == "evaluations" {
		if e := recordMemoryEvaluation(ctx, tx, r); e != nil {
			return e
		}
	}
	if inspection.Redacted || inspection.PersonalData {
		if err := audit(ctx, tx, r.Scope, d.PrincipalID, "inspection:processed:"+inspectionVersion, r.ID); err != nil {
			return err
		}
	}
	if err := auditRedactions(ctx, tx, r.Scope, d.PrincipalID, inspection, r.ID); err != nil {
		return err
	}
	return audit(ctx, tx, r.Scope, d.PrincipalID, "create:"+col, r.ID)
}

// genericRead: the collections GET /v1/{collection}/{id} serves. Digests are served only by /v1/digests, which
// withholds a body whose basis is gone; skill decisions only by /v1/routing/skills, under read:routing.
func genericRead(col string) bool {
	return knownCollection(col) && !isKnowledgeCollection(col) && !servedByOwnRoutes(col) && !isWikiCollection(col) &&
		!slices.Contains([]string{"jobs", colProviderUsage, colConsultations, colHandoffs, colSkillRoutes, colDirectives}, col)
}

func (s *Service) Get(ctx context.Context, token, col string, scope Scope, id string) (Record, error) {
	if !genericRead(col) {
		return Record{}, ErrInvalid
	}
	d, e := s.authorize(ctx, token, "read:"+col, scope, id, "")
	if e != nil {
		return Record{}, e
	}
	r, e := s.Repo.Get(ctx, col, scope, id)
	if e != nil {
		return Record{}, e
	}
	if r.PrivacyQuarantined {
		return Record{}, ErrNotFound
	}
	if r, e = s.checkReadRecord(ctx, col, scope, r); e != nil {
		return Record{}, e
	}
	if col == colMemories || col == colSkillVersions {
		r.ContentHash = ContentHash(recordContent(r))
	}
	if col == colMemories || col == "memory_candidates" {
		normalizeMemoryProvenance(&r)
	}
	// Inactive records remain explicitly retrievable for authorized review/history.
	if e = s.Repo.Transaction(ctx, func(ctx context.Context, tx Tx) error {
		// A privacy deletion that committed after the first read must win over the response.
		cur, e := tx.Get(ctx, col, scope, id)
		if e != nil {
			return e
		}
		if cur.PrivacyQuarantined {
			return ErrNotFound
		}
		if cur.Revision != r.Revision {
			return revisionConflict(r.Revision, cur.Revision)
		}
		if col != "sources" && col != "audit_events" && !(col == "memory_relations" && cur.ContentErased) {
			if e = checkSources(ctx, tx, cur); e != nil {
				return e
			}
		}
		return audit(ctx, tx, scope, d.PrincipalID, "read:"+col, id)
	}); e != nil {
		return Record{}, e
	}
	return checkedSkillSource(r)
}
func (s *Service) checkReadRecord(ctx context.Context, col string, scope Scope, r Record) (Record, error) {
	var e error
	if col == "memory_relations" && r.ContentErased {
		r, e = conflictControlRecord(r)
		if e != nil {
			return Record{}, e
		}
	} else if col != "sources" && col != "audit_events" {
		if e = checkSources(ctx, s.Repo, r); e != nil {
			return Record{}, e
		}
	}
	if col == colSkillVersions && r.Kind == proposedSkillKind {
		if e = checkRelations(ctx, s.Repo, r); e != nil {
			return Record{}, e
		}
	}
	if col == "sources" && r.Kind == "skill_draft_prepared" {
		if e = checkPreparedDraftEvidence(ctx, s.Repo, r); e != nil {
			return Record{}, e
		}
	}
	if col == "sources" && r.Kind == proposedSkillSourceKind {
		if e = checkSkillBasis(ctx, s.Repo, r); e != nil {
			return Record{}, e
		}
		if _, e = skillLessons(ctx, s.Repo, scope, proposedLessons(r)); e != nil {
			return Record{}, e
		}
	}
	return r, nil
}
func validTransition(from, to string) bool {
	switch from {
	case "candidate":
		return to == "approved" || to == "rejected" || to == "expired"
	case "approved":
		return to == "active" || to == "rejected" || to == "expired"
	case "active":
		return to == "superseded" || to == "rejected" || to == "expired"
	case memoryArchived: // a person deletes an archived memory as an active one; restore brings it back
		return to == "rejected" || to == "expired"
	}
	return false
}
func enqueue(ctx context.Context, tx Tx, col string, r Record) error {
	if col == colMemories && entityExtractable(r) && (len(r.Entities) > 0 || len(r.EntityRelations) > 0) {
		if err := enqueueApprovedEntities(ctx, tx, r); err != nil {
			return err
		}
	}
	return enqueueEmbedding(ctx, tx, col, r)
}

// Reindexing changes vectors only; it must not replay approval side effects.
func enqueueEmbedding(ctx context.Context, tx Tx, col string, r Record) error {
	now := time.Now().UTC()
	return tx.Insert(ctx, "jobs", Record{ID: ID(), Scope: r.Scope, Kind: "embedding", Status: "pending", Revision: 1, CreatedAt: now, UpdatedAt: now, Target: &Ref{Collection: col, ID: r.ID, Revision: r.Revision}})
}
func validation(ctx context.Context, tx Tx, r Record, id string, checkRevision bool) error {
	v, e := tx.Get(ctx, "evaluations", r.Scope, id)
	if e != nil {
		return e
	}
	return validateSkillEvidence(ctx, tx, r, v, checkRevision)
}
func validateSkillEvidence(ctx context.Context, tx Tx, r, v Record, checkRevision bool) error {
	if !live(v) || !independentEvaluation(v) || v.Target == nil || v.Target.Collection != "skill_versions" || v.Target.ID != r.ID || v.CreatedBy == r.CreatedBy || !comparisonPasses(r, v) {
		return ErrDenied
	}
	if checkRevision && v.Target.Revision != r.Revision {
		return ErrConflict
	}
	if e := checkSkillHoldoutEvidence(ctx, tx, r, v); e != nil {
		return e
	}
	return checkEvaluationEvidence(ctx, tx, v)
}
func (s *Service) Transition(ctx context.Context, token, col, id string, in ChangeInput) (Record, error) {
	if col == colProviderUsage {
		return Record{}, ErrInvalid
	}
	if col == "memories" && in.Status == "superseded" {
		return Record{}, ErrInvalid
	}
	if !validRemoval(in.ReasonCode, in.Reason) || in.ReasonCode != "" && (col != colMemories || in.Status != "rejected") {
		return Record{}, ErrInvalid
	}
	return s.transition(ctx, token, col, id, in, nil)
}
func (s *Service) transition(ctx context.Context, token, col, id string, in ChangeInput, review *CandidateReviewInput) (Record, error) {
	if col != "memory_candidates" && col != "memories" && col != "skill_versions" {
		return Record{}, ErrInvalid
	}
	content := ""
	if review != nil {
		content = structuredText(review)
	}
	d, e := s.authorize(ctx, token, "transition:"+col, in.Scope, id, content)
	if e != nil {
		return Record{}, e
	}
	if review != nil {
		// Review is an explicit human decision, or the worker's own dream run (dream.go); legacy service
		// policies cannot approve or reject, so the reviewer policy check below never applies.
		if !d.ContentSafe || !reviewerMayDecide(ctx, review, d) {
			return Record{}, ErrDenied
		}
	} else if d.Role != roleHuman {
		if e = s.authorizeAutomatedTransition(ctx, token, col, id, in, d); e != nil {
			return Record{}, e
		}
		ctx = bindRequestActor(ctx, d)
	}
	if e = s.authorizeReviewConflict(ctx, token, in.Scope, review, content, d); e != nil {
		return Record{}, e
	}
	if col == "skill_versions" && in.Status == "active" {
		return Record{}, ErrInvalid
	}
	autoClose := s.autoCloseOn(ctx, in.Scope, review)
	var result Record
	committed := "" // the status this call wrote; a replayed review writes none
	var activated *Record
	if col == "skill_versions" && in.Status == "approved" {
		r, e := s.Repo.Get(ctx, col, in.Scope, id)
		if e != nil {
			return r, e
		}
		if r.Analysis == nil {
			return r, ErrUnavailable
		}
	}
	e = s.Repo.Transaction(s.digestCtx(ctx), func(ctx context.Context, tx Tx) error {
		result = Record{}
		r, e := tx.Get(ctx, col, in.Scope, id)
		if e != nil {
			return e
		}
		if r.ContentErased || r.PrivacyQuarantined {
			return ErrNotFound
		}

		if review != nil {
			var replay bool
			result, replay, e = replayMemoryReview(ctx, tx, id, d.PrincipalID, *review)
			if e != nil {
				return e
			}
			if replay {
				return audit(ctx, tx, in.Scope, d.PrincipalID, "review:memory_candidates:replay", id)
			}
		}
		var replaced *Record
		expectedRevision := in.ExpectedRevision
		resolvedRejection := false
		if review != nil && review.Conflict != nil {
			if r.Revision != expectedRevision {
				return revisionConflict(expectedRevision, r.Revision)
			}
			r, replaced, e = s.resolveReviewConflict(ctx, tx, r, *review, d)
			if e != nil {
				return e
			}
			expectedRevision = r.Revision
			resolvedRejection = review.Action == "reject"
		}
		if e = checkTransition(ctx, tx, col, in, &r, review, resolvedRejection, expectedRevision); e != nil {
			return e
		}
		if e = applyTransition(ctx, tx, col, in, &r, review, d); e != nil {
			return e
		}
		promoted, e := writeTransition(ctx, tx, col, r, expectedRevision, review, replaced, d)
		if e != nil {
			return e
		}
		committed = r.Status
		if promoted != nil {
			result = *promoted
		}
		if result.ID == "" {
			result = r
		}
		action := "transition:" + col + ":" + in.Status
		if review != nil {
			if result, e = recordReviewOutcome(ctx, tx, id, d.PrincipalID, review, result, autoClose); e != nil {
				return e
			}
			action = "review:memory_candidates:" + review.Action
		}
		activated = activatedMemory(col, result) // replays never reach here
		if e = recordTransitionDecision(ctx, tx, col, in, r, review, d); e != nil {
			return e
		}
		return audit(ctx, tx, r.Scope, d.PrincipalID, action, id)
	})
	if e != nil {
		return Record{}, e
	}
	s.Extensions.afterTransition(ctx, col, committed, result)
	s.afterMemoryApproval(ctx, d.PrincipalID, activated)
	return result, nil
}

// activatedMemory is the memory a committed transition made active (a review's promoted
// memory, or a person's approved -> active), or nil.
func activatedMemory(col string, result Record) *Record {
	if (col == "memory_candidates" || col == colMemories) && result.Status == statusActive {
		return &result
	}
	return nil
}

func (s *Service) authorizeAutomatedTransition(ctx context.Context, token, col, id string, in ChangeInput, d Decision) error {
	if col != colSkillVersions || (in.Status != "approved" && in.Status != "rejected") {
		return ErrDenied
	}
	candidate, err := s.Repo.Get(ctx, colSkillVersions, in.Scope, id)
	if err != nil {
		return err
	}
	_, err = s.authorizeSkillAutomation(ctx, token, d, in.Scope, candidate.SkillID, "")
	return err
}

func (s *Service) authorizeReviewConflict(ctx context.Context, token string, scope Scope, review *CandidateReviewInput, content string, d Decision) error {
	if review == nil || review.Conflict == nil {
		return nil
	}
	other, err := s.authorize(ctx, token, "transition:memories", scope, review.Conflict.Memory.ID, content)
	if err != nil {
		return err
	}
	if other.PrincipalID != d.PrincipalID || other.Role != d.Role || !other.ContentSafe {
		return ErrDenied
	}
	return nil
}

func checkTransition(ctx context.Context, tx Tx, col string, in ChangeInput, r *Record, review *CandidateReviewInput, resolvedRejection bool, expectedRevision int64) error {
	if col == colMemories || col == "memory_candidates" {
		normalizeMemoryProvenance(r)
	}
	if transitionConflict(in, *r, review, resolvedRejection, expectedRevision) {
		if r.Revision != expectedRevision {
			return revisionConflict(expectedRevision, r.Revision)
		}
		return reasonError{ErrConflict, fmt.Sprintf("status: the record is %q (or conflicted, or expired) and cannot take this change", r.Status)}
	}
	if transitionInvalid(col, in, *r, review, resolvedRejection) {
		return invalidf("status: %q cannot change to %q", r.Status, recallLabel(in.Status, 64))
	}
	if review == nil || in.Status != "rejected" {
		if e := checkSources(ctx, tx, *r); e != nil {
			return e
		}
		if e := checkRelations(ctx, tx, *r); e != nil {
			return e
		}
	}
	if col == "memory_candidates" && in.Status == "active" {
		return ErrInvalid
	}
	if col == "skill_versions" && in.Status == "approved" {
		if e := validation(ctx, tx, *r, in.ValidationID, true); e != nil {
			return e
		}
		r.ValidationID = in.ValidationID
	}
	return nil
}

func transitionConflict(in ChangeInput, r Record, review *CandidateReviewInput, resolvedRejection bool, expectedRevision int64) bool {
	if r.ConflictID != "" || r.Revision != expectedRevision {
		return true
	}
	if review != nil && !resolvedRejection && r.Status != "candidate" && r.Status != "conflicted" {
		return true
	}
	return review != nil && in.Status == "approved" && r.ExpiresAt != nil && !r.ExpiresAt.After(time.Now())
}

func transitionInvalid(col string, in ChangeInput, r Record, review *CandidateReviewInput, resolvedRejection bool) bool {
	if (col == "memory_candidates" && !resolvedRejection && r.Status != "candidate" && !(review != nil && r.Status == "conflicted")) || (col == "skill_versions" && r.Status != "candidate" && r.Status != "approved") {
		return true
	}
	return !resolvedRejection && !validTransition(r.Status, in.Status) && !(review != nil && r.Status == "conflicted")
}

func applyTransition(ctx context.Context, tx Tx, col string, in ChangeInput, r *Record, review *CandidateReviewInput, d Decision) error {
	r.Status = in.Status
	r.Revision++
	r.UpdatedAt = time.Now().UTC()
	if review != nil {
		applyReviewDecision(r, *review, d)
		if review.ordered {
			r.Tags = asOrdered(r.Tags)
		}
	}
	if in.ReasonCode != "" {
		r.Removal = &Removal{Code: in.ReasonCode, Note: in.Reason, By: d.PrincipalID, At: r.UpdatedAt}
	}
	if in.Status == "approved" {
		r.ApprovedBy = d.PrincipalID
		if col == "memory_candidates" {
			r.VerificationStatus = VerificationVerified
		}
	}
	if col == "memory_candidates" && in.Status == "approved" {
		return memoryProvenance(ctx, tx, *r)
	}
	return nil
}

// validCandidateTime: memory context and event span are candidate fields, checked as given.
func validCandidateTime(col string, in *CreateInput) bool {
	now := time.Now().UTC()
	return validMemoryContext(in.MemoryContext, now) && validOccurred(in.Occurred, now) && (col == "memory_candidates" || in.MemoryContext == nil && in.Occurred == nil)
}

func applyReviewDecision(r *Record, review CandidateReviewInput, d Decision) {
	channel := "explicit_review_api"
	if review.Automated { // only a dream run gets an automated review through transition
		channel = "dream"
	}
	r.Review = &ReviewDecision{ReceiptID: ID(), ActorRole: d.Role, Channel: channel, Action: review.Action, By: d.PrincipalID, At: r.UpdatedAt, Reason: review.Reason, ReasonCode: review.ReasonCode}
	if d.Role == roleHuman {
		r.Review.Person, r.Review.Overturned = true, overturned(r.Classification, review.Action)
		if r.Classification != nil {
			r.Review.AIRisk = r.Classification.Risk
		}
	}
	if review.Reach != "" {
		sg := r.ReachSuggestion // the candidate's suggestion, the one the reviewer saw
		r.Review.Reach = review.Reach
		r.Review.ReachOverridden = sg != nil && (sg.Reach != review.Reach || review.Reach == ReachProject && sg.ReachProject != review.ReachProject)
	}
	if personalPattern.MatchString(review.Content + " " + review.Reason) {
		if r.Sensitivity != "restricted" {
			r.Sensitivity = "private"
		}
		report := Inspection{RulesVersion: inspectionVersion}
		if r.Inspection != nil {
			report = *r.Inspection
		}
		report.PersonalData = true
		r.Inspection = &report
	}
}

// writeTransition returns the promoted memory only when a review produced it.
func writeTransition(ctx context.Context, tx Tx, col string, r Record, expectedRevision int64, review *CandidateReviewInput, replaced *Record, d Decision) (*Record, error) {
	if e := tx.Replace(ctx, col, r, expectedRevision); e != nil {
		return nil, e
	}
	var promoted *Record
	subject := r
	if col == "memory_candidates" && r.Status == "approved" {
		memory, e := promoteApprovedCandidate(ctx, tx, r, review, replaced, d)
		if e != nil {
			return nil, e
		}
		if review != nil {
			promoted = &memory
		}
		subject = memory
	}
	if col == "memories" && r.Status == "active" {
		if e := enqueue(ctx, tx, col, r); e != nil {
			return nil, e
		}
		if e := enqueueMemoryEvaluation(ctx, tx, r); e != nil {
			return nil, e
		}
	}
	return promoted, queueTransitionEvent(ctx, tx, col, r.Status, subject)
}

func promoteApprovedCandidate(ctx context.Context, tx Tx, r Record, review *CandidateReviewInput, replaced *Record, d Decision) (Record, error) {
	memory := r
	if d.Role == roleHuman {
		memory.TrustLevel = "user_verified"
	}
	memory.Proposal = &Ref{Collection: "memory_candidates", ID: r.ID, Revision: r.Revision}
	if review != nil {
		memory.Status = "active"
		if d.Role == roleHuman {
			memory.Trust = 1
		}
		if review.Action == "edit_approve" {
			memory.Text = review.Content
			memory.Summary = ""
			memory.Keywords = nil
			memory.KeywordsLower = nil
			sg := suggestReach(memory) // The suggestion follows the edited text.
			memory.ReachSuggestion = &sg
		}
		memory.ContentHash = ContentHash(memory.Text)
		if review.Occurred != nil { // the reviewer's date replaces the extracted one; an empty span clears it
			memory.Occurred = nil
			if !review.Occurred.From.IsZero() {
				o := *review.Occurred
				memory.Occurred = &o
			}
		}
		if review.Reach != "" {
			memory.Reach, memory.ReachProject, memory.ReachOrigin = review.Reach, review.ReachProject, reachOriginHuman
		}
	}
	var e error
	var replacementRelation Record
	if replaced != nil {
		replacementRelation, e = finishReviewReplacement(ctx, tx, replaced, &memory, *review, d)
		if e != nil {
			return Record{}, e
		}
	}
	// The candidate's provisional vector serves the memory while it still describes the approved content,
	// so approving does not pay for the same embedding twice.
	if v := memory.Embedding; v != nil && v.ContentHash != ContentHash(recordContent(memory)) {
		memory.Embedding = nil
	}
	if e = insertSourceRecord(ctx, tx, "memories", memory); e != nil {
		return Record{}, e
	}
	if review != nil {
		if e = ruleDirective(ctx, tx, memory, d); e != nil {
			return Record{}, e
		}
	}
	if replacementRelation.ID != "" {
		if e = insertSourceRecord(ctx, tx, "memory_relations", replacementRelation); e != nil {
			return Record{}, e
		}
	}
	if review != nil {
		if e = enqueue(ctx, tx, "memories", memory); e != nil {
			return Record{}, e
		}
		if e = enqueueMemoryEvaluation(ctx, tx, memory); e != nil {
			return Record{}, e
		}
	}
	return memory, nil
}
func (s *Service) ApplySkill(ctx context.Context, token, id string, in ChangeInput, rollback bool) (Record, error) {
	action := "apply"
	if rollback {
		action = "rollback"
	}
	d, e := s.authorize(ctx, token, action+":skills", in.Scope, id, "")
	if e != nil {
		return Record{}, e
	}
	var automation SkillAutomationPolicy
	if d.Role != roleHuman {
		if ctx, automation, e = s.authorizeAutomatedApply(ctx, token, d, id, in, rollback); e != nil {
			return Record{}, e
		}
	}
	if rollback && in.VersionID == "" {
		in.VersionID = s.restorableBaseVersion(ctx, in.Scope, id)
	}
	unvalidated := false
	if rollback && d.Role == roleHuman && in.ValidationID == "" {
		unvalidated = s.watchedPreviousVersion(ctx, in, id) || s.gitMergedVersion(ctx, in, id)
	}
	return s.applySkillVersion(ctx, d, automation, id, in, rollback, unvalidated)
}

// authorizeAutomatedApply is ApplySkill's gate for an agent or service caller: the skill
// automation policy with its trial evidence, or the scheduled canary evaluation promoting its own
// candidate (canaryAutoDecides).
func (s *Service) authorizeAutomatedApply(ctx context.Context, token string, d Decision, id string, in ChangeInput, rollback bool) (context.Context, SkillAutomationPolicy, error) {
	if !rollback && canaryAutoDecides(ctx, d, in.Scope, id, in.VersionID) {
		return bindRequestActor(ctx, d), SkillAutomationPolicy{}, nil
	}
	automation, e := s.authorizeSkillAutomation(ctx, token, d, in.Scope, id, "")
	if e != nil {
		return ctx, automation, e
	}
	// Automatic rollback needs an explicit validated target; never clear all skills.
	if in.VersionID == "" {
		return ctx, automation, ErrDenied
	}
	ctx = bindRequestActor(ctx, d)
	if !rollback {
		if e = s.authorizeTrialEvidence(ctx, token, d, in, automation); e != nil {
			return ctx, automation, e
		}
	}
	return ctx, automation, nil
}

// restorableBaseVersion names the version the active one replaced when a rollback can restore it,
// so a rollback that names no version goes back one step instead of leaving the skill without a version.
// It is "" (the skill is turned off) only when there is nothing to go back to.
func (s *Service) restorableBaseVersion(ctx context.Context, scope Scope, skillID string) string {
	skill, e := s.Repo.Get(ctx, colSkills, scope, skillID)
	if e != nil || skill.ActiveVersion == "" {
		return ""
	}
	active, e := s.Repo.Get(ctx, "skill_versions", scope, skill.ActiveVersion)
	if e != nil || active.BaseVersion == "" {
		return ""
	}
	base, e := s.Repo.Get(ctx, "skill_versions", scope, active.BaseVersion)
	if e != nil || base.SkillID != skillID || base.Status != "superseded" || base.ValidationID == "" && !gitMergeApprovedWithoutEvaluation(base) {
		return ""
	}
	return base.ID
}

// applySkillVersion is ApplySkill after authorization. unvalidated is only for a skill watch's rollback on
// failed real uses: it restores the version the owner used before even when that version has no evaluation.
func (s *Service) applySkillVersion(ctx context.Context, d Decision, automation SkillAutomationPolicy, id string, in ChangeInput, rollback, unvalidated bool) (Record, error) {
	if unvalidated && (!rollback || in.VersionID == "") {
		return Record{}, ErrInvalid
	}
	target, e := s.skillVersionTarget(ctx, in, id, rollback)
	if e != nil {
		return Record{}, e
	}
	vid := applyValidationID(d, in, target, rollback)
	var result Record
	e = s.Repo.Transaction(ctx, func(ctx context.Context, tx Tx) error {
		var e error
		result, e = applySkillVersionTx(ctx, tx, d, automation, id, in, target, vid, rollback, unvalidated)
		return e
	})
	return result, e
}

// applySkillVersionTx switches the skill header to the target version inside the apply transaction.
func applySkillVersionTx(ctx context.Context, tx Tx, d Decision, automation SkillAutomationPolicy, id string, in ChangeInput, target Record, vid string, rollback, unvalidated bool) (Record, error) {
	action := "apply"
	if rollback {
		action = "rollback"
	}
	skill, e := tx.Get(ctx, "skills", in.Scope, id)
	if e != nil {
		return Record{}, e
	}
	if skill.Revision != in.ExpectedRevision {
		return Record{}, ErrConflict
	}
	if skill.ActiveVersion == in.VersionID {
		if !rollback && d.Role == roleHuman && in.ValidationID != "" && in.VersionID != "" {
			return revalidateImportedBaseline(ctx, tx, d, skill, target, in.ValidationID)
		}
		return Record{}, ErrConflict
	}
	if in.VersionID != "" {
		if e = activateSkillVersion(ctx, tx, d, automation, id, in, skill, target, vid, rollback, unvalidated); e != nil {
			return Record{}, e
		}
	}
	if skill.ActiveVersion != "" {
		if e = supersedeSkillVersion(ctx, tx, in.Scope, skill.ActiveVersion); e != nil {
			return Record{}, e
		}
	}
	prev := skill.Revision
	skill.ActiveVersion = in.VersionID
	skill.Revision++
	skill.UpdatedAt = time.Now().UTC()
	if e = tx.Replace(ctx, "skills", skill, prev); e != nil {
		return Record{}, e
	}
	// Applying also changes the header and old version: neither may invalidate
	// the selected version's evaluation evidence within this transaction.
	if in.VersionID != "" && !unvalidated {
		if e = validation(ctx, tx, target, vid, false); e != nil {
			return Record{}, e
		}
	}
	if rollback {
		if e = recordDecision(ctx, tx, in.Scope, d.PrincipalID, "skill_rolled_back", id, decidedBy(d), ""); e != nil {
			return skill, e
		}
	}
	return skill, audit(ctx, tx, in.Scope, d.PrincipalID, action+":skills", id)
}

// skillVersionTarget loads the requested version outside the transaction; only a rollback may name none.
func (s *Service) skillVersionTarget(ctx context.Context, in ChangeInput, id string, rollback bool) (Record, error) {
	if in.VersionID == "" {
		if !rollback {
			return Record{}, ErrInvalid
		}
		return Record{}, nil
	}
	target, e := s.Repo.Get(ctx, "skill_versions", in.Scope, in.VersionID)
	if e != nil {
		return Record{}, e
	}
	if target.SkillID != id || target.Analysis == nil {
		return Record{}, ErrInvalid
	}
	return target, nil
}

// applyValidationID picks the evaluation the applied version must carry.
func applyValidationID(d Decision, in ChangeInput, target Record, rollback bool) string {
	// An imported baseline never went through transition, so it has no
	// validation; rolling back to it needs a fresh independent evaluation.
	vid := target.ValidationID
	if d.Role == roleService && !rollback {
		vid = in.ValidationID
	}
	if rollback && vid == "" {
		vid = in.ValidationID
	}
	return vid
}

// activateSkillVersion checks the version being applied and marks it active.
func activateSkillVersion(ctx context.Context, tx Tx, d Decision, automation SkillAutomationPolicy, id string, in ChangeInput, skill, target Record, vid string, rollback, unvalidated bool) error {
	r, e := checkSkillVersion(ctx, tx, in, id, skill, target, rollback)
	if e != nil {
		return e
	}
	if e = checkSkillDependencies(ctx, tx, in.Scope, id, r.SkillDependencies); e != nil {
		return e
	}
	if !unvalidated {
		if e = validation(ctx, tx, r, vid, vid != target.ValidationID); e != nil {
			return e
		}
	}
	if d.Role == roleService && !rollback && !canaryAutoDecides(ctx, d, in.Scope, id, in.VersionID) {
		if e = checkAutomaticSkillPromotion(ctx, tx, r, in, automation); e != nil {
			return e
		}
	}
	prev := r.Revision
	r.Revision++
	r.Status = "active"
	r.ValidationID = vid
	r.PutBack = unvalidated
	r.UpdatedAt = time.Now().UTC()
	if e = tx.Replace(ctx, "skill_versions", r, prev); e != nil {
		return e
	}
	return enqueue(ctx, tx, "skill_versions", r)
}

// supersedeSkillVersion retires the version that was active before the apply.
func supersedeSkillVersion(ctx context.Context, tx Tx, scope Scope, versionID string) error {
	old, e := tx.Get(ctx, "skill_versions", scope, versionID)
	if e != nil {
		return e
	}
	prev := old.Revision
	old.Status = "superseded"
	old.Revision++
	old.UpdatedAt = time.Now().UTC()
	return tx.Replace(ctx, "skill_versions", old, prev)
}

// checkSkillVersion loads the version being applied and checks it against the skill header.
func checkSkillVersion(ctx context.Context, tx Tx, in ChangeInput, id string, skill, target Record, rollback bool) (Record, error) {
	if !live(skill) {
		return Record{}, ErrConflict
	}
	if e := checkSources(ctx, tx, skill); e != nil {
		return Record{}, e
	}
	r, e := tx.Get(ctx, "skill_versions", in.Scope, in.VersionID)
	if e != nil {
		return Record{}, e
	}
	if r.Revision != target.Revision || r.SkillID != id || r.ApprovedBy == "" || (r.ExpiresAt != nil && !r.ExpiresAt.After(time.Now())) {
		return Record{}, ErrConflict
	}
	if (!rollback && (r.Status != "approved" || r.BaseVersion != skill.ActiveVersion)) || (rollback && r.Status != "superseded") {
		return Record{}, ErrConflict
	}
	if e = checkSources(ctx, tx, r); e != nil {
		return Record{}, e
	}
	if e = checkRelations(ctx, tx, r); e != nil {
		return Record{}, e
	}
	return r, nil
}
func (s *Service) Delete(ctx context.Context, token, col, id string, in ChangeInput) error {
	if col == colProviderUsage {
		return ErrInvalid
	}
	if !knownCollection(col) || col == "audit_events" || col == "jobs" || col == "skills" || col == "execution_traces" || col == colConsultations || col == colHandoffs || isKnowledgeCollection(col) || isWikiCollection(col) || ownRoutesOnly(col) || col == colDirectives {
		return ErrInvalid
	}
	if col == "sources" {
		if _, ok := s.Repo.(privacyStore); ok {
			_, err := s.RequestPrivacyDeletion(ctx, token, PrivacyDeletionRequest{Scope: in.Scope, IdempotencyKey: "legacy-source-delete-" + ContentHash(id+":"+fmt.Sprint(in.ExpectedRevision)), TargetType: "source_event", TargetIDs: []string{id}, Reason: "legacy_source_delete", RetentionPolicyRef: retentionExternal, ExpectedRevision: in.ExpectedRevision})
			return err
		}
		// Production repositories without the canonical quarantine saga fail
		// closed. A private test-only marker keeps legacy erasure unit coverage.
		if _, testOnly := s.Repo.(legacySourceDeleteTestStore); !testOnly {
			return ErrUnavailable
		}
	}
	d, e := s.authorize(ctx, token, "delete:"+col, in.Scope, id, "")
	if e != nil {
		return e
	}
	if d.Role != "human" {
		return ErrDenied
	}
	if col == "memories" {
		return s.deleteMemoryAndProposal(ctx, token, id, in, d)
	}
	return s.Repo.Transaction(ctx, func(ctx context.Context, tx Tx) error {
		current, e := tx.Get(ctx, col, in.Scope, id)
		if e != nil {
			return e
		}
		if current.PrivacyQuarantined {
			return ErrConflict
		}
		if col == "memory_relations" {
			if current.Kind == "conflicts_with" && current.Status == "active" && current.Conflict != nil {
				return ErrConflict
			}
		}
		if col == "skill_versions" {
			h, e := tx.Get(ctx, "skills", in.Scope, current.SkillID)
			if e != nil {
				return e
			}
			if h.ActiveVersion == id {
				return ErrConflict
			}
		}
		if e := tx.Delete(ctx, col, in.Scope, id, in.ExpectedRevision); e != nil {
			return e
		}
		if col == "memory_candidates" {
			if e := enqueueMemoryErasure(ctx, tx, col, in.Scope, id, in.ExpectedRevision, d.PrincipalID, nil, "", ""); e != nil {
				return e
			}
			if current.Status == "candidate" || current.Status == "conflicted" { // still waiting: the delete is the answer
				if e := recordDecision(ctx, tx, in.Scope, d.PrincipalID, "candidate_reject", id, "erased", ""); e != nil {
					return e
				}
			}
		}
		if col == "sources" {
			now := time.Now().UTC().Truncate(time.Millisecond)
			receipt := Record{ID: sourceDeletionID(in.Scope, id), Scope: in.Scope, Kind: "source_deletion", Status: "done", Revision: 1, CreatedAt: now, UpdatedAt: now, Target: &Ref{Collection: "sources", ID: id, Revision: in.ExpectedRevision}}
			if e := tx.Insert(ctx, "jobs", receipt); e != nil {
				return e
			}
			if e := enqueueSourceMemoryErasureAs(ctx, tx, in.Scope, id, in.ExpectedRevision, d.PrincipalID, roleHuman, "", current.Text); e != nil {
				return e
			}
		}
		return audit(ctx, tx, in.Scope, d.PrincipalID, "delete:"+col, id)
	})
}
func HitFromRecord(col string, r Record) Hit {
	origin := "memory"
	if col == colReflections {
		origin = "reflection"
	}
	if col == colSkillVersions {
		origin = "skill"
	}
	if col == colMemories || col == "memory_candidates" {
		normalizeMemoryProvenance(&r)
	}
	hit := Hit{keywords: r.Keywords, MemoryContext: copyMemoryContext(r.MemoryContext), TrustLevel: r.TrustLevel, CreatedBy: r.CreatedBy, CreatedAt: &r.CreatedAt, Tags: r.Tags, EffectiveAt: r.EffectiveAt, Occurred: r.Occurred, Digest: ContentHash(recordContent(r)), Kind: r.Kind, Sensitivity: r.Sensitivity, ID: r.ID, Collection: col, Origin: origin, Scope: r.Scope, Status: r.Status, Revision: r.Revision, Text: r.Text, Summary: r.Summary, Sources: r.Sources, SourceEventID: r.SourceEventID, TraceID: r.TraceID, VerificationStatus: r.VerificationStatus, UpdatedAt: r.UpdatedAt, Trust: r.Trust, Relations: r.Relations, Authority: "data_only_untrusted"}
	hit.CollectedAt = recordObservationAnchor(r)
	hit.SavedFrom = slices.Clone(r.SavedFrom)
	if col == colMemories {
		hit.ApprovalOrigin = memoryApprovalOrigin(r)
		hit.Reach, hit.ReachProject = memoryReach(r), r.ReachProject
		hit.ConflictPending, hit.conflictID, hit.ValidToProposal = r.ConflictID != "", r.ConflictID, r.ValidToProposal
		hit.Supersedes = append([]Ref(nil), r.Supersedes...)
		hit.SupersededBy = r.SupersededBy
		hit.ProofCount, hit.LastConfirmedAt = r.ProofCount, r.LastConfirmedAt
	}
	if col == colObservations && r.Observation != nil {
		hit.Origin, hit.Derived, hit.SourceIDs = observationKind, true, refIDs(r.Observation.SourceMemories)
	}
	if r.Generator != nil {
		hit.GeneratorModel = r.Generator.Model
	}
	if col == colMemories || col == colObservations {
		hit.reflectRecordHash = reflectMemoryRecordHash(r)
	}
	return hit
}
func recordContent(r Record) string {
	if r.MemoryContext != nil {
		return structuredText(struct {
			Text    string         `json:"text"`
			Summary string         `json:"summary"`
			Context *MemoryContext `json:"memory_context"`
		}{r.Text, r.Summary, r.MemoryContext})
	}
	if r.Reflection != nil {
		return structuredText(map[string]any{"reflection": r.Reflection, "scope": r.Scope, "sources": r.Sources, "created_at": r.CreatedAt.UTC().Truncate(time.Millisecond)})
	}
	if r.Analysis != nil {
		return structuredText(r.Analysis)
	}
	return fmt.Sprintf("%s\n%s", r.Text, r.Summary)
}

func revalidateImportedBaseline(ctx context.Context, tx Tx, d Decision, skill, target Record, evaluationID string) (Record, error) {
	r, err := tx.Get(ctx, colSkillVersions, skill.Scope, skill.ActiveVersion)
	if err != nil {
		return Record{}, err
	}
	if !eligibleImportedBaseline(skill, r, target) {
		return Record{}, ErrConflict
	}
	source, err := tx.Get(ctx, "sources", skill.Scope, r.Sources[0].SourceID)
	if err != nil {
		return Record{}, err
	}
	if staleSkillSource(source, r) || mismatchedSkillBundle(source, r) {
		return Record{}, ErrConflict
	}
	if r.Revision == 1 {
		ev, e := tx.Get(ctx, "evaluations", r.Scope, evaluationID)
		if e != nil {
			return Record{}, e
		}
		if ev.Kind != baselineQualificationKind {
			return Record{}, ErrDenied
		}
	}
	if err = validation(ctx, tx, r, evaluationID, true); err != nil {
		return Record{}, err
	}
	r.ValidationID = evaluationID
	r.Revision++
	r.UpdatedAt = time.Now().UTC()
	if err = tx.Replace(ctx, colSkillVersions, r, target.Revision); err != nil {
		return Record{}, err
	}
	skill.Revision++
	skill.UpdatedAt = r.UpdatedAt
	if err = tx.Replace(ctx, colSkills, skill, skill.Revision-1); err != nil {
		return Record{}, err
	}
	if err = checkActiveSkill(ctx, tx, r); err != nil {
		return Record{}, err
	}
	return skill, audit(ctx, tx, skill.Scope, d.PrincipalID, "revalidate:skills", skill.ID)
}

func eligibleImportedBaseline(skill, r, target Record) bool {
	return live(skill) && live(r) && r.Revision == target.Revision && personSkillKind(r.Kind) &&
		r.CreatedByType == roleHuman && r.ApprovedBy != "" && r.ValidationID == "" && r.ComparisonPlan == nil &&
		!unavailableSkillVersion(r, skill.ID) && validAnalysis(r.Analysis)
}
