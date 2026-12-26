//go:build linux

package memory

import (
	"errors"
	"testing"
	"time"
)

// What a space finds again by an id made from its name (a captured turn, a claim, a registered source, a knowledge
// file) it finds under every name it gets, and the old name is free: another space there keeps the same things itself.
func TestPostgresSpaceRenameFreesTheOldName(t *testing.T) {
	e := newInstalledScopeEnv(t)
	e.svc.BlobDirectory, e.svc.SyntheticHandoff = blobTestDir(t), true
	ctx, own := ContextWithPostgresToken(testCtx, e.owner), ownersScope(e.project)
	at := func(name string) Scope {
		return Scope{WorkspaceID: own.WorkspaceID, ProjectID: name, UserID: own.UserID}
	}
	first, second := explicit("The owner reads the quokka mail before nine"), explicit("The quokka rent is paid on the first")
	second.Kind, second.Repo = "episodic", "acme/quokka"
	second.OccurredFrom = "2026-01-05"
	turn := func(scope Scope, event string) []CaptureItem {
		t.Helper()
		out, err := e.svc.Capture(ctx, e.owner, captureInput(scope, event, first, second))
		if err != nil {
			t.Fatal(err)
		}
		return out.Items
	}
	source := CreateInput{Text: "The quokka lease, as signed", IdempotencyKey: "lease-1"}
	register := func(scope Scope, key string) string {
		t.Helper()
		in := source
		in.Scope, in.IdempotencyKey = scope, key
		r, err := e.svc.Create(ctx, e.owner, "sources", sourceInput(in))
		if err != nil {
			t.Fatal(err)
		}
		return r.ID
	}
	file := func(scope Scope, content string, revision int64) KnowledgeIngestResult {
		t.Helper()
		in := knowledgeFixtureInput()
		scope.AgentID = "codex"
		in.Scope, in.Content, in.ExpectedRevision = scope, content, revision
		out, err := e.svc.IngestKnowledge(ctx, e.owner, in)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	binding := func(scope Scope, source Record) (Record, error) {
		scope.AgentID = "codex"
		in := KnowledgeBindingInput{Scope: scope, BindingKey: "b", KnowledgeSourceID: source.ID, SpecialistProfileID: "p", SpecialistProfileVersionID: "v", TrustRequirement: "reviewed", AccessMode: "cite_required"}
		return e.svc.CreateKnowledgeBinding(ctx, e.owner, in)
	}
	content := knowledgeFixtureInput().Content

	items := turn(own, "turn-1")
	kept := register(own, "lease-1")
	handbook := file(own, content, 0)
	if _, err := binding(own, handbook.Source); err != nil {
		t.Fatal(err)
	}
	bound, err := binding(own, handbook.Source) // as it is stored
	if err != nil {
		t.Fatal(err)
	}
	names := []string{e.project.ProjectID, "team-renamed", "team-again", "team-renamed"} // back to one it had, too
	for i, name := range names[1:] {
		if done, code := e.renameSpace(t, e.owner, spaceScope(at(names[i])), name, true); code != 200 || !done.Executed {
			t.Fatalf("rename to %s = %d %+v", name, code, done)
		}
		for event, reason := range map[string]string{"turn-1": "duplicate_event", "turn-later-" + ID(): "duplicate_claim"} {
			for j, it := range turn(at(name), event) {
				if it.Status != "merged" || it.Reason != reason || reason == "duplicate_claim" && it.CandidateID != items[j].CandidateID {
					t.Fatalf("%s in %s: claim %d = %+v, before %+v", event, name, j, it, items[j])
				}
			}
		}
		if again := register(at(name), "lease-1"); again != kept {
			t.Fatalf("the same request in %s stored %s, before %s", name, again, kept)
		}
		again := file(at(name), content, 0)
		if !again.Duplicate || again.Source.Revision != handbook.Source.Revision || len(again.Chunks) != len(handbook.Chunks) {
			t.Fatalf("the same file in %s = %+v", name, again.Source)
		}
		anchor, err := e.admin.Get(testCtx, "sources", again.Source.Scope, knowledgeAnchorID(again.Source.ID)) // the wiki finds it so
		if err != nil || anchor.SourceRef != "synthetic/knowledge/"+again.Source.ID || again.Document.ID != knowledgeDocumentID(again.Source.ID, again.Source.Knowledge.SourceVersion) {
			t.Fatalf("the file's source in %s = %+v %v", name, anchor, err)
		}
		if b, err := binding(at(name), again.Source); err != nil || !b.CreatedAt.Equal(bound.CreatedAt) {
			t.Fatalf("the same binding in %s = %s %v", name, b.ID, err)
		}
	}
	here := at("team-renamed")
	if next := file(here, content+"\n\nA new line.", handbook.Source.Revision); next.Duplicate || len(next.Source.Knowledge.DocumentIDs) != 2 {
		t.Fatalf("a new version of the file = %+v", next.Source.Knowledge)
	}

	// Another space under each of the old names.
	for _, name := range []string{e.project.ProjectID, "team-again"} {
		e.grant(t, spaceScope(at(name)), "team:owner", roleHuman, e.owner, "*", AsUserAction+"*")
		for _, it := range turn(at(name), "turn-1") {
			if it.Status != "candidate" && it.Status != "accepted" {
				t.Fatalf("the same turn in the new %s = %+v", name, it)
			}
		}
		if id := register(at(name), "lease-1"); id == kept {
			t.Fatalf("the new %s got the other space's source", name)
		}
		if got := file(at(name), content, 0); got.Duplicate {
			t.Fatalf("the new %s has the file already: %+v", name, got.Source)
		}
	}
}

// The same file goes into a renamed space without a second copy, and a copy of the space under the old name is whole.
func TestPostgresSpaceImportAndCopyAfterARename(t *testing.T) {
	e := newInstalledScopeEnv(t)
	from := Scope{WorkspaceID: e.project.WorkspaceID, ProjectID: "from"}
	e.grant(t, from, "team:owner", roleHuman, e.owner, "*", AsUserAction+"*")
	texts := []string{"The owner keeps the quokka budget in euros", "The quokka build needs the long timeout", "The quokka board meets on Mondays"}
	for _, text := range texts {
		e.remember(t, e.owner, e.owner, ownersScope(from), text)
	}
	bundle, _ := e.exportSpace(t, e.owner, from, SpaceExportInput{Include: []string{colMemories}})
	in := SpaceImportInput{Bundle: bundle, ImportAs: "approved"}
	if job := e.spaceJob(t, e.owner, "POST", spacePath(e.project, "/import"), in); job.Report.Approved != len(texts) {
		t.Fatalf("import = %+v", job.Report)
	}
	before := e.levelRows(t, colMemories, e.project)
	renamed := Scope{WorkspaceID: e.project.WorkspaceID, ProjectID: "team-renamed"}
	if done, code := e.renameSpace(t, e.owner, e.project, renamed.ProjectID, true); code != 200 || !done.Executed {
		t.Fatalf("rename = %d %+v", code, done)
	}
	if job := e.spaceJob(t, e.owner, "POST", spacePath(renamed, "/import"), in); job.Report.Merged != len(texts) || job.Report.Imported != 0 {
		t.Fatalf("the same import after the rename = %+v", job.Report)
	}
	job := e.spaceJob(t, e.owner, "POST", spacePath(renamed, "/clone"), SpaceCloneInput{Target: e.project, Include: []string{colMemories}, ImportAs: "approved"})
	if job.Report.Approved != len(texts) || job.Report.Rejected != 0 {
		t.Fatalf("copy to the old name = %+v", job.Report)
	}
	if got := e.levelRows(t, colMemories, e.project); !sameLevels(got, before) {
		t.Fatalf("the copy holds %v, want %v", got, before)
	}
	if again := e.spaceJob(t, e.owner, "POST", spacePath(e.project, "/import"), in); again.Report.Merged != len(texts) || again.Report.Imported != 0 {
		t.Fatalf("the same import into the copy = %+v", again.Report)
	}
}

// A deleted space leaves its name when the row that says who deleted it is gone. Its decision counts, which nothing
// removes, do not hold the name, and the space that takes it does not go on with them.
func TestPostgresSpaceTakesTheNameOfADeletedOne(t *testing.T) {
	e := newInstalledScopeEnv(t)
	gone := Scope{WorkspaceID: e.project.WorkspaceID, ProjectID: "gone"}
	e.grant(t, gone, "team:owner", roleHuman, e.owner, "*", AsUserAction+"*")
	e.remember(t, e.owner, e.owner, gone, "The team quokka board lives in the shared wiki")
	e.remember(t, e.owner, e.owner, e.project, "The team quokka board lives in the shared wiki")
	e.want(t, 200, e.owner, "DELETE", spacePath(gone, "?confirm="+gone.ProjectID), nil)
	counts := func(space Scope) (n int64) {
		t.Helper()
		if err := e.admin.pool.QueryRow(testCtx, `SELECT COALESCE(sum(count),0) FROM arkism.decision_daily_counts WHERE workspace_id=$1 AND project_id=$2`, space.WorkspaceID, space.ProjectID).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	own := counts(e.project)
	if counts(gone) == 0 || own == 0 {
		t.Fatal("nothing was counted")
	}
	if code := e.refusedRename(t, gone.ProjectID, true); code != "handle_taken" {
		t.Fatalf("rename while the deletion is on record = %s", code)
	}
	// What the audit retention does one day.
	if _, err := e.admin.q().Exec(testCtx, `DELETE FROM memory_records WHERE collection='audit_events' AND project_id=$1`, gone.ProjectID); err != nil {
		t.Fatal(err)
	}
	if done, code := e.renameSpace(t, e.owner, e.project, gone.ProjectID, true); code != 200 || !done.Executed {
		t.Fatalf("rename to the free name = %d %+v", code, done)
	}
	if got := counts(gone); got != own {
		t.Fatalf("the space counts %d decisions, before %d", got, own)
	}
}

// A copy from or to a space, an export and an import hold off its deletion and the clearing of its memories, also for
// a person who cannot see the space the copy comes from.
func TestPostgresSpaceDeleteWaitsForAnImportOrACopy(t *testing.T) {
	e := newInstalledScopeEnv(t)
	other := Scope{WorkspaceID: e.project.WorkspaceID, ProjectID: "other"}
	for _, r := range []Record{{Scope: e.project, Kind: spaceJobImport, SpaceJob: &SpaceJob{Kind: spaceJobImport}},
		{Scope: e.project, Kind: spaceJobExport, SpaceJob: &SpaceJob{Kind: spaceJobExport}}, {Scope: other, Kind: spaceJobClone, SpaceJob: &SpaceJob{Kind: spaceJobClone, Target: &e.project}}} {
		e.remember(t, e.owner, e.owner, e.project, "The team quokka board lives in the shared wiki")
		r.ID, r.Status, r.Revision, r.CreatedAt, r.UpdatedAt, r.SpaceJob.State = "spj_"+ID(), JobStatusDone, 1, time.Now().UTC(), time.Now().UTC(), "queued"
		if err := e.admin.Insert(testCtx, colJobs, r); err != nil {
			t.Fatal(err)
		}
		for _, rest := range []string{"?confirm=", "/memories?confirm="} {
			if code, detail := e.refusal(t, e.owner, "DELETE", spacePath(e.project, rest+e.project.ProjectID), ""); code != 409 {
				t.Fatalf("DELETE %s during %s = %d %s", rest, r.Kind, code, detail)
			}
		}
		if len(e.levelRows(t, colMemories, e.project)) != 1 {
			t.Fatal("a refused deletion took the memories")
		}
		if _, err := e.admin.q().Exec(testCtx, `UPDATE memory_records SET updated_at=$2 WHERE collection='jobs' AND id=$1`, r.ID, r.UpdatedAt.Add(-spaceJobTimeout-2*time.Minute)); err != nil {
			t.Fatal(err)
		}
		e.want(t, 200, e.owner, "DELETE", spacePath(e.project, "?confirm="+e.project.ProjectID), nil)
	}
	// Whoever may not write in a space is not told what runs there.
	if _, err := e.app.spaceCopying(ContextWithPostgresToken(testCtx, e.owner), other); !errors.Is(err, ErrDenied) {
		t.Fatalf("asked about another space: %v", err)
	}
}
