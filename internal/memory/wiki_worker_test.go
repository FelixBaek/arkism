//go:build linux || windows

package memory

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"testing"
	"time"
)

// WaitingWikiJobs is the fake of the worker's look across spaces.
func (f *fakeRepo) WaitingWikiJobs(_ context.Context, now time.Time, limit int) ([]Record, error) {
	out := []Record{}
	for _, r := range f.rows(colJobs) {
		if r.Kind == wikiJobKind && (r.Status == JobStatusPending || r.Status == JobStatusRetry) && (r.RunAt == nil || !r.RunAt.After(now)) && len(out) < limit {
			out = append(out, r)
		}
	}
	slices.SortFunc(out, func(a, b Record) int { return cmp.Or(a.UpdatedAt.Compare(b.UpdatedAt), cmp.Compare(a.ID, b.ID)) })
	return out, nil
}

func queueWikiBuild(t *testing.T, f *fixture, scope Scope, query string) WikiJobView {
	t.Helper()
	got, err := f.svc.BuildWikiFromMemories(testCtx, f.human, WikiMemoryBuildInput{Scope: scope, Query: query})
	if err != nil || got.Job == nil || got.Job.Status != JobStatusPending {
		t.Fatalf("queue: %+v %v", got, err)
	}
	return *got.Job
}

func wikiJobRow(t *testing.T, f *fixture, job WikiJobView, scope Scope) Record {
	t.Helper()
	r, err := f.repo.Get(testCtx, colJobs, scope, job.ID)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// A person asked for wiki pages and nothing ever wrote them: the job stayed pending until
// somebody called its run route.
func TestWorkerRunsAWaitingWikiBuild(t *testing.T) {
	f, llm := wikiMemoryFixture(t)
	m := f.activeMemory("Bleed is the 3 mm edge outside the trim", "bleed")
	llm.answers = wikiMemoryAnswers(m.ID)
	job := queueWikiBuild(t, f, m.Scope, "bleed")

	if err := f.svc.RunWaitingWikiJob(testCtx, f.work); err != nil {
		t.Fatal(err)
	}
	if r := wikiJobRow(t, f, job, m.Scope); r.Status != JobStatusDone || r.Attempts != 1 {
		t.Fatalf("the build did not run: %s, attempts %d", r.Status, r.Attempts)
	}
	page, err := f.svc.GetWikiPage(testCtx, f.human, m.Scope, wikiPageID(m.Scope, "bleed"))
	if err != nil || page.ReviewState != "draft" {
		t.Fatalf("no draft for a person: %+v %v", page, err)
	}
	if err = f.svc.RunWaitingWikiJob(testCtx, f.work); !errors.Is(err, ErrNotFound) || len(llm.prompts) != 2 {
		t.Fatalf("a finished build ran again: %v, %d model calls", err, len(llm.prompts))
	}
}

func TestWorkerRetriesAWikiBuildAfterAWait(t *testing.T) {
	f, llm := wikiMemoryFixture(t) // no answers: the model is down
	m := f.activeMemory("Bleed is the 3 mm edge outside the trim", "bleed")
	job := queueWikiBuild(t, f, m.Scope, "bleed")
	due := func() {
		r := wikiJobRow(t, f, job, m.Scope)
		past := time.Now().Add(-time.Second)
		r.RunAt = &past
		f.repo.store[colJobs][recKey(r.Scope, r.ID)] = r
	}
	for attempt := 1; attempt <= wikiMaxAttempts; attempt++ {
		if err := f.svc.RunWaitingWikiJob(testCtx, f.work); err != nil {
			t.Fatal(err)
		}
		r := wikiJobRow(t, f, job, m.Scope)
		if attempt == wikiMaxAttempts {
			if r.Status != JobStatusFailed || wikiJobOf(r).Error == "" {
				t.Fatalf("the last attempt must end the build with a reason: %s %+v", r.Status, wikiJobOf(r))
			}
			break
		}
		if wait := time.Until(*r.RunAt); r.Status != JobStatusPending || r.Attempts != attempt || wait < time.Minute {
			t.Fatalf("attempt %d: %s, attempts %d, next in %s", attempt, r.Status, r.Attempts, wait)
		}
		calls := len(llm.prompts)
		if err := f.svc.RunWaitingWikiJob(testCtx, f.work); !errors.Is(err, ErrNotFound) || len(llm.prompts) != calls {
			t.Fatalf("a build tried again without a wait: %v", err)
		}
		due()
	}
}

// projectDeny refuses one account everything in one project.
type projectDeny struct {
	Authorizer
	token, project string
}

func (a projectDeny) Authorize(ctx context.Context, token string, req Authorization) (Decision, error) {
	if token == a.token && req.Scope.ProjectID == a.project {
		return Decision{}, ErrDenied
	}
	return a.Authorizer.Authorize(ctx, token, req)
}

// A space the worker may not write in keeps its build for a person, and holds up no other space.
func TestWorkerLeavesAWikiBuildItMayNotRun(t *testing.T) {
	f, llm := wikiMemoryFixture(t)
	other := scopeA
	other.ProjectID = "project-other"
	first := f.activeMemoryIn(other, "Trim is where the sheet is cut", "trim")
	denied := queueWikiBuild(t, f, other, "trim")
	m := f.activeMemory("Bleed is the 3 mm edge outside the trim", "bleed")
	llm.answers = wikiMemoryAnswers(m.ID)
	allowed := queueWikiBuild(t, f, m.Scope, "bleed")
	f.svc.Auth = projectDeny{Authorizer: f.auth, token: f.work, project: other.ProjectID}

	if err := f.svc.RunWaitingWikiJob(testCtx, f.work); err != nil {
		t.Fatal(err)
	}
	if r := wikiJobRow(t, f, allowed, m.Scope); r.Status != JobStatusDone {
		t.Fatalf("the other space's build waited behind the refused one: %s", r.Status)
	}
	r := wikiJobRow(t, f, denied, other)
	if r.Status != JobStatusPending || r.Attempts != 0 || r.RunAt == nil || time.Until(*r.RunAt) < 50*time.Minute {
		t.Fatalf("refused build: %s, attempts %d, next %v", r.Status, r.Attempts, r.RunAt)
	}
	if err := f.svc.RunWaitingWikiJob(testCtx, f.work); !errors.Is(err, ErrNotFound) {
		t.Fatalf("the refused build is asked again at once: %v", err)
	}
	llm.answers = append(llm.answers, wikiMemoryAnswers(first.ID)...)
	if got, err := f.svc.RunWikiJob(testCtx, f.human, other, denied.ID); err != nil || got.Status != JobStatusDone {
		t.Fatalf("a person can still run it: %+v %v", got, err)
	}
}

func TestWikiBuildWithoutAModelIsRefusedAndKept(t *testing.T) {
	f, llm := wikiMemoryFixture(t)
	src := wikiSource(t, f, "print", wikiPrintSource)
	m := f.activeMemory("Bleed is the 3 mm edge outside the trim", "bleed")
	job := queueWikiBuild(t, f, m.Scope, "bleed")
	f.svc.Wiki = nil
	if _, err := f.svc.CreateWikiJob(testCtx, f.human, WikiJobInput{Scope: src.Scope, KnowledgeSourceID: src.ID}); !errors.Is(err, ErrModelNotConfigured) {
		t.Fatalf("a build nothing can run was queued: %v", err)
	}
	if err := f.svc.RunWaitingWikiJob(testCtx, f.work); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	if _, err := f.svc.RunWikiJob(testCtx, f.human, m.Scope, job.ID); !errors.Is(err, ErrModelNotConfigured) {
		t.Fatalf("a person's run must say that there is no model: %v", err)
	}
	if r := wikiJobRow(t, f, job, m.Scope); r.Status != JobStatusPending || r.Attempts != 0 || len(llm.prompts) != 0 {
		t.Fatalf("an earlier build must wait for a model: %s, attempts %d", r.Status, r.Attempts)
	}
}

type deadlineWikiLLM struct {
	*fakeWikiLLM
	until time.Time
}

func (l *deadlineWikiLLM) Complete(ctx context.Context, system, user string, n int) (string, ProviderUsage, error) {
	l.until, _ = ctx.Deadline()
	return l.fakeWikiLLM.Complete(ctx, system, user, n)
}

// The model may take longer than the lease: the run has to end first, or the lease sweep hands
// the same build to a second run.
func TestWikiBuildEndsBeforeItsLease(t *testing.T) {
	f, llm := wikiMemoryFixture(t)
	m := f.activeMemory("Bleed is the 3 mm edge outside the trim", "bleed")
	llm.answers = wikiMemoryAnswers(m.ID)
	slow := &deadlineWikiLLM{fakeWikiLLM: llm}
	f.svc.Wiki = slow
	job := queueWikiBuild(t, f, m.Scope, "bleed")
	if _, err := f.svc.RunWikiJob(testCtx, f.work, m.Scope, job.ID); err != nil {
		t.Fatal(err)
	}
	if left := time.Until(slow.until); slow.until.IsZero() || left >= wikiJobLease {
		t.Fatalf("model calls may run for %s of a %s lease", left, wikiJobLease)
	}
}

type hangingWikiLLM struct {
	*fakeWikiLLM
	called func()
}

func (l *hangingWikiLLM) Complete(ctx context.Context, _, _ string, _ int) (string, ProviderUsage, error) {
	l.called()
	<-ctx.Done()
	return "", ProviderUsage{}, ErrUnavailable
}

// Restarting the worker in the middle of a build must not spend one of its three attempts.
func TestWikiBuildCutShortByARestartKeepsItsAttempts(t *testing.T) {
	f, llm := wikiMemoryFixture(t)
	m := f.activeMemory("Bleed is the 3 mm edge outside the trim", "bleed")
	job := queueWikiBuild(t, f, m.Scope, "bleed")
	ctx, stop := context.WithCancel(testCtx)
	f.svc.Wiki = &hangingWikiLLM{fakeWikiLLM: llm, called: stop}
	if err := f.svc.RunWaitingWikiJob(ctx, f.work); err != nil {
		t.Fatal(err)
	}
	if r := wikiJobRow(t, f, job, m.Scope); r.Status != JobStatusPending || r.Attempts != 0 || r.RunAt != nil || r.LeaseToken != "" {
		t.Fatalf("after the restart: %s, attempts %d, next %v", r.Status, r.Attempts, r.RunAt)
	}
	f.svc.Wiki, llm.answers = llm, wikiMemoryAnswers(m.ID)
	if err := f.svc.RunWaitingWikiJob(testCtx, f.work); err != nil {
		t.Fatal(err)
	}
	if r := wikiJobRow(t, f, job, m.Scope); r.Status != JobStatusDone || wikiJobOf(r).Error != "" {
		t.Fatalf("the build did not go on: %s %+v", r.Status, wikiJobOf(r))
	}
}

func TestWaitingWikiJobsAreDueOnesOfEverySpace(t *testing.T) {
	p := isolatedPostgres(t)
	now := time.Now().UTC().Truncate(time.Millisecond)
	past, future := now.Add(-time.Minute), now.Add(time.Hour)
	insert := func(id, kind, status string, scope Scope, at *time.Time, created time.Time) {
		r := Record{ID: id, Kind: kind, Status: status, Scope: scope, Revision: 1, RunAt: at, CreatedAt: created, UpdatedAt: created}
		if kind == wikiJobKind {
			r.Wiki = &WikiRecord{Job: &WikiJob{RequestedBy: "person", Memory: &WikiMemoryRequest{Query: id}}}
		}
		if err := p.Insert(testCtx, colJobs, r); err != nil {
			t.Fatal(err)
		}
	}
	other := Scope{WorkspaceID: scopeA.WorkspaceID, ProjectID: scopeA.ProjectID, UserID: "somebody-else"}
	insert("newer", wikiJobKind, JobStatusPending, scopeA, nil, now)
	insert("older", wikiJobKind, JobStatusPending, other, &past, now.Add(-time.Hour))
	insert("later", wikiJobKind, JobStatusPending, scopeA, &future, now.Add(-2*time.Hour))
	insert("finished", wikiJobKind, JobStatusDone, scopeA, nil, now)
	insert("running", wikiJobKind, JobStatusRunning, scopeA, nil, now)
	insert("embedding", "embedding", JobStatusPending, scopeA, nil, now)
	rows, err := p.WaitingWikiJobs(testCtx, now, 10)
	if err != nil {
		t.Fatal(err)
	}
	ids := []string{}
	for _, r := range rows {
		ids = append(ids, r.ID)
	}
	if !slices.Equal(ids, []string{"older", "newer"}) {
		t.Fatalf("waiting builds: %v", ids)
	}
}
