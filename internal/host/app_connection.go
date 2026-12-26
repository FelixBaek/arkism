package host

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// AppConnection is what the Arkism app writes while its built-in Arkism runs on this PC
// (runtime/agents.json in the app's data folder). With it the agents talk to that Arkism
// directly; without it they reach the server over SSH as before.
type AppConnection struct {
	Mode             string `json:"mode"`
	URL              string `json:"url"`
	TokenFile        string `json:"token_file"`
	CaptureTokenFile string `json:"capture_token_file"`
	Scope            struct {
		WorkspaceID string `json:"workspace_id"`
		ProjectID   string `json:"project_id"`
		UserID      string `json:"user_id"`
	} `json:"scope"`
	// With mode "server": the SSH address the app connected with (설정에서 서버에 연결).
	SSHHost           string `json:"ssh_host"`
	SSHPort           int    `json:"ssh_port"`
	SSHKey            string `json:"ssh_key"`
	SSHKnownHosts     string `json:"ssh_known_hosts"`
	SSHHostAlias      string `json:"ssh_host_alias"`
	SSHHostAlgorithms string `json:"ssh_host_algorithms"`
}

// AppConnectionPath is the app's agents.json, in Tauri's local data folder for the app on each system.
func AppConnectionPath(home string) string {
	var local string
	switch runtime.GOOS {
	case "windows":
		local = Env("LOCALAPPDATA", filepath.Join(home, "AppData", "Local"))
	case "darwin":
		local = filepath.Join(home, "Library", "Application Support")
	default:
		local = Env("XDG_DATA_HOME", filepath.Join(home, ".local", "share"))
	}
	return Env("ARKISM_AGENT_CONNECTION", filepath.Join(local, "dev.arkism.desktop", "runtime", "agents.json"))
}

// LocalApp is the app's own loopback Arkism while it runs; a file that points elsewhere is ignored.
func LocalApp() (AppConnection, bool) {
	var c AppConnection
	data, err := os.ReadFile(AppConnectionPath(Home))
	if err != nil || json.Unmarshal(data, &c) != nil || c.Mode != "local" || !strings.HasPrefix(c.URL, "http://127.0.0.1:") || c.TokenFile == "" {
		return c, false
	}
	_, err = os.Stat(c.TokenFile)
	return c, err == nil
}
