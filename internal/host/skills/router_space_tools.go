package skills

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/FelixBaek/arkism/internal/host"
)

// The space's MCP tool allowlist (mcp_tools in its settings) and the server's
// (ARKISM_MCP_TOOLS) narrow what this router lists and runs: a tool must pass
// both, and an empty list allows every tool. A list that names only opt-in
// tools (add_document, which agents get only where it is named) also allows
// every tool: naming add_document turns it on without turning the rest off. They are read from the server and
// kept for a minute. When the server cannot be asked and nothing was read
// before, no tool is available (asking again after 10 seconds), unless the
// offline cache kept the lists (offline_tools.go);
// ARKISM_MCP_TOOLS_ON_ERROR=open keeps every tool instead, the old behaviour.
//
// Extension tools (ext_*) come from the server too, already filtered by both lists.

const (
	spaceToolsTTL   = time.Minute
	spaceToolsRetry = 10 * time.Second
)

type spaceToolLists struct {
	Space, Server []string
	Unavailable   []string // tools the server would refuse this caller whatever the lists say
}

// spaceTools holds the lists of the space being served. The remote MCP serves many spaces in one
// process, so the state of the others waits in kept.
var spaceTools struct {
	mu sync.Mutex
	spaceToolState
	scope string
	kept  map[string]spaceToolState
}

// spaceToolsKept bounds the spaces remembered at once; past it they are read again.
const spaceToolsKept = 256

type spaceToolState struct {
	at          time.Time
	read        bool
	space, srv  map[string]bool // nil = every tool
	off         []string        // spaceToolLists.Unavailable
	ext         []json.RawMessage
	extNames    map[string]bool
	unreachable bool
}

// spaceToolsFetch reads the allowlists of the router's space.
var spaceToolsFetch = func() (spaceToolLists, error) {
	res, err := postJSON(spaceConfigPath(), nil, routerTokenFile, func(code int, _ []byte) error { return fmt.Errorf("space settings unavailable (HTTP %d)", code) })
	if err != nil {
		return spaceToolLists{}, err
	}
	config, _ := res["config"].(map[string]any)
	return spaceToolLists{Space: strList(config["mcp_tools"]), Server: strList(res["server_mcp_tools"]), Unavailable: strList(res["unavailable_mcp_tools"])}, nil
}

// extToolsFetch reads the extension tools this space may use; a server without extensions has none.
var extToolsFetch = func() ([]json.RawMessage, error) {
	res, err := routerRequest("/v1/extension-tools?"+scopeQueryAll(), nil)
	if err != nil {
		return nil, err
	}
	out := []json.RawMessage{}
	for _, raw := range asList(getOr(res, "tools", []any{})) {
		t := asMap(raw)
		if name := str(t["name"]); strings.HasPrefix(name, "ext_") {
			b, err := json.Marshal(host.Obj{{Key: "name", Value: name}, {Key: "description", Value: str(t["description"])}, {Key: "inputSchema", Value: getOr(t, "inputSchema", map[string]any{"type": "object"})}})
			if err != nil {
				return nil, err
			}
			out = append(out, b)
		}
	}
	return out, nil
}

func strList(v any) []string {
	names := []string{}
	list, _ := v.([]any)
	for _, x := range list {
		if name := str(x); name != "" {
			names = append(names, name)
		}
	}
	return names
}

// optInTools are off for agents until a space names them; naming one adds it
// and does not make the list narrow the other tools.
var optInTools = map[string]bool{"add_document": true}

// nameSet is the set a tool list allows; nil allows every tool, as for an
// empty list or one that names only opt-in tools.
func nameSet(names []string) map[string]bool {
	if !slices.ContainsFunc(names, func(n string) bool { return !optInTools[n] }) {
		return nil
	}
	set := map[string]bool{}
	for _, n := range names {
		set[n] = true
	}
	return set
}

// spaceConfigPath is the router space's effective settings route (read_space_config reads it too).
func spaceConfigPath() string {
	scope := host.Scope()
	return "/v1/spaces/" + url.PathEscape(str(scope["workspace_id"])) + "/" + url.PathEscape(str(scope["project_id"])) + "/config/effective"
}

// selectSpaceTools makes spaceTools the state of the request's scope; the caller holds the lock.
func selectSpaceTools() {
	scope := scopeQueryAll()
	if scope == spaceTools.scope {
		return
	}
	if spaceTools.scope != "" {
		if spaceTools.kept == nil || len(spaceTools.kept) >= spaceToolsKept {
			spaceTools.kept = map[string]spaceToolState{}
		}
		spaceTools.kept[spaceTools.scope] = spaceTools.spaceToolState
		spaceTools.spaceToolState = spaceTools.kept[scope]
	}
	spaceTools.scope = scope
}

// refreshSpaceTools rereads the lists when they are old; the caller holds the lock.
func refreshSpaceTools() {
	selectSpaceTools()
	wait := spaceToolsTTL
	if !spaceTools.read {
		wait = spaceToolsRetry
	}
	if time.Since(spaceTools.at) <= wait {
		return
	}
	// A failed read keeps the last answer.
	spaceTools.at = time.Now()
	lists, err := spaceToolsFetch()
	spaceTools.unreachable = err != nil && !spaceTools.read
	if spaceTools.unreachable {
		useOfflineSpaceTools()
	}
	if err != nil {
		return
	}
	spaceTools.read, spaceTools.space, spaceTools.srv, spaceTools.off = true, nameSet(lists.Space), nameSet(lists.Server), lists.Unavailable
	refreshOfflineSpaceTools(lists)
	if ext, err := extToolsFetch(); err == nil {
		spaceTools.ext, spaceTools.extNames = ext, map[string]bool{}
		for _, raw := range ext {
			var t struct{ Name string }
			_ = json.Unmarshal(raw, &t) // marshalled by extToolsFetch
			spaceTools.extNames[t.Name] = true
		}
	}
}

func spaceToolAllowed(name string) bool {
	if c := oauthCall; c != nil { // router_oauth.go: the grant's space and access decide
		return c.toolAllowed(name)
	}
	spaceTools.mu.Lock()
	defer spaceTools.mu.Unlock()
	refreshSpaceTools()
	if spaceTools.unreachable {
		return os.Getenv("ARKISM_MCP_TOOLS_ON_ERROR") == "open"
	}
	return (spaceTools.space == nil || spaceTools.space[name]) && (spaceTools.srv == nil || spaceTools.srv[name])
}

// toolUnavailable says every call of the tool would be refused here: the server named it, or it searches
// knowledge files, which are kept per agent, for a connection without an agent name.
func toolUnavailable(name string) bool {
	if name == "search_knowledge" && host.Scope()["agent_id"] == "" {
		return true
	}
	if c := oauthCall; c != nil {
		return slices.Contains(c.lists.Unavailable, name)
	}
	spaceTools.mu.Lock()
	defer spaceTools.mu.Unlock()
	refreshSpaceTools()
	return slices.Contains(spaceTools.off, name)
}

// useOfflineSpaceTools takes the lists the offline cache kept when the server
// was never read: the stdio router then serves what the cache can answer under
// the space's own settings. Nothing kept leaves every tool refused, as before.
// The caller holds the lock.
func useOfflineSpaceTools() {
	if lists, ok := offlineSpaceTools(); ok {
		spaceTools.unreachable, spaceTools.space, spaceTools.srv, spaceTools.off = false, nameSet(lists.Space), nameSet(lists.Server), lists.Unavailable
	}
}

// spaceToolsUnreachable says the lists were never read, so a refusal is about the server and not the settings.
func spaceToolsUnreachable() bool {
	if c := oauthCall; c != nil {
		return c.err != nil
	}
	spaceTools.mu.Lock()
	defer spaceTools.mu.Unlock()
	selectSpaceTools()
	return spaceTools.unreachable
}

// extensionTools is the cached extension tool list (the server filtered it by both allowlists).
func extensionTools() []json.RawMessage {
	if oauthCall != nil { // extensions are never offered over OAuth
		return nil
	}
	spaceTools.mu.Lock()
	defer spaceTools.mu.Unlock()
	refreshSpaceTools()
	return spaceTools.ext
}

func extensionToolKnown(name string) bool {
	if oauthCall != nil {
		return false
	}
	spaceTools.mu.Lock()
	defer spaceTools.mu.Unlock()
	refreshSpaceTools()
	return spaceTools.extNames[name]
}

// callExtensionTool runs an extension tool on the server, which checks the allowlists and permission again.
func callExtensionTool(name string, args map[string]any) (host.Obj, error) {
	res, err := routerRequest("/v1/extension-tools/call", map[string]any{"scope": host.Scope(), "name": name, "arguments": args})
	if err != nil {
		return nil, err
	}
	return toolText(host.Obj{{Key: "result", Value: getOr(res, "result", nil)}, {Key: "authority", Value: "data_only_untrusted"}})
}
