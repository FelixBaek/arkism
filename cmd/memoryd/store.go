package main

import (
	"context"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/FelixBaek/arkism/internal/memory"
)

// syntheticEmbedderAllowed keeps synthetic mode free of embedding providers
// unless the operator opts in explicitly: loopback TEI or Ollama, or Gemini with
// MEMORY_EXTERNAL_EMBEDDER_OPTIN=1. There is no default-on path and no
// external provider fallback.
func syntheticEmbedderAllowed() error {
	embedder := os.Getenv("MEMORY_EMBEDDER")
	if embedder == "none" {
		return nil
	}
	if os.Getenv("MEMORY_SEMANTIC_RETRIEVAL") != "1" {
		return memory.ErrInvalid
	}
	// An external provider is a separate, explicit opt-in: text leaves the
	// host, and each request still needs the decision's external transfer.
	if embedder == "gemini" {
		if os.Getenv("MEMORY_EXTERNAL_EMBEDDER_OPTIN") != "1" {
			return memory.ErrInvalid
		}
		return nil
	}
	endpoint := ""
	switch embedder {
	case "tei", memory.EmbedTextsProtocol, memory.EmbedPassageProtocol:
		endpoint = os.Getenv("TEI_ENDPOINT_URL")
	case "ollama":
		endpoint = os.Getenv("OLLAMA_ENDPOINT_URL")
	default:
		return memory.ErrInvalid
	}
	parsed, err := url.Parse(endpoint)
	if err != nil || parsed.Scheme != "http" || !memory.LoopbackHost(parsed.Hostname()) {
		return memory.ErrInvalid
	}
	return nil
}

// Postgres is the only store. MEMORY_STORE may be omitted or "postgres".
func configuredStore() (string, error) {
	if store := os.Getenv("MEMORY_STORE"); store != "" && store != "postgres" {
		return "", daemonUsageError{"MEMORY_STORE may only be postgres; remove it"}
	}
	if os.Getenv("MEMORY_DATABASE_URL") == "" {
		return "", daemonUsageError{"MEMORY_DATABASE_URL is not set; it is the PostgreSQL address, such as postgres://arkism_app:password@127.0.0.1:5432/arkism"}
	}
	return "postgres", nil
}

// configuredEmbedder is the embedder for one-shot commands; memoryd itself
// uses selectEmbedder so it can report the selection.
func configuredEmbedder(worker, recovery bool) (memory.Embedder, error) {
	selection, err := selectEmbedder(context.Background(), worker, recovery, slog.Default())
	return selection.Embedder, err
}

// explicitEmbedder builds the provider MEMORY_EMBEDDER names.
func explicitEmbedder(worker bool) (memory.Embedder, error) {
	provider := os.Getenv("MEMORY_EMBEDDER")
	if provider == "" {
		// The worker exists to embed; it needs an explicit provider.
		if worker {
			return nil, daemonUsageError{"MEMORY_EMBEDDER is not set; the worker needs tei, ollama, gemini, " + memory.EmbedTextsProtocol + ", " + memory.EmbedPassageProtocol + " or none"}
		}
		return nil, nil
	}
	switch provider {
	case "none":
		return nil, nil
	case "tei", memory.EmbedTextsProtocol, memory.EmbedPassageProtocol:
		embed, err := configuredTEIEmbedder(provider)
		return namedEmbedder(embed, err, "TEI_ENDPOINT_URL, TEI_MODEL, TEI_REVISION, TEI_QUERY_PREFIX, TEI_DOCUMENT_PREFIX or TEI_API_KEY is missing or not valid")
	case "ollama":
		embed, err := ollamaEmbedder(os.Getenv("OLLAMA_ENDPOINT_URL"))
		return namedEmbedder(embed, err, "OLLAMA_ENDPOINT_URL (loopback only) or OLLAMA_MODEL is missing or not valid")
	case "gemini":
		embed, err := geminiEmbedder()
		return namedEmbedder(embed, err, "GEMINI_API_KEY, GEMINI_EMBEDDING_REVISION or another GEMINI setting is missing or not valid")
	default:
		return nil, daemonUsageError{"MEMORY_EMBEDDER must be auto, tei, ollama, gemini, " + memory.EmbedTextsProtocol + ", " + memory.EmbedPassageProtocol + " or none"}
	}
}

// namedEmbedder adds the variables to check to a refusal that does not name one itself.
func namedEmbedder(embed memory.Embedder, err error, settings string) (memory.Embedder, error) {
	if err == nil {
		return embed, nil
	}
	if safeFailureText(err) != "" {
		return nil, err
	}
	return nil, fmt.Errorf("%s: %w", settings, err)
}

// ollamaEmbedder is loopback only, like TEI: text never leaves the host. The
// defaults are the Qwen3-Embedding instruction a TEI deployment would use; an
// override that is set but empty means no prefix.
func ollamaEmbedder(endpoint string) (memory.Embedder, error) {
	prefixes := map[string]string{"query": memory.OllamaDefaultQueryPrefix, "document": memory.OllamaDefaultDocumentPrefix}
	for purpose, name := range map[string]string{"query": "OLLAMA_QUERY_PREFIX", "document": "OLLAMA_DOCUMENT_PREFIX"} {
		if value, set := os.LookupEnv(name); set {
			prefixes[purpose] = strings.ReplaceAll(value, `\n`, "\n")
		}
	}
	return memory.NewOllamaEmbedder(memory.OllamaConfig{EndpointURL: endpoint, Model: os.Getenv("OLLAMA_MODEL"), Prefixes: prefixes})
}

func geminiEmbedder() (memory.Embedder, error) {
	if dimension := os.Getenv("GEMINI_EMBEDDING_DIMENSION"); dimension != "" && dimension != "1024" {
		return nil, daemonUsageError{"GEMINI_EMBEDDING_DIMENSION may only be 1024"}
	}
	return memory.NewGeminiEmbedder(memory.GeminiConfig{BaseURL: os.Getenv("GEMINI_EMBEDDING_BASE_URL"), APIKey: os.Getenv("GEMINI_API_KEY"), Model: os.Getenv("GEMINI_EMBEDDING_MODEL"), Revision: os.Getenv("GEMINI_EMBEDDING_REVISION"), IPv4Only: os.Getenv("GEMINI_IPV4_ONLY") == "1"})
}

// configuredTEIEmbedder reads TEI_* for the tei protocol (picked by URL path)
// or one of the hosted embedding protocols named by MEMORY_EMBEDDER.
func configuredTEIEmbedder(provider string) (memory.Embedder, error) {
	query, querySet := os.LookupEnv("TEI_QUERY_PREFIX")
	document, documentSet := os.LookupEnv("TEI_DOCUMENT_PREFIX")
	// The hosted protocols carry the purpose as input_type, so their prefixes default to none.
	if provider == "tei" && (!querySet || !documentSet) {
		return nil, daemonUsageError{"MEMORY_EMBEDDER=tei needs TEI_QUERY_PREFIX and TEI_DOCUMENT_PREFIX; set them empty for a model without prefixes"}
	}
	protocol := provider // "tei" picks the protocol from the URL path
	if provider == "tei" {
		protocol = ""
	}
	// An env file cannot hold a newline, and instruction-tuned models (such as
	// Qwen3) put one between the instruction and the query: write it as \n.
	query, document = strings.ReplaceAll(query, `\n`, "\n"), strings.ReplaceAll(document, `\n`, "\n")
	// The client batch, the service-side index queue batch and the TEI
	// server's max-client-batch-size must all stay at the same CPU backend
	// ceiling. A mismatch is a startup failure, not a runtime surprise.
	clientBatch := memory.TeiMaxBatchSize
	if raw := os.Getenv("TEI_MAX_BATCH"); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil {
			return nil, daemonUsageError{"TEI_MAX_BATCH must be a whole number"}
		}
		clientBatch = parsed
	}
	serverBatch := clientBatch
	if raw := os.Getenv("TEI_SERVER_MAX_CLIENT_BATCH"); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil {
			return nil, daemonUsageError{"TEI_SERVER_MAX_CLIENT_BATCH must be a whole number"}
		}
		serverBatch = parsed
	}
	if err := memory.ValidateTEIBatchLimits(clientBatch, memory.KnowledgeIndexBatch, serverBatch); err != nil {
		return nil, err
	}
	return memory.NewTEIEmbedder(memory.TEIConfig{
		EndpointURL: os.Getenv("TEI_ENDPOINT_URL"), Protocol: protocol, Model: os.Getenv("TEI_MODEL"), Revision: os.Getenv("TEI_REVISION"),
		Prefixes: map[string]string{"query": query, "document": document}, MaxBatchSize: clientBatch,
		APIKey: os.Getenv("TEI_API_KEY"), SendDimensions: os.Getenv("TEI_SEND_DIMENSIONS") == "1",
	})
}

// configuredReranker reads ARKISM_RERANK_URL (base URL of a POST /rerank service), the
// optional ARKISM_RERANK_MODEL (switches to the hosted model/documents protocol),
// ARKISM_RERANK_API_KEY (or ARKISM_RERANK_API_KEY_FILE, re-read per call),
// ARKISM_RERANK_PROTOCOL (passages or records: URL is then the full endpoint)
// and ARKISM_RERANK_TIMEOUT (Go duration). Unset URL disables
// reranking unless ARKISM_RERANK_LOCAL=1 asks for the in-process lexical reranker.
// ARKISM_RERANK_FALLBACK_URL (with the same _MODEL, _API_KEY, _API_KEY_FILE and
// _PROTOCOL suffixes) is tried when the first fails, and ARKISM_RERANK_LOCAL=1 next
// to a URL adds the lexical reranker as the last stage; after them the fused order stays.
func configuredReranker() (*memory.TEIReranker, error) {
	if os.Getenv("ARKISM_RERANK_URL") == "" {
		if os.Getenv("ARKISM_RERANK_FALLBACK_URL") != "" {
			return nil, daemonUsageError{"ARKISM_RERANK_FALLBACK_URL needs ARKISM_RERANK_URL"}
		}
		if os.Getenv("ARKISM_RERANK_LOCAL") == "1" {
			return memory.NewLocalReranker(), nil
		}
		return nil, nil
	}
	var timeout time.Duration
	if v := os.Getenv("ARKISM_RERANK_TIMEOUT"); v != "" {
		parsed, err := time.ParseDuration(v)
		if err != nil || parsed <= 0 || parsed > time.Minute {
			return nil, daemonUsageError{"ARKISM_RERANK_TIMEOUT must be a duration up to 1m"}
		}
		timeout = parsed
	}
	var last *memory.TEIReranker
	if os.Getenv("ARKISM_RERANK_LOCAL") == "1" {
		last = memory.NewLocalReranker()
	}
	for _, prefix := range []string{"ARKISM_RERANK_FALLBACK", "ARKISM_RERANK"} {
		if os.Getenv(prefix+"_URL") == "" {
			continue
		}
		r, err := memory.NewTEIReranker(memory.TEIRerankConfig{URL: os.Getenv(prefix + "_URL"), Model: os.Getenv(prefix + "_MODEL"), APIKey: os.Getenv(prefix + "_API_KEY"),
			APIKeyFile: os.Getenv(prefix + "_API_KEY_FILE"), Protocol: os.Getenv(prefix + "_PROTOCOL"), Timeout: timeout})
		if err != nil {
			return nil, fmt.Errorf("%s: %w", prefix, err)
		}
		last = r.WithFallback(last)
	}
	return last, nil
}

// PostgreSQL permissions are canonical; the other authorizers serve non-Postgres test wiring.
func configuredAuthorizer(repo memory.Repository, standalone string) (memory.Authorizer, error) {
	if pg, ok := repo.(*memory.Postgres); ok {
		return memory.NewPostgresAuthorizer(pg)
	}
	if standalone == "true" {
		return memory.NewLocalStandaloneAuthorizer(memory.LocalStandaloneConfig{OwnerTokenSHA256: os.Getenv("MEMORY_LOCAL_OWNER_TOKEN_SHA256"), WorkerTokenSHA256: os.Getenv("MEMORY_LOCAL_WORKER_TOKEN_SHA256")})
	}
	return nil, fmt.Errorf("authorizer: use Postgres storage or set MEMORY_LOCAL_STANDALONE=true: %w", memory.ErrInvalid)
}
