package memory

import (
	"slices"
	"strings"
)

// mcpToolNames are the tools the MCP router has (internal/host/skills/router_tools.json; a test there
// keeps the two equal). The router reads mcp_tools; the server only says which names mean nothing.
var mcpToolNames = []string{
	"save_work", "resume_work", "list_work", "create_handoff", "resume_handoff", "acquire_lease", "release_lease",
	"search_session_archives", "recall_at", "trace_memory_sources", "read_session_message", "record_memory_usage",
	"route_skills", "list_skill_categories", "enable_tool", "load_skill", "read_skill_file", "execute_skill_tool",
	"record_skill_usage", "refresh_skills", "run_workflow", "list_workflow_runs", "get_workflow", "wait_workflow",
	"cancel_workflow", "decide_workflow", "list_crew", "start_flow_improvement", "get_flow_improvement",
	"list_flow_improvements", "advance_flow_improvement", "recall", "router_status", "remember",
	"search_knowledge", "recall_digest", "get_profile", "read_wiki", "reflect", "browse_memory",
	"code_search_symbols", "code_callers", "code_callees", "code_impact", "recent_sessions", "recall_for_role",
	"expand_knowledge_graph", "handoff_work", "send_session_message", "read_session_messages",
	"propose_directive", "propose_mental_model", "propose_memory_update", "propose_invalidation",
	"propose_change", "add_document", "read_document", "cancel_job", "read_space_config",
}

// MCPToolNames is a copy of the names the server knows.
func MCPToolNames() []string { return slices.Clone(mcpToolNames) }

// unknownMCPTools are the names no tool has. An extension brings its own ext_ names, so those are not judged.
func unknownMCPTools(tools []string) []string {
	var out []string
	for _, name := range tools {
		if !strings.HasPrefix(name, "ext_") && !slices.Contains(mcpToolNames, name) {
			out = append(out, name)
		}
	}
	return out
}

// unavailableMCPTools are the tools every call of this caller would be refused, so the router does not
// offer them: knowledge search where knowledge files are off, and uploads by an agent where the space
// does not name add_document.
func (s *Service) unavailableMCPTools(role string, settings SpaceConfig) []string {
	var out []string
	if !s.SyntheticHandoff {
		out = append(out, "search_knowledge")
	}
	if role == roleAgent && !s.agentMayUpload(settings) {
		out = append(out, agentUploadTool)
	}
	return out
}
