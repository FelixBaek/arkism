package skills

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/FelixBaek/arkism/internal/host"
)

// The keys of a new MCP server (mcp_add) never sit in the request: it names them, and the values are collected
// here once from memoryd's memory (GET /v1/agent_tools/handoff) and written into the agent's own config.

// secretsKept is how long memoryd holds a key (providerKeyTTL).
const secretsKept = 10 * time.Minute

// collectSecrets puts the handed-out values into their requests (req["_secrets"]). One that names keys but got
// none (the server restarted, or ten minutes passed) is left without, and addServer refuses it. When the server
// does not answer, only the requests that need a key sit this round out: every other switch still applies.
func collectSecrets(doc map[string]any, now time.Time) {
	waiting, added := map[string]map[string]any{}, loadAddResults(doc)
	for _, r := range asList(doc["requests"]) {
		if req := asMap(r); req["status"] == "pending" && len(asList(req["secret_names"])) > 0 && added[str(req["id"])] == nil {
			waiting[str(req["id"])] = req
		}
	}
	if len(waiting) == 0 {
		return
	}
	page, err := host.Get("/v1/agent_tools/handoff?"+scopeQuery(host.Scope()), 30*time.Second)
	if err != nil {
		_ = host.Metric(map[string]any{"event": "mcp_key_handoff_failed", "error": pyErrName(err)})
		for _, req := range waiting {
			// Past the server's own limit the key is gone: let addServer say so instead of waiting for ever.
			if at, perr := time.Parse(time.RFC3339, str(req["requested_at"])); perr == nil && now.Sub(at) < secretsKept {
				req["status"] = "waiting"
			}
		}
		return
	}
	for _, it := range asList(page["items"]) {
		item := asMap(it)
		if req, ok := waiting[str(item["id"])]; ok {
			req["_secrets"] = item["secrets"]
		}
	}
}

// addResults are the results of mcp_add requests the server still shows as pending, by request id. A key is handed
// out once, so an add cannot run again when only its report was lost: its first result is reported again instead.
type addResults map[string]map[string]any

func addResultsPath() string { return filepath.Join(agentsState, "agent-adds.json") }

func loadAddResults(doc map[string]any) addResults {
	kept := addResults{}
	saved, _ := readJSONMap(addResultsPath())
	if len(saved) == 0 {
		return kept
	}
	for _, r := range asList(doc["requests"]) {
		req := asMap(r)
		id := str(req["id"])
		if res := asMap(saved[id]); req["status"] == "pending" && req["kind"] == "mcp_add" && len(res) > 0 {
			kept[id] = res
		}
	}
	return kept
}

// apply is applyCatalogRequest with an mcp_add's result written down before anything after it can fail.
func (a addResults) apply(req, stash map[string]any) (host.Obj, bool) {
	id := str(req["id"])
	if saved := a[id]; saved != nil && req["kind"] == "mcp_add" {
		res := host.Obj{}
		for _, k := range []string{"id", "status", "error", "detail"} {
			if v, ok := saved[k]; ok {
				res.Set(k, v)
			}
		}
		return res, true
	}
	res, ok := applyCatalogRequest(req, stash)
	if !ok || req["kind"] != "mcp_add" {
		return res, ok
	}
	a[id] = map[string]any{}
	for _, kv := range res {
		a[id][kv.Key] = kv.Value
	}
	if err := a.save(); err != nil { // the add itself stands
		_ = host.Metric(map[string]any{"event": "mcp_add_result_not_kept", "error": pyErrName(err)})
	}
	return res, true
}

func (a addResults) save() error {
	raw, err := json.Marshal(a)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(agentsState, 0o700); err != nil {
		return err
	}
	return host.ReplacePrivateFile(addResultsPath(), raw)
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

// hideSecrets keeps keys out of an error an agent's CLI printed; a longer value first, so one that contains
// another is not left half shown.
func hideSecrets(keys map[string]any, err error) error {
	var values []string
	for _, v := range keys {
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
		quoted, _ := json.Marshal(v) // as it stands in a definition the CLI printed
		msg = strings.ReplaceAll(strings.ReplaceAll(msg, v, "***"), strings.Trim(string(quoted), `"`), "***")
	}
	for _, v := range values {
		msg = hideCutTail(msg, v)
	}
	return runtimeError{msg}
}

// hideCutTail hides the first part of a key that a message ends with: a long message is cut before it gets here.
func hideCutTail(msg, key string) string {
	for n := min(len(key), len(msg)); n > 3; n-- {
		if strings.HasSuffix(msg, key[:n]) {
			return msg[:len(msg)-n] + "***"
		}
	}
	return msg
}

// hasKeys: the definition carries headers or environment variables, so its file is for the owner only.
func hasKeys(d map[string]any) bool { return truthy(d["headers"]) || truthy(d["env"]) }

// keysOf is what may be a key in a definition that did not come from a request: its headers and variables. A value
// of a few characters is none, and hiding it would garble the message it stands in.
func keysOf(d map[string]any) map[string]any {
	keys := map[string]any{}
	for _, part := range []string{"headers", "env"} {
		for k, v := range orMap(d[part]) {
			if len(str(v)) > 3 {
				keys[part+" "+k] = v
			}
		}
	}
	return keys
}
