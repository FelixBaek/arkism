package memory

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// tracingRepo is the fake repository with a retrieval trace store: it keeps what was written,
// or fails, panics or blocks the write on demand.
type tracingRepo struct {
	*fakeRepo
	traceMu sync.Mutex
	traces  []RetrievalTrace
	fail    error
	panics  bool
	block   chan struct{}
}

func (r *tracingRepo) InsertRetrievalTrace(_ context.Context, t RetrievalTrace) error {
	if r.block != nil {
		<-r.block
	}
	if r.panics {
		panic("trace store broke")
	}
	if r.fail != nil {
		return r.fail
	}
	r.traceMu.Lock()
	defer r.traceMu.Unlock()
	r.traces = append(r.traces, t)
	return nil
}

// ListRetrievalTraces mirrors the Postgres keyset: newest first, strictly after the cursor.
func (r *tracingRepo) ListRetrievalTraces(_ context.Context, scope Scope, kind string, after *retrievalTraceCursor, limit int) ([]RetrievalTrace, error) {
	r.traceMu.Lock()
	defer r.traceMu.Unlock()
	rows := slices.Clone(r.traces)
	slices.SortFunc(rows, func(a, b RetrievalTrace) int {
		if c := b.CreatedAt.Compare(a.CreatedAt); c != 0 {
			return c
		}
		return strings.Compare(b.ID, a.ID)
	})
	out := []RetrievalTrace{}
	for _, t := range rows {
		older := after == nil || t.CreatedAt.Before(after.CreatedAt) || (t.CreatedAt.Equal(after.CreatedAt) && t.ID < after.ID)
		if t.Scope.WorkspaceID == scope.WorkspaceID && t.Scope.ProjectID == scope.ProjectID && (kind == "" || t.Kind == kind) && older && len(out) < limit {
			out = append(out, t)
		}
	}
	return out, nil
}

func (r *tracingRepo) written() []RetrievalTrace {
	retrievalTraceWrites.Wait()
	r.traceMu.Lock()
	defer r.traceMu.Unlock()
	return slices.Clone(r.traces)
}

func tracingFixture(t *testing.T) (*fixture, *tracingRepo) {
	t.Helper()
	f := newFixture(t)
	repo := &tracingRepo{fakeRepo: f.repo}
	f.svc.Repo = repo
	return f, repo
}

func TestSearchWritesARecallTrace(t *testing.T) {
	f, repo := tracingFixture(t)
	mem := f.activeMemory("deploys go out on tuesdays after the review", "deploy")
	out, err := f.svc.Search(testCtx, f.human, SearchInput{Scope: scopeA, Query: "deploy", Limit: 5})
	if err != nil || len(out.Items) == 0 {
		t.Fatal(out, err)
	}
	traces := repo.written()
	if len(traces) != 1 {
		t.Fatalf("traces = %+v", traces)
	}
	tr := traces[0]
	if tr.Kind != RetrievalTraceRecall || tr.Query != "deploy" || tr.Actor != "human-1" || tr.Scope != scopeA || tr.ID == "" {
		t.Fatalf("trace = %+v", tr)
	}
	if len(tr.Results) != len(out.Items) || tr.Results[0].ID != out.Items[0].ID || tr.Results[0].Score != out.Items[0].Score || !slices.ContainsFunc(tr.Results, func(r RetrievalTraceResult) bool { return r.ID == mem.ID }) {
		t.Fatalf("results = %+v, items %+v", tr.Results, out.Items)
	}
	if tr.EstimatedTokens <= 0 || tr.LatencyMS < 0 || tr.CreatedAt.IsZero() {
		t.Fatalf("measures = %+v", tr)
	}
	// A refused search writes nothing.
	if _, err := f.svc.Search(testCtx, "no-such-token", SearchInput{Scope: scopeA, Query: "deploys", Limit: 5}); err == nil {
		t.Fatal("unknown token searched")
	}
	if got := repo.written(); len(got) != 1 {
		t.Fatalf("a refused search was traced: %+v", got)
	}
}

func TestRetrievalTraceFailureNeverBreaksTheSearch(t *testing.T) {
	f, repo := tracingFixture(t)
	f.activeMemory("the build cache lives under var cache", "cache")
	in := SearchInput{Scope: scopeA, Query: "cache", Limit: 5}
	want, err := f.svc.Search(testCtx, f.human, in)
	if err != nil || len(want.Items) == 0 {
		t.Fatal(want, err)
	}
	if got := repo.written(); len(got) != 1 {
		t.Fatalf("traces = %+v", got)
	}
	repo.fail = errors.New("database down")
	if got, err := f.svc.Search(testCtx, f.human, in); err != nil || len(got.Items) != len(want.Items) {
		t.Fatal("a failed trace write changed the search", got, err)
	}
	retrievalTraceWrites.Wait() // the store fields change only while no write runs
	repo.fail, repo.panics = nil, true
	if got, err := f.svc.Search(testCtx, f.human, in); err != nil || len(got.Items) != len(want.Items) {
		t.Fatal("a panicking trace store changed the search", got, err)
	}
	retrievalTraceWrites.Wait()
	// A store that hangs holds every writer slot; later searches drop their traces instead of waiting.
	repo.panics, repo.block = false, make(chan struct{})
	done := make(chan error, 1)
	go func() {
		for range cap(retrievalTraceSlots) + 3 {
			if _, err := f.svc.Search(testCtx, f.human, in); err != nil {
				done <- err
				return
			}
		}
		done <- nil
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("searches waited for a hanging trace store")
	}
	close(repo.block)
	if got := repo.written(); len(got) != 1+cap(retrievalTraceSlots) {
		t.Fatalf("kept %d traces, want the first plus one per writer slot", len(got))
	}
}

func TestSkillRouteWritesATrace(t *testing.T) {
	f, repo := tracingFixture(t)
	v := analyzedSkill(t, f)
	f.svc.Router = judgeFunc(func(_ context.Context, _ string, c []SkillCandidate) (RouteResult, error) {
		return RouteResult{SelectedID: c[0].ID, Provider: "test", Judgments: []SkillJudgment{{ID: c[0].ID, Suitability: 3, Confidence: 0.5}}}, nil
	})
	out, err := f.svc.RouteSkills(testCtx, f.human, SearchInput{Scope: scopeA, Query: "index"})
	if err != nil || out.SelectedID != v.ID {
		t.Fatal(out, err)
	}
	var route []RetrievalTrace
	for _, tr := range repo.written() {
		if tr.Kind == RetrievalTraceSkillRoute {
			route = append(route, tr)
		}
	}
	if len(route) != 1 {
		t.Fatalf("skill route traces = %+v", route)
	}
	tr := route[0]
	if tr.Query != "index" || tr.Actor != "human-1" || len(tr.Results) != 1 || tr.Results[0].ID != v.ID || tr.Results[0].Score != 1.5 || tr.EstimatedTokens <= 0 {
		t.Fatalf("trace = %+v", tr)
	}
}

func TestNewRetrievalTraceBoundsWhatIsKept(t *testing.T) {
	start := time.Now().Add(-25 * time.Millisecond)
	results := make([]RetrievalTraceResult, retrievalTraceResultsMax+5)
	long := strings.Repeat("가", retrievalTraceQueryMax+10)
	tr := newRetrievalTrace(RetrievalTraceRecall, scopeA, Decision{PrincipalID: "p"}, long, results, -3, start)
	if len([]rune(tr.Query)) != retrievalTraceQueryMax || len(tr.Results) != retrievalTraceResultsMax || tr.EstimatedTokens != 0 || tr.LatencyMS < 25 {
		t.Fatalf("trace = query %d runes, %d results, %d tokens, %dms", len([]rune(tr.Query)), len(tr.Results), tr.EstimatedTokens, tr.LatencyMS)
	}
	secret := newRetrievalTrace(RetrievalTraceRecall, scopeA, Decision{}, "why does ghp_"+strings.Repeat("a", 36)+" fail", nil, 1, start)
	if secret.Query != "" || !secret.QueryWithheld {
		t.Fatalf("a secret query was kept: %+v", secret)
	}
	if _, tokens := recallTraceResults(ContextBundle{TokensUsed: 42, Items: []Hit{{ID: "m", Text: "text"}}}); tokens != 42 {
		t.Fatal("the budget's own count was not used", tokens)
	}
}

func TestListRetrievalTracesPagesNewestFirst(t *testing.T) {
	f, repo := tracingFixture(t)
	base := time.Now().UTC().Truncate(time.Microsecond)
	for i, kind := range []string{RetrievalTraceRecall, RetrievalTraceSkillRoute, RetrievalTraceRecall, RetrievalTraceRecall} {
		repo.traces = append(repo.traces, RetrievalTrace{ID: ID(), Scope: scopeA, Kind: kind, Query: "q", Results: []RetrievalTraceResult{}, CreatedAt: base.Add(time.Duration(i) * time.Second)})
	}
	repo.traces = append(repo.traces, RetrievalTrace{ID: ID(), Scope: Scope{WorkspaceID: scopeA.WorkspaceID, ProjectID: "other"}, Kind: RetrievalTraceRecall, CreatedAt: base})
	page, err := f.svc.ListRetrievalTraces(testCtx, f.human, RetrievalTraceQuery{Scope: scopeA, Kind: RetrievalTraceRecall, Limit: 2})
	if err != nil || page.Authority != AuthorityDataOnly || len(page.Items) != 2 || page.NextCursor == "" || !page.Items[0].CreatedAt.Equal(base.Add(3*time.Second)) {
		t.Fatalf("first page = %+v %v", page, err)
	}
	next, err := f.svc.ListRetrievalTraces(testCtx, f.human, RetrievalTraceQuery{Scope: scopeA, Kind: RetrievalTraceRecall, Limit: 2, Cursor: page.NextCursor})
	if err != nil || len(next.Items) != 1 || next.NextCursor != "" || !next.Items[0].CreatedAt.Equal(base) {
		t.Fatalf("second page = %+v %v", next, err)
	}
	all, err := f.svc.ListRetrievalTraces(testCtx, f.human, RetrievalTraceQuery{Scope: scopeA})
	if err != nil || len(all.Items) != 4 {
		t.Fatalf("all kinds = %+v %v", all, err)
	}
	for _, bad := range []RetrievalTraceQuery{{Scope: scopeA, Kind: "other"}, {Scope: scopeA, Limit: retrievalTraceListMax + 1}, {Scope: scopeA, Limit: -1}, {Scope: scopeA, Cursor: "not-a-cursor"}, {}} {
		if _, err := f.svc.ListRetrievalTraces(testCtx, f.human, bad); !errors.Is(err, ErrInvalid) {
			t.Fatalf("%+v: %v", bad, err)
		}
	}
	if _, err := f.svc.ListRetrievalTraces(testCtx, f.agent, RetrievalTraceQuery{Scope: scopeA}); !errors.Is(err, ErrDenied) {
		t.Fatal("an agent read the queries people asked", err)
	}
	f.svc.Repo = f.repo
	if _, err := f.svc.ListRetrievalTraces(testCtx, f.human, RetrievalTraceQuery{Scope: scopeA}); !errors.Is(err, ErrUnavailable) {
		t.Fatal("a store without traces answered", err)
	}
}

// A recall trace keeps each hit's score breakdown: the lanes' fusion credits (summing to the fused
// score), the recency and outcome factors; explain shows the same lane parts as lane_scores.
func TestRecallTraceKeepsTheScoreBreakdown(t *testing.T) {
	f, repo := tracingFixture(t)
	f.activeMemory("deploys go out on tuesdays after the review", "deploy")
	out, err := f.svc.Search(testCtx, f.human, SearchInput{Scope: scopeA, Query: "deploy", Limit: 5, Explain: true})
	if err != nil || len(out.Items) == 0 || out.Items[0].Explain == nil {
		t.Fatal(out, err)
	}
	e := out.Items[0].Explain
	sum := 0.0
	for _, v := range e.LaneScores {
		sum += v
	}
	if len(e.LaneScores) == 0 || math.Abs(sum-e.FusedScore) > 1e-9 {
		t.Fatalf("lane scores %+v do not add up to the fused %v", e.LaneScores, e.FusedScore)
	}
	traces := repo.written()
	if len(traces) != 1 || len(traces[0].Results) == 0 {
		t.Fatalf("traces = %+v", traces)
	}
	p := traces[0].Results[0].Parts
	if p == nil || len(p.Lanes) != len(e.LaneScores) || math.Abs(p.Fused-e.FusedScore) > 1e-6 || p.Recency == nil || p.Outcome == nil {
		t.Fatalf("parts = %+v, explain %+v", p, e)
	}
	for lane, v := range p.Lanes {
		if math.Abs(v-e.LaneScores[lane]) > 1e-6 {
			t.Fatalf("lane %s: %v vs %v", lane, v, e.LaneScores[lane])
		}
	}
	// Without explain the trace still has its breakdown, and the answer has no explain.
	plain, err := f.svc.Search(testCtx, f.human, SearchInput{Scope: scopeA, Query: "deploy", Limit: 5})
	if err != nil || len(plain.Items) == 0 || plain.Items[0].Explain != nil {
		t.Fatal(plain, err)
	}
	if got := repo.written(); len(got) != 2 || got[1].Results[0].Parts == nil {
		t.Fatalf("plain trace = %+v", got)
	}
}

func TestRetrievalTracePartsAreRoundedAndBounded(t *testing.T) {
	if retrievalTraceParts(Hit{ID: "x"}) != nil {
		t.Fatal("a hit without fusion got parts")
	}
	credits := map[string]float64{}
	for i := range retrievalTraceLanesMax + 4 {
		credits[fmt.Sprintf("lane%02d", i)] = 1.0 / 61
	}
	p := retrievalTraceParts(Hit{laneCredits: credits, rerankScore: 0.123456789, reranked: true, boosts: [2]float64{0.987654321, 1}, boosted: true})
	if len(p.Lanes) != retrievalTraceLanesMax || p.Lanes["lane00"] != 0.016393 || *p.Rerank != 0.123457 || *p.Recency != 0.987654 || *p.Outcome != 1 {
		t.Fatalf("parts = %+v", p)
	}
	if math.Abs(p.Fused-float64(len(credits))/61) > 1e-6 {
		t.Fatalf("fused %v counts every lane", p.Fused)
	}
}
