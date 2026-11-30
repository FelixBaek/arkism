package skills

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/FelixBaek/arkism/internal/host"
)

var errCodexInstalledUnsupported = errors.New("Codex installed-plugin query unsupported")
var readCodexInstalled = codexInstalledPlugins

// Installed reads local installation state. The broader plugin list command may
// wait for remote catalogs and mix install suggestions with installed plugins.
func codexInstalledPlugins() ([]map[string]any, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, inventoryCodexBin(), "app-server")
	cmd.Dir = host.Home
	host.QuietChild(cmd)
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(strings.ToUpper(kv), "ARKISM_") {
			cmd.Env = append(cmd.Env, kv)
		}
	}
	cmd.Env = append(cmd.Env, "ARKISM_CAPTURE_CHILD=1")
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	defer stdin.Close()
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	scan := bufio.NewScanner(io.LimitReader(stdout, 32<<20))
	scan.Buffer(make([]byte, 4096), 16<<20)
	rows, exchangeErr := readInstalledPluginProtocol(stdin, scan)
	stdin.Close()
	// A child that rejects app-server can close stdin before our first write.
	// Wait for its exit status in both cases; the context bounds the wait.
	closed := errors.Is(exchangeErr, io.EOF) || errors.Is(exchangeErr, io.ErrClosedPipe)
	if exchangeErr != nil && !closed {
		cancel()
	}
	waitErr := cmd.Wait()
	if closed && ctx.Err() == nil {
		var exit *exec.ExitError
		if errors.As(waitErr, &exit) && exit.ExitCode() == 2 {
			return nil, errCodexInstalledUnsupported
		}
	}
	if exchangeErr != nil {
		return nil, exchangeErr
	}
	if waitErr != nil {
		return nil, waitErr
	}
	return rows, nil
}

func inventoryCodexBin() string {
	bin := codexBin
	if runtime.GOOS == "windows" && os.Getenv("ARKISM_CODEX_BIN") == "" {
		// A Windows installation may expose just an npm command shim to this client.
		if _, err := os.Stat(bin); err != nil || !strings.EqualFold(filepath.Ext(bin), ".exe") {
			native := filepath.Join(host.Env("CODEX_HOME", filepath.Join(agentsHome, ".codex")), "plugins", ".plugin-appserver", "codex.exe")
			if info, err := os.Stat(native); err == nil && info.Mode().IsRegular() {
				bin = native
			}
		}
	}
	return bin
}

func readInstalledPluginProtocol(out io.Writer, scan *bufio.Scanner) ([]map[string]any, error) {
	write := func(s string) error {
		_, err := io.WriteString(out, s+"\n")
		if err != nil {
			return errors.Join(io.ErrClosedPipe, err)
		}
		return nil
	}
	if err := write(`{"method":"initialize","id":1,"params":{"clientInfo":{"name":"arkism_inventory","title":"Arkism inventory","version":"1"},"capabilities":{"experimentalApi":true}}}`); err != nil {
		return nil, err
	}
	if _, err := codexPluginReply(scan, 1); err != nil {
		return nil, err
	}
	if err := write(`{"method":"initialized","params":{}}`); err != nil {
		return nil, err
	}
	if err := write(`{"method":"plugin/installed","id":2,"params":{}}`); err != nil {
		return nil, err
	}
	raw, err := codexPluginReply(scan, 2)
	if err != nil {
		return nil, err
	}
	return installedPluginRows(raw)
}
func installedPluginRows(raw json.RawMessage) ([]map[string]any, error) {
	var result struct {
		Markets *[]struct {
			Plugins *[]struct {
				ID        string `json:"id"`
				Installed *bool  `json:"installed"`
				Enabled   *bool  `json:"enabled"`
				Version   string `json:"version"`
			} `json:"plugins"`
		} `json:"marketplaces"`
		Errors *[]json.RawMessage `json:"marketplaceLoadErrors"`
	}
	if json.Unmarshal(raw, &result) != nil || result.Markets == nil || result.Errors == nil || len(*result.Errors) > 0 {
		return nil, errors.New("incomplete Codex installed-plugin response")
	}
	rows := []map[string]any{}
	for _, market := range *result.Markets {
		if market.Plugins == nil {
			return nil, errors.New("missing marketplace plugins")
		}
		for _, item := range *market.Plugins {
			if item.Installed == nil {
				return nil, errors.New("missing plugin installation state")
			}
			if !*item.Installed {
				continue
			}
			if item.Enabled == nil || !agentNameRx.MatchString(item.ID) {
				return nil, errors.New("invalid installed plugin")
			}
			state := "off"
			if *item.Enabled {
				state = "on"
			}
			rows = append(rows, map[string]any{"name": item.ID, "state": state, "version": runeCut(item.Version, 40)})
		}
	}
	return rows, nil
}

func codexPluginReply(scan *bufio.Scanner, id int) (json.RawMessage, error) {
	for scan.Scan() {
		var msg struct {
			ID     *int            `json:"id"`
			Method string          `json:"method"`
			Result json.RawMessage `json:"result"`
			Error  *struct {
				Code int `json:"code"`
			} `json:"error"`
		}
		if err := json.Unmarshal(scan.Bytes(), &msg); err != nil {
			return nil, err
		}
		if msg.Method != "" || msg.ID == nil || *msg.ID != id {
			continue
		}
		if msg.Error != nil {
			if msg.Error.Code == -32601 || (id == 1 && msg.Error.Code == -32602) {
				return nil, errCodexInstalledUnsupported
			}
			return nil, fmt.Errorf("Codex plugin query failed (%d)", msg.Error.Code)
		}
		if len(msg.Result) == 0 || string(msg.Result) == "null" {
			return nil, errors.New("missing Codex result")
		}
		return msg.Result, nil
	}
	if err := scan.Err(); err != nil {
		return nil, err
	}
	return nil, io.EOF
}
