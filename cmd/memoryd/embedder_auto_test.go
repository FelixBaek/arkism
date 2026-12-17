package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/FelixBaek/arkism/internal/memory"
)

type fakeEmbedServer struct {
	*httptest.Server
	calls atomic.Int32
}

func vectorOf(dimension int) []float64 {
	vector := make([]float64, dimension)
	for i := range vector {
		vector[i] = 0.01
	}
	return vector
}

// fakeEmbedder answers Ollama /api/embed, TEI /embed and Gemini batchEmbedContents with one vector of dimension.
func fakeEmbedder(t *testing.T, dimension int) *fakeEmbedServer {
	t.Helper()
	fake := &fakeEmbedServer{}
	fake.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fake.calls.Add(1)
		vector := vectorOf(dimension)
		var body any
		switch {
		case r.URL.Path == "/api/embed":
			body = map[string]any{"embeddings": [][]float64{vector}, "prompt_eval_count": 3}
		case r.URL.Path == "/embed":
			body = [][]float64{vector}
		case strings.HasSuffix(r.URL.Path, ":batchEmbedContents"):
			body = map[string]any{"embeddings": []map[string]any{{"values": vector}}}
		default:
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(body)
	}))
	t.Cleanup(fake.Close)
	return fake
}

// closedLoopbackURL is a loopback address nothing listens on.
func closedLoopbackURL(t *testing.T) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := listener.Addr().String()
	listener.Close()
	return "http://" + addr
}

// autoEnv clears every embedder setting and points Ollama at a closed port.
func autoEnv(t *testing.T) {
	t.Helper()
	for _, name := range []string{"MEMORY_EXTERNAL_EMBEDDER_OPTIN", "GEMINI_API_KEY", "GEMINI_EMBEDDING_BASE_URL", "GEMINI_EMBEDDING_MODEL", "GEMINI_EMBEDDING_REVISION",
		"GEMINI_EMBEDDING_DIMENSION", "TEI_ENDPOINT_URL", "TEI_MODEL", "TEI_REVISION", "TEI_MAX_BATCH", "TEI_SERVER_MAX_CLIENT_BATCH", "OLLAMA_MODEL", "MEMORY_EMBEDDER_AUTO_TIMEOUT"} {
		t.Setenv(name, "")
	}
	t.Setenv("MEMORY_EMBEDDER", "auto")
	t.Setenv("OLLAMA_ENDPOINT_URL", closedLoopbackURL(t))
	t.Setenv("TEI_QUERY_PREFIX", "")
	t.Setenv("TEI_DOCUMENT_PREFIX", "")
}

func localTEIEnv(t *testing.T, endpoint string) {
	t.Setenv("TEI_ENDPOINT_URL", endpoint)
	t.Setenv("TEI_MODEL", "local-model")
	t.Setenv("TEI_REVISION", "r1")
}

func geminiEnv(t *testing.T, base string) {
	t.Setenv("GEMINI_API_KEY", "test-key")
	t.Setenv("GEMINI_EMBEDDING_BASE_URL", base)
	t.Setenv("GEMINI_EMBEDDING_REVISION", "r1")
}

func runAutoSelection(t *testing.T) (embedderSelection, string) {
	t.Helper()
	var logs bytes.Buffer
	selection, err := selectEmbedder(context.Background(), true, false, slog.New(slog.NewTextHandler(&logs, nil)))
	if err != nil {
		t.Fatal(err)
	}
	return selection, logs.String()
}

func TestAutoEmbedderSelectionMatrix(t *testing.T) {
	for _, c := range []struct {
		name string
		run  func(*testing.T)
	}{
		{"external opted in", autoCaseExternalOptedIn},
		{"external without opt-in is never called", autoCaseExternalWithoutOptinIsNeverCalled},
		{"local ollama up", autoCaseLocalOllamaUp},
		{"tei up", autoCaseTeiUp},
		{"nothing up", autoCaseNothingUp},
		{"wrong dimension", autoCaseWrongDimension},
		{"wrong dimension falls through to the next candidate", autoCaseWrongDimensionFallsThroughToTheNextCandidate},
		{"non-loopback endpoints refused without opt-in", autoCaseNonloopbackEndpointsRefusedWithoutOptin},
	} {
		t.Run(c.name, c.run)
	}
}

func autoCaseExternalOptedIn(t *testing.T) {
	autoEnv(t)
	external, ollama := fakeEmbedder(t, memory.VectorDimension), fakeEmbedder(t, memory.VectorDimension)
	geminiEnv(t, external.URL)
	t.Setenv("OLLAMA_ENDPOINT_URL", ollama.URL)
	t.Setenv("MEMORY_EXTERNAL_EMBEDDER_OPTIN", "1")
	selection, _ := runAutoSelection(t)
	if selection.Code != selectionAutoExternal || selection.Embedder == nil || !strings.HasPrefix(selection.Embedder.Space(), "gemini:") {
		t.Fatalf("got %+v", selection)
	}
	if ollama.calls.Load() != 0 {
		t.Fatal("local model probed after the external provider answered")
	}
}

func autoCaseExternalWithoutOptinIsNeverCalled(t *testing.T) {
	autoEnv(t)
	external, ollama := fakeEmbedder(t, memory.VectorDimension), fakeEmbedder(t, memory.VectorDimension)
	geminiEnv(t, external.URL)
	t.Setenv("OLLAMA_ENDPOINT_URL", ollama.URL)
	selection, logs := runAutoSelection(t)
	if selection.Code != selectionAutoOllama || external.calls.Load() != 0 {
		t.Fatalf("got %+v, external calls %d", selection, external.calls.Load())
	}
	if !strings.Contains(logs, "MEMORY_EXTERNAL_EMBEDDER_OPTIN=1") {
		t.Fatal("skipped external provider not explained:", logs)
	}
}

func autoCaseLocalOllamaUp(t *testing.T) {
	autoEnv(t)
	ollama := fakeEmbedder(t, memory.VectorDimension)
	t.Setenv("OLLAMA_ENDPOINT_URL", ollama.URL)
	selection, logs := runAutoSelection(t)
	if selection.Code != selectionAutoOllama || !strings.HasPrefix(selection.Embedder.Space(), "ollama:"+memory.OllamaDefaultModel+":") || ollama.calls.Load() != 1 {
		t.Fatalf("got %+v", selection)
	}
	if !strings.Contains(logs, "embedder auto: selected") {
		t.Fatal(logs)
	}
}

func autoCaseTeiUp(t *testing.T) {
	autoEnv(t)
	tei := fakeEmbedder(t, memory.VectorDimension)
	localTEIEnv(t, tei.URL+"/embed")
	selection, _ := runAutoSelection(t)
	if selection.Code != selectionAutoTEI || !strings.HasPrefix(selection.Embedder.Space(), "tei:local-model:r1:") {
		t.Fatalf("got %+v", selection)
	}
}

func autoCaseNothingUp(t *testing.T) {
	autoEnv(t)
	localTEIEnv(t, closedLoopbackURL(t)+"/embed")
	selection, logs := runAutoSelection(t)
	if selection.Code != selectionAutoNone || selection.Embedder != nil {
		t.Fatalf("got %+v", selection)
	}
	if strings.Count(logs, "level=WARN") != 1 || !strings.Contains(logs, "keyword search only") || !strings.Contains(logs, "ollama pull "+memory.OllamaDefaultModel) {
		t.Fatal("want one warning that says how to enable semantic search:", logs)
	}
}

func autoCaseWrongDimension(t *testing.T) {
	autoEnv(t)
	ollama := fakeEmbedder(t, 768)
	t.Setenv("OLLAMA_ENDPOINT_URL", ollama.URL)
	selection, logs := runAutoSelection(t)
	if selection.Code != selectionAutoNone || selection.Embedder != nil || ollama.calls.Load() != 1 {
		t.Fatalf("got %+v", selection)
	}
	if !strings.Contains(logs, "level=ERROR") || !strings.Contains(logs, "dimension=768") || !strings.Contains(logs, "MEMORY_EMBEDDER=none") {
		t.Fatal("dimension refusal not explained:", logs)
	}
}

func autoCaseWrongDimensionFallsThroughToTheNextCandidate(t *testing.T) {
	autoEnv(t)
	ollama, tei := fakeEmbedder(t, 768), fakeEmbedder(t, memory.VectorDimension)
	t.Setenv("OLLAMA_ENDPOINT_URL", ollama.URL)
	localTEIEnv(t, tei.URL+"/embed")
	if selection, _ := runAutoSelection(t); selection.Code != selectionAutoTEI {
		t.Fatalf("got %+v", selection)
	}
}

func autoCaseNonloopbackEndpointsRefusedWithoutOptin(t *testing.T) {
	autoEnv(t)
	t.Setenv("OLLAMA_ENDPOINT_URL", "http://192.0.2.10:11434")
	localTEIEnv(t, "https://embed.example.invalid/embed")
	started := time.Now()
	selection, logs := runAutoSelection(t)
	if selection.Code != selectionAutoNone || time.Since(started) > 5*time.Second {
		t.Fatalf("got %+v after %s", selection, time.Since(started))
	}
	if !strings.Contains(logs, `candidate=ollama reason=invalid_settings`) || !strings.Contains(logs, "MEMORY_EXTERNAL_EMBEDDER_OPTIN=1") {
		t.Fatal("non-loopback endpoints must be refused before any call:", logs)
	}
}

func TestAutoEmbedderTimeoutSetting(t *testing.T) {
	autoEnv(t)
	t.Setenv("MEMORY_EMBEDDER_AUTO_TIMEOUT", "forever")
	if _, err := selectEmbedder(context.Background(), true, false, slog.Default()); !errors.Is(err, memory.ErrInvalid) {
		t.Fatal("unreadable probe timeout accepted", err)
	}
	t.Setenv("MEMORY_EMBEDDER_AUTO_TIMEOUT", "50ms")
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(2 * time.Second):
		}
	}))
	defer slow.Close()
	t.Setenv("OLLAMA_ENDPOINT_URL", slow.URL)
	selection, logs := runAutoSelection(t)
	if selection.Code != selectionAutoNone || !strings.Contains(logs, "reason=timeout") {
		t.Fatalf("got %+v: %s", selection, logs)
	}
}

func TestExplicitEmbedderSelectionReported(t *testing.T) {
	autoEnv(t)
	t.Setenv("MEMORY_EMBEDDER", "none")
	if selection, _ := runAutoSelection(t); selection.Code != selectionNone || selection.Embedder != nil {
		t.Fatalf("got %+v", selection)
	}
	t.Setenv("MEMORY_EMBEDDER", "ollama")
	// An explicit provider is not probed at startup: an Ollama that is down is still selected.
	if selection, _ := runAutoSelection(t); selection.Code != selectionConfigured || selection.Embedder == nil {
		t.Fatalf("got %+v", selection)
	}
	if selection, err := selectEmbedder(context.Background(), true, true, slog.Default()); err != nil || selection.Embedder != nil {
		t.Fatal("recovery must run without an embedder", err)
	}
}

type fakeSpaceCounter struct {
	count int
	err   error
	space string
}

func (f *fakeSpaceCounter) CountOutsideEmbeddingSpace(_ context.Context, space string) (int, error) {
	f.space = space
	return f.count, f.err
}

func TestEmbeddingSpaceMismatchWarning(t *testing.T) {
	autoEnv(t)
	ollama := fakeEmbedder(t, memory.VectorDimension)
	embed, err := ollamaEmbedder(ollama.URL)
	if err != nil {
		t.Fatal(err)
	}
	var logs bytes.Buffer
	log := slog.New(slog.NewTextHandler(&logs, nil))
	store := &fakeSpaceCounter{count: 42}
	warnEmbeddingSpace(context.Background(), store, embed, log)
	if store.space != embed.Space() || !strings.Contains(logs.String(), "records=42") || !strings.Contains(logs.String(), "memoryd -reindex") {
		t.Fatal("mismatch warning must give the count and the reindex command:", logs.String())
	}
	if ollama.calls.Load() != 0 {
		t.Fatal("the space check must not embed")
	}
	logs.Reset()
	warnEmbeddingSpace(context.Background(), &fakeSpaceCounter{}, embed, log)
	warnEmbeddingSpace(context.Background(), store, nil, log)
	if logs.Len() != 0 {
		t.Fatal("no warning expected:", logs.String())
	}
	warnEmbeddingSpace(context.Background(), &fakeSpaceCounter{err: memory.ErrUnavailable}, embed, log)
	if !strings.Contains(logs.String(), "could not be counted") {
		t.Fatal(logs.String())
	}
}

func TestDimensionMismatchParsesProviderErrors(t *testing.T) {
	for _, message := range []string{"ollama embeddings: expected dimension 1024, got 768", "embeddings: expected dimension 1024, got 768", "gemini embeddings: expected dimension 1024, got 768"} {
		if got, ok := dimensionMismatch(errors.New(message)); !ok || got != 768 {
			t.Fatal(message, got, ok)
		}
	}
	if _, ok := dimensionMismatch(errors.New("connection refused")); ok {
		t.Fatal("not a dimension error")
	}
}
