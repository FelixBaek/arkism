// memoryd runs the API and the leased embedding worker against a dedicated
// PostgreSQL database. It never connects to Design databases or Qdrant.
package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"math"
	"net"
	"os"
	"os/signal"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"
	_ "time/tzdata" // Windows and minimal images have no zone database, so "Asia/Seoul" would be refused

	"github.com/FelixBaek/arkism/internal/memory"
)

func main() {
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stderr, nil)))
	if err := run(); err != nil {
		slog.Error(daemonFailureMessage(err))
		os.Exit(1)
	}
}

// restoreFailureMessages names, for each state a restore leaves behind, the
// next command of guide/backup-restore.md. Every writer stays stopped meanwhile.
var restoreFailureMessages = []struct {
	err     error
	message string
}{
	{memory.ErrBlobStoreOtherDatabase, "MEMORY_BLOB_DIRECTORY is bound to another database, as after loading a dump into a new one; with every writer stopped run memoryd --adopt-restored-blobs --restored-dump <the dump file the database was loaded from> (guide/backup-restore.md, Restore step 3)"},
	{memory.ErrRestoredBlobsPending, "MEMORY_BLOB_DIRECTORY holds restored files not yet adopted (.restore-pending); with every writer stopped run memoryd --adopt-restored-blobs (guide/backup-restore.md, Restore step 3)"},
	{memory.ErrRecoveryWritesPaused, "database writes are paused by the recovery write gate; on the arkism_init connection read it with memoryd --recovery-write-gate status --expected-storage-identity <storage identity>, then resume it with memoryd --recovery-write-gate resume --expected-storage-identity <storage identity> --expected-write-generation <generation>"},
	{memory.ErrRestoreReviewPending, "this restored database waits for the deletion replay review; replay deletions with memoryd --recovery, then run memoryd --release-restore-review on the arkism_init connection (guide/backup-restore.md, Restore steps 4-5)"},
	{memory.ErrNativeRestoreReviewPending, "this restored database waits for native recovery; memoryd --release-restore-review on the arkism_init connection clears that when the database holds no native dynamics records and keeps the server closed when it does (guide/backup-restore.md, Restore step 5)"},
}

func run() error {
	cfg := daemonFlags()
	if err := configureLogging(cfg.LogLevel); err != nil {
		return daemonStepError{"the log level must be debug, info, warn or error", err}
	}
	standalone, err := validateDaemonOptions(cfg)
	if err != nil {
		return err
	}
	mode, _ := daemonMode(cfg)
	warnSettings(mode, os.Environ())
	cfg, err = prepareDaemonDynamics(cfg)
	if err != nil {
		return during("the dynamics configuration", err)
	}
	store, err := configuredStore()
	if err != nil {
		return err
	}
	synthetic, err := validateSyntheticDaemon(cfg, store)
	if err != nil {
		return during("the synthetic mode settings", err, "MEMORY_SYNTHETIC_HANDOFF", "MEMORY_EMBEDDER", "MEMORY_SEMANTIC_RETRIEVAL", "MEMORY_DATABASE_URL")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	closeDiagnostics, err := startDiagnostics(ctx, cfg.Pprof, os.Getenv("MEMORY_DIAGNOSTICS_TOKEN"))
	if err != nil {
		return err
	}
	defer closeDiagnostics()
	op, cancel := context.WithTimeout(ctx, 15*time.Second)
	pg, err := memory.NewPostgres(op, os.Getenv("MEMORY_DATABASE_URL"))
	cancel()
	if err != nil {
		return during("the database", err, "MEMORY_DATABASE_URL")
	}
	defer pg.Close()
	if cfg.usesWorkerToken() {
		ctx = memory.ContextWithPostgresToken(ctx, os.Getenv("MEMORY_WORKER_TOKEN"))
	}
	if snapshotDaemonMode(mode) {
		_, err := runDaemonMaintenance(ctx, pg, cfg, standalone)
		return err
	}
	if err := configureDaemonPostgres(pg, cfg); err != nil {
		return err
	}
	if handled, err := runDaemonMaintenance(ctx, pg, cfg, standalone); handled {
		return err
	}
	if !cfg.Recovery {
		if err := checkDaemonReadiness(ctx, pg); err != nil {
			return during("the database schema", err, "MEMORY_DATABASE_URL")
		}
	}
	auth, err := configuredAuthorizer(pg, standalone)
	if err != nil {
		return during("the token check", err)
	}
	selection, stopSidecar, err := startModels(ctx, cfg)
	if err != nil {
		return during("the embedder", err, "MEMORY_EMBEDDER", "TEI_ENDPOINT_URL", "OLLAMA_ENDPOINT_URL", "OLLAMA_MODEL")
	}
	defer stopSidecar()
	setModelVectorDistance(pg, selection.Embedder)
	if cfg.Reindex {
		return runDaemonReindex(ctx, pg, selection.Embedder, cfg.ReindexMemory)
	}
	warnEmbeddingSpace(spaceCheckContext(ctx, cfg), pg, selection.Embedder, slog.Default())
	defer closeDaemonExtensions()
	svc, err := newDaemonService(ctx, pg, cfg, store, standalone, synthetic, auth, selection.Embedder)
	if err != nil {
		return startupError(err)
	}
	svc.EmbedderSelection = selection.Code
	if cfg.Consolidate != "" {
		return runDaemonConsolidate(ctx, svc, cfg)
	}
	stopTelemetry, err := startTelemetry(svc)
	if err != nil {
		return during("the telemetry export", err, "ARKISM_OTLP_ENDPOINT", "ARKISM_OTLP_METRICS_ENDPOINT")
	}
	defer stopTelemetry()
	return serveDaemon(ctx, svc, cfg)
}

// startTelemetry starts the OTLP span and metrics exports, each off by default.
func startTelemetry(svc *memory.Service) (func(), error) {
	stops := []func(){}
	stopAll := func() {
		for _, stop := range stops {
			stop()
		}
	}
	if endpoint := os.Getenv("ARKISM_OTLP_ENDPOINT"); endpoint != "" { // request tracing
		ratio := memory.SettingIn("ARKISM_OTLP_SAMPLE_RATIO", 0, 1, 1, memory.ParseFraction)
		stop, err := memory.StartTracing(endpoint, os.Getenv("ARKISM_OTLP_SERVICE_NAME"), ratio)
		if err != nil {
			return nil, err
		}
		stops = append(stops, stop)
	}
	if endpoint := os.Getenv("ARKISM_OTLP_METRICS_ENDPOINT"); endpoint != "" { // metrics push
		every, err := time.ParseDuration(cmp.Or(os.Getenv("ARKISM_OTLP_METRICS_INTERVAL"), "30s"))
		if err != nil {
			stopAll()
			return nil, daemonUsageError{"ARKISM_OTLP_METRICS_INTERVAL must be a duration such as 30s"}
		}
		stop, err := memory.StartMetricsExport(svc, endpoint, os.Getenv("ARKISM_OTLP_SERVICE_NAME"), every)
		if err != nil {
			stopAll()
			return nil, err
		}
		stops = append(stops, stop)
	}
	return stopAll, nil
}
func checkDaemonReadiness(ctx context.Context, pg *memory.Postgres) error {

	ready, cancelReady := context.WithTimeout(ctx, 30*time.Second)
	defer cancelReady()
	restore := pg.CheckRestorePublication(ctx)
	schema := pg.SearchReady(ready)
	for _, known := range restoreFailureMessages {
		if errors.Is(restore, known.err) {
			return restore
		}
	}
	// The restore check reads tables an unmigrated database lacks: the schema error says that plainly.
	return cmp.Or(schema, restore)
}
func runDaemonReindex(ctx context.Context, pg *memory.Postgres, embed memory.Embedder, target string) error {
	if embed == nil {
		return daemonUsageError{"-reindex needs an embedder; set MEMORY_EMBEDDER to the one the server uses"}
	}
	var queued int
	var err error
	if target == "" {
		queued, err = pg.EnqueueReindex(ctx, embed.Space())
	} else {
		fields := strings.Split(target, "/")
		if len(fields) != 5 || fields[4] == "" {
			return daemonUsageError{"-reindex-memory takes workspace/project/user/agent/memory-id"}
		}
		scope := memory.Scope{WorkspaceID: fields[0], ProjectID: fields[1], UserID: fields[2], AgentID: fields[3]}
		queued, err = pg.EnqueueMemoryReindex(ctx, embed.Space(), scope, fields[4])
	}
	if err != nil {
		return err
	}
	fmt.Printf("{\"queued\":%d,\"space\":%q}\n", queued, embed.Space())
	return nil
}

func costRatesFromEnv() (memory.CostRates, error) {
	const rule = " must be a price in US dollars above 0 and at most 1000"
	perMillion := func(name string) (int64, error) {
		raw := os.Getenv(name)
		if raw == "" {
			return 0, nil
		}
		value, err := strconv.ParseFloat(raw, 64)
		if err != nil || value <= 0 || value > 1000 {
			return 0, daemonUsageError{name + rule}
		}
		return int64(math.Round(value * 1_000_000)), nil
	}
	perRequest := func(name string) (int64, error) {
		raw := os.Getenv(name)
		if raw == "" {
			return 0, nil
		}
		value, err := strconv.ParseFloat(raw, 64)
		if err != nil || value <= 0 || value > 1000 {
			return 0, daemonUsageError{name + rule}
		}
		return int64(math.Round(value * 1_000_000_000_000)), nil
	}
	var rates memory.CostRates
	var err error
	rates.Revision = os.Getenv("MEMORY_PRICING_REVISION")
	if rates.SkillLLMInputTokenPicoUSD, err = perMillion("SKILL_LLM_INPUT_USD_PER_MILLION_TOKENS"); err != nil {
		return rates, err
	}
	if rates.SkillLLMOutputTokenPicoUSD, err = perMillion("SKILL_LLM_OUTPUT_USD_PER_MILLION_TOKENS"); err != nil {
		return rates, err
	}
	if rates.JEVRequestPicoUSD, err = perRequest("JEV_USD_PER_REQUEST"); err != nil {
		return rates, err
	}
	if rates.Revision == "" && (rates.SkillLLMInputTokenPicoUSD > 0 || rates.SkillLLMOutputTokenPicoUSD > 0 || rates.JEVRequestPicoUSD > 0) {
		return rates, daemonUsageError{"MEMORY_PRICING_REVISION is needed when a model price is set"}
	}
	return rates, nil
}

// mcpOAuth turns on the OAuth server for the remote MCP endpoint. It is off
// unless ARKISM_MCP_OAUTH=on; then ARKISM_PUBLIC_URL must be the public https
// origin. MEMORY_WORKER_TOKEN, when set, signs the audit events that no owner
// or grant token covers (a client's own revocation, a reused refresh token).
func mcpOAuth() (*memory.OAuthServer, error) {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("ARKISM_MCP_OAUTH"))) {
	case "", "off", "0", "false":
		return nil, nil
	case "on", "1", "true":
		return memory.NewOAuthServer(os.Getenv("ARKISM_PUBLIC_URL"), os.Getenv("MEMORY_WORKER_TOKEN"))
	}
	return nil, daemonUsageError{"ARKISM_MCP_OAUTH must be on or off"}
}

// googleLogin turns on desktop Google sign-in (the Google preset of OIDC
// sign-in) when all four values are set; a partial configuration is refused at
// start rather than half working.
func googleLogin() (*memory.OIDCLogin, error) {
	id, secret := os.Getenv("MEMORY_GOOGLE_CLIENT_ID"), os.Getenv("MEMORY_GOOGLE_CLIENT_SECRET")
	emails, token := os.Getenv("MEMORY_GOOGLE_ALLOWED_EMAILS"), os.Getenv("MEMORY_DESKTOP_TOKEN")
	if id == "" && secret == "" && emails == "" && token == "" {
		return nil, nil
	}
	if id == "" || secret == "" || emails == "" || len(token) < 32 {
		return nil, daemonUsageError{"google login needs MEMORY_GOOGLE_CLIENT_ID, MEMORY_GOOGLE_CLIENT_SECRET, MEMORY_GOOGLE_ALLOWED_EMAILS and MEMORY_DESKTOP_TOKEN together"}
	}
	return memory.NewGoogleLogin(id, secret, lowerSet(emails), token), nil
}
