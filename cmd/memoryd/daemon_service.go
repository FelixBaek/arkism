package main

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/FelixBaek/arkism/internal/memory"
)

func newDaemonService(ctx context.Context, pg *memory.Postgres, cfg daemonOptions, store, standalone, syntheticHandoff string, auth memory.Authorizer, embed memory.Embedder) (*memory.Service, error) {
	candidateLimit := 0
	if raw := os.Getenv("MEMORY_CANDIDATE_DAILY_LIMIT"); raw != "" {
		var e error
		candidateLimit, e = strconv.Atoi(raw)
		if e != nil || candidateLimit < 0 || candidateLimit > 100000 {
			return nil, daemonUsageError{"MEMORY_CANDIDATE_DAILY_LIMIT must be 0-100000"}
		}
	}
	if candidateLimit == 0 {
		slog.Warn("MEMORY_CANDIDATE_DAILY_LIMIT is unset or 0; every AI-written memory candidate will be refused")
	}
	modelLimit, rereadLimit, e := dailyLimitsFromEnv()
	if e != nil {
		return nil, e
	}
	passages, e := reflectPassagesFromEnv()
	if e != nil {
		return nil, e
	}
	mergeSimilarity, gateBudget, e := captureGateFromEnv()
	if e != nil {
		return nil, e
	}
	costRates, e := costRatesFromEnv()
	if e != nil {
		return nil, e
	}
	oauth, err := mcpOAuth()
	if err != nil {
		return nil, during("the MCP sign-in settings", err, "ARKISM_PUBLIC_URL", "MEMORY_WORKER_TOKEN")
	}
	reranker, err := configuredReranker()
	if err != nil {
		return nil, during("the reranker settings", err, "ARKISM_RERANK_URL")
	}
	objects, err := memory.BlobObjectStoreFromEnv()
	if err != nil {
		return nil, during("the object storage settings", err, "MEMORY_BLOB_*")
	}
	svc := &memory.Service{BlobObjects: objects, OAuth: oauth, SyntheticHandoff: syntheticHandoff == "1", BlobDirectory: os.Getenv("MEMORY_BLOB_DIRECTORY"), Repo: pg, Auth: auth, Embedder: embed, CandidateDailyLimit: candidateLimit, ModelDailyLimit: modelLimit, ReflectRereadDailyLimit: rereadLimit, ReflectPassages: passages, CaptureMergeSimilarity: mergeSimilarity, CaptureGateBudget: gateBudget, CostRates: costRates,
		Reranker: reranker, RecallGraph: os.Getenv("ARKISM_RECALL_GRAPH") == "1"}

	if err := configurePersonSignIn(svc); err != nil {
		return nil, during("the sign-in settings", err)
	}
	if err := setCaptureRuntimeID(svc, standalone, os.Getenv("MEMORY_CAPTURE_RUNTIME_ID")); err != nil {
		return nil, err
	}
	if err := configureReviewClassifier(svc, cfg); err != nil {
		return nil, during("the review classifier", err, "MEMORY_REVIEW_CLASSIFIER")
	}
	if err := configureDaemonPolicies(svc); err != nil {
		return nil, during("the policy settings", err)
	}
	if err := configureDaemonDynamics(ctx, svc, cfg); err != nil {
		return nil, during("the dynamics configuration", err)
	}
	if err := configureDaemonStorage(ctx, svc, cfg, store); err != nil {
		return nil, during("the file directory", err, "MEMORY_BLOB_DIRECTORY", "MEMORY_WORKER_TOKEN")
	}
	if err := configureDaemonProviders(svc, cfg); err != nil {
		return nil, during("the model and file settings", err)
	}
	return svc, nil
}
func configureDaemonPolicies(svc *memory.Service) error {
	var e error
	if svc.Public, e = publicModeFromEnv(); e != nil {
		return e
	}
	if svc.SpaceTemplate, e = memory.LoadSpaceTemplate(os.Getenv("ARKISM_SPACE_DEFAULT_TEMPLATE")); e != nil {
		return during("the space template", e, "ARKISM_SPACE_DEFAULT_TEMPLATE")
	}
	if e = configureDaemonExtensions(svc); e != nil {
		return e
	}
	if svc.SpaceTemplate != nil {
		svc.SpaceTemplate.Auto = os.Getenv("ARKISM_SPACE_TEMPLATE_AUTO") == "1"
	}
	svc.ModelBudgetPolicy, e = memory.ParseModelBudgetPolicy(os.Getenv("MEMORY_MODEL_BUDGET_POLICY"))
	if e != nil {
		return during("the model budget policy", e, "MEMORY_MODEL_BUDGET_POLICY")
	}
	svc.MemoryReviewPolicies, e = memory.ParseMemoryReviewPolicies(os.Getenv("MEMORY_REVIEW_POLICIES"))
	if e != nil {
		return during("the review policies", e, "MEMORY_REVIEW_POLICIES")
	}
	svc.SkillAutomationPolicies, e = memory.ParseSkillAutomationPolicies(os.Getenv("MEMORY_SKILL_AUTOMATION_POLICIES"))
	if e != nil {
		return during("the skill automation policies", e, "MEMORY_SKILL_AUTOMATION_POLICIES")
	}
	if e = configureSealingKeys(svc); e != nil {
		return e
	}
	svc.WebhookAllowPrivate = os.Getenv("ARKISM_WEBHOOK_ALLOW_PRIVATE") == "1"
	svc.URLAllowPrivate = os.Getenv("ARKISM_URL_ALLOW_PRIVATE") == "1"
	configureConnectors(svc)
	return nil
}

// configureSealingKeys reads the key that encrypts kept conversations and the ones that seal webhook secrets and
// connector grants. Those two are derived from the first when they have no variable of their own, so webhooks and
// connectors work on the desktop app's server and in Docker without another secret. A server that gets a variable
// later still opens what the derived key sealed.
func configureSealingKeys(svc *memory.Service) (err error) {
	if svc.SessionArchiveKey, err = hexKeyFromEnv("MEMORY_SESSION_ARCHIVE_KEY"); err != nil {
		return err
	}
	for _, k := range []struct {
		name        string
		derive      func(archiveKey []byte) ([]byte, error)
		key, before *[]byte
	}{
		{"MEMORY_WEBHOOK_KEY", memory.DeriveWebhookKey, &svc.WebhookKey, &svc.WebhookKeyBefore},
		{"MEMORY_CONNECTOR_KEY", memory.DeriveConnectorKey, &svc.ConnectorKey, &svc.ConnectorKeyBefore},
	} {
		if *k.key, err = hexKeyFromEnv(k.name); err != nil {
			return err
		}
		if svc.SessionArchiveKey == nil {
			continue
		}
		place := k.key
		if *k.key != nil {
			place = k.before
		}
		if *place, err = k.derive(svc.SessionArchiveKey); err != nil {
			return err
		}
	}
	return nil
}

// hexKeyFromEnv is the 32-byte key a variable holds as hex, nil when it is unset.
func hexKeyFromEnv(name string) ([]byte, error) {
	raw := os.Getenv(name)
	if raw == "" {
		return nil, nil
	}
	key, err := hex.DecodeString(raw)
	if err != nil || len(key) != 32 {
		return nil, daemonUsageError{name + " must be 32 bytes of hex (64 digits)"}
	}
	return key, nil
}

// configureConnectors reads the connector settings: the OAuth callback and each
// provider app's client. Without them no connector can connect.
func configureConnectors(svc *memory.Service) {
	svc.ConnectorRedirectURL = strings.TrimSpace(os.Getenv("ARKISM_CONNECTOR_REDIRECT_URL"))
	svc.ConnectorSchedule = os.Getenv("MEMORY_CONNECTOR_SYNC") == "on"
	svc.ConnectorApps = map[string]memory.ConnectorApp{}
	for _, app := range []string{"google", "notion"} {
		prefix := "ARKISM_" + strings.ToUpper(app) + "_"
		svc.ConnectorApps[app] = memory.ConnectorApp{ClientID: strings.TrimSpace(os.Getenv(prefix + "CLIENT_ID")), ClientSecret: strings.TrimSpace(os.Getenv(prefix + "CLIENT_SECRET"))}
	}
}
func configureDaemonStorage(ctx context.Context, svc *memory.Service, cfg daemonOptions, store string) error {
	blobReady, cancelBlobReady := context.WithTimeout(ctx, 10*time.Second)
	if store == "postgres" {
		// Startup binding is maintenance work; HTTP requests still bind their
		// own principal (including an explicit empty token) in the handler.
		blobReady = memory.ContextWithPostgresToken(blobReady, os.Getenv("MEMORY_WORKER_TOKEN"))
		svc.ReadinessToken = os.Getenv("MEMORY_WORKER_TOKEN")
		// Failed skill.usage traces are evaluated by this service principal (operator-approved 2026-09-23).
		svc.ReflectionToken = os.Getenv("MEMORY_WORKER_TOKEN")
		// An instant activation for a write-only caller (API key, OAuth grant) runs as this service principal.
		svc.ActivationToken = os.Getenv("MEMORY_WORKER_TOKEN")
		// MEMORY_SKILL_SCOPE=workspace/project/user: canonical skills other runtimes resolve from.
		if parts := strings.Split(os.Getenv("MEMORY_SKILL_SCOPE"), "/"); len(parts) == 3 {
			svc.SkillScope = memory.Scope{WorkspaceID: parts[0], ProjectID: parts[1], UserID: parts[2]}
		}
	}
	e := checkWorkerToken(blobReady, svc, svc.CheckBlobStorage(blobReady))
	cancelBlobReady()
	return e
}

// checkWorkerToken names the server's own token when nobody holds it any more. The file folder is opened with
// it, so that is why the folder stays shut; without a folder the server starts and only its background work fails.
func checkWorkerToken(ctx context.Context, svc *memory.Service, failed error) error {
	pg, ok := svc.Repo.(*memory.Postgres)
	if !ok || svc.ReadinessToken == "" {
		return failed
	}
	var problem *memory.StoreProblem
	if !errors.As(pg.CheckWorkerToken(ctx, svc.ReadinessToken), &problem) || !errors.Is(problem, memory.ErrDenied) {
		return failed
	}
	if failed == nil {
		slog.Warn(problem.Problem)
		return nil
	}
	return problem
}
func configureDaemonProviders(svc *memory.Service, cfg daemonOptions) error {
	key := os.Getenv("MEMORY_UNSPLASH_ACCESS_KEY")
	if key == "" {
		key = os.Getenv("ARKISM_UNSPLASH_KEY") // same key, the shorter name the app docs use
	}
	if key != "" {
		svc.Unsplash = &memory.Unsplash{Key: key}
	}
	svc.LLMTraceContent = os.Getenv("ARKISM_LLM_TRACE_CONTENT") == "1" // model call traces keep redacted text
	svc.AuditBodies = os.Getenv("ARKISM_AUDIT_BODIES") == "1"          // audit events keep the redacted JSON request body
	// Which operations get a trace row: comma lists, a trailing * matches a prefix.
	svc.LLMTraceInclude, svc.LLMTraceExclude = envList("ARKISM_LLM_TRACE_OPERATIONS"), envList("ARKISM_LLM_TRACE_EXCLUDE_OPERATIONS")
	svc.Prometheus = memory.PrometheusConfig{Enabled: os.Getenv("ARKISM_PROMETHEUS") == "1", Token: os.Getenv("ARKISM_PROMETHEUS_TOKEN")}
	config, err := configuredServerLLM(cfg.Recovery)
	if err != nil {
		return during("the server model settings", err, "SKILL_LLM_ENDPOINT_URL", "SKILL_LLM_BASE_URL", "SKILL_LLM_MODEL", "SKILL_LLM_PROTOCOL", "SKILL_LLM_PRESET")
	}
	if err := configureTerraText(svc, config, cfg.Recovery); err != nil {
		return during("the local text model", err, "MEMORY_LOCAL_TERRA_TEXT", "MEMORY_LOCAL_TERRA_SKILLS")
	}
	if config.Configured() {
		svc.Analyzer = &memory.ChatSkillAnalyzer{Config: config}
		svc.Drafter = &memory.ChatSkillDrafter{Config: config}
		// MEMORY_DREAM_MODEL: the model the dream's generative stages call on the server model's endpoint.
		if model := os.Getenv("MEMORY_DREAM_MODEL"); model != "" {
			svc.DreamModel = config
			svc.DreamModel.Model = model
		}
		// ARKISM_REFLECT_REREAD=on: a reflect answer first has a model copy the conversation lines it needs
		// (ARKISM_REFLECT_REREAD_MODEL names a cheaper model on the same endpoint).
		if v := os.Getenv("ARKISM_REFLECT_REREAD"); v == "on" || v == "1" {
			reread := config
			if model := os.Getenv("ARKISM_REFLECT_REREAD_MODEL"); model != "" {
				reread.Model = model
			}
			svc.ReflectReread = &memory.ChatWikiLLM{Config: reread}
		}
		if os.Getenv("ARKISM_WIKI") == "on" { // optional LLM-Wiki jobs, off by default
			// MEMORY_FILE_VISION=1: the model reads uploaded images and scanned PDFs.
			svc.Wiki = &memory.ChatWikiLLM{Config: config, Vision: os.Getenv("MEMORY_FILE_VISION") == "1", Batch: os.Getenv("MEMORY_EXTRACT_BATCH") == "1"}
		} else { // a file a person uploads is still extracted; the other model features stay off
			svc.ExtractModel = &memory.ChatWikiLLM{Config: config}
		}
	}
	if !cfg.Recovery {
		warnNeedsModel(svc)
	}
	svc.SignalRankingOff = os.Getenv("ARKISM_RANK_SIGNAL") == "off" // recall ranking ignores judged outcomes
	// Empty: no web screens, and GET / keeps the plain text.
	if err := svc.SetWebUIDir(os.Getenv("ARKISM_WEB_UI_DIR")); err != nil {
		return during("the web screens", err, "ARKISM_WEB_UI_DIR")
	}
	if cfg.Recovery {
		return nil
	}
	if err := configureDaemonAnthropic(svc); err != nil {
		return err
	}
	configureDaemonRouting(svc)
	transcriber, err := memory.TranscriberFromEnv() // MEMORY_TRANSCRIBE_*: uploaded audio becomes text
	if transcriber != nil {
		svc.Transcriber = transcriber
	}
	if err != nil {
		return during("the transcription settings", err, "MEMORY_TRANSCRIBE_*")
	}
	svc.Files, err = memory.FileSettingsFromEnv() // MEMORY_FILE_*: upload limits and reader order
	return during("the file settings", err, "MEMORY_FILE_*")
}
func configureDaemonAnthropic(svc *memory.Service) error {
	if os.Getenv("ARKISM_ANTHROPIC_SKILL_DRAFTER") != "1" {
		return nil
	}

	keyFile := os.Getenv("ARKISM_ANTHROPIC_KEY_FILE")
	key, err := os.ReadFile(keyFile)
	if err != nil || strings.TrimSpace(string(key)) == "" || os.Getenv("ARKISM_ANTHROPIC_WORKSPACE_ID") == "" || svc.ModelBudgetPolicy == nil {
		return daemonUsageError{"Anthropic skill drafter requires key file, workspace and model budget policy"}
	}
	svc.Drafter = &memory.AnthropicSkillDrafter{Service: svc, APIKey: strings.TrimSpace(string(key)), WorkspaceID: os.Getenv("ARKISM_ANTHROPIC_WORKSPACE_ID"), BudgetScope: svc.ModelBudgetPolicy.Scope}
	return nil
}
func configureDaemonRouting(svc *memory.Service) {

	// Skill routing: Cloudflare Clef-flash when its account and token are set, with Jev as the spare; else Jev alone.
	var jev memory.MeteredSkillJudge
	var jevPicker memory.ModelPicker
	if key := os.Getenv("TYPESAFE_API_KEY"); key != "" {
		j := &memory.JevJudge{APIKey: key}
		jev, jevPicker = j, j
	}
	var clef *memory.JevJudge
	if account, token := os.Getenv("CLOUDFLARE_ACCOUNT_ID"), os.Getenv("CLOUDFLARE_AI_TOKEN"); account != "" && token != "" {
		clef = memory.NewClefJudge(account, token)
		svc.ReviewPrescorer = clef // the host reviewer's optional pre-score (ARKISM_REVIEW_TIERS=rules,clef,llm)
	}
	// Every engine this server can run, by name: 설정 › 역할별 모델 may pick one per scope (role_models.go).
	judges, pickers := map[string]memory.SkillJudge{}, map[string]memory.ModelPicker{}
	if analyzer, ok := svc.Analyzer.(*memory.ChatSkillAnalyzer); ok && analyzer.TextModel != nil {
		judges["codex"] = &memory.CodexSkillJudge{Model: analyzer.TextModel}
	}
	if jev != nil {
		judges["jev"], pickers["jev"] = jev, jevPicker
	}
	if clef != nil {
		judges["clef"], pickers["clef"] = &memory.FallbackJudge{Primary: clef, Secondary: jev}, clef // 라우팅: Clef picks the model
	}
	// The server default: ARKISM_SKILL_JUDGE and ARKISM_MODEL_JUDGE are fixed (rules / the fixed model), clef or jev;
	// unset prefers Clef, then Jev.
	pickJudge := func(env string) string {
		switch os.Getenv(env) {
		case "fixed":
			return "fixed"
		case "jev":
			return "jev"
		}
		if clef != nil {
			return "clef"
		}
		return "jev"
	}
	svc.Router = judges[pickJudge("ARKISM_SKILL_JUDGE")]
	svc.ModelPicker = pickers[pickJudge("ARKISM_MODEL_JUDGE")]
	svc.SkillCandidates = memory.SettingIn("ARKISM_SKILL_CANDIDATES", 1, 8, 0, strconv.Atoi)
	// 라우팅 with the user's own chat model (Ollama, OpenAI, OpenRouter…): replaces Clef or Jev for picking models.
	if endpoint, model := os.Getenv("ARKISM_ROUTING_PICKER_URL"), os.Getenv("ARKISM_ROUTING_PICKER_MODEL"); endpoint != "" && model != "" {
		pickers["chat"] = &memory.ChatModelPicker{Endpoint: endpoint, APIKey: os.Getenv("ARKISM_ROUTING_PICKER_KEY"), Model: model}
		svc.ModelPicker = pickers["chat"]
	}
	svc.Judges, svc.Pickers = judges, pickers
}

// envList reads a comma-separated variable; blanks are dropped.
func envList(name string) []string {
	var out []string
	for part := range strings.SplitSeq(os.Getenv(name), ",") {
		if part = strings.TrimSpace(part); part != "" {
			out = append(out, part)
		}
	}
	return out
}

// reflectPassagesDefault is ARKISM_REFLECT_PASSAGES when unset.
const reflectPassagesDefault = 0

// dailyLimitsFromEnv reads the daily caps on model calls: MEMORY_MODEL_DAILY_LIMIT and
// ARKISM_REFLECT_REREAD_DAILY_LIMIT; 0 (unset) keeps the default cap.
func dailyLimitsFromEnv() (model, reread int, err error) {
	if model, err = dailyLimitFromEnv("MEMORY_MODEL_DAILY_LIMIT"); err == nil {
		reread, err = dailyLimitFromEnv("ARKISM_REFLECT_REREAD_DAILY_LIMIT")
	}
	return model, reread, err
}

func dailyLimitFromEnv(name string) (int, error) {
	raw := os.Getenv(name)
	if raw == "" {
		return 0, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 1 || n > 100000 {
		return 0, daemonUsageError{name + " must be 1-100000"}
	}
	return n, nil
}

// reflectPassagesFromEnv reads ARKISM_REFLECT_PASSAGES; unset keeps the default.
func reflectPassagesFromEnv() (int, error) {
	raw := os.Getenv("ARKISM_REFLECT_PASSAGES")
	if raw == "" {
		return reflectPassagesDefault, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 0 || n > memory.ReflectPassagesMax {
		return 0, daemonUsageError{fmt.Sprintf("ARKISM_REFLECT_PASSAGES must be 0-%d", memory.ReflectPassagesMax)}
	}
	return n, nil
}

// captureGateFromEnv reads the capture merge gate's MEMORY_CAPTURE_MERGE_SIMILARITY and
// MEMORY_CAPTURE_GATE_BUDGET; 0 (unset) is the service default for each.
func captureGateFromEnv() (float64, time.Duration, error) {
	similarity, budget := 0.0, time.Duration(0)
	if raw := os.Getenv("MEMORY_CAPTURE_MERGE_SIMILARITY"); raw != "" {
		var err error
		similarity, err = strconv.ParseFloat(raw, 64)
		if err != nil || similarity <= 0 || similarity > 1 {
			return 0, 0, daemonUsageError{"MEMORY_CAPTURE_MERGE_SIMILARITY must be above 0 and at most 1"}
		}
	}
	if raw := os.Getenv("MEMORY_CAPTURE_GATE_BUDGET"); raw != "" {
		var err error
		budget, err = time.ParseDuration(raw)
		if err != nil || budget <= 0 || budget > 40*time.Second { // under the 45s request timeout
			return 0, 0, daemonUsageError{"MEMORY_CAPTURE_GATE_BUDGET must be a duration up to 40s"}
		}
	}
	return similarity, budget, nil
}

func setCaptureRuntimeID(svc *memory.Service, standalone, id string) error {
	if id == "" {
		return nil
	}
	raw, err := hex.DecodeString(id)
	if standalone != "true" || err != nil || len(raw) != 32 || id != strings.ToLower(id) {
		return daemonUsageError{"MEMORY_CAPTURE_RUNTIME_ID is 64 lowercase hex digits and needs MEMORY_LOCAL_STANDALONE=true"}
	}
	svc.CaptureRuntimeID = id
	return nil
}

func configureReviewClassifier(svc *memory.Service, cfg daemonOptions) error {
	if !cfg.Recovery {
		if path := os.Getenv("MEMORY_REVIEW_CLASSIFIER"); path != "" {
			classifier, err := memory.LoadReviewClassifier(path)
			if err != nil {
				return err
			}
			svc.ReviewClassifier = classifier
		}
	}
	return nil
}
