package memory

import (
	"context"
	"errors"
	"math"
	"slices"
	"testing"
	"time"
)

// moveArchiveClock runs the archive stage as if it were later by d.
func moveArchiveClock(t *testing.T, d time.Duration) time.Time {
	t.Helper()
	later := time.Now().Add(d)
	archiveClock = func() time.Time { return later }
	t.Cleanup(func() { archiveClock = time.Now })
	return later
}

func archivedIDs(plan []ArchiveCandidate) []string {
	out := []string{}
	for _, c := range plan {
		out = append(out, c.ID)
	}
	return out
}

func TestArchiveScoreDecaysByKindUseAndImportance(t *testing.T) {
	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	half := recencyHalfLife["episodic"]
	r := Record{Kind: "episodic", CreatedAt: now.Add(-4 * half)}
	score, idle, ok := archiveScore(r, MemoryUseCount{}, now)
	if !ok || idle != 4*half || math.Abs(score-archiveDefaultConf/16) > 1e-9 {
		t.Fatal("four half-lives of an unused memory", score, idle, ok)
	}
	used, _, _ := archiveScore(r, MemoryUseCount{Uses: 3, Last: now.Add(-half)}, now)
	if want := archiveDefaultConf / 2 * (1 + math.Log1p(3)); math.Abs(used-want) > 1e-9 {
		t.Fatal("a use resets the idle time and counts", used, want)
	}
	sure := 1.0
	r.Confidence = &sure
	if s, _, _ := archiveScore(r, MemoryUseCount{}, now); math.Abs(s-2*score) > 1e-9 {
		t.Fatal("importance scales the score", s)
	}
	for _, kind := range []string{"user", "procedural", "raw"} {
		if _, _, ok := archiveScore(Record{Kind: kind, CreatedAt: now.Add(-10 * 365 * 24 * time.Hour)}, MemoryUseCount{}, now); ok {
			t.Fatal("a kind without a half-life decays", kind)
		}
	}
}

// archiveSeed: five old episodic memories, of which only plain may be archived.
type archiveSeed struct {
	f                                  *fixture
	plain, stated, ruled, pinned, used Record
}

func newArchiveSeed(t *testing.T, f *fixture, now time.Time) archiveSeed {
	episodic := func(text string, change func(*Record)) Record {
		m := f.activeMemory(text)
		return dreamPatch(t, f, colMemories, m.ID, func(r *Record) {
			r.Kind = "episodic"
			if change != nil {
				change(r)
			}
		})
	}
	s := archiveSeed{f: f}
	s.plain = episodic("looked at the old build log once", nil)
	s.stated = episodic("the user said the build log matters", func(r *Record) {
		r.MemoryContext = &MemoryContext{Domains: []string{"work"}, EvidenceKind: "user_statement", SemanticKind: "fact"}
	})
	s.ruled = episodic("never skip the build log", func(r *Record) { r.Tags = append(slices.Clone(r.Tags), ruleTagPrefix+"never") })
	s.pinned = episodic("the build log lives in ci/", nil)
	s.used = episodic("the build log names the failing step", nil)
	useReceipt(t, f.svc.Repo, "use-recent", scopeA, Ref{Collection: colMemories, ID: s.used.ID, Revision: s.used.Revision}, now.Add(-24*time.Hour))
	if err := f.svc.Repo.Insert(testCtx, colCrew, Record{ID: "crew-pins", Scope: scopeA, Kind: "crew", Status: statusActive, Revision: 1, CreatedAt: now, UpdatedAt: now,
		Crew: &Crew{Pinned: []CrewPin{{Collection: colMemories, ID: s.pinned.ID, Injection: "full"}}}}); err != nil {
		t.Fatal(err)
	}
	return s
}

func TestArchiveCandidatesThresholdsAndExclusions(t *testing.T) {
	f := newFixture(t)
	now := time.Now().Add(80 * 24 * time.Hour)
	s := newArchiveSeed(t, f, now)
	set := archiveSettings{score: 0.05, age: 60 * 24 * time.Hour, recent: 30 * 24 * time.Hour, max: 50}
	plan, err := f.svc.archiveCandidates(testCtx, scopeA, set, now)
	if err != nil || !slices.Equal(archivedIDs(plan), []string{s.plain.ID}) {
		t.Fatal("only the plain unused memory goes", archivedIDs(plan), err)
	}
	if plan[0].Uses != 0 || plan[0].IdleDays != 79 && plan[0].IdleDays != 80 {
		t.Fatal("report", plan[0])
	}
	// The score at its edge: kept at exactly the threshold, archived just above it.
	exact := plan[0].Score
	for threshold, want := range map[float64]int{exact - 1e-4: 0, exact + 1e-4: 1} {
		set.score = threshold
		if got, _ := f.svc.archiveCandidates(testCtx, scopeA, set, now); len(got) != want {
			t.Fatal("threshold", threshold, len(got))
		}
	}
	set.score = 0.05
	// The age at its edge: a memory changed after the cutoff stays.
	set.age = 81 * 24 * time.Hour
	if got, _ := f.svc.archiveCandidates(testCtx, scopeA, set, now); len(got) != 0 {
		t.Fatal("too young", archivedIDs(got))
	}
	set.age, set.score = 60*24*time.Hour, 0
	if got, _ := f.svc.archiveCandidates(testCtx, scopeA, set, now); len(got) != 0 {
		t.Fatal("score 0 turns archiving off")
	}
	// A use older than the recent window still counts, but no longer protects the memory outright.
	set.score, set.recent = 1, 24*time.Hour
	if got, _ := f.svc.archiveCandidates(testCtx, scopeA, set, now); !slices.Contains(archivedIDs(got), s.used.ID) {
		t.Fatal("recent window", archivedIDs(got))
	}
	set.max = 1
	if got, _ := f.svc.archiveCandidates(testCtx, scopeA, set, now); len(got) != 1 {
		t.Fatal("cap per run", len(got))
	}
}

// "맞아요" on a memory sets the day to ask again: until then the dream leaves it, however little it is used.
func TestArchiveWaitsForTheReviewDate(t *testing.T) {
	f := newFixture(t)
	now := time.Now().Add(80 * 24 * time.Hour)
	s := newArchiveSeed(t, f, now)
	set := archiveSettings{score: 0.05, age: 60 * 24 * time.Hour, recent: 30 * 24 * time.Hour, max: 50}
	for _, c := range []struct {
		name string
		due  time.Time
		want int
	}{{"still to come", now.Add(24 * time.Hour), 0}, {"passed", now.Add(-24 * time.Hour), 1}} {
		dreamPatch(t, f, colMemories, s.plain.ID, func(r *Record) { r.ReviewDueAt = &c.due })
		if got, err := f.svc.archiveCandidates(testCtx, scopeA, set, now); err != nil || len(got) != c.want {
			t.Fatal(c.name, archivedIDs(got), err)
		}
	}
}

func TestArchiveConfigReadsEnvironment(t *testing.T) {
	t.Setenv("MEMORY_DREAM_ARCHIVE_SCORE", "0.1")
	t.Setenv("MEMORY_DREAM_ARCHIVE_AGE", "2160h")
	t.Setenv("MEMORY_DREAM_ARCHIVE_RECENT", "1h") // below the floor: default
	t.Setenv("MEMORY_DREAM_ARCHIVE_MAX", "7")
	if set := archiveConfig(); set.score != 0.1 || set.age != 90*24*time.Hour || set.recent != 30*24*time.Hour || set.max != 7 {
		t.Fatal(set)
	}
}

// The dream archives without a model, recall stops returning the memory, a history search still finds
// it, and undo or restore brings it back.
func TestDreamArchivesUnusedMemoryReversibly(t *testing.T) {
	checkDreamArchive(t, newDreamSeed(t, nil))
}

func TestPostgresDreamArchivesUnusedMemoryReversibly(t *testing.T) {
	checkDreamArchive(t, newDreamSeed(t, isolatedPostgres(t)))
}

func checkDreamArchive(t *testing.T, s dreamSeed) {
	f := s.f
	old := f.activeMemory("the staging host archivecanary was renamed to blue")
	old = dreamPatch(t, f, colMemories, old.ID, func(r *Record) { r.Kind = "episodic" })
	query := SearchInput{Scope: scopeA, Query: "archivecanary", Modes: []string{"fts"}, Limit: 5}
	found := func(b ContextBundle) bool {
		return slices.ContainsFunc(b.Items, func(h Hit) bool { return h.ID == old.ID }) || slices.ContainsFunc(b.History, func(h HistoricalHit) bool { return h.ID == old.ID })
	}
	if !found(f.search(f.human, query)) {
		t.Fatal("the active memory is not found to begin with")
	}
	moveArchiveClock(t, 90*24*time.Hour)
	item := s.run(t)
	var c DreamChange
	for _, ch := range item.Run.Changes {
		if ch.Op == "archive" && ch.Target == colMemories+"/"+old.ID {
			c = ch
		}
	}
	if c.After != memoryArchived || c.Before != statusActive || item.Run.ModelCalls != 0 {
		t.Fatal("not archived", item.Run.Changes, item.Run.Skipped)
	}
	got := f.get(f.human, colMemories, scopeA, old.ID)
	if got.Status != memoryArchived {
		t.Fatal(got.Status)
	}
	if found(f.search(f.human, query)) {
		t.Fatal("recall still returns an archived memory")
	}
	history := query
	history.IncludeInactive, history.SearchCriteria = true, SearchCriteria{Filters: &SearchFilters{Statuses: []string{memoryArchived}}}
	if !found(f.search(f.human, history)) {
		t.Fatal("a history search does not find it")
	}
	out, err := f.svc.UndoDream(testCtx, f.human, item.ID, DreamUndoInput{Scope: scopeA})
	if err != nil || len(out.Conflicts) != 0 {
		t.Fatal("undo", out, err)
	}
	if got = f.get(f.human, colMemories, scopeA, old.ID); got.Status != statusActive {
		t.Fatal("undo did not bring it back", got.Status)
	}
	// Restore: archived by a later run (undo tagged this one, so archive a fresh one), then restored.
	again := f.activeMemory("the build cache moved to disk two")
	again = dreamPatch(t, f, colMemories, again.ID, func(r *Record) { r.Kind = "episodic" })
	run := &DreamRun{StartedAt: time.Now().UTC()}
	if _, err = f.svc.dream(testCtx, s.worker, scopeA, dreamSettings{auto: true, items: 50, modelCalls: 0, minConfidence: 0.7, timeLimit: time.Minute}, run); err != nil {
		t.Fatal(err)
	}
	if got = f.get(f.human, colMemories, scopeA, again.ID); got.Status != memoryArchived {
		t.Fatal("second run", got.Status)
	}
	if _, err = f.svc.RestoreMemory(testCtx, f.agent, again.ID, MemoryRestoreInput{Scope: scopeA, ExpectedRevision: got.Revision}); !errors.Is(err, ErrDenied) {
		t.Fatal("an agent restored", err)
	}
	restored, err := f.svc.RestoreMemory(testCtx, f.human, again.ID, MemoryRestoreInput{Scope: scopeA, ExpectedRevision: got.Revision})
	if err != nil || restored.Status != statusActive {
		t.Fatal("restore", restored.Status, err)
	}
}

// Two runners for one scope: while one holds the scope's dream, the other writes nothing.
func TestDreamSingleRunnerPerScope(t *testing.T) {
	s := newDreamSeed(t, nil)
	job, err := s.f.svc.Repo.Get(testCtx, colJobs, scopeA, dreamJobID(scopeA))
	if err != nil {
		t.Fatal(err)
	}
	release, err := s.f.svc.lockDream(testCtx, scopeA)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.f.svc.runDream(testCtx, s.worker, job); !errors.Is(err, errDreamBusy) {
		t.Fatal("second runner ran", err)
	}
	if _, err = s.f.svc.Consolidate(testCtx, s.worker, scopeA, false); !errors.Is(err, errDreamBusy) {
		t.Fatal("one-shot ran beside the worker", err)
	}
	if runs, _ := s.f.svc.Repo.ListRecordsByStatus(testCtx, scopeA, colJobs, dreamRunStatus, 10); len(runs) != 0 {
		t.Fatal("a skipped run left a report", len(runs))
	}
	if other, e := s.f.svc.lockDream(testCtx, scopeB); e != nil {
		t.Fatal("another scope waits", e)
	} else {
		other()
	}
	release()
	s.run(t) // the lock is free again
}

func TestPostgresDreamLockIsExclusive(t *testing.T) {
	pg := isolatedPostgres(t)
	release, ok, err := pg.TryLockDream(testCtx, scopeA)
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	if _, ok, err = pg.TryLockDream(testCtx, scopeA); err != nil || ok {
		t.Fatal("a second session took the scope's dream", ok, err)
	}
	other, ok, err := pg.TryLockDream(testCtx, scopeB)
	if err != nil || !ok {
		t.Fatal("another scope", ok, err)
	}
	other()
	release()
	again, ok, err := pg.TryLockDream(testCtx, scopeA)
	if err != nil || !ok {
		t.Fatal("not released", ok, err)
	}
	again()
}

// A dry run lists what would change and writes nothing.
func TestConsolidateDryRunWritesNothing(t *testing.T) {
	s := newDreamSeed(t, nil)
	f := s.f
	old := dreamPatch(t, f, colMemories, f.activeMemory("the old runner image was ubuntu 20").ID, func(r *Record) { r.Kind = "episodic" })
	moveArchiveClock(t, 90*24*time.Hour)
	before := structuredText(f.repo.store)
	report, err := f.svc.Consolidate(testCtx, s.worker, scopeA, true)
	if err != nil || !report.DryRun || report.Model != "" || report.Run != nil {
		t.Fatal(report, err)
	}
	if !slices.Contains(archivedIDs(report.Archive), old.ID) || !slices.Contains(report.Expire, s.stale.ID) || report.OpenProposals != 1 || report.Candidates == 0 {
		t.Fatal("plan", report)
	}
	if structuredText(f.repo.store) != before {
		t.Fatal("a dry run wrote")
	}
	if _, err = f.svc.Consolidate(testCtx, f.human, scopeA, true); !errors.Is(err, ErrDenied) {
		t.Fatal("a person ran the worker's dream", err)
	}
	done, err := f.svc.Consolidate(testCtx, s.worker, scopeA, false)
	if err != nil || done.Run == nil || done.RunID == "" || done.Run.Trigger != "manual" {
		t.Fatal("execute", done, err)
	}
	if got := f.get(f.human, colMemories, scopeA, old.ID); got.Status != memoryArchived {
		t.Fatal("execute did not archive", got.Status)
	}
}

func TestEpisodeClustersGroupCloseRecentEpisodes(t *testing.T) {
	now := time.Now()
	vec := func(x, y float64) *Embedding { return &Embedding{Space: "s", Vector: []float64{x, y, 0}} }
	ep := func(id string, e *Embedding, age time.Duration) Record {
		return Record{ID: id, Kind: "episodic", CreatedAt: now.Add(-age), Embedding: e}
	}
	pool := []Record{
		ep("a", vec(1, 0), time.Hour), ep("b", vec(0.99, 0.1), 2*time.Hour), ep("c", vec(0.95, 0.2), 3*time.Hour), // a chain: c is close to b
		ep("far", vec(0, 1), time.Hour),
		ep("old", vec(1, 0), 8*24*time.Hour),
		ep("novec", nil, time.Hour),
		{ID: "sem", Kind: "semantic", CreatedAt: now, Embedding: vec(1, 0)},
	}
	other := ep("space", vec(1, 0), time.Hour)
	other.Embedding.Space = "t"
	pool = append(pool, other)
	got := episodeIDs(episodeClusters(pool, now))
	if len(got) != 1 || !slices.Equal(got[0], []string{"a", "b", "c"}) {
		t.Fatal(got)
	}
	if got := episodeClusters([]Record{ep("x", nil, time.Hour), ep("y", nil, time.Hour)}, now); len(got) != 0 {
		t.Fatal("grouped without vectors", got)
	}
}

// The consolidate stage hands the model last week's close episodes as one batch and supersedes them
// with the merged memory.
func TestDreamMergesCloseEpisodes(t *testing.T) {
	s := newDreamModelSeed(t, nil)
	f := s.f
	texts := []string{"Fixed the flaky login test by waiting for the token", "The flaky login test was fixed by waiting for the token"}
	eps := []Record{}
	for _, text := range texts {
		m := f.agentWritten(text)
		eps = append(eps, dreamPatch(t, f, colMemories, m.ID, func(r *Record) {
			r.Kind = "episodic"
			r.Embedding = &Embedding{Space: "fake", Dimension: 3, Vector: []float64{1, 0.01 * float64(len(eps)), 0}}
		}))
	}
	merged := "Fixed the flaky login test by waiting for the token"
	dreamModelServer(t, f, func(system, user string) string {
		if ids := idsOf(user, texts...); len(ids) == 2 {
			return structuredText(map[string]any{"groups": []dreamGroup{{IDs: ids, Text: merged, Confidence: 0.95}}})
		}
		return s.answer(system, user)
	})
	item := s.run(t)
	if _, i := s.changeOf(item.Run, "merge"); i < 0 {
		t.Fatal("no merge", item.Run.Skipped)
	}
	for _, e := range eps {
		got := f.get(f.human, colMemories, scopeA, e.ID)
		if got.Status != "superseded" || got.SupersededBy == nil {
			t.Fatal("episode not superseded", got.Status, got.SupersededBy)
		}
	}
}

// With MEMORY_DREAM_SKILLS=review, a drafted skill waits as an inactive candidate version for a person.
func TestDreamSkillDraftAwaitsReview(t *testing.T) {
	t.Setenv("MEMORY_DREAM_SKILLS", "review")
	checkPromotionGate(t, func(*testing.T, dreamModelSeed) {}, "skill_awaits_review")
	s := newDreamModelSeed(t, nil)
	run := s.run(t).Run
	if _, i := s.changeOf(run, "promote_skill"); i >= 0 || !skipReasons(run)["skill_awaits_review"] {
		t.Fatal("promoted without review", run.Changes, run.Skipped)
	}
	versions, err := s.f.svc.Repo.ListRecordsByStatus(testCtx, scopeA, colSkillVersions, "candidate", 50)
	if err != nil || len(versions) == 0 {
		t.Fatal("no candidate version waits", err)
	}
	if skill, err := s.f.svc.Repo.Get(testCtx, colSkills, scopeA, versions[0].SkillID); err == nil && skill.ActiveVersion == versions[0].ID {
		t.Fatal("the draft is the active version")
	}
}

// E2E round 3: a whole-space run (memoryd -consolidate ws/proj) never saw the user-scoped
// memories, where the hooks write. It now plans and runs each user scope too.
func TestConsolidateWholeSpaceCoversUserScopes(t *testing.T) {
	s := newDreamSeed(t, nil)
	f := s.f
	f.svc.Repo = subScopeRepo{f.repo}
	user := Scope{WorkspaceID: scopeA.WorkspaceID, ProjectID: scopeA.ProjectID, UserID: "management:owner"}
	mine := s.stale
	mine.ID, mine.Scope = ID(), user
	if err := f.svc.Repo.Transaction(testCtx, func(ctx context.Context, tx Tx) error { return tx.Insert(ctx, colMemories, mine) }); err != nil {
		t.Fatal(err)
	}
	report, err := f.svc.Consolidate(testCtx, s.worker, scopeA, true)
	if err != nil || !slices.Contains(report.Expire, s.stale.ID) || slices.Contains(report.Expire, mine.ID) {
		t.Fatal(report, err)
	}
	if len(report.SubScopes) != 1 || report.SubScopes[0].Scope != user || !slices.Contains(report.SubScopes[0].Expire, mine.ID) || len(report.SkippedScopes) != 0 {
		t.Fatal("user scope not planned", report.SubScopes, report.SkippedScopes)
	}
	done, err := f.svc.Consolidate(testCtx, s.worker, scopeA, false)
	if err != nil || len(done.SubScopes) != 1 || done.SubScopes[0].Run == nil {
		t.Fatal("execute", done, err)
	}
	if got, _ := f.svc.Repo.Get(testCtx, colMemories, user, mine.ID); got.Status != "expired" {
		t.Fatal("the user scope's expired memory stayed", got.Status)
	}
	// One user scope alone does not fan out.
	if alone, err := f.svc.Consolidate(testCtx, s.worker, Scope{WorkspaceID: user.WorkspaceID, ProjectID: user.ProjectID, UserID: user.UserID}, true); err != nil || alone.SubScopes != nil {
		t.Fatal(alone, err)
	}
}

// subScopeRepo lists a space's sub-scopes from the fake store (spaces_test.go does it on Linux only).
type subScopeRepo struct{ *fakeRepo }

func (r subScopeRepo) SpaceCounts(context.Context, string, string, []string, int) ([]SpaceCount, error) {
	return nil, ErrUnavailable
}
func (r subScopeRepo) SpaceAliasOwners(context.Context, string, string) ([]Record, error) {
	return nil, ErrUnavailable
}
func (r subScopeRepo) SpaceSubScopes(_ context.Context, space Scope, collections []string, limit int) ([]Scope, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := []Scope{}
	for _, col := range collections {
		for _, rec := range r.store[col] {
			if rec.Scope.WorkspaceID == space.WorkspaceID && rec.Scope.ProjectID == space.ProjectID && !slices.Contains(out, rec.Scope) {
				out = append(out, rec.Scope)
			}
		}
	}
	return out[:min(limit, len(out))], nil
}
