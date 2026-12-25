package memory

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"
)

// Every test here runs on the fake store and on Postgres.
func onBothStores(t *testing.T, check func(*testing.T, *fixture)) {
	t.Run("fake", func(t *testing.T) { check(t, newFixture(t)) })
	t.Run("postgres", func(t *testing.T) {
		f := newFixture(t)
		f.svc.Repo = isolatedPostgres(t)
		check(t, f)
	})
}

func runErasure(t *testing.T, f *fixture) {
	t.Helper()
	w := erasureWorker(f)
	f.auth.actors[w] = actor("eraser-1", "service", true, "erase", "embed", "read")
	for range 40 {
		// The embedding job of an erased or replaced row is refused; the check below is on erasure jobs.
		if e := f.svc.WorkOnce(testCtx, w); errors.Is(e, ErrNotFound) {
			break
		} else if e != nil && !errors.Is(e, ErrConflict) && !errors.Is(e, ErrDenied) {
			t.Fatal(e)
		}
	}
	for _, status := range []string{JobStatusPending, JobStatusRetry, JobStatusRunning, JobStatusFailed} {
		rows, e := f.svc.Repo.ListRecordsByStatus(testCtx, scopeA, colJobs, status, 100)
		if e != nil {
			t.Fatal(e)
		}
		for _, r := range rows {
			if r.SourceMemoryErasure != nil {
				t.Fatalf("erasure job left %s: %+v", status, r.Target)
			}
		}
	}
}

func importedSkill(t *testing.T, f *fixture, in ImportSkillInput, content string) Record {
	t.Helper()
	in.Content = content
	out, e := f.svc.ImportSkill(testCtx, f.human, in)
	if e != nil {
		t.Fatal(e)
	}
	return out.Record
}

func deleteMemory(t *testing.T, f *fixture, m Record) {
	t.Helper()
	if e := f.svc.Delete(testCtx, f.human, colMemories, m.ID, ChangeInput{Scope: scopeA, ExpectedRevision: m.Revision}); e != nil {
		t.Fatal(e)
	}
}

func wantRow(t *testing.T, f *fixture, col, id string, want bool) Record {
	t.Helper()
	r, e := f.svc.Repo.Get(testCtx, col, scopeA, id)
	if e != nil && !errors.Is(e, ErrNotFound) {
		t.Fatal(e)
	}
	if (e == nil) != want {
		t.Errorf("%s/%s exists = %v, want %v", col, id, e == nil, want)
	}
	return r
}

func dreamDerived(t *testing.T, f *fixture, col, id, status, text string, from Record) Record {
	t.Helper()
	r := Record{ID: id, Scope: scopeA, Kind: "semantic", Status: status, Revision: 1, Text: text, Sources: from.Sources, ApprovedBy: "human-1", DreamDerivedFrom: []string{from.ID}, CreatedAt: from.CreatedAt, UpdatedAt: from.UpdatedAt}
	if e := f.svc.Repo.Insert(testCtx, col, r); e != nil {
		t.Fatal(e)
	}
	return r
}

// A skill written from a memory a dream merged loses the text when a member of the merge is deleted.
func TestErasureReachesASkillMadeFromAMergedMemory(t *testing.T) {
	onBothStores(t, func(t *testing.T, f *fixture) {
		orig := f.activeMemory("whale shark orig")
		merged := dreamDerived(t, f, colMemories, "merged", statusActive, "whale shark merged", orig)
		again := dreamDerived(t, f, colMemories, "merged-again", statusActive, "whale shark merged again", merged)
		in := memorySkillInput(again)
		version := importedSkill(t, f, in, "# S\nwhale shark merged again")
		lesson := version
		lesson.ID, lesson.Kind, lesson.SkillID, lesson.Status = "lesson-draft", proposedSkillKind, "lesson-skill", "candidate"
		lesson.Relations = []Ref{recordRef(colMemories, merged)}
		if e := f.svc.Repo.Insert(testCtx, colSkillVersions, lesson); e != nil {
			t.Fatal(e)
		}
		deleteMemory(t, f, orig)
		runErasure(t, f)
		for _, id := range []string{merged.ID, again.ID} {
			if r := wantRow(t, f, colMemories, id, true); r.Text != "" || !r.ContentErased {
				t.Errorf("%s keeps %q", id, r.Text)
			}
		}
		wantRow(t, f, colSkillVersions, version.ID, false)
		wantRow(t, f, "sources", skillVersionFile(version.ID), false)
		wantRow(t, f, colSkills, in.SkillID, false)
		wantRow(t, f, colSkillVersions, lesson.ID, false)
		status, e := f.svc.deletionStatus(testCtx, f.human, colMemories, scopeA, orig.ID)
		if e != nil || status.DependentCleanup == nil || !status.DependentCleanup.Complete || status.QueuedMemoryJobs != 2 {
			t.Fatalf("%+v %+v %v", status, status.DependentCleanup, e)
		}
		f.auth.actors["exporter"] = actor("human-1", "human", true, "export", "read")
		if _, e = f.svc.ExportDeletions(testCtx, "exporter", scopeA); e != nil {
			t.Fatal("deletion list", e)
		}
		// The empty row can still be deleted by itself.
		deleteMemory(t, f, wantRow(t, f, colMemories, merged.ID, true))
		runErasure(t, f)
		wantRow(t, f, colMemories, merged.ID, false)
	})
}

func TestErasureBlanksDerivedRowsInEveryStatus(t *testing.T) {
	onBothStores(t, func(t *testing.T, f *fixture) {
		orig := f.activeMemory("whale shark orig")
		rows := map[string]string{colMemories: "approved", "memory_candidates": "expired"}
		for col, status := range rows {
			dreamDerived(t, f, col, "derived-"+status, status, "whale shark merged", orig)
		}
		deleteMemory(t, f, orig)
		runErasure(t, f)
		for col, status := range rows {
			if r := wantRow(t, f, col, "derived-"+status, true); r.Text != "" {
				t.Errorf("%s/%s keeps %q", col, status, r.Text)
			}
		}
	})
}

// Deleting a memory erases the versions that name it or repeat it, and keeps the person's own ones.
func TestErasureKeepsTheSkillsOwnVersions(t *testing.T) {
	onBothStores(t, func(t *testing.T, f *fixture) {
		a, b := f.activeMemory("Run the release step, then tag."), f.activeMemory("other")
		in := memorySkillInput(a, b)
		first := importedSkill(t, f, in, "# S\nRun the release step, then tag.")
		in.Memories = nil
		own := importedSkill(t, f, in, "# Entirely my own text\nNothing copied.")
		copied := importedSkill(t, f, in, "# My edit\n- run the **release step**,\n  then tag")
		deleteMemory(t, f, a)
		runErasure(t, f)
		for _, gone := range []Record{first, copied} {
			wantRow(t, f, colSkillVersions, gone.ID, false)
			wantRow(t, f, "sources", skillVersionFile(gone.ID), false)
		}
		kept := wantRow(t, f, colSkillVersions, own.ID, true)
		wantRow(t, f, "sources", skillVersionFile(own.ID), true)
		skill := wantRow(t, f, colSkills, in.SkillID, true)
		if skill.ActiveVersion != "" || !slices.Equal(skill.VersionHistory, []string{own.ID}) || len(skill.Sources) != 1 || skill.Sources[0].SourceID != skillVersionFile(own.ID) {
			t.Fatalf("skill: %+v", skill)
		}
		if kept.Status != "candidate" || kept.BaseVersion != "" {
			t.Fatalf("own version: %s base %q", kept.Status, kept.BaseVersion)
		}
		if e := checkSources(testCtx, f.svc.Repo, skill); e != nil {
			t.Fatal(e)
		}
		// The draft can be evaluated, approved and applied again.
		ev := f.create(f.human2, "evaluations", ratingInput(CreateInput{Scope: scopeA, Text: "independent check", Passed: true, Sources: refs(f.source()), Target: &Ref{Collection: colSkillVersions, ID: kept.ID, Revision: kept.Revision}}))
		f.transition(f.human, colSkillVersions, kept.ID, ChangeInput{Scope: scopeA, ExpectedRevision: kept.Revision, Status: "approved", ValidationID: ev.ID})
		applied, e := f.svc.ApplySkill(testCtx, f.human, in.SkillID, ChangeInput{Scope: scopeA, ExpectedRevision: skill.Revision, VersionID: kept.ID}, false)
		if e != nil || applied.ActiveVersion != kept.ID {
			t.Fatal(applied.ActiveVersion, e)
		}
	})
}

// The active version is the person's own: it stays active. A new import also works afterwards.
func TestErasureLeavesAnUnrelatedActiveVersionActive(t *testing.T) {
	onBothStores(t, func(t *testing.T, f *fixture) {
		a := f.activeMemory("run the release step")
		in := memorySkillInput(a)
		memories := in.Memories
		in.Memories = nil
		own := importedSkill(t, f, in, "# My own text")
		in.Memories = memories
		drafted := importedSkill(t, f, in, "# S\nrun the release step")
		before := wantRow(t, f, colSkills, in.SkillID, true)
		deleteMemory(t, f, a)
		runErasure(t, f)
		wantRow(t, f, colSkillVersions, drafted.ID, false)
		skill := wantRow(t, f, colSkills, in.SkillID, true)
		if before.ActiveVersion != own.ID || skill.ActiveVersion != own.ID || !slices.Equal(skill.VersionHistory, []string{own.ID}) {
			t.Fatalf("%+v", skill)
		}
	})
}

func TestImportAfterTheActiveVersionWasErased(t *testing.T) {
	onBothStores(t, func(t *testing.T, f *fixture) {
		a := f.activeMemory("run the release step")
		in := memorySkillInput(a)
		importedSkill(t, f, in, "# S\nrun the release step")
		in.Memories = nil
		own := importedSkill(t, f, in, "# My own text")
		deleteMemory(t, f, a)
		runErasure(t, f)
		next := importedSkill(t, f, in, "# My own text, again")
		skill := wantRow(t, f, colSkills, in.SkillID, true)
		if next.Status != statusActive || skill.ActiveVersion != next.ID || !slices.Equal(skill.VersionHistory, []string{own.ID, next.ID}) {
			t.Fatalf("%s %+v", next.Status, skill)
		}
	})
}

// A source both versions' memories came from is erased with every version in one batch.
func TestErasingASharedSourceTakesEveryVersionThatCitesIt(t *testing.T) {
	onBothStores(t, func(t *testing.T, f *fixture) {
		a := f.activeMemory("run the release step")
		in := memorySkillInput(a)
		first := importedSkill(t, f, in, "# S\nrun the release step")
		second := importedSkill(t, f, in, "# T\nrun the release step twice")
		memories := in.Memories
		in.Memories = nil
		own := importedSkill(t, f, in, "# My own text")
		in.Memories = memories
		src := wantRow(t, f, "sources", a.Sources[0].SourceID, true)
		now := time.Now().UTC()
		if e := f.svc.Repo.Transaction(testCtx, func(ctx context.Context, tx Tx) error {
			if e := tx.Delete(ctx, "sources", scopeA, src.ID, src.Revision); e != nil {
				return e
			}
			receipt := Record{ID: sourceDeletionID(scopeA, src.ID), Scope: scopeA, Kind: "source_deletion", Status: JobStatusDone, Revision: 1, CreatedAt: now, UpdatedAt: now, Target: &Ref{Collection: "sources", ID: src.ID, Revision: src.Revision}}
			if e := tx.Insert(ctx, colJobs, receipt); e != nil {
				return e
			}
			return enqueueSourceMemoryErasureAs(ctx, tx, scopeA, src.ID, src.Revision, "human-1", roleHuman, "", src.Text)
		}); e != nil {
			t.Fatal(e)
		}
		runErasure(t, f)
		wantRow(t, f, colMemories, a.ID, false)
		wantRow(t, f, colSkillVersions, first.ID, false)
		wantRow(t, f, colSkillVersions, second.ID, false)
		wantRow(t, f, colSkillVersions, own.ID, true)
		if skill := wantRow(t, f, colSkills, in.SkillID, true); skill.ActiveVersion != "" || skill.Sources[0].SourceID != skillVersionFile(own.ID) {
			t.Fatalf("%+v", skill)
		}
	})
}

// The same through a person's own deletion request, which withholds the skill until it is done.
func TestPostgresSourceDeletionReleasesTheSkillItKeeps(t *testing.T) {
	p := isolatedPostgres(t)
	f := deletionReplayFixture(t, p)
	a := f.activeMemory("run the release step")
	in := memorySkillInput(a)
	first := importedSkill(t, f, in, "# S\nrun the release step")
	in.Memories = nil
	own := importedSkill(t, f, in, "# My own text")
	src := wantRow(t, f, "sources", a.Sources[0].SourceID, true)
	if e := f.svc.Delete(testCtx, f.human, "sources", src.ID, ChangeInput{Scope: scopeA, ExpectedRevision: src.Revision}); e != nil {
		t.Fatal(e)
	}
	if skill := wantRow(t, f, colSkills, in.SkillID, true); !skill.PrivacyQuarantined {
		t.Fatal("fixture was not withheld")
	}
	drainDeletionReplayFixture(t, f, p)
	wantRow(t, f, colSkillVersions, first.ID, false)
	wantRow(t, f, colSkillVersions, own.ID, true)
	if skill := wantRow(t, f, colSkills, in.SkillID, true); skill.PrivacyQuarantined || skill.ActiveVersion != "" {
		t.Fatalf("%+v", skill)
	}
	importedSkill(t, f, in, "# My own text, again")
}
