package main

import (
	"fmt"
	"os"
	"strings"

	"github.com/FelixBaek/arkism/internal/host"
	"github.com/FelixBaek/arkism/internal/memory"
)

// configuredServerLLM reads the server model: SKILL_LLM_ENDPOINT_URL (or
// SKILL_LLM_BASE_URL plus the protocol's path), SKILL_LLM_API_KEY (or
// SKILL_LLM_API_KEY_FILE, a 0600 file or container secret holding it), SKILL_LLM_MODEL,
// SKILL_LLM_PROTOCOL and the optional SKILL_LLM_PRESET (local, runner, proxy,
// gateway). The gateway preset reaches this host's model gateway at
// ARKISM_GATEWAY_LISTEN with its local token (ARKISM_GATEWAY_TOKEN or the token
// file) when no key is set. Nothing is configured in recovery mode.
func configuredServerLLM(recovery bool) (memory.LLMConfig, error) {
	config := memory.LLMConfig{Endpoint: os.Getenv("SKILL_LLM_ENDPOINT_URL"), APIKey: os.Getenv("SKILL_LLM_API_KEY"), Model: os.Getenv("SKILL_LLM_MODEL"), Protocol: os.Getenv("SKILL_LLM_PROTOCOL")}
	preset, base := os.Getenv("SKILL_LLM_PRESET"), os.Getenv("SKILL_LLM_BASE_URL")
	if recovery {
		return memory.LLMConfig{}, nil
	}
	if file := os.Getenv("SKILL_LLM_API_KEY_FILE"); file != "" {
		key, err := serverLLMKeyFile(file, config.APIKey)
		if err != nil {
			return memory.LLMConfig{}, err
		}
		config.APIKey = key
	}
	if preset == "" && base == "" && config.APIKey == "" {
		return memory.LLMConfig{}, nil
	}
	if preset == "gateway" && config.APIKey == "" {
		token := os.Getenv("ARKISM_GATEWAY_TOKEN")
		if token == "" {
			var err error
			if token, err = host.ReadGatewayToken(host.GatewayTokenFile); err != nil {
				return config, err
			}
		}
		config.APIKey = token
	}
	return memory.ApplyLLMPreset(config, preset, base, "http://"+host.Env("ARKISM_GATEWAY_LISTEN", host.DefaultGatewayListen))
}

// serverLLMKeyFile is the key in file: one value, surrounding whitespace and a byte order mark removed. Setting
// the key both inline and as a file, or a missing, empty or oversized file, stops the start instead of running
// without a model. Errors name the variable, never the file's content.
func serverLLMKeyFile(file, inline string) (string, error) {
	if inline != "" {
		return "", fmt.Errorf("set SKILL_LLM_API_KEY or SKILL_LLM_API_KEY_FILE, not both: %w", memory.ErrInvalid)
	}
	info, err := os.Stat(file)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 64<<10 {
		return "", daemonUsageError{"SKILL_LLM_API_KEY_FILE is not a readable key file"}
	}
	raw, err := os.ReadFile(file)
	if err != nil {
		return "", daemonUsageError{"SKILL_LLM_API_KEY_FILE is not a readable key file"}
	}
	key := strings.TrimSpace(strings.TrimPrefix(string(raw), "\ufeff"))
	if key == "" || strings.ContainsAny(key, "\r\n") {
		return "", daemonUsageError{"SKILL_LLM_API_KEY_FILE must hold one key"}
	}
	return key, nil
}
