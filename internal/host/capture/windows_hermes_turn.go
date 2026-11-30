package capture

import (
	"bytes"
	"context"
	"encoding/hex"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/FelixBaek/arkism/internal/host"
)

// Bind a native turn to the managed database, its scope and its capture credential before starting the hook.
func winHermesTurn(data []byte, stdout, stderr io.Writer) int {
	c, ok := winLocalConnection()
	u, err := url.Parse(c.URL)
	if !ok || err != nil || u.Scheme != "http" || u.Hostname() != "127.0.0.1" || u.Port() == "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
		fmt.Fprintln(stderr, "Arkism: Hermes 수집 연결과 전용 자격을 확인해 주세요.")
		return 0
	}
	settings, ok := winHermesEnvironment(c)
	if !ok {
		fmt.Fprintln(stderr, "Arkism: Hermes 전용 자격과 저장소 식별 정보를 확인해 주세요.")
		return 0
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, host.Executable(), "capture", "hermes-turn")
	cmd.Env = append(os.Environ(), settings...)
	cmd.Stdin = bytes.NewReader(data)
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	detach(cmd)
	if err := cmd.Run(); err != nil {
		fmt.Fprintln(stderr, "Arkism: Hermes 기억 연결을 확인해 주세요.")
	}
	return 0
}

func winHermesEnvironment(c winLocalConn) ([]string, bool) {
	settings := []string{"ARKISM_URL=" + c.URL, "ARKISM_CLIENT=pc", "ARKISM_ORIGIN=hermes", "ARKISM_PC_LOCAL=1"}
	// Older profiles inherit their client scope. Bind the child and the spool
	// to that same effective scope, even when no scope is stored in agents.json.
	if c.Scope.WorkspaceID == "" && c.Scope.ProjectID == "" && c.Scope.UserID == "" {
		inherited := host.Scope()
		c.Scope.WorkspaceID = str(inherited["workspace_id"])
		c.Scope.ProjectID = str(inherited["project_id"])
		c.Scope.UserID = str(inherited["user_id"])
	}
	if c.Scope.WorkspaceID == "" || c.Scope.ProjectID == "" || c.Scope.UserID == "" {
		return nil, false
	}
	settings = append(settings, "ARKISM_WORKSPACE="+c.Scope.WorkspaceID, "ARKISM_PROJECT="+c.Scope.ProjectID, "ARKISM_USER="+c.Scope.UserID)
	// Stock desktop profiles have a read credential but no capture identity. Only
	// an explicitly configured external reader can return context on that path.
	if c.CaptureTokenFile == "" {
		reader := os.Getenv("ARKISM_HERMES_RECALL_TOKEN_FILE")
		if !filepath.IsAbs(reader) || !isFile(reader) {
			return nil, false
		}
		return append(settings, "ARKISM_HERMES_READ_ONLY=1", "ARKISM_TOKEN_FILE="+reader), true
	}
	if !filepath.IsAbs(c.CaptureTokenFile) || !isFile(c.CaptureTokenFile) {
		return nil, false
	}
	raw, err := os.ReadFile(filepath.Join(filepath.Dir(c.CaptureTokenFile), "capture.runtime-id"))
	id := strings.TrimSpace(string(raw))
	decoded, hexErr := hex.DecodeString(id)
	if err != nil || hexErr != nil || len(decoded) != 32 {
		return nil, false
	}
	parts := []string{c.URL, c.CaptureTokenFile, id, c.Scope.WorkspaceID, c.Scope.ProjectID, c.Scope.UserID}
	if agent := os.Getenv("ARKISM_AGENT"); agent != "" {
		parts = append(parts, agent)
	}
	identity := sha256Hex([]byte(strings.Join(parts, "\x00")))
	return append(settings, "ARKISM_HERMES_READ_ONLY=0", "ARKISM_TOKEN_FILE="+c.CaptureTokenFile, "ARKISM_HARNESS_TOKEN_FILE="+c.CaptureTokenFile, "ARKISM_CAPTURE_STATE="+filepath.Join(winState, "local-capture-hermes", "native-"+identity)), true
}
