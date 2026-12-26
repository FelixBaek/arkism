package memory

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

func TestSavedFromAgentChannelAndFilter(t *testing.T) {
	for product, want := range map[string]string{
		"claude_code": "claude_code", "claude-code": "claude_code", "Codex": "codex", "antigravity": "gemini", "agy": "gemini",
		"muse": "muse", "meta_muse": "muse", "opencode": "opencode", "hermes": "hermes", "my-new-agent": "my-new-agent",
		"assistant_api": "", "arkism": "", "mcp_client": "", "synthetic-handoff": "", "": "",
	} {
		if got := savedFromAgent(product); got != want {
			t.Errorf("agent %q = %q, want %q", product, got, want)
		}
	}
	for _, c := range []struct{ pipeline, product, want string }{
		{"memory-mcp-v1", "codex", savedFromMCP},
		{"claude-code-hook-v1", "claude_code", savedFromHook},
		{"claude-code-hook-v2", "claude_code", savedFromHook},
		{"hermes-reflect-v1", "hermes", savedFromHook},
		{"session-processor-v1", "codex", savedFromHook},
		{"codex-import-v1", "codex", savedFromImport},
		{"ark-command-v1", "claude_code", savedFromCLI},
		{"assistant-api-v1", "assistant_api", savedFromAPIKey},
		{"capture-v1", "space_import", savedFromImport},
		{"capture-v1", "claude_code", savedFromAPI},
	} {
		if got := savedFromChannel(c.pipeline, c.product); got != c.want {
			t.Errorf("channel %q/%q = %q, want %q", c.pipeline, c.product, got, c.want)
		}
	}
	want, ok := normalizeSavedFromFilter([]string{"Claude-Code", "claude_code", "Pickle", "antigravity"})
	if !ok || !slices.Equal(want, []string{"claude_code", "pickle", "gemini"}) {
		t.Fatalf("filter %v %v", want, ok)
	}
	for _, bad := range [][]string{{""}, {" codex"}, {strings.Repeat("a", 81)}, slices.Repeat([]string{"x"}, 17)} {
		if _, ok := normalizeSavedFromFilter(bad); ok {
			t.Fatalf("filter %q accepted", bad)
		}
	}
	labels := []SavedFrom{{Channel: savedFromAPIKey, App: "Pickle"}, {Agent: "codex", Channel: savedFromMCP}}
	if !savedFromMatches(labels, []string{"pickle"}) || !savedFromMatches(labels, []string{"codex"}) || savedFromMatches(labels, []string{"claude_code"}) ||
		savedFromMatches(nil, []string{"codex"}) || !savedFromMatches(nil, nil) || savedFromMatches(labels, []string{"api_key"}) {
		t.Fatal("savedFromMatches")
	}
	merged := mergeSavedFrom(labels, []SavedFrom{{}, {Agent: "codex", Channel: savedFromMCP}, {Agent: "hermes", Channel: savedFromHook}})
	if len(merged) != 3 || merged[0].App != "Pickle" || merged[2].Agent != "hermes" {
		t.Fatalf("merge %+v", merged)
	}
	many := []SavedFrom{}
	for i := range 12 {
		many = append(many, SavedFrom{Agent: strings.Repeat("a", i+1)})
	}
	if len(mergeSavedFrom(many)) != savedFromMax {
		t.Fatal("merge is unbounded")
	}
}

func savedFromCapture(scope Scope, event, product, pipeline, host, text string) CaptureInput {
	in := captureInput(scope, event, explicit(text))
	in.Event.OriginProduct, in.Generator.PipelineVersion, in.Event.Host = product, pipeline, host
	return in
}

// A capture's saved-from label rides from the source and candidate to the approved memory, shows in
// recall hits and the memory list, and narrows both.
func TestSavedFromCarriedThroughApprovalAndFiltered(t *testing.T) {
	f := newFixture(t)
	codex := f.captureAndReview(f.human, savedFromCapture(scopeA, "sf-codex", "codex", "memory-mcp-v1", "pc", "Use pnpm for the dashboard workspace."))[0]
	claude := f.captureAndReview(f.human, savedFromCapture(scopeA, "sf-claude", "claude_code", "claude-code-hook-v1", "server", "Use bun for the dashboard scripts."))[0]
	if codex.Status != "accepted" || claude.Status != "accepted" {
		t.Fatal(codex, claude)
	}
	m := f.get(f.human, colMemories, scopeA, codex.MemoryID)
	want := []SavedFrom{{Agent: "codex", Channel: savedFromMCP, Host: "pc"}}
	if !slices.Equal(m.SavedFrom, want) {
		t.Fatalf("memory saved_from %+v", m.SavedFrom)
	}
	cand := f.get(f.human, "memory_candidates", scopeA, m.Proposal.ID)
	src := f.get(f.human, "sources", scopeA, m.SourceEventID)
	if !slices.Equal(cand.SavedFrom, want) || !slices.Equal(src.SavedFrom, want) {
		t.Fatalf("candidate %+v source %+v", cand.SavedFrom, src.SavedFrom)
	}
	raw, _ := json.Marshal(m)
	if !strings.Contains(string(raw), `"saved_from":[{"agent":"codex","channel":"mcp","host":"pc"}]`) {
		t.Fatalf("json %s", raw)
	}
	out, err := f.svc.Search(testCtx, f.human, SearchInput{Scope: scopeA, Query: "dashboard", Limit: 10, MaxChars: 4000,
		SearchCriteria: SearchCriteria{Filters: &SearchFilters{SavedFrom: []string{"Claude-Code"}}}})
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Items) != 1 || out.Items[0].ID != claude.MemoryID || out.Items[0].SavedFrom[0].Agent != "claude_code" {
		t.Fatalf("filtered search %+v", out.Items)
	}
	page, err := f.svc.ListMemories(testCtx, f.human, MemoryListInput{Scope: scopeA, SavedFrom: "codex"})
	if err != nil || len(page.Items) != 1 || page.Items[0].ID != codex.MemoryID {
		t.Fatalf("filtered list %+v %v", page.Items, err)
	}
	if _, err := parseMemoryListQuery("workspace_id=ws-a&project_id=proj-a&saved_from="); err == nil {
		t.Fatal("empty saved_from accepted")
	}
	if _, err := f.svc.Search(testCtx, f.human, SearchInput{Scope: scopeA, Query: "dashboard", Limit: 5, MaxChars: 4000,
		SearchCriteria: SearchCriteria{Filters: &SearchFilters{SavedFrom: []string{""}}}}); err == nil {
		t.Fatal("invalid saved_from filter accepted")
	}
}

// A person's own memory is labelled the app; an agent write that names nothing keeps no label.
func TestSavedFromHumanAppAndUnknownAgent(t *testing.T) {
	f := newFixture(t)
	d := Decision{PrincipalID: "human-1", Role: roleHuman}
	if got := f.svc.savedFromFor(testCtx, f.human, d, nil); !slices.Equal(got, []SavedFrom{{Channel: savedFromApp}}) {
		t.Fatalf("human %+v", got)
	}
	if got := f.svc.savedFromFor(testCtx, f.agent, Decision{PrincipalID: "agent-1", Role: roleAgent}, nil); got != nil {
		t.Fatalf("agent %+v", got)
	}
	pc := f.svc.savedFromFor(testCtx, f.agent, Decision{PrincipalID: "pc-capture", Role: roleService}, []SavedFrom{{Agent: "codex", Channel: savedFromAPI, App: "x", Host: "server"}})
	if !slices.Equal(pc, []SavedFrom{{Agent: "codex", Channel: savedFromHook, Host: "pc"}}) {
		t.Fatalf("pc capture %+v", pc)
	}
}

// An API key's memories are labelled from the key itself: a request body naming an agent, and a host
// header, cannot claim another origin or app.
func TestSavedFromAPIKeyCannotBeSpoofed(t *testing.T) {
	kh := newKeyHarness(t)
	key, _ := kh.create("write", "")
	body := map[string]any{"scope": scopeA, "generator": map[string]any{"model": "m", "prompt_version": "memory-mcp-v1", "pipeline_version": "memory-mcp-v1"},
		"event":  map[string]any{"id": "spoof-1", "type": "turn_completed", "origin_product": "codex", "occurred_at": "2026-01-02T03:04:05Z"},
		"claims": []any{map[string]any{"subject": "memory", "text": "The release train leaves on Thursdays.", "kind": "decision", "basis": "inferred"}}}
	raw, _ := json.Marshal(body)
	req := httptest.NewRequest("POST", "/v1/capture", strings.NewReader(string(raw)))
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("X-Arkism-Host", "pc")
	w := httptest.NewRecorder()
	kh.h.ServeHTTP(w, req)
	var out CaptureResult
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &out) != nil || len(out.Items) != 1 || out.Items[0].CandidateID == "" {
		t.Fatalf("capture %d %s", w.Code, w.Body)
	}
	cand := kh.f.get(kh.f.human, "memory_candidates", scopeA, out.Items[0].CandidateID)
	if !slices.Equal(cand.SavedFrom, []SavedFrom{{Channel: savedFromAPIKey, App: "Assistant"}}) {
		t.Fatalf("key candidate %+v", cand.SavedFrom)
	}
	// The assistant API names no agent either, and its recall filter is the same one.
	code, rem, text := kh.call("POST", "/v1/assistant/remember", key, map[string]any{"text": "I keep notes in Korean."})
	if code != 200 {
		t.Fatalf("remember %d %s", code, text)
	}
	c := kh.f.get(kh.f.human, "memory_candidates", scopeA, rem["candidate_id"].(string))
	if !slices.Equal(c.SavedFrom, []SavedFrom{{Channel: savedFromAPIKey, App: "Assistant"}}) {
		t.Fatalf("assistant candidate %+v", c.SavedFrom)
	}
	if code, _, text = kh.call("POST", "/v1/assistant/recall", key, map[string]any{"query": "notes", "saved_from": []string{""}}); code != http.StatusBadRequest {
		t.Fatalf("invalid recall filter: %d %s", code, text)
	}
}

// The capture route reads the host from X-Arkism-Host only, and drops an unknown value; a body
// field named host is refused like any unknown field, so the header is the one way in.
func TestSavedFromHostHeader(t *testing.T) {
	for header, want := range map[string]string{"pc": "pc", "server": "server", "laptop": "", "": ""} {
		req := httptest.NewRequest("POST", "/v1/capture", nil)
		if header != "" {
			req.Header.Set("X-Arkism-Host", header)
		}
		if got := savedFromHostHeader(req); got != want {
			t.Fatalf("%q -> %q", header, got)
		}
	}
}

// The app's memory list counts each agent or app and narrows to one; the choices stay counted while one is picked.
func TestSavedFromCatalogFacetAndFilter(t *testing.T) {
	rows := []Record{
		{ID: "a", Text: "x", Status: statusActive, SavedFrom: []SavedFrom{{Agent: "codex", Channel: savedFromMCP}}},
		{ID: "b", Text: "x", Status: statusActive, SavedFrom: []SavedFrom{{Channel: savedFromAPIKey, App: "Pickle"}}},
		{ID: "c", Text: "x", Status: statusActive},
	}
	in, err := normalizeCatalog(CatalogQueryInput{Scope: scopeA, State: "active", SavedFrom: "PICKLE"}, "memories")
	if err != nil || in.SavedFrom != "pickle" {
		t.Fatal(in.SavedFrom, err)
	}
	facets := newCatalogFacets()
	items := filterMemoryCatalog(rows, in, false, nil, nil, &facets)
	if len(items) != 1 || items[0].ID != "b" || facets.SavedFrom["codex"] != 1 || facets.SavedFrom["Pickle"] != 1 || len(facets.SavedFrom) != 2 {
		t.Fatalf("items %+v facets %+v", items, facets.SavedFrom)
	}
	if _, err := normalizeCatalog(CatalogQueryInput{Scope: scopeA, SavedFrom: "codex"}, "skills"); err == nil {
		t.Fatal("skills accepted saved_from")
	}
}
