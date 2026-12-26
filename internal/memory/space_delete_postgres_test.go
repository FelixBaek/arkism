//go:build linux || windows

package memory

import (
	"errors"
	"testing"
	"time"
)

// finishWithLease ends a job the way an older server left an upload: done, with its lease still running.
func finishWithLease(t *testing.T, p *Postgres, job Record) {
	t.Helper()
	job, err := p.Get(testCtx, colJobs, job.Scope, job.ID)
	if err != nil {
		t.Fatal(err)
	}
	job.Status, job.Revision = JobStatusDone, job.Revision+1
	if err := p.Replace(testCtx, colJobs, job, job.Revision-1); err != nil {
		t.Fatal(err)
	}
}

// Deleting a space empties every table of it (records of every sub-scope,
// graph, traces), gives back its share of a stored file another space still
// uses, and leaves the other space alone.
func TestPostgresSpaceDeleteRemovesEveryRow(t *testing.T) {
	f, _ := wikiFixture(t, wikiPrintAnswers()...)
	p := isolatedPostgres(t)
	f.svc.Repo = p
	mem := f.activeMemory("prefer tabs over spaces", "style")
	src := wikiSource(t, f, "print", wikiPrintSource)
	wikiBuild(t, f, src)
	other := Record{ID: "keep-b", Scope: scopeB, Kind: "decision", Status: statusActive, Revision: 1, Text: "other space", CreatedAt: time.Now().UTC()}
	if err := p.Insert(testCtx, colMemories, other); err != nil {
		t.Fatal(err)
	}
	if _, err := p.q().Exec(testCtx, `INSERT INTO entities (organization_id,project_id,kind,external_id) VALUES ($1,$2,'note','a'),($1,$2,'note','b'),($1,$3,'note','c')`, scopeA.WorkspaceID, scopeA.ProjectID, scopeB.ProjectID); err != nil {
		t.Fatal(err)
	}
	if _, err := p.q().Exec(testCtx, `INSERT INTO relations (organization_id,project_id,source_kind,source_id,target_kind,target_id,relation_kind) VALUES ($1,$2,'note','a','note','b','cites')`, scopeA.WorkspaceID, scopeA.ProjectID); err != nil {
		t.Fatal(err)
	}
	store := blobStore{dir: blobTestDir(t)}
	digest := ""
	if err := store.locked(testCtx, func(b *lockedBlobs) error {
		a := attachTestArtifact(t, b, p, artifactSource(t, p, scopeA), `{"shared":true}`)
		attachTestArtifact(t, b, p, artifactSource(t, p, scopeB), `{"shared":true}`)
		digest = a.Artifact.Digest
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// A running job blocks the delete and nothing changes.
	lease := Record{ID: "busy", Scope: scopeA, Kind: "embedding", Status: JobStatusRunning, Revision: 1, CreatedAt: time.Now().UTC(), LeaseUntil: time.Now().Add(time.Minute)}
	if err := p.Insert(testCtx, colJobs, lease); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.DeleteSpace(testCtx, f.human, scopeA, scopeA.ProjectID); !errors.Is(err, ErrConflict) {
		t.Fatalf("delete under a running job: %v", err)
	}
	if _, err := p.Get(testCtx, colMemories, scopeA, mem.ID); err != nil {
		t.Fatalf("a refused delete removed a memory: %v", err)
	}
	finishWithLease(t, p, lease)

	report, err := f.svc.DeleteSpace(testCtx, f.human, scopeA, scopeA.ProjectID)
	if err != nil || report.Attachments < 1 || report.Deleted[colMemories] < 1 || report.Deleted[colWikiPages] < 1 || report.Deleted["entities"] < 2 || report.Deleted["relations"] < 1 {
		t.Fatalf("delete %+v %v", report, err)
	}
	var left int
	if err = p.q().QueryRow(testCtx, `SELECT count(*) FROM memory_records WHERE workspace_id=$1 AND project_id=$2 AND collection<>'audit_events'`, scopeA.WorkspaceID, scopeA.ProjectID).Scan(&left); err != nil || left != 0 {
		t.Fatalf("rows left in the deleted space: %d %v", left, err)
	}
	if err = p.q().QueryRow(testCtx, `SELECT (SELECT count(*) FROM entities WHERE project_id=$1)+(SELECT count(*) FROM relations WHERE project_id=$1)`, scopeA.ProjectID).Scan(&left); err != nil || left != 0 {
		t.Fatalf("graph left in the deleted space: %d %v", left, err)
	}
	if n, err := p.BlobReferences(testCtx, digest); err != nil || n != 1 {
		t.Fatalf("stored file references after delete: %d %v", n, err)
	}
	if _, err = p.Get(testCtx, colMemories, scopeB, other.ID); err != nil {
		t.Fatalf("the other space lost a memory: %v", err)
	}
	if err = p.q().QueryRow(testCtx, `SELECT count(*) FROM entities WHERE project_id=$1 AND external_id='c'`, scopeB.ProjectID).Scan(&left); err != nil || left != 1 {
		t.Fatalf("the other space lost its graph: %d %v", left, err)
	}
}

// A space can go as soon as its last upload was read, or failed to be read.
func TestPostgresSpaceDeleteRightAfterAnUpload(t *testing.T) {
	f, _ := wikiFixture(t, extractAnswer(extractRuleClaim))
	p := isolatedPostgres(t)
	f.svc.Repo = p
	read := extractUpload(t, f, "선택 상태에는 주황 강조선을 쓰지 않는다.")
	unread, err := f.svc.ExtractFileMemories(testCtx, f.human, FileMemoriesInput{Scope: scopeA, Filename: "notes.txt", ContentBase64: "7J2Y6rKs"})
	if !errors.Is(err, ErrUnavailable) {
		t.Fatalf("upload without a model = %+v %v", unread, err)
	}
	for id, status := range map[string]string{read.JobID: JobStatusDone, unread.JobID: JobStatusFailed} {
		job, err := p.Get(testCtx, colJobs, scopeA, id)
		if err != nil || job.Status != status || job.LeaseToken != "" || !job.LeaseUntil.IsZero() {
			t.Fatalf("job = %s, lease %q until %s, %v; want %s without a lease", job.Status, job.LeaseToken, job.LeaseUntil, err, status)
		}
	}
	if report, err := f.svc.DeleteSpace(testCtx, f.human, scopeA, scopeA.ProjectID); err != nil || report.Deleted[colJobs] < 2 {
		t.Fatalf("delete %+v %v", report, err)
	}
}

// Accepting a proposal to delete the space counts once, as the proposal. The proposal and its audit row go with the
// space, the count stays; a delete that is refused leaves the proposal open and counts nothing.
func TestPostgresAcceptedSpaceDeleteIsCounted(t *testing.T) {
	f := newFixture(t)
	p := isolatedPostgres(t)
	f.svc.Repo = p
	f.activeMemory("prefer tabs over spaces", "style")
	proposal, err := f.svc.ProposeMaintenance(testCtx, f.agent, changeInput(ChangeRequest{Action: "space_delete"}))
	if err != nil {
		t.Fatal(err)
	}
	accepted := func() (n int64) {
		t.Helper()
		counts, err := p.DecisionDailyCounts(testCtx, scopeA, time.Now().UTC().AddDate(0, 0, -1))
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range counts {
			switch {
			case c.Kind == "decision:dreaming_accept" && c.ReasonCode == "space_delete":
				n += c.Count
			case c.Kind == "decision:memory_deleted" || c.Kind == "decision:dreaming_accept":
				t.Fatalf("the same act is counted again: %+v", c)
			}
		}
		return n
	}
	accept := func() (Record, error) {
		return f.svc.DecideMaintenance(testCtx, f.human, proposal.ID, MaintenanceDecision{Scope: scopeA, ExpectedRevision: 1, Decision: "accept", Confirm: scopeA.ProjectID})
	}
	lease := Record{ID: "busy", Scope: scopeA, Kind: "embedding", Status: JobStatusRunning, Revision: 1, CreatedAt: time.Now().UTC(), LeaseUntil: time.Now().Add(time.Minute)}
	if err = p.Insert(testCtx, colJobs, lease); err != nil {
		t.Fatal(err)
	}
	if _, err = accept(); !errors.Is(err, ErrConflict) {
		t.Fatalf("accepted under a running job: %v", err)
	}
	if open, err := p.Get(testCtx, colMaintenance, scopeA, proposal.ID); err != nil || open.Status != maintenanceOpen || accepted() != 0 {
		t.Fatalf("a refused delete closed the proposal: %s %v", open.Status, err)
	}
	if _, err = p.q().Exec(testCtx, `UPDATE memory_records SET lease_until=NULL WHERE collection=$1 AND id=$2`, colJobs, lease.ID); err != nil {
		t.Fatal(err)
	}
	if done, err := accept(); err != nil || done.Status != "accepted" || done.Maintenance.DecidedAt == nil {
		t.Fatalf("accept %+v %v", done, err)
	}
	if n := accepted(); n != 1 {
		t.Fatal("counted", n)
	}
	if _, err = accept(); !errors.Is(err, ErrNotFound) || accepted() != 1 {
		t.Fatal("a second answer", err)
	}
}

// Clearing memories by kind removes that kind, its causal links and its
// queued embedding jobs, and keeps the rest of the space.
func TestPostgresSpaceClearMemories(t *testing.T) {
	f := newFixture(t)
	p := isolatedPostgres(t)
	f.svc.Repo = p
	put := func(col string, r Record) {
		r.Scope, r.Revision, r.CreatedAt = scopeA, 1, time.Now().UTC()
		if err := p.Insert(testCtx, col, r); err != nil {
			t.Fatal(err)
		}
	}
	put(colMemories, Record{ID: "lesson-1", Kind: "lesson", Status: statusActive, Text: "retry once"})
	put(colMemories, Record{ID: "decision-1", Kind: "decision", Status: statusActive, Text: "use tabs"})
	put(colMemories, Record{ID: "decision-2", Kind: "decision", Status: "rejected", Text: "use both"})
	put(colObservations, Record{ID: "obs-1", Kind: "observation", Status: statusActive, Text: "likes tabs"})
	put(colMentalModels, Record{ID: "model-1", Kind: "mental_model", Status: statusActive, Text: "style"})
	put(colJobs, Record{ID: "embed-1", Kind: "embedding", Status: JobStatusPending, Target: &Ref{Collection: colMemories, ID: "lesson-1"}})
	one, err := f.svc.ClearSpaceMemories(testCtx, f.human, scopeA, scopeA.ProjectID, "lesson")
	if err != nil || one.Deleted[colMemories] != 1 || one.Deleted[colJobs] != 1 {
		t.Fatalf("clear lesson %+v %v", one, err)
	}
	if _, err = p.Get(testCtx, colMemories, scopeA, "decision-1"); err != nil {
		t.Fatalf("clear by kind removed another kind: %v", err)
	}
	all, err := f.svc.ClearSpaceMemories(testCtx, f.human, scopeA, scopeA.ProjectID, "")
	if err != nil || all.Deleted[colMemories] != 2 || all.Deleted[colObservations] != 1 {
		t.Fatalf("clear all %+v %v", all, err)
	}
	// One count for each memory that was in use; decision-2 had been deleted before.
	counts, err := p.DecisionDailyCounts(testCtx, scopeA, time.Now().UTC().AddDate(0, 0, -1))
	if err != nil || len(counts) != 1 || counts[0].Kind != decisionKindPrefix+"memory_deleted" || counts[0].ReasonCode != "cleared" || counts[0].Count != 2 {
		t.Fatalf("counted %+v %v", counts, err)
	}
	if _, err = p.Get(testCtx, colMentalModels, scopeA, "model-1"); err != nil {
		t.Fatalf("clear removed a mental model: %v", err)
	}
}
