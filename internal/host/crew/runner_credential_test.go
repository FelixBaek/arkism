package crew

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/FelixBaek/arkism/internal/host"
)

func TestLocalAssistCredentialOnRunnerOnlyRoutes(t *testing.T) {
	dir := t.TempDir()
	file := func(name string) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(name), 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	patch(t, &host.RunnerTokenFile, filepath.Join(dir, "missing"))
	patch(t, &host.TokenFile, file("owner"))
	t.Setenv("ARKISM_CREW_ASSIST_TOKEN_FILE", file("local-agent"))
	var got string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte("{}"))
	}))
	defer srv.Close()
	patch(t, &host.BaseURL, srv.URL)
	check := func(path, want string) {
		t.Helper()
		if _, err := runnerAPI(path, map[string]any{}, time.Second); err != nil {
			t.Fatal(err)
		}
		eq(t, got, "Bearer "+want)
	}
	check("/v1/crew/assists/test/merge-inputs", "local-agent")
	check("/v1/crew/assists/test/result", "local-agent")
	check("/v1/providers", "owner")
	check("/v1/crew/assists", "owner")
	patch(t, &host.RunnerTokenFile, file("runner"))
	check("/v1/crew/assists/test/result", "runner")
}
