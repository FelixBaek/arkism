package memory

import (
	"testing"
	"time"
)

// embedJobFixture finishes every queued job so only the job a test inserts runs.
func embedJobFixture(t *testing.T) (*fixture, *Postgres) {
	t.Helper()
	p := isolatedPostgres(t)
	f := newFixture(t)
	f.svc.Repo = p
	return f, p
}

func settleQueuedJobs(t *testing.T, p *Postgres) {
	t.Helper()
	for _, j := range pgCollection(t, p, colJobs) {
		if j.Status == JobStatusDone {
			continue
		}
		j.Status = JobStatusDone
		j.Revision++
		if e := p.Replace(testCtx, colJobs, j, j.Revision-1); e != nil {
			t.Fatal(e)
		}
	}
}

func queueEmbedding(t *testing.T, p *Postgres, col string, r Record) Record {
	t.Helper()
	now := time.Now().UTC()
	job := Record{ID: ID(), Scope: r.Scope, Kind: "embedding", Status: JobStatusPending, Revision: 1, CreatedAt: now, UpdatedAt: now, Target: &Ref{Collection: col, ID: r.ID, Revision: r.Revision}}
	if e := p.Insert(testCtx, colJobs, job); e != nil {
		t.Fatal(e)
	}
	return job
}

// workJob runs the worker until job leaves the queue or rounds run out.
func workJob(t *testing.T, f *fixture, p *Postgres, job Record, rounds int) Record {
	t.Helper()
	for i := 0; i < rounds; i++ {
		makeDue(t, p, job.ID)
		_ = f.svc.WorkOnce(testCtx, f.work)
		got, e := p.Get(testCtx, colJobs, job.Scope, job.ID)
		if e != nil {
			t.Fatal(e)
		}
		if got.Status == JobStatusDone || got.Status == JobStatusFailed {
			return got
		}
	}
	got, _ := p.Get(testCtx, colJobs, job.Scope, job.ID)
	return got
}

// Every reflection on the server was unverified, so recall never serves it,
// yet its embedding job was denied as if a retry could help: all five
// attempts were spent and the job was left failed. It is settled at once.
func TestUnverifiedReflectionEmbeddingSettlesWithoutAttempts(t *testing.T) {
	f, p := embedJobFixture(t)
	src := f.source()
	now := time.Now().UTC()
	r := Record{ID: ID(), Scope: scopeA, Kind: "reflection", Status: statusActive, Revision: 1, CreatedAt: now, UpdatedAt: now, Sensitivity: "private",
		Sources: refs(src), Reflection: &Reflection{TaskType: "skill_run", Outcome: "failed", Lesson: "check the output path first", VerificationMethod: "runtime status",
			RunID: "run-1", EvaluationID: "evaluation-1", SecretChecked: true}}
	if e := p.Insert(testCtx, colReflections, r); e != nil {
		t.Fatal(e)
	}
	if embeddingEligible(colReflections, r) {
		t.Fatal("an unverified reflection is not embeddable")
	}
	settleQueuedJobs(t, p)
	job := queueEmbedding(t, p, colReflections, r)
	calls := len(f.emb.calls)
	got := workJob(t, f, p, job, maxJobAttempts+1)
	if got.Status != JobStatusDone || got.Attempts != 1 || len(f.emb.calls) != calls {
		t.Fatalf("reflection job: %s after %d attempts, %d embed calls", got.Status, got.Attempts, len(f.emb.calls)-calls)
	}
	// The reindex after a model change queues nothing for it either.
	if n, e := p.EnqueueReindex(testCtx, "another-space"); e != nil || pendingFor(t, p, r.ID) != 0 {
		t.Fatalf("reindex queued the reflection: %d %v", n, e)
	}
}

func pendingFor(t *testing.T, p *Postgres, id string) int {
	t.Helper()
	n := 0
	for _, j := range pgCollection(t, p, colJobs) {
		if j.Target != nil && j.Target.ID == id && j.Status != JobStatusDone && j.Status != JobStatusFailed {
			n++
		}
	}
	return n
}

func memoryWikiPage(t *testing.T, p *Postgres, scope Scope, memoryIDs []string, locked bool) Record {
	t.Helper()
	now := time.Now().UTC()
	body := &WikiBody{Title: "Deploys", Text: "Deploys go out on Thursday.", By: "person", At: now}
	r := Record{ID: "wiki-page-" + ID(), Scope: scope, Kind: "wiki_page", Status: statusActive, Revision: 2, CreatedAt: now, UpdatedAt: now, CreatedByType: roleHuman,
		Sensitivity: "private", Text: body.Text, Wiki: &WikiRecord{Page: &WikiPage{Slug: "deploys", Type: "concept", Locked: locked, ReviewState: "reviewed", Reviewed: body, MemoryIDs: memoryIDs}}}
	if e := p.Insert(testCtx, colWikiPages, r); e != nil {
		t.Fatal(e)
	}
	return r
}

// A wiki page built from approved memories has no source rows of its own. The
// transfer check was asked about an empty source list, refused it as invalid
// on every attempt, and the job failed. The memories' sources bound it now.
func TestMemoryWikiPageEmbedsThroughItsMemoriesSources(t *testing.T) {
	f, p := embedJobFixture(t)
	m := f.agentMemory(t, "Deploys go out on Thursday.")
	page := memoryWikiPage(t, p, m.Scope, []string{m.ID}, false)
	settleQueuedJobs(t, p)
	job := queueEmbedding(t, p, colWikiPages, page)
	got := workJob(t, f, p, job, maxJobAttempts+1)
	stored, e := p.Get(testCtx, colWikiPages, page.Scope, page.ID)
	if e != nil || got.Status != JobStatusDone || got.Attempts != 1 || stored.Embedding == nil || stored.Embedding.ContentHash != ContentHash(recordContent(stored)) {
		t.Fatalf("memory page job %s after %d attempts (%s), embedded %v", got.Status, got.Attempts, got.JobError, stored.Embedding != nil)
	}
}

// A locked sourceless page belongs to a person and is never sent to a model;
// its job settles instead of failing after every attempt.
func TestLockedSourcelessWikiPageIsNotEmbedded(t *testing.T) {
	f, p := embedJobFixture(t)
	page := memoryWikiPage(t, p, scopeA, nil, true)
	settleQueuedJobs(t, p)
	job := queueEmbedding(t, p, colWikiPages, page)
	calls := len(f.emb.calls)
	got := workJob(t, f, p, job, maxJobAttempts+1)
	stored, _ := p.Get(testCtx, colWikiPages, page.Scope, page.ID)
	if got.Status != JobStatusDone || got.Attempts != 1 || stored.Embedding != nil || len(f.emb.calls) != calls {
		t.Fatalf("locked page job %s after %d attempts, embedded %v", got.Status, got.Attempts, stored.Embedding != nil)
	}
}

// A failed attempt keeps its error code on the job, and the operation view
// shows it, so a job failed after its last attempt says why.
func TestEmbeddingJobKeepsLastErrorCode(t *testing.T) {
	f, p := embedJobFixture(t)
	src := f.create(f.agent, "sources", sourceInput(CreateInput{Scope: scopeA, Kind: conversationSourceKind, Text: "The release train leaves at noon."}))
	settleQueuedJobs(t, p)
	job := queueEmbedding(t, p, "sources", src)
	f.svc.Embedder = &failingEmbedder{inner: f.emb, n: maxJobAttempts + 1, err: ErrInvalid}
	got := workJob(t, f, p, job, maxJobAttempts+1)
	if got.Status != JobStatusFailed || got.JobError == "" {
		t.Fatalf("failed job: %s error %q", got.Status, got.JobError)
	}
	if v := viewOperation(got); v.Error != got.JobError {
		t.Fatalf("operation view error %q, job %q", v.Error, got.JobError)
	}
	f.svc.Embedder = f.emb
	requeueJob(&got, time.Now().UTC())
	got.Revision++
	if e := p.Replace(testCtx, colJobs, got, got.Revision-1); e != nil {
		t.Fatal(e)
	}
	if got = workJob(t, f, p, got, 2); got.Status != JobStatusDone || got.JobError != "" {
		t.Fatalf("retried job: %s error %q", got.Status, got.JobError)
	}
}
