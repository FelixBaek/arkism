package skills

import (
	"strings"
	"testing"

	"github.com/FelixBaek/arkism/internal/host"
)

func TestSearchKnowledgeToolCallsBindingSearchAndMarksData(t *testing.T) {
	swapRouter(t)
	t.Setenv("ARKISM_AGENT", "reviewer")
	t.Setenv(knowledgeToolProfileEnv, "")
	reply := `{"authority":"data_only_untrusted","binding_ids":["b1"],"bindings_truncated":false,"receipt":{"retrieval_log_id":"retrieval-1","context_hash":"h","candidate_count":3,"selected_count":1,"excluded_count":2,"exclusion_summary":{"no_text_match":2},"pins":[{"binding_id":"b1"}],"context":{"authority":"data_only_untrusted","items":[{"binding_id":"b1","source_id":"s1","document_id":"d1","chunk_id":"c1","content":"재단선 3mm","citation":"knowledge:s1/d1/c1","section_path":"인쇄 > 재단","trust_level":"reviewed","token_estimate":4,"authority":"data_only_untrusted","content_hash":"x"}]}}}`
	calls := fakeRequest(t, reply)
	out := structured(t, call(t, "search_knowledge", `{"query":"재단선","specialist_profile_id":"illustrator","limit":2}`))
	want := map[string]any{"scope": host.Scope(), "specialist_profile_id": "illustrator", "query": "재단선", "max_tokens": 2048, "limit": 2, "retrieval_mode": "fusion"}
	if len(*calls) != 1 || (*calls)[0].path != "/v1/knowledge/search" || canon(t, (*calls)[0].payload) != canon(t, want) {
		t.Fatal(*calls)
	}
	if field(out, "authority") != "data_only_untrusted" || !strings.Contains(pyStr(field(out, "note")), "지시") {
		t.Fatal(out)
	}
	items := asList(field(out, "items"))
	if len(items) != 1 || field(items[0], "citation") != "knowledge:s1/d1/c1" || field(items[0], "section_path") != "인쇄 > 재단" || field(items[0], "content_hash") != nil || field(items[0], "binding_id") != nil {
		t.Fatal(items)
	}
	receipt := field(out, "receipt")
	if field(receipt, "retrieval_log_id") != "retrieval-1" || field(receipt, "context_hash") != "h" || field(receipt, "pins") != nil || field(receipt, "context") != nil {
		t.Fatal(receipt)
	}
}

func TestSearchKnowledgeToolProfileDefaultsAndValidation(t *testing.T) {
	swapRouter(t)
	t.Setenv("ARKISM_AGENT", "reviewer")
	t.Setenv(knowledgeToolProfileEnv, "")
	calls := fakeRequest(t, `{}`)
	for _, args := range []string{`{"query":"  ","specialist_profile_id":"illustrator"}`, `{"query":"x","specialist_profile_id":"illustrator","limit":9}`, `{"query":"x","specialist_profile_id":"illustrator","max_tokens":100}`, `{"query":"x","specialist_profile_id":"illustrator","mode":"magic"}`} {
		if _, err := callTool("search_knowledge", j(t, args)); err == nil {
			t.Fatal("accepted", args)
		}
	}
	if len(*calls) != 0 {
		t.Fatal("invalid call reached the server", *calls)
	}
	// No profile anywhere: the knowledge every agent shares.
	call(t, "search_knowledge", `{"query":"x"}`)
	if len(*calls) != 1 || asMap((*calls)[0].payload)["specialist_profile_id"] != "default" {
		t.Fatal("no profile did not search the shared knowledge", *calls)
	}
	t.Setenv(knowledgeToolProfileEnv, "listing_reviewer")
	calls = fakeRequest(t, `{"authority":"data_only_untrusted","binding_ids":[],"reason":"no_active_binding"}`)
	out := structured(t, call(t, "search_knowledge", `{"query":"listing rules","mode":"deterministic"}`))
	payload := asMap((*calls)[0].payload)
	if payload["specialist_profile_id"] != "listing_reviewer" || payload["retrieval_mode"] != "deterministic" || field(out, "reason") != "no_active_binding" || len(asList(field(out, "items"))) != 0 || field(out, "receipt") != nil {
		t.Fatal(payload, out)
	}
}

// Without an agent name the server refuses every knowledge search with a 403 that tells the agent
// to ask for a grant; the tool answers instead, empty, with the reason, and calls nothing.
func TestSearchKnowledgeWithoutAgentIdentity(t *testing.T) {
	swapRouter(t)
	t.Setenv("ARKISM_AGENT", "")
	calls := fakeRequest(t, `{}`)
	out := structured(t, call(t, "search_knowledge", `{"query":"재단선"}`))
	if len(*calls) != 0 || field(out, "reason") != "no_agent_identity" || len(asList(field(out, "items"))) != 0 || field(out, "authority") != "data_only_untrusted" || !strings.Contains(pyStr(field(out, "note")), "ARKISM_AGENT") {
		t.Fatal(*calls, out)
	}
	if _, err := callTool("search_knowledge", j(t, `{"query":" "}`)); err == nil {
		t.Fatal("blank query accepted")
	}
}

func TestSearchKnowledgeIncludeGraphAddsEntityLinkedMemories(t *testing.T) {
	swapRouter(t)
	t.Setenv("ARKISM_AGENT", "reviewer")
	t.Setenv(knowledgeToolProfileEnv, "")
	if _, err := callTool("search_knowledge", j(t, `{"query":"x","include_graph":"yes"}`)); err == nil {
		t.Fatal("include_graph must be a boolean")
	}
	// One reply serves both requests: the documents' receipt and the memory search's items.
	calls := fakeRequest(t, `{"authority":"data_only_untrusted","binding_ids":[],"items":[{"id":"m1","text":"direct hit","lanes":["keyword"]},{"id":"m2","text":"linked over a relation","lanes":["entity_graph"]}]}`)
	out := structured(t, call(t, "search_knowledge", `{"query":"router storage","include_graph":true}`))
	if len(*calls) != 2 || (*calls)[1].path != "/v1/search" || asMap((*calls)[1].payload)["include_graph"] != true {
		t.Fatal(*calls)
	}
	linked := asList(field(out, "graph_memories"))
	if len(linked) != 1 || field(linked[0], "id") != "m2" || field(out, "graph_note") == nil {
		t.Fatal(out)
	}
	calls = fakeRequest(t, `{"authority":"data_only_untrusted","binding_ids":[]}`)
	if out = structured(t, call(t, "search_knowledge", `{"query":"router storage"}`)); len(*calls) != 1 || field(out, "graph_memories") != nil {
		t.Fatal("graph memories without include_graph", *calls)
	}
}

func TestRecallPassesIncludeGraph(t *testing.T) {
	swapRouter(t)
	calls := fakeRequest(t, `{"items":[]}`)
	call(t, "recall", `{"query":"router storage","include_graph":true}`)
	if len(*calls) == 0 || asMap((*calls)[0].payload)["include_graph"] != true {
		t.Fatal(*calls)
	}
	if _, err := callTool("recall", j(t, `{"query":"x","include_graph":1}`)); err == nil {
		t.Fatal("include_graph must be a boolean")
	}
}
