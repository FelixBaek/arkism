package memory

import (
	"errors"
	"sync"
	"testing"
	"time"
)

// Racing capped reservations cannot pass the day's cap on Postgres: the scope's ledger
// lock makes counting and inserting one step even across processes.
func TestPostgresProviderCallReservationsHoldTheCap(t *testing.T) {
	p := isolatedPostgres(t)
	f := newFixture(t)
	f.svc.Repo = p
	c := callCap{prefix: "wiki_", limit: 5}
	var wg sync.WaitGroup
	errs := make([]error, 8)
	for i := range errs {
		wg.Go(func() {
			_, errs[i] = f.svc.reserveProviderCalls(testCtx, scopeA, "wiki_write", wikiProvider, "m", 2, c)
		})
	}
	wg.Wait()
	ok := 0
	for _, err := range errs {
		if err == nil {
			ok++
		} else if !errors.Is(err, ErrModelBudget) {
			t.Fatal(err)
		}
	}
	calls, err := f.svc.dailyModelCalls(testCtx, scopeA, "wiki_", time.Now())
	if err != nil || ok != 2 || calls != 4 {
		t.Fatalf("reserved %d batches, %d calls, %v", ok, calls, err)
	}
}

// Other calls, such as one per search, do not push the day's counted ones out of sight.
func TestPostgresCountsTheDaysCalls(t *testing.T) {
	p := isolatedPostgres(t)
	f := newFixture(t)
	f.svc.Repo = p
	now := time.Now().UTC()
	today := now.Truncate(24 * time.Hour)
	call := func(id, operation, status string, scope Scope, at time.Time) Record {
		return Record{ID: id, Scope: scope, Kind: providerUsageKind, Status: status, Revision: 1, CreatedAt: at, UpdatedAt: today.Add(time.Second),
			Cost: &ProviderCost{Operation: operation, Provider: wikiProvider, Model: "m", Requests: 1}}
	}
	search := call("search", "embedding_query", JobStatusDone, scopeA, now)
	search.UpdatedAt = now.Add(time.Second)
	insertPGRecords(t, p, colProviderUsage, search,
		call("done", "wiki_write", JobStatusDone, scopeA, today), call("failed", "wiki_file_vision", JobStatusFailed, scopeA, today),
		call("open", fileExtractOperation, JobStatusPending, scopeA, today),
		call("yesterday", "wiki_write", JobStatusDone, scopeA, today.Add(-time.Millisecond)),
		call("other space", "wiki_write", JobStatusDone, scopeB, today), call("other call", "wikipedia", JobStatusDone, scopeA, today))
	schemaExec(t, p, `INSERT INTO memory_records(collection,id,workspace_id,project_id,user_id,agent_id,revision,status,kind,updated_at,payload,doc)
SELECT collection,id||n,workspace_id,project_id,user_id,agent_id,revision,status,kind,updated_at,payload,doc FROM memory_records, generate_series(1,1000) n WHERE collection='provider_usage' AND id='search'`)
	if n, err := f.svc.dailyModelCalls(testCtx, scopeA, "wiki_", now); err != nil || n != 3 {
		t.Fatal(n, err)
	}
	if n, err := f.svc.dailyModelCalls(testCtx, scopeA, "embedding_query", now); err != nil || n != 1001 {
		t.Fatal("searches", n, err)
	}
}

func TestPostgresWaitingExtractBatchesListsOnlyWaitingBatches(t *testing.T) {
	p := isolatedPostgres(t)
	now := time.Now().UTC().Truncate(time.Millisecond)
	job := func(id, status string, batch *ExtractBatch) Record {
		return Record{ID: id, Scope: scopeA, Kind: fileExtractJobKind, Status: status, Revision: 1, CreatedAt: now, UpdatedAt: now,
			FileExtract: &FileExtractJob{Label: "doc", Batch: batch}}
	}
	b := &ExtractBatch{ID: "batch_1", SubmittedAt: now, Reserved: map[string]string{"c0": "row"}}
	insertPGRecords(t, p, colJobs, job("waiting", JobStatusRetry, b), job("plain", JobStatusRetry, nil), job("done", JobStatusDone, b))
	got, err := p.WaitingExtractBatches(testCtx, 10)
	if err != nil || len(got) != 1 || got[0].ID != "waiting" || got[0].FileExtract.Batch.Reserved["c0"] != "row" {
		t.Fatalf("%+v %v", got, err)
	}
}
