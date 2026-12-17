package main

// MEMORY_EMBEDDER=auto picks an embedding model at startup instead of naming
// one. Order: an external provider the operator configured and opted into
// (MEMORY_EXTERNAL_EMBEDDER_OPTIN=1), then a loopback Ollama, then a loopback
// TEI. Each candidate must answer one tiny embedding with a 1024-dimension
// vector within the probe timeout; the first that does is used. When none
// does, memoryd runs without an embedder (keyword search) and logs how to turn
// semantic search on. A non-loopback endpoint is never called without the
// opt-in. The choice is fixed for the life of the process: the service, the
// index worker and the stored vector space all hold the embedder they started
// with, so a model that comes up later needs a restart.

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"time"

	"github.com/FelixBaek/arkism/internal/memory"
)

// Selection codes, reported by GET /metrics/health as embedder_selection.
const (
	selectionConfigured   = "configured"
	selectionNone         = "none"
	selectionAutoExternal = "auto_external"
	selectionAutoOllama   = "auto_ollama"
	selectionAutoTEI      = "auto_tei"
	selectionAutoNone     = "auto_none"

	defaultOllamaEndpoint   = "http://127.0.0.1:11434"
	defaultAutoProbeTimeout = 10 * time.Second
	autoProbeText           = "arkism embedding probe"
	semanticSearchHint      = "run a local Ollama with `ollama pull " + memory.OllamaDefaultModel + "` (or set OLLAMA_ENDPOINT_URL to a loopback Ollama), set TEI_ENDPOINT_URL to a loopback TEI, or configure an external provider with MEMORY_EXTERNAL_EMBEDDER_OPTIN=1, then restart memoryd"
)

// embedderSelection is the embedder memoryd runs with and why.
type embedderSelection struct {
	Embedder memory.Embedder
	Code     string
}

type autoCandidate struct {
	name, code string
	// build returns nil, nil when the candidate is not configured.
	build func() (memory.Embedder, error)
}

// selectEmbedder reads MEMORY_EMBEDDER; auto probes the candidates.
func selectEmbedder(ctx context.Context, worker, recovery bool, log *slog.Logger) (embedderSelection, error) {
	if recovery {
		return embedderSelection{Code: selectionNone}, nil
	}
	if os.Getenv("MEMORY_EMBEDDER") == "auto" {
		timeout, err := autoProbeTimeout()
		if err != nil {
			return embedderSelection{}, err
		}
		return autoSelectEmbedder(ctx, timeout, log), nil
	}
	embed, err := explicitEmbedder(worker)
	if err != nil || embed == nil {
		return embedderSelection{Code: selectionNone}, err
	}
	return embedderSelection{Embedder: embed, Code: selectionConfigured}, nil
}

func autoProbeTimeout() (time.Duration, error) {
	raw := os.Getenv("MEMORY_EMBEDDER_AUTO_TIMEOUT")
	if raw == "" {
		return defaultAutoProbeTimeout, nil
	}
	parsed, err := time.ParseDuration(raw)
	if err != nil || parsed <= 0 || parsed > 2*time.Minute {
		return 0, fmt.Errorf("MEMORY_EMBEDDER_AUTO_TIMEOUT must be a duration up to 2m: %w", memory.ErrInvalid)
	}
	return parsed, nil
}

func autoSelectEmbedder(ctx context.Context, timeout time.Duration, log *slog.Logger) embedderSelection {
	for _, candidate := range autoCandidates(log) {
		embed, err := candidate.build()
		if err != nil {
			log.Warn("embedder auto: candidate refused by its settings", "candidate", candidate.name, "reason", safeReason(err))
			continue
		}
		if embed == nil {
			continue
		}
		if err := probeEmbedder(ctx, embed, timeout); err != nil {
			logProbeFailure(log, candidate.name, err)
			continue
		}
		log.Info("embedder auto: selected", "candidate", candidate.name, "selection", candidate.code, "space", embed.Space())
		return embedderSelection{Embedder: embed, Code: candidate.code}
	}
	log.Warn("embedder auto: no embedding model answered; semantic search is off and recall uses keyword search only", "enable", semanticSearchHint)
	return embedderSelection{Code: selectionAutoNone}
}

func autoCandidates(log *slog.Logger) []autoCandidate {
	return []autoCandidate{
		{name: "external", code: selectionAutoExternal, build: func() (memory.Embedder, error) { return autoExternalEmbedder(log) }},
		{name: "ollama", code: selectionAutoOllama, build: func() (memory.Embedder, error) {
			return ollamaEmbedder(cmp.Or(os.Getenv("OLLAMA_ENDPOINT_URL"), defaultOllamaEndpoint))
		}},
		{name: "tei", code: selectionAutoTEI, build: autoLocalTEIEmbedder},
	}
}

// autoExternalEmbedder builds the configured external provider (Gemini by
// GEMINI_API_KEY, or a TEI_ENDPOINT_URL that is not loopback), only with the opt-in.
func autoExternalEmbedder(log *slog.Logger) (memory.Embedder, error) {
	gemini := os.Getenv("GEMINI_API_KEY") != ""
	tei := os.Getenv("TEI_ENDPOINT_URL") != "" && !loopbackURL(os.Getenv("TEI_ENDPOINT_URL"))
	if !gemini && !tei {
		return nil, nil
	}
	if os.Getenv("MEMORY_EXTERNAL_EMBEDDER_OPTIN") != "1" {
		log.Warn("embedder auto: an external embedding provider is configured but skipped; set MEMORY_EXTERNAL_EMBEDDER_OPTIN=1 to let memory text leave this host")
		return nil, nil
	}
	if gemini {
		return geminiEmbedder()
	}
	return configuredTEIEmbedder("tei")
}

// autoLocalTEIEmbedder builds TEI only for a loopback TEI_ENDPOINT_URL.
func autoLocalTEIEmbedder() (memory.Embedder, error) {
	if raw := os.Getenv("TEI_ENDPOINT_URL"); raw == "" || !loopbackURL(raw) {
		return nil, nil
	}
	return configuredTEIEmbedder("tei")
}

func loopbackURL(raw string) bool {
	parsed, err := url.Parse(raw)
	return err == nil && parsed.Scheme == "http" && memory.LoopbackHost(parsed.Hostname())
}

// probeEmbedder makes one tiny query embedding. The providers already refuse a
// vector that is not memory.VectorDimension long; that refusal is a dimension error.
func probeEmbedder(ctx context.Context, embed memory.Embedder, timeout time.Duration) error {
	probe, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	vectors, err := embed.Embed(probe, []string{autoProbeText}, "query")
	if err != nil {
		if got, ok := dimensionMismatch(err); ok {
			return &dimensionError{got: got}
		}
		return err
	}
	if len(vectors) != 1 || len(vectors[0].Vector) != memory.VectorDimension {
		got := 0
		if len(vectors) == 1 {
			got = len(vectors[0].Vector)
		}
		return &dimensionError{got: got}
	}
	return nil
}

type dimensionError struct{ got int }

func (e *dimensionError) Error() string {
	return fmt.Sprintf("model returns %d-dimension vectors, the store needs %d", e.got, memory.VectorDimension)
}

var dimensionPattern = regexp.MustCompile(`expected dimension \d+, got (\d+)`)

func dimensionMismatch(err error) (int, bool) {
	match := dimensionPattern.FindStringSubmatch(err.Error())
	if match == nil {
		return 0, false
	}
	got, _ := strconv.Atoi(match[1])
	return got, true
}

func logProbeFailure(log *slog.Logger, name string, err error) {
	var dimension *dimensionError
	if errors.As(err, &dimension) {
		log.Error("embedder auto: candidate refused: its vectors do not fit the store", "candidate", name, "dimension", dimension.got, "required", memory.VectorDimension,
			"options", "use a model with 1024-dimension output (for example "+memory.OllamaDefaultModel+"), set TEI_SEND_DIMENSIONS=1 for a model that shortens its output on request, or set MEMORY_EMBEDDER=none for keyword search only")
		return
	}
	log.Info("embedder auto: candidate did not answer", "candidate", name, "reason", safeReason(err))
}

// safeReason keeps provider error text out of the log: only the error class.
func safeReason(err error) string {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	case errors.Is(err, memory.ErrInvalid):
		return "invalid_settings"
	case errors.Is(err, memory.ErrUnavailable):
		return "unavailable"
	}
	return "unreachable"
}
