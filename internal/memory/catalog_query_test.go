package memory

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// The fixture implements the same ID seek as Postgres, including one lookahead, and refuses the same collections.
func (f *fakeRepo) ListCatalogRecords(ctx context.Context, scope Scope, col, after string, limit int) ([]Record, error) {
	if !listedCollection(col) {
		return nil, ErrInvalid
	}
	rows, err := f.ListRecords(ctx, scope, col, 1<<30)
	if err != nil {
		return nil, err
	}
	slices.SortFunc(rows, func(a, b Record) int { return strings.Compare(a.ID, b.ID) })
	out := []Record{}
	for _, r := range rows {
		if r.ID > after {
			out = append(out, r)
			if len(out) == limit+1 {
				break
			}
		}
	}
	return out, nil
}

// seedCatalogMemories stores catalog-000..149 in repo:fixture and catalog-150, the only "Rare NEEDLE", in repo:far.
func seedCatalogMemories(t *testing.T, f *fixture) {
	t.Helper()
	seed := f.activeMemory("seed", "fixture")
	for i := 0; i < 151; i++ {
		r := seed
		r.ID = fmt.Sprintf("catalog-%03d", i)
		r.Text = fmt.Sprintf("record %03d", i)
		r.CreatedAt = time.Date(2026, 1, 1, 0, 0, i, 0, time.UTC)
		r.Tags = []string{"repo:fixture"}
		if i == 150 {
			r.Text = "Rare NEEDLE"
			r.Tags = []string{"repo:far"}
		}
		if e := f.repo.Insert(testCtx, colMemories, r); e != nil {
			t.Fatal(e)
		}
	}
}
func TestCatalogMemoryGlobalQueryPrivacyAndCursor(t *testing.T) {
	f := newFixture(t)
	f.svc.Embedder = nil
	seedCatalogMemories(t, f)
	in := CatalogQueryInput{Scope: scopeA, Query: "needle", Repository: "far", Sort: "old", Limit: 10}
	page, e := f.svc.QueryMemoryCatalog(testCtx, f.human, in, false)
	if e != nil || page.Total != 1 || page.Items[0].ID != "catalog-150" {
		t.Fatal(page, e)
	}
	denied := map[string]bool{"catalog-149": true}
	f.svc.Auth = &memoryListAuth{Authorizer: f.auth, deny: denied}
	in = CatalogQueryInput{Scope: scopeA, Sort: "old", Limit: 50}
	page, e = f.svc.QueryMemoryCatalog(testCtx, f.human, in, false)
	if e != nil || page.Total != 151 || len(page.Items) != 50 || page.NextCursor == "" {
		t.Fatal(page, e)
	}
	next := in
	next.Cursor = page.NextCursor
	second, e := f.svc.QueryMemoryCatalog(testCtx, f.human, next, false)
	if e != nil || len(second.Items) != 50 || second.Items[0].ID == page.Items[0].ID {
		t.Fatal(second, e)
	}
	other := next
	other.Query = "different"
	if _, e = f.svc.QueryMemoryCatalog(testCtx, f.human, other, false); !errors.Is(e, ErrInvalid) {
		t.Fatal("cursor not query bound", e)
	}
	row, e := f.repo.Get(testCtx, colMemories, scopeA, "catalog-150")
	if e != nil {
		t.Fatal(e)
	}
	row.PrivacyQuarantined = true
	if e = f.repo.Replace(testCtx, colMemories, row, row.Revision); e != nil {
		t.Fatal(e)
	}
	if _, e = f.svc.QueryMemoryCatalog(testCtx, f.human, next, false); !errors.Is(e, ErrConflict) {
		t.Fatal("snapshot changed", e)
	}
	in.Query = "needle"
	page, e = f.svc.QueryMemoryCatalog(testCtx, f.human, in, false)
	if e != nil || page.Total != 0 {
		t.Fatal("quarantined result", page, e)
	}
	if _, e = f.svc.QueryMemoryCatalog(testCtx, "", in, false); !errors.Is(e, ErrDenied) {
		t.Fatal("anonymous", e)
	}
}

// 다시 볼 기억: a memory a person set a date for is asked about on that day, not before it for how it is used.
func TestCatalogIdleWaitsForTheReviewDate(t *testing.T) {
	f := newFixture(t)
	f.svc.Embedder = nil
	seed, yesterday, tomorrow := f.activeMemory("saved today"), time.Now().Add(-24*time.Hour), time.Now().Add(24*time.Hour)
	for _, c := range []struct {
		id, kind string
		due      *time.Time
	}{{"unused", "semantic", nil}, {"unused-later", "semantic", &tomorrow}, {"unused-due", "semantic", &yesterday}, {"rule", "procedural", nil}, {"rule-due", "procedural", &yesterday}, {"rule-later", "procedural", &tomorrow}} {
		r := seed
		r.ID, r.Text, r.Kind, r.ReviewDueAt, r.CreatedAt = c.id, c.id, c.kind, c.due, time.Now().Add(-30*24*time.Hour)
		if err := f.repo.Insert(testCtx, colMemories, r); err != nil {
			t.Fatal(err)
		}
	}
	page, err := f.svc.QueryMemoryCatalog(testCtx, f.human, CatalogQueryInput{Scope: scopeA, State: "idle", Limit: 10}, false)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, r := range page.Items {
		got = append(got, r.ID)
	}
	slices.Sort(got)
	if want := []string{"rule-due", "unused", "unused-due"}; !slices.Equal(got, want) {
		t.Fatal("asked about", got, "want", want)
	}
}

// ids names the records to read in one call (불러오기 shows recalled memories by text); denied and unknown ids are just absent.
func TestCatalogMemoryIDsFilter(t *testing.T) {
	f := newFixture(t)
	f.svc.Embedder = nil
	seedCatalogMemories(t, f)
	f.svc.Auth = &memoryListAuth{Authorizer: f.auth, deny: map[string]bool{"catalog-002": true}}
	page, e := f.svc.QueryMemoryCatalog(testCtx, f.human, CatalogQueryInput{Scope: scopeA, IDs: []string{"catalog-150", "catalog-001", "catalog-002", "no-such"}, Limit: 100}, false)
	if e != nil || page.Total != 2 || len(page.Items) != 2 || page.Items[0].ID != "catalog-150" || page.Items[1].ID != "catalog-001" || page.Items[0].Text != "Rare NEEDLE" {
		t.Fatal(page, e)
	}
	many := make([]string, 101)
	for i := range many {
		many[i] = fmt.Sprintf("catalog-%03d", i)
	}
	for _, bad := range []CatalogQueryInput{{Scope: scopeA, IDs: many}, {Scope: scopeA, IDs: []string{"bad\nid"}}} {
		if _, e = f.svc.QueryMemoryCatalog(testCtx, f.human, bad, false); !errors.Is(e, ErrInvalid) {
			t.Fatal("accepted", len(bad.IDs), e)
		}
	}
	if _, e = f.svc.QuerySkillCatalog(testCtx, f.human, CatalogQueryInput{Scope: scopeA, IDs: []string{"catalog-001"}}); !errors.Is(e, ErrInvalid) {
		t.Fatal("skills accepted ids", e)
	}
}
func TestCatalogWindowBindingCyclesAndCancellation(t *testing.T) {
	in := CatalogQueryInput{Scope: scopeA, Limit: 1}
	binding := catalogBinding(in, "fixture", "reader/human")
	_, cursor, e := catalogWindow([]string{"a", "b"}, in, binding)
	if e != nil || cursor == "" {
		t.Fatal(e)
	}
	in.Cursor = cursor
	if _, _, e = catalogWindow([]string{"a", "b"}, in, "other"); !errors.Is(e, ErrInvalid) {
		t.Fatal(e)
	}
	if _, _, e = catalogWindow([]string{"a", "changed"}, in, binding); !errors.Is(e, ErrConflict) {
		t.Fatal(e)
	}
	calls := 0
	_, e = collectCatalogPages(testCtx, func(string) ([]int, string, error) { calls++; return []int{1}, "repeated", nil })
	if !errors.Is(e, ErrUnavailable) || calls != 2 {
		t.Fatal(calls, e)
	}
	ctx, cancel := context.WithCancel(testCtx)
	cancel()
	_, e = collectCatalogPages(ctx, func(string) ([]int, string, error) { t.Fatal("read after cancellation"); return nil, "", nil })
	if !errors.Is(e, ErrUnavailable) {
		t.Fatal(e)
	}
}
func TestCatalogKnowledgeBeyondSourceAndSectionLimits(t *testing.T) {
	f := newFixture(t)
	f.svc.SyntheticHandoff = true
	scope := Scope{WorkspaceID: scopeA.WorkspaceID, ProjectID: scopeA.ProjectID, UserID: "fixture-user", AgentID: "fixture-agent"}
	anchor := f.source()
	anchor.Scope = scope
	put := func(col string, r Record) {
		t.Helper()
		if err := f.repo.Insert(testCtx, col, r); err != nil {
			t.Fatal(err)
		}
	}
	put("sources", anchor)
	source := Record{ID: "catalog-source", Scope: scope, Kind: colKnowledgeSources, Status: "active", Revision: 1, Sources: refs(anchor), Knowledge: &KnowledgeRecord{DisplayName: "Original", LifecycleStatus: "active", TrustLevel: "reviewed", SourceVersion: "v1", DocumentID: "catalog-document", DocumentIDs: []string{"catalog-document"}}}
	doc := Record{ID: "catalog-document", Scope: scope, Kind: colKnowledgeDocuments, Status: "active", Revision: 1, Sources: refs(anchor), Knowledge: &KnowledgeRecord{KnowledgeSourceID: source.ID, SourceVersion: "v1"}}
	// Seed canonical current sections: the query test must not depend on the
	// platform-specific ingestion/artifact writer or exercise a different gate.
	for i := 0; i < 225; i++ {
		chunk := Record{ID: fmt.Sprintf("catalog-chunk-%03d", i), Scope: scope, Kind: colKnowledgeChunks, Status: "active", Revision: 1, Sources: refs(anchor), Knowledge: &KnowledgeRecord{KnowledgeSourceID: source.ID, DocumentID: doc.ID, SectionPath: fmt.Sprintf("Heading %03d", i)}}
		doc.Knowledge.ChunkIDs = append(doc.Knowledge.ChunkIDs, chunk.ID)
		put(colKnowledgeChunks, chunk)
	}
	put(colKnowledgeSources, source)
	put(colKnowledgeDocuments, doc)
	for i := 0; i < 525; i++ {
		r := source
		r.ID = fmt.Sprintf("source-copy-%03d", i)
		k := *r.Knowledge
		k.DisplayName = fmt.Sprintf("copy %03d", i)
		k.DocumentIDs = nil
		k.DocumentID = ""
		k.ChunkIDs = nil
		r.Knowledge = &k
		if e := f.repo.Insert(testCtx, colKnowledgeSources, r); e != nil {
			t.Fatal(e)
		}
	}
	page, e := f.svc.QueryKnowledgeCatalog(testCtx, f.human, CatalogQueryInput{Scope: scope, Query: "copy 524"})
	if e != nil || page.Total != 1 {
		t.Fatal("source past 500", page, e)
	}
	page, e = f.svc.QueryKnowledgeCatalog(testCtx, f.human, CatalogQueryInput{Scope: scope, Query: "Heading 224"})
	if e != nil || page.Total < 1 {
		t.Fatal("heading past 200", page, e)
	}
}
func TestCatalogSessionsAllRowsGlobalOrderAndStableCursor(t *testing.T) {
	f := newFixture(t)
	now := time.Now().UTC().Truncate(time.Second)
	fee := 0.1
	for i := 0; i < 20005; i++ {
		r := Record{ID: fmt.Sprintf("usage-%05d", i), Scope: scopeA, Status: statusActive, Revision: 1, UsageSession: &UsageSession{Agent: "codex", SessionID: fmt.Sprint(i), Title: fmt.Sprintf("Session %d", i), StartedAt: now, EndedAt: now, Messages: i, Days: map[string]map[string]UsageTokens{"2026-01-01": {"a": {Input: int64(i), CostUSD: &fee}, "b": {Input: int64(i), CostUSD: &fee}}}}}
		if e := f.repo.Insert(testCtx, colUsageSessions, r); e != nil {
			t.Fatal(e)
		}
	}
	first, e := f.svc.UsageSessionListPage(testCtx, f.human, scopeA, "all", "", "", "tokens", "", 50)
	if e != nil || first["total"] != 20005 || first["items"].([]map[string]any)[0]["id"] != "usage-20004" {
		t.Fatal(first, e)
	}
	// the sums cover every session, not the 50 on the page
	if sums := first["sums"].(*UsageSessionSums); sums.Messages != 200090010 || sums.Tokens != 400180020 || sums.Today != 20005 {
		t.Fatalf("sums %+v", *sums)
	}
	cursor := first["next_cursor"].(string)
	second, e := f.svc.UsageSessionListPage(testCtx, f.human, scopeA, "all", "", "", "tokens", cursor, 50)
	if e != nil || len(second["items"].([]map[string]any)) != 50 {
		t.Fatal(e)
	}
	if _, e = f.svc.UsageSessionListPage(testCtx, f.human, scopeA, "all", "", "", "messages", cursor, 50); !errors.Is(e, ErrInvalid) {
		t.Fatal("session sort binding", e)
	}
}

func TestCatalogSkillsGlobalNameCategoryAndModelFilters(t *testing.T) {
	f := newFixture(t)
	f.svc.Embedder = nil
	seed, e := f.svc.ImportSkill(testCtx, f.human, ImportSkillInput{Scope: scopeA, SkillID: "design-review", Path: "/skills/design-review/SKILL.md", Content: "# Review\nA synthetic fixture.", Analysis: detailedSkillAnalysis()})
	if e != nil {
		t.Fatal(e)
	}
	for i := 0; i < 515; i++ {
		id := fmt.Sprintf("skill-%03d", i)
		parent := seed.Skill
		parent.ID = id
		parent.ActiveVersion = "version-" + id
		version := seed.Record
		version.ID = parent.ActiveVersion
		version.SkillID = id
		analysis := *version.Analysis
		analysis.SkillID = id
		analysis.Name = fmt.Sprintf("Fixture %03d", i)
		if i == 514 {
			analysis.Name = "A rare skill"
			analysis.SourcePath = `C:\tools\plugins\rare\SKILL.md`
			version.SkillCompatibility = map[string]string{"codex": "unsupported"}
		}
		version.Analysis = &analysis
		if e = f.repo.Insert(testCtx, colSkillVersions, version); e != nil {
			t.Fatal(e)
		}
		if e = f.repo.Insert(testCtx, colSkills, parent); e != nil {
			t.Fatal(e)
		}
	}
	in := CatalogQueryInput{Scope: scopeA, Sort: "name", Limit: 50, Agents: []string{"codex", "codex", "gemini"}}
	page, e := f.svc.QuerySkillCatalog(testCtx, f.human, in)
	if e != nil || page.Total != 516 || page.Items[0].ContentHash != ContentHash("# Review\nA synthetic fixture.") || page.Facets.Agents["codex"] != 515 || page.Items[0].ID != "skill-514" {
		t.Fatal(page, e)
	}
	in.Query = "rare"
	in.State = "plugin"
	in.Model = "!codex"
	in.Category = "custom"
	in.Categories = []CatalogCategory{{ID: "custom", Rules: [][]string{{"name", "*rare*"}}}}
	page, e = f.svc.QuerySkillCatalog(testCtx, f.human, in)
	if e != nil || page.Total != 1 || page.Facets.Categories["custom"] != 1 {
		t.Fatal(page, e)
	}
	in.Model = "codex"
	page, e = f.svc.QuerySkillCatalog(testCtx, f.human, in)
	if e != nil || page.Total != 0 || page.Facets.Agents["gemini"] != 1 || page.Facets.Agents["codex"] != 0 {
		t.Fatal(page, e)
	}
}

func TestCatalogPluginSkillPaths(t *testing.T) {
	for source, want := range map[string]bool{
		`C:\Users\tester\.codex\plugins\cache\example\SKILL.md`: true,
		`C:\tools/plugin\example/SKILL.md`:                      true,
		"/home/tester/plugins/example/SKILL.md":                 true,
		`C:\tools\plugins-backup\SKILL.md`:                      false,
		"/home/tester/skills/plugin-help/SKILL.md":              false,
	} {
		entry := catalogSkill{Item: SkillListItem{SourcePath: source}}
		if got := skillStateAndCategoryMatch(entry, CatalogQueryInput{State: "plugin"}); got != want {
			t.Errorf("plugin filter on %q = %t, want %t", source, got, want)
		}
	}
}

type listCountRepo struct {
	Repository
	lists int
}

func (r *listCountRepo) ListMemories(ctx context.Context, in MemoryListInput) ([]Record, error) {
	r.lists++
	return r.Repository.ListMemories(ctx, in)
}

// #176: a malformed cursor is refused before any memory is read.
func TestCatalogBadCursorRefusedBeforeScan(t *testing.T) {
	f := newFixture(t)
	f.activeMemory("cursor scan", "cursor")
	counter := &listCountRepo{Repository: f.svc.Repo}
	f.svc.Repo = counter
	_, e := f.svc.QueryMemoryCatalog(testCtx, f.human, CatalogQueryInput{Scope: scopeA, Cursor: strings.Repeat("A", 1500)}, false)
	if !errors.Is(e, ErrInvalid) || counter.lists != 0 {
		t.Fatal(e, "memory list reads:", counter.lists)
	}
}

// slowUsageRepo stands in for a usage query that runs until the request deadline.
type slowUsageRepo struct{ *fakeRepo }

func (r slowUsageRepo) MemoryUsageWindow(ctx context.Context, _ Scope, _, _ time.Time) ([]MemoryUsageCount, error) {
	<-ctx.Done()
	return nil, ErrUnavailable
}

func TestCatalogUsedSortDoesNotWaitForUsageCounts(t *testing.T) {
	f := newFixture(t)
	f.svc.Embedder = nil
	f.activeMemory("first", "fixture")
	f.activeMemory("second", "fixture")
	f.svc.Repo = slowUsageRepo{f.repo}
	budget := catalogUsageBudget
	catalogUsageBudget = 20 * time.Millisecond
	t.Cleanup(func() { catalogUsageBudget = budget })
	page, e := f.svc.QueryMemoryCatalog(testCtx, f.human, CatalogQueryInput{Scope: scopeA, Sort: "used"}, false)
	if e != nil || page.Total != 2 || len(page.Items) != 2 {
		t.Fatal("used sort should list without usage counts:", page.Total, e)
	}
	short, cancel := context.WithTimeout(testCtx, 50*time.Millisecond)
	defer cancel()
	if _, e = f.svc.QueryMemoryCatalog(short, f.human, CatalogQueryInput{Scope: scopeA, State: "idle"}, false); e == nil {
		t.Fatal("idle needs usage counts and must not guess without them")
	}
}

// countingUsageRepo holds every usage scan until release closes, counting how many started.
type countingUsageRepo struct {
	*fakeRepo
	calls   *atomic.Int32
	release chan struct{}
}

func (r countingUsageRepo) MemoryUsageWindow(ctx context.Context, s Scope, since, recent time.Time) ([]MemoryUsageCount, error) {
	r.calls.Add(1)
	<-r.release
	return r.fakeRepo.MemoryUsageWindow(ctx, s, since, recent)
}

func TestMemoryUsageSummaryRunsOneScanForConcurrentCallers(t *testing.T) {
	f := newFixture(t)
	repo := countingUsageRepo{f.repo, &atomic.Int32{}, make(chan struct{})}
	f.svc.Repo = repo
	errs := make(chan error, 3)
	for range 3 {
		go func() { _, e := f.svc.MemoryUsageSummary(testCtx, f.human, scopeA); errs <- e }()
	}
	time.Sleep(200 * time.Millisecond) // let all three join before the scan returns
	close(repo.release)
	for range 3 {
		if e := <-errs; e != nil {
			t.Fatal(e)
		}
	}
	if n := repo.calls.Load(); n != 1 {
		t.Fatal("three callers at once should share one scan, ran", n)
	}
}

// 개요 counts 분류 대기 over every candidate, not the loaded page: the facet counts rows without a classification
// before the category filter, and memory pages never count it.
func TestCatalogCandidateUnclassifiedFacet(t *testing.T) {
	rows := []Record{{ID: "a", Text: "x"}, {ID: "b", Text: "x", Classification: &CandidateClassification{Risk: "low"}}, {ID: "c", Text: "x", Status: "conflicted"}}
	facets := newCatalogFacets()
	items := filterMemoryCatalog(rows, CatalogQueryInput{State: "all", Category: "confusing"}, true, nil, nil, &facets)
	if facets.Unclassified != 2 || len(items) != 1 {
		t.Fatal(facets.Unclassified, len(items))
	}
	facets = newCatalogFacets()
	filterMemoryCatalog(rows, CatalogQueryInput{State: "active"}, false, nil, nil, &facets)
	if facets.Unclassified != 0 {
		t.Fatal("memories counted", facets.Unclassified)
	}
}

func TestCandidateCatalogListsADecidedStateByName(t *testing.T) {
	f := newFixture(t)
	c := f.create(f.agent, "memory_candidates", candidateInput(CreateInput{Scope: scopeA, Text: "decided candidate", Generator: &Generator{Model: "test-model", PromptVersion: "p1", PipelineVersion: "v1"}, Sources: refs(f.source())}))
	f.transition(f.human, "memory_candidates", c.ID, ChangeInput{Scope: scopeA, ExpectedRevision: c.Revision, Status: "rejected"})
	for state, want := range map[string]int{"all": 0, "rejected": 1} {
		page, err := f.svc.QueryMemoryCatalog(testCtx, f.human, CatalogQueryInput{Scope: scopeA, State: state, Limit: 10}, true)
		if err != nil || len(page.Items) != want {
			t.Fatalf("state %s: %d items %v, want %d", state, len(page.Items), err, want)
		}
	}
}
