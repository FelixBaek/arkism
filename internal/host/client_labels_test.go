package host

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// A hook's Client and Session go out as headers on every call; unset labels send no header.
func TestCallSendsClientAndSessionLabels(t *testing.T) {
	var got []http.Header
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = append(got, r.Header.Clone())
		w.Write([]byte(`{}`))
	}))
	defer srv.Close()
	file := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(file, []byte("tok"), 0o600); err != nil {
		t.Fatal(err)
	}
	oldURL, oldFile := BaseURL, TokenFile
	defer func() { BaseURL, TokenFile, Client, Session = oldURL, oldFile, "", "" }()
	BaseURL, TokenFile = srv.URL, file
	Client, Session = "codex", "s-1"
	if _, err := Post("/v1/search", map[string]any{}, 5*time.Second); err != nil {
		t.Fatal(err)
	}
	Client, Session = "", ""
	if _, err := Post("/v1/search", map[string]any{}, 5*time.Second); err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Get("X-Arkism-Client") != "codex" || got[0].Get("X-Arkism-Session") != "s-1" {
		t.Fatal("labels not sent", got)
	}
	if _, has := got[1]["X-Arkism-Client"]; has {
		t.Fatal("empty label sent")
	}
}

// The bound server instance id goes only with the credential it belongs to.
func TestCallSendsRuntimeIDOnlyWithItsCredential(t *testing.T) {
	var got []http.Header
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = append(got, r.Header.Clone())
		w.Write([]byte(`{}`))
	}))
	defer srv.Close()
	dir := t.TempDir()
	file, other := filepath.Join(dir, "capture.token"), filepath.Join(dir, "other.token")
	for _, f := range []string{file, other} {
		if err := os.WriteFile(f, []byte("tok"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	oldURL, oldFile := BaseURL, TokenFile
	defer func() { BaseURL, TokenFile, RuntimeID = oldURL, oldFile, "" }()
	BaseURL, TokenFile, RuntimeID = srv.URL, file, "abc"
	if _, err := Post("/v1/capture", map[string]any{}, 5*time.Second); err != nil {
		t.Fatal(err)
	}
	if _, err := PostWith(other, "/v1/search", map[string]any{}, 5*time.Second); err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Get("X-Arkism-Runtime-Id") != "abc" || got[1].Get("X-Arkism-Runtime-Id") != "" {
		t.Fatal("runtime id sent wrongly", got)
	}
}

// Without ARKISM_URL the client reads the optional settings file; the environment wins.
func TestClientSettingReadsTheConfigFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "client.env")
	text := "# Docker install\nexport ARKISM_URL=\"http://127.0.0.1:18080\"\nARKISM_TOKEN_FILE='/srv/arkism/config/agent.token'\nMEMORY_KEK=ignored\n"
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ARKISM_CONFIG", path)
	t.Setenv("ARKISM_URL", "") // restored after the test
	t.Setenv("ARKISM_TOKEN_FILE", "")
	os.Unsetenv("ARKISM_URL")
	os.Unsetenv("ARKISM_TOKEN_FILE")
	if got := ClientSetting("ARKISM_URL", DefaultURL); got != "http://127.0.0.1:18080" {
		t.Fatalf("url = %q", got)
	}
	if got := ClientSetting("ARKISM_TOKEN_FILE", "x"); got != "/srv/arkism/config/agent.token" {
		t.Fatalf("token file = %q", got)
	}
	if got := ClientSetting("MEMORY_KEK", "def"); got != "def" {
		t.Fatalf("a key outside the client settings was read: %q", got)
	}
	t.Setenv("ARKISM_URL", "http://example.test:9")
	if got := ClientSetting("ARKISM_URL", DefaultURL); got != "http://example.test:9" {
		t.Fatalf("environment must win: %q", got)
	}
	t.Setenv("ARKISM_CONFIG", filepath.Join(t.TempDir(), "missing.env"))
	os.Unsetenv("ARKISM_URL")
	if got := ClientSetting("ARKISM_URL", DefaultURL); got != DefaultURL {
		t.Fatalf("missing file must keep the default: %q", got)
	}
}

// A test that names no server must not reach the Arkism installed on the computer that runs it.
func TestTestsNeverUseTheInstalledArkism(t *testing.T) {
	for _, name := range []string{"ARKISM_CONFIG", "ARKISM_URL", "ARKISM_TOKEN_FILE"} {
		t.Setenv(name, "") // restored after the test
		os.Unsetenv(name)
	}
	if got := installed(DefaultClientConfig, ""); got != "" {
		t.Fatalf("client settings file under test = %q", got)
	}
	if got := ClientSetting("ARKISM_URL", installed(DefaultURL, "http://127.0.0.1:1")); got != "http://127.0.0.1:1" {
		t.Fatalf("API address under test = %q", got)
	}
	if _, set := LookupClientSetting("ARKISM_REVIEW_PROVIDER"); set {
		t.Fatal("a setting of the installed Arkism was read")
	}
}
