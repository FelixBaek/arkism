package main

import (
	"errors"
	"fmt"
	"io/fs"
	"net"
	"strings"
	"testing"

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
	for want, err := range map[string]error{
		"check this setting: MEMORY_VECTOR_MAX_DISTANCE must be a cosine distance in (0,2)":                             errors.New("MEMORY_VECTOR_MAX_DISTANCE must be a cosine distance in (0,2)"),
		"check this setting: TEI_MAX_BATCH":                                                                             fmt.Errorf("TEI_MAX_BATCH: %w", memory.ErrInvalid),
		"check this setting: MEMORY_OIDC_REDIRECT_URIS":                                                                 fmt.Errorf("MEMORY_OIDC_REDIRECT_URIS: %q is not https", dsn),
		"check this setting: ARKISM_WEB_UI_DIR":                                                                         fmt.Errorf("ARKISM_WEB_UI_DIR %q is not a built UI", dsn),
		"check this setting: MEMORY_DATABASE_URL":                                                                       errors.New("env MEMORY_DATABASE_URL=" + dsn),
		"database schema history incomplete; run --init-db with the migration owner":                                    fmt.Errorf("%s: database schema history incomplete; run --init-db with the migration owner: %w", dsn, memory.ErrUnavailable),
		"database schema migration 22 failed (SQLSTATE 42501)":                                                          fmt.Errorf("database schema migration 22 failed (SQLSTATE 42501): %w", memory.ErrUnavailable),
		"the database in MEMORY_DATABASE_URL does not answer or refuses the login (raw errors suppressed)":              daemonStepError{"the database in MEMORY_DATABASE_URL does not answer or refuses the login", errors.New(dsn)},
		"the token in MEMORY_WORKER_TOKEN is missing, wrong, revoked or expired":                                        startupError(memory.ErrUnavailable),
		"a file or folder named in the settings":                                                                        startupError(&fs.PathError{Op: "open", Path: dsn, Err: fs.ErrNotExist}),
		"a setting is not valid, or the folder in MEMORY_BLOB_DIRECTORY is open to other users (raw errors suppressed)": startupError(memory.ErrInvalid),
		"configuration or dependency failure (raw errors suppressed)":                                                   errors.New(dsn),
	} {
		got := daemonFailureMessage(err)
		if !strings.HasPrefix(got, "memoryd stopped: "+want) || strings.Contains(got, "hunter2") || strings.Contains(got, "://") {
			t.Errorf("%v:\n got %q\nwant %q", err, got, want)
		}
	}
	if !errors.Is(startupError(memory.ErrDenied), memory.ErrDenied) {
		t.Error("the step hides the cause")
	}
	_, err := net.Listen("tcp", "127.0.0.1:99999")
	if got := daemonFailureMessage(err); !strings.Contains(got, "--listen") {
		t.Errorf("listen: %q", got)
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
