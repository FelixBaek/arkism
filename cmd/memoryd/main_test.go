package main

import (
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/FelixBaek/arkism/internal/memory"
)

func TestCostRatesFromEnv(t *testing.T) {
	for _, name := range []string{"MEMORY_PRICING_REVISION", "SKILL_LLM_INPUT_USD_PER_MILLION_TOKENS", "SKILL_LLM_OUTPUT_USD_PER_MILLION_TOKENS", "JEV_USD_PER_REQUEST"} {
		t.Setenv(name, "")
	}
	t.Setenv("MEMORY_PRICING_REVISION", "prices-2026-09-21")
	t.Setenv("JEV_USD_PER_REQUEST", "0.0015")
	rates, err := costRatesFromEnv()
	if err != nil || rates.JEVRequestPicoUSD != 1_500_000_000 || rates.Revision != "prices-2026-09-21" {
		t.Fatalf("rates: %+v %v", rates, err)
	}
	t.Setenv("MEMORY_PRICING_REVISION", "")
	if _, err = costRatesFromEnv(); err == nil {
		t.Fatal("priced configuration without revision accepted")
	}
}

func TestGoogleLoginIsAllOrNothing(t *testing.T) {
	set := func(id, secret, emails, token string) {
		t.Setenv("MEMORY_GOOGLE_CLIENT_ID", id)
		t.Setenv("MEMORY_GOOGLE_CLIENT_SECRET", secret)
		t.Setenv("MEMORY_GOOGLE_ALLOWED_EMAILS", emails)
		t.Setenv("MEMORY_DESKTOP_TOKEN", token)
	}
	token := strings.Repeat("t", 32)
	set("", "", "", "")
	if g, err := googleLogin(); g != nil || err != nil {
		t.Fatalf("unset login must stay off: %+v %v", g, err)
	}
	for name, c := range map[string][4]string{
		"no secret":   {"id", "", "a@example.com", token},
		"no emails":   {"id", "secret", "", token},
		"short token": {"id", "secret", "a@example.com", token[:31]},
		"token only":  {"", "", "", token},
	} {
		set(c[0], c[1], c[2], c[3])
		if g, err := googleLogin(); g != nil || err == nil {
			t.Fatalf("%s: a partial login must be refused: %+v", name, g)
		}
	}
	set("id", "secret", " A@Example.com, ,b@example.com ", token)
	g, err := googleLogin()
	if err != nil || g.ClientID != "id" || g.ClientSecret != "secret" || g.RoleTokens["member"] != token || g.Issuer != "https://accounts.google.com" {
		t.Fatalf("login: %+v %v", g, err)
	}
	if len(g.AllowedEmails) != 2 || !g.AllowedEmails["a@example.com"] || !g.AllowedEmails["b@example.com"] {
		t.Fatalf("allowed emails are matched lowercase and trimmed, blanks dropped: %v", g.AllowedEmails)
	}
}

// A start-up failure names the setting or the step, never a value or a connection string.
func TestDaemonFailureNamesTheCauseWithoutValues(t *testing.T) {
	const dsn = "postgres://user:hunter2@db/arkism"
	directory := func(err error) error {
		return during("the file directory", err, "MEMORY_BLOB_DIRECTORY", "MEMORY_WORKER_TOKEN")
	}
	for want, err := range map[string]error{
		"configuration or dependency failure; check MEMORY_VECTOR_MAX_DISTANCE":                                   errors.New("MEMORY_VECTOR_MAX_DISTANCE must be a cosine distance in (0,2)"),
		"configuration or dependency failure: a value is missing or not allowed; check TEI_MAX_BATCH":             fmt.Errorf("TEI_MAX_BATCH: %w", memory.ErrInvalid),
		"configuration or dependency failure; check MEMORY_OIDC_REDIRECT_URIS":                                    fmt.Errorf("MEMORY_OIDC_REDIRECT_URIS: %q is not https", dsn),
		"the web screens; check ARKISM_WEB_UI_DIR":                                                                during("the web screens", fmt.Errorf("ARKISM_WEB_UI_DIR %q is not a built UI", dsn)),
		"configuration or dependency failure; check MEMORY_DATABASE_URL":                                          errors.New("env MEMORY_DATABASE_URL=" + dsn),
		"database schema history incomplete; run --init-db with the migration owner":                              fmt.Errorf("%s: %w", dsn, &memory.StoreProblem{Problem: "database schema history incomplete; run --init-db with the migration owner"}),
		"database schema migration 22 failed (SQLSTATE 42501)":                                                    during("the database schema", &memory.StoreProblem{Problem: "database schema migration 22 failed (SQLSTATE 42501)"}, "MEMORY_DATABASE_URL"),
		"the database; check MEMORY_DATABASE_URL (raw errors suppressed)":                                         during("the database", errors.New(dsn), "MEMORY_DATABASE_URL"),
		"the file directory: something it depends on did not answer as expected; check MEMORY_BLOB_DIRECTORY":     directory(memory.ErrUnavailable),
		"the file directory: the token is missing, wrong, replaced or expired (it lasts at most 90 days)":         directory(memory.ErrDenied),
		"the file directory: the file or directory does not exist; check MEMORY_BLOB_DIRECTORY":                   directory(&fs.PathError{Op: "open", Path: dsn, Err: fs.ErrNotExist}),
		"the file directory: a value is missing or not allowed; check MEMORY_BLOB_DIRECTORY, MEMORY_WORKER_TOKEN": directory(memory.ErrInvalid),
		"configuration or dependency failure (raw errors suppressed)":                                             errors.New(dsn),
	} {
		got := daemonFailureMessage(err)
		if !strings.HasPrefix(got, "memoryd stopped: "+want) || strings.Contains(got, "hunter2") || strings.Contains(got, "://") {
			t.Errorf("%v:\n got %q\nwant %q", err, got, want)
		}
	}
	if !errors.Is(directory(memory.ErrDenied), memory.ErrDenied) {
		t.Error("the step hides the cause")
	}
	_, err := net.Listen("tcp", "127.0.0.1:99999")
	if got := daemonFailureMessage(during("the listen address", err, "-listen")); !strings.Contains(got, "it is not an address such as 127.0.0.1:8091; check -listen") {
		t.Errorf("listen: %q", got)
	}
}

// The reason is there on Windows as well, whose socket errors have numbers that Go's constants do not match.
func TestDaemonFailureSaysWhyANetworkStepFailed(t *testing.T) {
	busy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := busy.Addr().String()
	_, taken := net.Listen("tcp", address)
	_ = busy.Close()
	_, refused := net.DialTimeout("tcp", address, 10*time.Second)
	onWindows := func(op string, code syscall.Errno) error {
		return &net.OpError{Op: op, Net: "tcp", Err: os.NewSyscallError(op, code)}
	}
	for _, c := range []struct {
		err  error
		want string
	}{
		{taken, "in use"}, {onWindows("listen", 10048), "in use"}, {onWindows("listen", 10049), "not an address of this computer"},
		{onWindows("listen", 10013), "it is reserved, or another program holds it"},
		{refused, "nothing accepts connections there"}, {onWindows("dial", 10061), "nothing accepts connections there"},
	} {
		if got := daemonFailureMessage(during("the listen address", c.err, "-listen")); !strings.Contains(got, c.want) || strings.Contains(got, address) {
			t.Errorf("%v: %q, want %q", c.err, got, c.want)
		}
	}
}

func TestEmbedderFailuresNameTheirSettings(t *testing.T) {
	for provider, want := range map[string]string{"gemini": "GEMINI_EMBEDDING_REVISION", "tei": "TEI_QUERY_PREFIX", "ollama": "OLLAMA_MODEL", "openai": "MEMORY_EMBEDDER", "": "MEMORY_EMBEDDER"} {
		t.Setenv("MEMORY_EMBEDDER", provider)
		_, err := explicitEmbedder(true)
		if !errors.Is(err, memory.ErrInvalid) || !strings.Contains(daemonFailureMessage(err), want) {
			t.Errorf("%q: %v", provider, err)
		}
	}
}
