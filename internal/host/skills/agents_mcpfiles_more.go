package skills

import "github.com/FelixBaek/arkism/internal/host"

// OpenCode, Cursor and Antigravity keep their MCP servers in a JSON file like Gemini CLI and ZCode do, and
// Hermes Agent in its config.yaml, so they are file-edited agents too (mcpFileAgents). Here: the three JSON
// entry formats, and their ids on the lists that name the agents the skill router and the on/off
// switches know.

func init() {
	for _, a := range mcpFileAgents {
		if _, ok := switches[a.id]; !ok {
			switches[a.id] = a.switchMCP
		}
	}
	for _, id := range []string{"opencode", "cursor", "hermes", "antigravity"} {
		if !containsStr(routerRuntimes, id) {
			routerRuntimes = append(routerRuntimes, id)
		}
		if !containsStr(pcOrigins, id) {
			pcOrigins = append(pcOrigins, id)
		}
	}
}

// OpenCode (~/.config/opencode/opencode.json, "mcp"): {"type": "local", "command": [program, args…],
// "environment", "enabled"} or {"type": "remote", "url", "headers", "enabled"}.
func fromOpenCode(o map[string]any) map[string]any {
	d := map[string]any{"_enabled": getOr(o, "enabled", true)}
	if o["type"] == "remote" || !truthy(o["command"]) && truthy(o["url"]) {
		d["type"], d["url"] = "http", o["url"]
		if truthy(o["headers"]) {
			d["headers"] = o["headers"]
		}
		return d
	}
	d["type"] = "stdio"
	if cmd := asList(o["command"]); len(cmd) > 0 {
		d["command"], d["args"] = cmd[0], append([]any{}, cmd[1:]...)
	}
	if truthy(o["environment"]) {
		d["env"] = o["environment"]
	}
	if truthy(o["cwd"]) {
		d["cwd"] = o["cwd"]
	}
	return d
}

func toOpenCode(d map[string]any) host.Obj {
	if isStdio(d) {
		cmd := append([]any{d["command"]}, asList(d["args"])...)
		o := host.Obj{{Key: "type", Value: "local"}, {Key: "command", Value: cmd}}
		if truthy(d["env"]) {
			o.Set("environment", d["env"])
		}
		setIf(&o, d, "cwd")
		o.Set("enabled", true)
		return o
	}
	o := host.Obj{{Key: "type", Value: "remote"}, {Key: "url", Value: d["url"]}}
	setIf(&o, d, "headers")
	o.Set("enabled", true)
	return o
}

// Cursor (~/.cursor/mcp.json, "mcpServers"): Claude's shape — {"type": "stdio", "command", "args",
// "env"} or {"url", "headers"} for a remote server.
func fromCursor(c map[string]any) map[string]any {
	d := copyExcept(c)
	if !truthy(d["type"]) {
		d["type"] = "stdio"
		if !truthy(d["command"]) && truthy(d["url"]) {
			d["type"] = "http"
		}
	}
	return d
}

func toCursor(d map[string]any) host.Obj {
	if isStdio(d) {
		o := host.Obj{{Key: "type", Value: "stdio"}, {Key: "command", Value: d["command"]}}
		setIf(&o, d, "args", "env", "cwd")
		return o
	}
	o := host.Obj{{Key: "url", Value: d["url"]}}
	setIf(&o, d, "headers")
	return o
}

// Antigravity (~/.gemini/config/mcp_config.json, "mcpServers"): {"command", "args", "env", "cwd"} or
// {"serverUrl", "headers"} for a remote server ("url" is read too); "disabled": true switches one off.
func fromAntigravity(g map[string]any) map[string]any {
	d := copyExcept(g, "serverUrl", "disabled", "type")
	d["type"], d["_enabled"] = "stdio", !truthy(g["disabled"])
	if url := firstOr(g["serverUrl"], g["url"]); !truthy(g["command"]) && truthy(url) {
		d["type"], d["url"] = "http", url
	}
	return d
}

func toAntigravity(d map[string]any) host.Obj {
	if isStdio(d) {
		o := host.Obj{{Key: "command", Value: d["command"]}}
		setIf(&o, d, "args", "env", "cwd")
		return o
	}
	o := host.Obj{{Key: "serverUrl", Value: d["url"]}}
	setIf(&o, d, "headers")
	return o
}
