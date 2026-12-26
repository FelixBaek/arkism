package memory

import (
	"maps"
	"net/url"
	"slices"
	"strconv"
	"testing"
	"time"
)

// recordLevelsEnv has candidates waiting at every level a connector, an import, a copy or an agent
// writes to: three shared ones, two of the owner's own, two of the owner's agent and one of alice's.
func recordLevelsEnv(t *testing.T) (e *userScopeEnv, own, agent Scope, waiting map[string]Record) {
	t.Helper()
	e = newInstalledScopeEnv(t)
	own = Scope{WorkspaceID: e.project.WorkspaceID, ProjectID: e.project.ProjectID, UserID: "team:owner"}
	agent, waiting = own, map[string]Record{}
	agent.AgentID = "codex"
	for _, c := range []struct {
		scope Scope
		text  string
	}{
		{e.project, "shared one"}, {e.project, "shared two"}, {e.project, "shared three"},
		{own, "own one"}, {own, "own two"}, {agent, "agent one"}, {agent, "agent two"},
	} {
		waiting[c.text] = e.propose(t, e.owner, c.scope, c.text)
	}
	waiting["alice one"] = e.propose(t, e.alice, e.aliceS, "alice one")
	return e, own, agent, waiting
}

func (e *userScopeEnv) reviewPage(t *testing.T, token string, scope Scope, option string, limit int, cursor string) ReviewPage {
	t.Helper()
	var page ReviewPage
	path := "/v1/memory_candidates?" + userScopeQuery(scope) + option + "&limit=" + strconv.Itoa(limit) + "&cursor=" + url.QueryEscape(cursor)
	if code := e.call(t, token, "GET", path, nil, &page); code != 200 {
		t.Fatalf("review list = %d", code)
	}
	return page
}

func (e *userScopeEnv) reviewTexts(t *testing.T, token string, scope Scope, option string, limit int) []string {
	t.Helper()
	out, cursor := []string{}, ""
	for range 20 {
		page := e.reviewPage(t, token, scope, option, limit, cursor)
		for _, r := range page.Items {
			out = append(out, r.Text)
		}
		if cursor = page.NextCursor; cursor == "" {
			return out
		}
	}
	t.Fatal("the review list does not end")
	return nil
}

func sortedCopy(in []string) []string { in = slices.Clone(in); slices.Sort(in); return in }

// What a connector, an import, a copy or a named agent leaves waiting is a person's to review, so their
// list shows every level they work with, page by page, and nobody else's own level.
func TestPostgresReviewListShowsEveryLevelOfThePerson(t *testing.T) {
	e, own, agent, waiting := recordLevelsEnv(t)
	mine := []string{"agent one", "agent two", "own one", "own two", "shared one", "shared three", "shared two"}
	for _, limit := range []int{1, 2, 3, 100} {
		got := e.reviewTexts(t, e.owner, own, "&levels=true", limit)
		if !slices.Equal(sortedCopy(got), mine) || !slices.Equal(sortedCopy(got[:2]), []string{"own one", "own two"}) {
			t.Fatalf("review list by %d = %v", limit, got)
		}
	}
	for _, option := range []string{"", "&levels=false"} {
		if got := e.reviewTexts(t, e.owner, own, option, 100); !slices.Equal(sortedCopy(got), []string{"own one", "own two"}) {
			t.Fatalf("one exact level = %v", got)
		}
	}
	if got := e.reviewTexts(t, e.alice, e.aliceS, "&levels=true", 2); !slices.Equal(sortedCopy(got), []string{"alice one", "shared one", "shared three", "shared two"}) {
		t.Fatalf("a member's list = %v", got)
	}
	e.want(t, 403, e.bob, "GET", "/v1/memory_candidates?"+userScopeQuery(e.aliceS)+"&levels=true", nil)
	e.want(t, 400, e.owner, "GET", "/v1/memory_candidates?"+userScopeQuery(own)+"&levels=yes", nil)

	// The cursor stands at the start of a level; deciding all of it does not hide what comes after.
	page := e.reviewPage(t, e.owner, own, "&levels=true", 2, "")
	e.want(t, 400, e.owner, "GET", "/v1/memory_candidates?"+userScopeQuery(own)+"&levels=true&status=conflicted&limit=2&cursor="+url.QueryEscape(page.NextCursor), nil)
	e.want(t, 400, e.owner, "GET", "/v1/memory_candidates?"+userScopeQuery(own)+"&limit=2&cursor="+url.QueryEscape(page.NextCursor), nil)
	next := e.reviewPage(t, e.owner, own, "&levels=true", 100, page.NextCursor)
	level := next.Items[0].Scope
	for _, r := range waiting {
		if r.Scope == level {
			e.want(t, 200, e.owner, "POST", "/v1/memory_candidates/"+r.ID+"/review", CandidateReviewInput{Scope: r.Scope, ExpectedRevision: r.Revision, Action: "reject", Reason: "not needed"})
		}
	}
	left := e.reviewPage(t, e.owner, own, "&levels=true", 100, page.NextCursor)
	if len(left.Items) != len(next.Items)-map[Scope]int{agent: 2, e.project: 3}[level] || slices.ContainsFunc(left.Items, func(r Record) bool { return r.Scope == level || r.Scope == own }) {
		t.Fatalf("after deciding %+v: %d of %d left", level, len(left.Items), len(next.Items))
	}
}

// A decided candidate stays at its level, and the lists of the app find it there.
func TestPostgresMemoryListsShowEveryLevelOfThePerson(t *testing.T) {
	e, own, agent, waiting := recordLevelsEnv(t)
	query := func(path string, in CatalogQueryInput) (out MemoryCatalogPage) {
		t.Helper()
		if code := e.call(t, e.owner, "POST", path, in, &out); code != 200 {
			t.Fatalf("%s = %d", path, code)
		}
		return out
	}
	if page := query("/v1/memory_candidates/query", CatalogQueryInput{Scope: own, Levels: true, State: "candidate", Limit: 50}); page.Total != 7 {
		t.Fatalf("waiting = %d", page.Total)
	}
	for _, text := range []string{"shared one", "own one", "agent one"} {
		r := waiting[text]
		e.want(t, 200, e.owner, "POST", "/v1/memory_candidates/"+r.ID+"/review", CandidateReviewInput{Scope: r.Scope, ExpectedRevision: r.Revision, Action: "approve"})
	}
	r := waiting["alice one"]
	e.want(t, 200, e.alice, "POST", "/v1/memory_candidates/"+r.ID+"/review", CandidateReviewInput{Scope: r.Scope, ExpectedRevision: r.Revision, Action: "approve"})

	levels := map[string]Scope{}
	for _, m := range query("/v1/memories/query", CatalogQueryInput{Scope: own, Levels: true, Limit: 50}).Items {
		levels[m.Text] = m.Scope
	}
	if len(levels) != 3 || levels["shared one"] != e.project || levels["own one"] != own || levels["agent one"] != agent {
		t.Fatalf("memories = %v", levels)
	}
	if page := query("/v1/memories/query", CatalogQueryInput{Scope: own, Limit: 50}); page.Total != 1 {
		t.Fatalf("one exact level = %d", page.Total)
	}
	e.want(t, 400, e.owner, "POST", "/v1/skills/query", CatalogQueryInput{Scope: own, Levels: true, Limit: 50})

	// A past day shows the same levels, page by page, and says where each memory is.
	then := map[string]Scope{}
	at := time.Now().UTC().Add(-time.Millisecond)
	for in, pages := (MemoryAtInput{Scope: own, AsOf: at, Levels: true, Limit: 1}), 0; ; pages++ {
		var page MemoryAtPage
		if code := e.call(t, e.owner, "POST", "/v1/memories/at", in, &page); code != 200 || pages > 5 || len(page.Items) != 1 {
			t.Fatalf("past day, page %d = %d %+v", pages, code, page)
		}
		then[page.Items[0].Text] = *page.Items[0].Scope
		if in.Cursor = page.NextCursor; in.Cursor == "" {
			break
		}
	}
	if !maps.Equal(then, levels) {
		t.Fatalf("past day = %v, want %v", then, levels)
	}
	var exact MemoryAtPage
	if code := e.call(t, e.owner, "POST", "/v1/memories/at", MemoryAtInput{Scope: own, AsOf: at}, &exact); code != 200 || len(exact.Items) != 1 || exact.Items[0].Scope != nil {
		t.Fatalf("past day of one exact level = %d %+v", code, exact)
	}

	// The use of a shared memory is counted at the shared level.
	at = time.Now().UTC().Add(-time.Hour)
	if err := e.admin.Insert(testCtx, colJobs, Record{ID: "use-shared", Scope: e.project, Kind: "context_usage", Status: "done", Revision: 1, CreatedAt: at, UpdatedAt: at, CreatedBy: "agent:alice",
		Usage: &ContextUsage{Items: []MemoryUse{{Memory: Ref{Collection: colMemories, ID: waiting["shared one"].ID, Revision: 1}, Rank: 1}}}}); err != nil {
		t.Fatal(err)
	}
	used := func(option string) []MemoryUsageCount {
		t.Helper()
		var page UsageSummaryPage
		if code := e.call(t, e.owner, "GET", "/v1/memory_usage?"+userScopeQuery(own)+option, nil, &page); code != 200 || page.MeasurementBasis != "server_return" || page.Items == nil {
			t.Fatalf("usage%s = %d %+v", option, code, page)
		}
		return page.Items
	}
	if got := used("&levels=true"); len(got) != 1 || got[0].MemoryID != waiting["shared one"].ID {
		t.Fatalf("usage over the levels = %+v", got)
	}
	if got := used(""); len(got) != 0 {
		t.Fatalf("usage of one exact level = %+v", got)
	}
	if first := query("/v1/memories/query", CatalogQueryInput{Scope: own, Levels: true, Sort: "used", Limit: 1}).Items[0]; first.Text != "shared one" {
		t.Fatalf("most used = %q", first.Text)
	}
	e.want(t, 400, e.owner, "GET", "/v1/memory_usage?"+userScopeQuery(own)+"&levels=1", nil)
}

// A person can correct what only one of their agents uses: the correction waits next to that memory and replaces
// it there. A new statement made through the agent still becomes the person's own.
func TestPostgresCorrectionStaysWithItsMemory(t *testing.T) {
	e, own, agent, waiting := recordLevelsEnv(t)
	var old Record
	c := waiting["agent one"]
	if code := e.call(t, e.owner, "POST", "/v1/memory_candidates/"+c.ID+"/review", CandidateReviewInput{Scope: agent, ExpectedRevision: c.Revision, Action: "approve"}, &old); code != 200 {
		t.Fatalf("approve = %d", code)
	}
	capture := func(text string, supersedes *Ref) string {
		t.Helper()
		now := time.Now().UTC()
		in := CaptureInput{Scope: agent, Generator: &Generator{Model: "user", PromptVersion: "v1", PipelineVersion: "app"},
			Event:  CaptureEvent{ID: "app:" + ContentHash(text), Type: "explicit_remember", OriginProduct: "arkism_desktop", OccurredAt: &now},
			Claims: []CaptureClaim{{Subject: "general", Text: text, Kind: old.Kind, Basis: "explicit_user", Reason: "written in the app", Supersedes: supersedes}}}
		var out CaptureResult
		if code := e.call(t, e.owner, "POST", "/v1/capture", in, &out); code != 200 || len(out.Items) != 1 || out.Items[0].CandidateID == "" {
			t.Fatalf("capture %q = %d %+v", text, code, out)
		}
		return out.Items[0].CandidateID
	}
	fixed := capture("agent one, corrected", &Ref{Collection: colMemories, ID: old.ID, Revision: old.Revision})
	var fix Record
	if code := e.call(t, e.owner, "GET", "/v1/memory_candidates/"+fixed+"?"+userScopeQuery(agent), nil, &fix); code != 200 || fix.Status != "conflicted" {
		t.Fatalf("correction next to its memory = %d %q", code, fix.Status)
	}
	var rel Record
	if code := e.call(t, e.owner, "GET", "/v1/memory_relations/"+fix.ConflictID+"?"+userScopeQuery(agent), nil, &rel); code != 200 {
		t.Fatalf("relation = %d", code)
	}
	at := rel.Relations[slices.IndexFunc(rel.Relations, func(r Ref) bool { return r.Collection == colMemories })]
	e.want(t, 200, e.owner, "POST", "/v1/memory_candidates/"+fixed+"/review", CandidateReviewInput{Scope: agent, ExpectedRevision: fix.Revision, Action: "approve", OperationID: "app-corrected",
		Conflict: &CandidateReviewConflict{ID: rel.ID, ExpectedRevision: rel.Revision, Memory: at, Resolution: "replace_old", Reason: "corrected"}})
	var left MemoryCatalogPage
	if code := e.call(t, e.owner, "POST", "/v1/memories/query", CatalogQueryInput{Scope: agent, Limit: 50}, &left); code != 200 || len(left.Items) != 1 || left.Items[0].ID != fixed {
		t.Fatalf("the agent's memories = %d %+v", code, left.Items)
	}
	e.want(t, 200, e.owner, "GET", "/v1/memory_candidates/"+capture("a new statement", nil)+"?"+userScopeQuery(own), nil)
}

// The app reads these lists again every few seconds. Each time is one entry in the record of accesses, at the level the
// person asked for; the levels that everybody shares would otherwise fill with everybody's.
func TestPostgresLevelListsAreRecordedOnce(t *testing.T) {
	e, own, _, waiting := recordLevelsEnv(t)
	for _, text := range []string{"shared one", "own one", "agent one"} {
		r := waiting[text]
		e.want(t, 200, e.owner, "POST", "/v1/memory_candidates/"+r.ID+"/review", CandidateReviewInput{Scope: r.Scope, ExpectedRevision: r.Revision, Action: "approve"})
	}
	recorded := func(kind string) map[Scope]int {
		out := map[Scope]int{}
		for _, r := range pgCollection(t, e.admin, "audit_events") {
			if r.Kind == kind {
				out[r.Scope]++
			}
		}
		return out
	}
	query := CatalogQueryInput{Scope: own, Levels: true, Limit: 50}
	for _, list := range []struct {
		kind, method, path string
		in                 any
	}{
		{"review:list", "GET", "/v1/memory_candidates?" + userScopeQuery(own) + "&levels=true", nil},
		{"review:list", "POST", "/v1/memory_candidates/query", query},
		{"read:memory_list", "POST", "/v1/memories/query", query},
		{"read:memory_usage", "GET", "/v1/memory_usage?" + userScopeQuery(own) + "&levels=true", nil},
	} {
		want := recorded(list.kind)
		e.want(t, 200, e.owner, list.method, list.path, list.in)
		want[own]++
		if got := recorded(list.kind); !maps.Equal(got, want) {
			t.Errorf("%s %s is recorded at %v, want %v", list.method, list.path, got, want)
		}
	}
}
