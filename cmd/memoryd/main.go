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

// daemonFailureMessage keeps raw errors, which may carry connection strings, out of the log. The
// exceptions are a daemonUsageError, whose text is fixed and names the accepted flag forms, the
// restore states in restoreFailureMessages, whose fixed text names the command that clears them,
// the parts safeFailureText recognises, and the step a daemonStepError names.
func daemonFailureMessage(err error) string {
	var usage daemonUsageError
	if errors.As(err, &usage) {
		return "memoryd stopped: invalid option: " + usage.Error()
	}
	for _, known := range restoreFailureMessages {
		if errors.Is(err, known.err) {
			return "memoryd stopped: " + known.message
		}
	}
	cause := err
	var step daemonStepError
	if errors.As(err, &step) {
		cause = step.err // the step's own text also names settings
	}
	if text := safeFailureText(cause); text != "" {
		return "memoryd stopped: " + text
	}
	if step.message != "" {
		return "memoryd stopped: " + step.message + " (raw errors suppressed)"
	}
	return "memoryd stopped: configuration or dependency failure (raw errors suppressed)"
}

// The two shapes of error text that may be logged. Neither can hold a connection string or a quoted
// value: the match ends at the first quote, colon, slash, at sign or equals sign.
var (
	schemaFailureText  = regexp.MustCompile(`database schema [a-z0-9 ;-]+(?:\(SQLSTATE [0-9A-Za-z]{5,7}\))?`)
	settingFailureText = regexp.MustCompile(`\b(?:ARKISM|GEMINI|JEV|MEMORY|OLLAMA|SKILL_LLM|TEI)_[A-Z0-9_]*[A-Z0-9][A-Za-z0-9 ,;.()|_-]*`)
)

// safeFailureText is what the error says about the schema (schema_migrations.go) or about a setting it
// names by its variable, or "" when it says neither.
func safeFailureText(err error) string {
	if errors.Is(err, memory.ErrUnavailable) {
		if text := schemaFailureText.FindString(err.Error()); text != "" {
			return strings.TrimSpace(text)
		}
	}
	if text := settingFailureText.FindString(err.Error()); text != "" {
		return "check this setting: " + strings.TrimSpace(text)
	}
	var listen *net.OpError
	if errors.As(err, &listen) && listen.Op == "listen" {
		return "cannot listen on the --listen address; it is in use by another program or not an address of this computer"
	}
	return ""
}

// daemonStepError names, in fixed text, the start-up step that failed.
type daemonStepError struct {
	message string
	err     error
}

func (e daemonStepError) Error() string { return e.message + ": " + e.err.Error() }
func (e daemonStepError) Unwrap() error { return e.err }

// startupError describes a failure to set up the service. The file store check is the only step that
// uses a token, the worker's, and the only one that opens a folder; with a refused token or another
// database's folder it reads as unavailable.
func startupError(err error) error {
	var path *fs.PathError
	switch {
	case errors.Is(err, memory.ErrDenied), errors.Is(err, memory.ErrUnavailable):
		return daemonStepError{"the token in MEMORY_WORKER_TOKEN is missing, wrong, revoked or expired (tokens last 90 days, see guide/principal-tokens.md), or MEMORY_BLOB_DIRECTORY is not the folder this database was used with", err}
	case errors.As(err, &path):
		return daemonStepError{"a file or folder named in the settings, such as MEMORY_BLOB_DIRECTORY, is missing or not accessible", err}
	}
	return daemonStepError{"a setting is not valid, or the folder in MEMORY_BLOB_DIRECTORY is open to other users", err}
}

// restoreFailureMessages names, for each state a restore leaves behind, the
// next command of guide/backup-restore.md. Every writer stays stopped meanwhile.
var restoreFailureMessages = []struct {
	err     error
	message string
}{
	{memory.ErrBlobStoreOtherDatabase, "MEMORY_BLOB_DIRECTORY is bound to another database, as after loading a dump into a new one; with every writer stopped run memoryd --adopt-restored-blobs --restored-dump <the dump file the database was loaded from> (guide/backup-restore.md, Restore step 3)"},
	{memory.ErrRestoredBlobsPending, "MEMORY_BLOB_DIRECTORY holds restored files not yet adopted (.restore-pending); with every writer stopped run memoryd --adopt-restored-blobs (guide/backup-restore.md, Restore step 3)"},
	{memory.ErrRecoveryWritesPaused, "database writes are paused by the recovery write gate; read it with memoryd --recovery-write-gate status --expected-storage-identity <storage identity>, then resume it with memoryd --recovery-write-gate resume --expected-storage-identity <storage identity> --expected-write-generation <generation>"},
	{memory.ErrRestoreReviewPending, "this restored database waits for the deletion replay review; replay deletions with memoryd --recovery, then run memoryd --release-restore-review on the arkism_init connection (guide/backup-restore.md, Restore steps 4-5)"},
	{memory.ErrNativeRestoreReviewPending, "this restored database waits for native recovery reconciliation before it can serve (guide/backup-restore.md)"},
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
	cfg, err = prepareDaemonDynamics(cfg)
	if err != nil {
		return err
	}
	store, err := configuredStore()
	if err != nil {
		return err
	}
	synthetic, err := validateSyntheticDaemon(cfg, store)
	if err != nil {
		return err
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
		return daemonStepError{"the database in MEMORY_DATABASE_URL does not answer or refuses the login", err}
	}
	defer pg.Close()
	if cfg.usesWorkerToken() {
		ctx = memory.ContextWithPostgresToken(ctx, os.Getenv("MEMORY_WORKER_TOKEN"))
	}
	mode, _ := daemonMode(cfg)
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
			return err
		}
	}
	auth, err := configuredAuthorizer(pg, standalone)
	if err != nil {
		return err
	}
	selection, stopSidecar, err := startModels(ctx, cfg)
	if err != nil {
		return err
	}
	defer stopSidecar()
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
		return err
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
		ratio, _ := strconv.ParseFloat(os.Getenv("ARKISM_OTLP_SAMPLE_RATIO"), 64) // unset or unreadable keeps every trace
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
			return nil, errors.New("ARKISM_OTLP_METRICS_INTERVAL must be a duration such as 30s")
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

	if e := pg.CheckRestorePublication(ctx); e != nil {
		return e
	}
	ready, cancelReady := context.WithTimeout(ctx, 30*time.Second)
	e := pg.SearchReady(ready)
	cancelReady()
	if e != nil {
		return e
	}
	return nil
}
func runDaemonReindex(ctx context.Context, pg *memory.Postgres, embed memory.Embedder, target string) error {
	if embed == nil {
		return memory.ErrInvalid
	}
	var queued int
	var err error
	if target == "" {
		queued, err = pg.EnqueueReindex(ctx, embed.Space())
	} else {
		fields := strings.Split(target, "/")
		if len(fields) != 5 || fields[4] == "" {
			return memory.ErrInvalid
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
	perMillion := func(name string) (int64, error) {
		raw := os.Getenv(name)
		if raw == "" {
			return 0, nil
		}
		value, err := strconv.ParseFloat(raw, 64)
		if err != nil || value <= 0 || value > 1000 {
			return 0, fmt.Errorf("%s must be a number above 0 and up to 1000: %w", name, memory.ErrInvalid)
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
			return 0, fmt.Errorf("%s must be a number above 0 and up to 1000: %w", name, memory.ErrInvalid)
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
		return rates, fmt.Errorf("MEMORY_PRICING_REVISION is required with a price: %w", memory.ErrInvalid)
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
	return nil, fmt.Errorf("ARKISM_MCP_OAUTH must be on or off")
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
		return nil, fmt.Errorf("google login needs MEMORY_GOOGLE_CLIENT_ID, MEMORY_GOOGLE_CLIENT_SECRET, MEMORY_GOOGLE_ALLOWED_EMAILS and MEMORY_DESKTOP_TOKEN together")
	}
	return memory.NewGoogleLogin(id, secret, lowerSet(emails), token), nil
}
