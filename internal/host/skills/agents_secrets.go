package skills

import (
	"os"
	"sort"
	"strings"
	"time"

	"github.com/FelixBaek/arkism/internal/host"
)

// The keys of a new MCP server (mcp_add) never sit in the request: it names them, and the values are collected
// here once from memoryd's memory (GET /v1/agent_tools/handoff) and written into the agent's own config.

// collectSecrets puts the handed-out values into their requests (req["_secrets"]). One that names keys but got
// none (the server restarted, or ten minutes passed) is left without, and addServer refuses it.
func collectSecrets(doc map[string]any) error {
	waiting := map[string]map[string]any{}
	for _, r := range asList(doc["requests"]) {
		if req := asMap(r); req["status"] == "pending" && len(asList(req["secret_names"])) > 0 {
			waiting[str(req["id"])] = req
		}
	}
	if len(waiting) == 0 {
		return nil
	}
	page, err := host.Get("/v1/agent_tools/handoff?"+scopeQuery(host.Scope()), 30*time.Second)
	if err != nil {
		return err
	}
	for _, it := range asList(page["items"]) {
		item := asMap(it)
		if req, ok := waiting[str(item["id"])]; ok {
			req["_secrets"] = item["secrets"]
		}
	}
	return nil
}

// withSecrets adds the request's keys to d: headers for an address, environment variables for a program.
func withSecrets(req map[string]any, d *host.Obj) error {
	names := asList(req["secret_names"])
	if len(names) == 0 {
		return nil
	}
	values, out := orMap(req["_secrets"]), map[string]any{}
	for _, n := range names {
		v := str(values[pyStr(n)])
		if v == "" {
			return runtimeError{"키를 받지 못했어요. 서버를 다시 추가해 주세요"}
		}
		out[pyStr(n)] = v
	}
	if truthy(req["url"]) {
		d.Set("headers", out)
	} else {
		d.Set("env", out)
	}
	return nil
}

// hideSecrets keeps a key out of an error an agent's CLI printed; a longer value first, so one that contains
// another is not left half shown.
func hideSecrets(req map[string]any, err error) error {
	var values []string
	for _, v := range orMap(req["_secrets"]) {
		if s := str(v); s != "" {
			values = append(values, s)
			if _, token, ok := strings.Cut(s, " "); ok && token != "" { // "Bearer <token>"
				values = append(values, token)
			}
		}
	}
	if err == nil || len(values) == 0 {
		return err
	}
	sort.Slice(values, func(i, j int) bool { return len(values[i]) > len(values[j]) })
	msg := err.Error()
	for _, v := range values {
		msg = strings.ReplaceAll(msg, v, "***")
	}
	return runtimeError{msg}
}

// codexFile edits ~/.codex/config.toml directly: "codex mcp add" has no option for headers.
var codexFile = mcpFileAgent{id: "codex", name: "Codex", home: ".codex", file: ".codex/config.toml"}

// ownerOnly closes a config file to other users once a key is in it.
func ownerOnly(path string) error { return os.Chmod(path, 0o600) }
