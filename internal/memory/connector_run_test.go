//go:build linux || windows

package memory

import (
	"context"
	"errors"
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"
)

// scheduledConnector is a connected test connector whose schedule is on, a worker that may run it
// and a turn so short that every worker run takes exactly one step.
func scheduledConnector(t *testing.T) (*fixture, *fakeDocs) {
	t.Helper()
	f, docs := connectorFixture(t)
	f.svc.Repo, f.svc.ConnectorSchedule = scheduledRepo{f.repo}, true
	f.svc.connectorTimes = connectorTimes{turn: 1}
	f.auth.actors[f.work] = actor("worker-1", "service", true, allVerbs...)
	connectTestDocs(t, f)
	if _, err := f.svc.UpdateConnector(testCtx, f.human, "testdocs", ConnectorInput{Scope: scopeA, Enabled: ptr(true)}); err != nil {
		t.Fatal(err)
	}
	return f, docs
}

func storedConnector(t *testing.T, f *fixture) Connector {
	t.Helper()
	r, err := connectorDoc(testCtx, f.repo, scopeA, "testdocs")
	if err != nil {
		t.Fatal(err)
	}
	return *r.Connector
}

func connectorNow(t *testing.T, f *fixture) ConnectorView {
	t.Helper()
	v, err := f.svc.GetConnector(testCtx, f.human, scopeA, "testdocs")
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// syncDocs is the owner pressing sync.
func syncDocs(t *testing.T, f *fixture) ConnectorSyncResult {
	t.Helper()
	got, err := f.svc.SyncConnector(testCtx, f.human, "testdocs", ConnectorSyncInput{Scope: scopeA})
	if err != nil {
		t.Fatalf("sync %+v %v", got, err)
	}
	return got
}

// workerTurns gives the connector turns until it is no longer due and returns how many it took.
func workerTurns(t *testing.T, f *fixture) int {
	t.Helper()
	for n := 0; n < 50; n++ {
		ran, err := f.svc.RunConnectorSyncs(testCtx, f.work)
		if err != nil {
			t.Fatal(err)
		}
		if ran == 0 {
			return n
		}
	}
	t.Fatalf("still due after 50 turns: %+v", storedConnector(t, f))
	return 0
}

func putDocs(docs *fakeDocs, ids ...string) {
	for _, id := range ids {
		docs.put(id, "Doc "+id, "Note "+id+" says the team ships on Fridays.")
	}
}

// held waits for ch, but not for ever: a run that should not be there must fail its test, not hang it.
func held(ch <-chan struct{}) {
	select {
	case <-ch:
	case <-time.After(5 * time.Second):
	}
}

// waitForRun waits until no run holds the connector.
func waitForRun(t *testing.T, f *fixture) ConnectorView {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if v := connectorNow(t, f); !v.Running {
			return v
		}
	}
	t.Fatal("the run does not end")
	return ConnectorView{}
}

// A turn ends when its time is up, and the next one goes on from there: every page of the listing
// and every document is asked for once.
func TestConnectorWorkerTurnsGoOnWhereTheLastStopped(t *testing.T) {
	f, docs := scheduledConnector(t)
	docs.page = 2
	putDocs(docs, "a", "b", "c", "d", "e")
	for turn, want := range []struct{ waiting, items, imported int }{{2, 0, 0}, {4, 0, 0}, {5, 0, 0}, {4, 1, 1}, {3, 2, 2}} {
		if turn == 3 {
			docs.set(func() { docs.expire = "acc-1" }) // the access token runs out in the middle
		}
		if n, err := f.svc.RunConnectorSyncs(testCtx, f.work); n != 1 || err != nil {
			t.Fatalf("turn %d: %d %v", turn, n, err)
		}
		v := connectorNow(t, f)
		if v.Waiting != want.waiting || v.Items != want.items || v.Stats.Imported != want.imported || v.Running || v.NextSyncAt == nil || v.NextSyncAt.After(time.Now()) {
			t.Fatalf("after turn %d: %+v, want %+v", turn, v, want)
		}
	}
	if n := workerTurns(t, f); n != 3 {
		t.Fatalf("%d more turns", n)
	}
	lists, reads := docs.calls()
	// The document whose token ran out is asked for again with the new one.
	if !slices.Equal(lists, []string{"", "2", "4"}) || !slices.Equal(reads, []string{"a", "b", "c", "d", "e"}) {
		t.Fatalf("asked for lists %v and documents %v", lists, reads)
	}
	v := connectorNow(t, f)
	if v.Stats != (ConnectorStats{Imported: 5}) || v.Waiting != 0 || v.LastError != "" || time.Until(*v.NextSyncAt) < 30*time.Minute || len(f.repo.rows("memory_candidates")) != 5 {
		t.Fatalf("after the last turn %+v, candidates %d", v, len(f.repo.rows("memory_candidates")))
	}
	if len(docs.grants) != 2 {
		t.Fatalf("token requests %v", docs.grants)
	}
}

// A run that takes longer than its request goes on by itself: the answer and the connector say so,
// nobody else starts a second one, and what it did is stored on the way.
func TestConnectorRunGoesOnAfterItsRequest(t *testing.T) {
	f, docs := scheduledConnector(t)
	f.svc.connectorTimes.answer = 20 * time.Millisecond
	putDocs(docs, "a", "b", "c")
	hold := make(chan struct{})
	docs.set(func() { docs.onRead = func(string) { held(hold) } })
	got := syncDocs(t, f)
	if !got.Running || !got.More || got.Error != "" || got.Stats != (ConnectorStats{}) {
		t.Fatalf("answer %+v", got)
	}
	if again := syncDocs(t, f); !again.Running {
		t.Fatalf("second press %+v", again)
	}
	if _, err := f.svc.SyncConnector(testCtx, f.human, "testdocs", ConnectorSyncInput{Scope: scopeA, DryRun: true}); !errors.Is(err, errConnectorRunning) {
		t.Fatalf("dry run %v", err)
	}
	if code, status := errorResponse(errConnectorRunning); code != "connector_running" || status != http.StatusConflict {
		t.Fatalf("code %s %d", code, status)
	}
	if n, err := f.svc.RunConnectorSyncs(testCtx, f.work); n != 0 || err != nil {
		t.Fatalf("the worker joined in: %d %v", n, err)
	}
	close(hold)
	v := waitForRun(t, f)
	if _, reads := docs.calls(); v.Stats != (ConnectorStats{Imported: 3}) || !slices.Equal(reads, []string{"a", "b", "c"}) {
		t.Fatalf("after the run %+v, read %v", v, reads)
	}
	// The next run shows its own counts from its first step on, not those of the last one.
	putDocs(docs, "d")
	hold = make(chan struct{})
	syncDocs(t, f)
	for end := time.Now().Add(5 * time.Second); v.Waiting != 1 && time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		v = connectorNow(t, f)
	}
	if !v.Running || v.Waiting != 1 || v.Stats != (ConnectorStats{}) {
		t.Fatalf("during the next run %+v", v)
	}
	close(hold)
	if v = waitForRun(t, f); v.Stats != (ConnectorStats{Imported: 1}) || v.Items != 4 {
		t.Fatalf("after the next run %+v", v)
	}
	f.svc.connectorTimes.answer = 0 // long enough for a slow computer to finish a run without news
	if got = syncDocs(t, f); got.Running || got.Stats != (ConnectorStats{}) {
		t.Fatalf("last press %+v", got)
	}
}

// A run that dies holds its connector only until its lease runs out, and one that lost its lease
// stores nothing more.
func TestConnectorLeaseRunsOut(t *testing.T) {
	f, docs := scheduledConnector(t)
	putDocs(docs, "a")
	lease := func(until time.Time) {
		r, _ := connectorDoc(testCtx, f.repo, scopeA, "testdocs")
		r.LeaseToken, r.LeaseUntil = "someone else", until
		if err := f.repo.Replace(testCtx, colConnectors, r, r.Revision); err != nil {
			t.Error(err)
		}
	}
	lease(time.Now().Add(time.Minute))
	f.svc.connectorTimes.answer = 1
	if got := syncDocs(t, f); !got.Running || len(docs.lists) != 0 {
		t.Fatalf("a held connector %+v %v", got, docs.lists)
	}
	lease(time.Now().Add(-time.Second))
	f.svc.connectorTimes.answer = 0
	docs.set(func() { docs.onRead = func(string) { lease(time.Now().Add(time.Minute)) } })
	if got, err := f.svc.SyncConnector(testCtx, f.human, "testdocs", ConnectorSyncInput{Scope: scopeA}); !errors.Is(err, errConnectorRunning) {
		t.Fatalf("a run without its lease %+v %v", got, err)
	}
	if c := storedConnector(t, f); len(c.Items) != 0 || c.LastSyncAt != nil {
		t.Fatalf("stored without the lease %+v", c)
	}
}

// A long text is read to its end, some chunks at a time, and counts only then.
func TestConnectorReadsALongTextToItsEnd(t *testing.T) {
	f, docs := scheduledConnector(t)
	text := longText(5, 35)
	docs.put("long", "Handbook", text)
	turns := 0
	for ; turns < 5; turns++ {
		if n, err := f.svc.RunConnectorSyncs(testCtx, f.work); n != 1 || err != nil {
			t.Fatalf("turn %d: %d %v", turns, n, err)
		}
		v := connectorNow(t, f)
		if v.Stats.Imported != 0 || v.Waiting != 1 || len(f.repo.rows("memory_candidates")) != turns {
			t.Fatalf("after turn %d: %+v, candidates %d", turns, v, len(f.repo.rows("memory_candidates")))
		}
	}
	// Somebody else may not go on with the worker's job, but what it read stays read.
	if got := syncDocs(t, f); got.Stats != (ConnectorStats{Imported: 1}) || got.More {
		t.Fatalf("the owner's run %+v", got)
	}
	if n := len(f.repo.rows("memory_candidates")); n != 6 { // the title and the five parts
		t.Fatalf("candidates %d", n)
	}
	if _, reads := docs.calls(); len(reads) != 2 {
		t.Fatalf("read the document %d times", len(reads))
	}
	docs.put("long", "Handbook", text+"Part 5. "+strings.Repeat("Now on Mondays. ", 60))
	if got := syncDocs(t, f); got.Stats != (ConnectorStats{Updated: 1}) || len(f.repo.rows("memory_candidates")) != 7 {
		t.Fatalf("a changed long text %+v, candidates %d", got, len(f.repo.rows("memory_candidates")))
	}
}

// One document the service cannot give does not stop the others, and it is asked for again later.
func TestConnectorOneFailingItemDoesNotStopTheOthers(t *testing.T) {
	f, docs := scheduledConnector(t)
	f.svc.connectorTimes = connectorTimes{}
	putDocs(docs, "a", "b", "c")
	docs.fail = map[string]int{"b": http.StatusInternalServerError}
	got := syncDocs(t, f)
	if want := []ExtractSkip{{Locator: "Doc b", Reason: "connector_provider_error"}}; got.Stats != (ConnectorStats{Imported: 2, Skipped: 1}) || !slices.Equal(got.Skipped, want) || got.State != connectorConnected || got.Error != "" || got.More {
		t.Fatalf("sync %+v", got)
	}
	docs.calls()
	due := func() {
		r, _ := connectorDoc(testCtx, f.repo, scopeA, "testdocs")
		r.Connector.NextSyncAt = ptr(time.Now().Add(-time.Second))
		if err := f.repo.Replace(testCtx, colConnectors, r, r.Revision); err != nil {
			t.Fatal(err)
		}
	}
	due()
	if workerTurns(t, f); len(docs.reads) != 0 {
		t.Fatalf("asked again at once: %v", docs.reads)
	}
	if v := connectorNow(t, f); v.Stats.Skipped != 1 || len(v.Skipped) != 1 {
		t.Fatalf("the card forgets it: %+v", v)
	}
	docs.set(func() { docs.fail = nil })
	if got = syncDocs(t, f); got.Stats != (ConnectorStats{Imported: 1}) || len(got.Skipped) != 0 { // a person does not wait
		t.Fatalf("after it works again %+v", got)
	}
	if _, reads := docs.calls(); !slices.Equal(reads, []string{"b"}) {
		t.Fatalf("read %v", reads)
	}
}

// When new documents fail one after another the service is down: the run ends and says so, and
// later runs still come to every document.
func TestConnectorEndsWhenEverythingFails(t *testing.T) {
	f, docs := scheduledConnector(t)
	f.svc.connectorTimes = connectorTimes{}
	ids := []string{"a", "b", "c", "d", "e"}
	putDocs(docs, ids...)
	docs.fail = map[string]int{}
	for _, id := range ids {
		docs.fail[id] = http.StatusBadGateway
	}
	_, err := f.svc.SyncConnector(testCtx, f.human, "testdocs", ConnectorSyncInput{Scope: scopeA})
	v := connectorNow(t, f)
	if !errors.Is(err, errConnectorProvider) || v.State != connectorError || v.LastError != "connector_provider_error" || v.Waiting != 2 || len(docs.reads) != 3 || time.Until(*v.NextSyncAt) < 30*time.Minute {
		t.Fatalf("all failing: %v %+v read %v", err, v, docs.reads)
	}
	docs.calls()
	if got := syncDocs(t, f); got.Stats.Skipped != 5 || got.More {
		t.Fatalf("second run %+v", got)
	}
	if _, reads := docs.calls(); !slices.Equal(reads, []string{"d", "e", "a", "b", "c"}) {
		t.Fatalf("the new ones do not come first: %v", reads)
	}
	docs.set(func() { docs.fail = nil })
	if got := syncDocs(t, f); got.Stats != (ConnectorStats{Imported: 5}) || got.State != connectorConnected {
		t.Fatalf("after it works again %+v", got)
	}
}

// Over the day's limit of candidates a sync would store documents without their candidates. It
// stops there instead, says why, and loses nothing.
func TestConnectorStopsAtTheDaysCandidateLimit(t *testing.T) {
	f, docs := scheduledConnector(t)
	f.svc.connectorTimes = connectorTimes{}
	f.svc.CandidateDailyLimit = 2
	putDocs(docs, "a", "b", "c", "d")
	got := syncDocs(t, f)
	v := connectorNow(t, f)
	midnight := time.Now().UTC().Truncate(24 * time.Hour).Add(24 * time.Hour)
	if got.Stats != (ConnectorStats{Imported: 2}) || got.Error != "candidate_daily_limit" || got.State != connectorConnected || !got.More || v.Waiting != 2 || !v.NextSyncAt.Equal(midnight) {
		t.Fatalf("over the limit %+v, card %+v", got, v)
	}
	if _, reads := docs.calls(); !slices.Equal(reads, []string{"a", "b", "c"}) {
		t.Fatalf("read on over the limit: %v", reads)
	}
	f.svc.CandidateDailyLimit = 50
	if got = syncDocs(t, f); got.Stats != (ConnectorStats{Imported: 4}) || got.Error != "" || got.More || len(f.repo.rows("memory_candidates")) != 4 {
		t.Fatalf("the next day %+v, candidates %d", got, len(f.repo.rows("memory_candidates")))
	}
}

// modelConnector is a scheduledConnector in a space whose texts the server model reads.
func modelConnector(t *testing.T, answers ...string) (*fixture, *fakeDocs, *fakeWikiLLM) {
	t.Helper()
	f, docs := scheduledConnector(t)
	f.svc.connectorTimes = connectorTimes{}
	if _, err := f.svc.PutSpaceConfig(testCtx, f.human, scopeA, SpaceConfigInput{ExpectedRevision: -1, ExtractionMode: ptr("concise")}, false); err != nil {
		t.Fatal(err)
	}
	f.auth.actors[f.human].verbs["generate"] = true
	llm := &fakeWikiLLM{answers: answers}
	f.svc.Wiki = llm
	return f, docs, llm
}

// The next run follows a changed interval at once, but one that waits for a limit to pass stays.
func TestConnectorIntervalMovesTheNextRun(t *testing.T) {
	f, docs := scheduledConnector(t)
	f.svc.connectorTimes = connectorTimes{}
	f.svc.CandidateDailyLimit = 1
	putDocs(docs, "a")
	set := func(minutes int) ConnectorView {
		t.Helper()
		v, err := f.svc.UpdateConnector(testCtx, f.human, "testdocs", ConnectorInput{Scope: scopeA, Interval: &minutes})
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	if due := connectorNow(t, f); !set(connectorIntervalMax).NextSyncAt.Equal(*due.NextSyncAt) {
		t.Fatal("the first run moved away")
	}
	syncDocs(t, f)
	for _, minutes := range []int{connectorIntervalMax, connectorIntervalMin, 600} {
		if v := set(minutes); !v.NextSyncAt.Equal(v.LastSyncAt.Add(time.Duration(minutes) * time.Minute)) {
			t.Fatalf("every %d minutes: last %v, next %v", minutes, v.LastSyncAt, v.NextSyncAt)
		}
	}
	docs.put("b", "Doc b", "Another document over the limit.")
	if got, waits := syncDocs(t, f), connectorNow(t, f); got.Error != "candidate_daily_limit" || !set(connectorIntervalMin).NextSyncAt.Equal(*waits.NextSyncAt) {
		t.Fatalf("over the limit %+v, waits until %v", got, waits.NextSyncAt)
	}
}

// The day's calls to the server model end a sync the same way, and the limit is a setting.
func TestConnectorStopsAtTheDaysModelLimit(t *testing.T) {
	f, docs, llm := modelConnector(t, slices.Repeat([]string{extractAnswer()}, 4)...)
	f.svc.ModelDailyLimit = 2
	putDocs(docs, "a", "b", "c", "d")
	got, v := syncDocs(t, f), connectorNow(t, f)
	midnight := time.Now().UTC().Truncate(24 * time.Hour).Add(24 * time.Hour)
	if got.Stats != (ConnectorStats{Imported: 2}) || got.Error != "model_budget_exceeded" || got.State != connectorConnected || v.LastError != got.Error || v.Waiting != 2 || !v.NextSyncAt.Equal(midnight) {
		t.Fatalf("over the limit %+v, card %+v", got, v)
	}
	if got = syncDocs(t, f); got.Error != "model_budget_exceeded" || len(llm.prompts) != 2 {
		t.Fatalf("again on the same day %+v, model calls %d", got, len(llm.prompts))
	}
	f.svc.ModelDailyLimit = 4
	if got = syncDocs(t, f); got.Stats != (ConnectorStats{Imported: 4}) || got.Error != "" || got.More || len(llm.prompts) != 4 {
		t.Fatalf("with the limit raised %+v, model calls %d", got, len(llm.prompts))
	}
}

// Signing in again during a run gives the next one everything to look at with the new grant.
func TestConnectorKeepsASignInDuringARun(t *testing.T) {
	f, docs := scheduledConnector(t)
	f.svc.connectorTimes = connectorTimes{}
	putDocs(docs, "a", "b")
	again := ""
	docs.set(func() {
		docs.onRead = func(string) {
			connectTestDocs(t, f)
			again = storedConnector(t, f).SealedToken
		}
	})
	got := syncDocs(t, f)
	if c := storedConnector(t, f); !got.More || c.SealedToken != again || c.Cursor != "" || c.unread() || len(c.Items) != 2 || c.State != connectorConnected {
		t.Fatalf("after the sign-in %+v %+v", got, c)
	}
	docs.calls()
	docs.set(func() { docs.onRead = nil })
	if got = syncDocs(t, f); got.Stats != (ConnectorStats{Unchanged: 2}) || got.More {
		t.Fatalf("the next run %+v", got)
	}
}

// A run is not part of a request any more: whatever goes wrong in it must not end the server.
func TestConnectorRunThatPanicsIsAnError(t *testing.T) {
	f, docs := scheduledConnector(t)
	putDocs(docs, "a")
	p := connectorProviders["testdocs"]
	read := p.read
	t.Cleanup(func() { p.read = read })
	p.read = func(context.Context, *connectorCall, *ConnectorRef) (string, error) { panic("a broken document") }
	if _, err := f.svc.SyncConnector(testCtx, f.human, "testdocs", ConnectorSyncInput{Scope: scopeA}); !errors.Is(err, ErrUnavailable) {
		t.Fatal(err)
	}
}

// What a person changes while a run is at work stays, and the run's place in the old listing no
// longer counts.
func TestConnectorKeepsAPersonsChangeDuringARun(t *testing.T) {
	f, docs := scheduledConnector(t)
	f.svc.connectorTimes = connectorTimes{}
	putDocs(docs, "a", "b")
	docs.set(func() {
		docs.onRead = func(string) {
			in := ConnectorInput{Scope: scopeA, Interval: ptr(120), Config: &ConnectorConfig{Query: "plans"}}
			if _, err := f.svc.UpdateConnector(testCtx, f.human, "testdocs", in); err != nil {
				t.Error(err)
			}
		}
	})
	if got := syncDocs(t, f); !got.More {
		t.Fatalf("the run says that it is done: %+v", got)
	}
	v, c := connectorNow(t, f), storedConnector(t, f)
	if v.Config.Query != "plans" || v.Interval != 120 || v.Items != 2 || c.Cursor != "" || c.unread() || time.Until(*v.NextSyncAt) > time.Minute {
		t.Fatalf("after the change %+v", c)
	}
	docs.calls()
	docs.set(func() { docs.onRead = nil })
	if got := syncDocs(t, f); got.Stats != (ConnectorStats{Unchanged: 2}) {
		t.Fatalf("with the new filter %+v", got)
	}
	if lists, _ := docs.calls(); !slices.Equal(lists, []string{""}) {
		t.Fatalf("listed from %v", lists)
	}
}

// Disconnecting ends a run that is at work first, so that no document comes in after it.
func TestConnectorDisconnectEndsARun(t *testing.T) {
	f, docs := scheduledConnector(t)
	f.svc.connectorTimes.answer = 20 * time.Millisecond
	putDocs(docs, "a", "b", "c")
	reached, hold := make(chan struct{}), make(chan struct{})
	t.Cleanup(func() { close(hold) })
	docs.set(func() {
		docs.onRead = func(id string) {
			if id == "b" {
				close(reached)
				held(hold)
			}
		}
	})
	if got := syncDocs(t, f); !got.Running {
		t.Fatalf("sync %+v", got)
	}
	held(reached)
	v, err := f.svc.DisconnectConnector(testCtx, f.human, "testdocs", ConnectorDisconnect{Scope: scopeA, RemoveDocuments: true})
	// A slow computer may answer before the end of the run; the run still ends on its own.
	for end := time.Now().Add(10 * time.Second); err == nil && v.Running && time.Now().Before(end); v = connectorNow(t, f) {
		time.Sleep(5 * time.Millisecond)
	}
	if err != nil || v.State != connectorNotConnected || v.Running || v.Items != 0 || v.Waiting != 0 {
		t.Fatalf("disconnect %+v %v", v, err)
	}
	for _, c := range f.repo.rows("memory_candidates") {
		if c.Status != "rejected" {
			t.Fatalf("a document came in after the end: %+v", c)
		}
	}
	if _, reads := docs.calls(); !slices.Equal(reads, []string{"a", "b"}) {
		t.Fatalf("the run went on: %v", reads)
	}
	if c := storedConnector(t, f); c.SealedToken != "" || len(c.Queue) != 0 || c.Listing || c.Open {
		t.Fatalf("stored %+v", c)
	}
}

// heldDeletes holds a document's deletion where it reads the document's source.
type heldDeletes struct {
	scheduledRepo
	hold <-chan struct{}
}

func (r heldDeletes) Get(ctx context.Context, col string, scope Scope, id string) (Record, error) {
	if col == "sources" {
		held(r.hold)
	}
	return r.scheduledRepo.Get(ctx, col, scope, id)
}

// Disconnecting forgets the sign-in first and then deletes the documents, for as long as that
// takes. One that cannot be deleted right now does not stop the others: it stays counted, and the
// same request tries it again.
func TestConnectorDisconnectDeletesDocumentsAfterItsRequest(t *testing.T) {
	f, docs := scheduledConnector(t)
	putDocs(docs, "a", "b", "c")
	syncDocs(t, f)
	doc, err := f.svc.extractDocument(testCtx, f.human, scopeA, storedConnector(t, f).Items["b"].Document)
	if err != nil {
		t.Fatal(err)
	}
	beingRead := func(status string, until time.Time) {
		job, err := f.repo.Get(testCtx, "jobs", scopeA, doc.Target.ID)
		if err != nil {
			t.Fatal(err)
		}
		job.Status, job.LeaseUntil = status, until
		if err = f.repo.Replace(testCtx, "jobs", job, job.Revision); err != nil {
			t.Fatal(err)
		}
	}
	disconnect := func() ConnectorView {
		t.Helper()
		v, err := f.svc.DisconnectConnector(testCtx, f.human, "testdocs", ConnectorDisconnect{Scope: scopeA, RemoveDocuments: true})
		if err != nil || v.State != connectorNotConnected || v.Enabled || storedConnector(t, f).SealedToken != "" || len(docs.revoked) != 1 {
			t.Fatalf("disconnect %+v %v, revoked %v", v, err, docs.revoked)
		}
		return v
	}
	beingRead(JobStatusRunning, time.Now().Add(time.Hour))
	hold := make(chan struct{})
	f.svc.Repo, f.svc.connectorTimes.answer = heldDeletes{scheduledRepo{f.repo}, hold}, 20*time.Millisecond
	if v := disconnect(); !v.Running || v.Items != 3 || v.Pending != 3 {
		t.Fatalf("the answer %+v", v)
	}
	close(hold)
	if v := waitForRun(t, f); v.Items != 1 || v.Pending != 1 || v.Stats != (ConnectorStats{Removed: 2}) {
		t.Fatalf("with one document being read %+v", v)
	}
	beingRead(JobStatusDone, time.Time{})
	disconnect()
	if v := waitForRun(t, f); v.Items != 0 || v.Pending != 0 || v.Stats != (ConnectorStats{Removed: 1}) || v.State != connectorNotConnected {
		t.Fatalf("the second time %+v", v)
	}
}

// Connecting again while the documents are being deleted ends that, and what is still shown stays.
func TestConnectorConnectedAgainWhileItDeletes(t *testing.T) {
	f, docs := scheduledConnector(t)
	putDocs(docs, "a", "b", "c")
	syncDocs(t, f)
	hold := make(chan struct{})
	f.svc.Repo, f.svc.connectorTimes.answer = heldDeletes{scheduledRepo{f.repo}, hold}, 20*time.Millisecond
	if v, err := f.svc.DisconnectConnector(testCtx, f.human, "testdocs", ConnectorDisconnect{Scope: scopeA, RemoveDocuments: true}); err != nil || !v.Running {
		t.Fatalf("disconnect %+v %v", v, err)
	}
	connectTestDocs(t, f)
	close(hold)
	if v := waitForRun(t, f); v.State != connectorConnected || v.Items != 2 || v.Pending != 2 {
		t.Fatalf("connected again %+v", v)
	}
	syncDocs(t, f)
	if v := waitForRun(t, f); v.Items != 3 || v.Pending != 0 || v.Stats != (ConnectorStats{Imported: 1, Unchanged: 2}) {
		t.Fatalf("synced again %+v", v)
	}
}

// A place in a listing is good for some hours only: when the service refuses it, the listing begins
// again, and what is stored already is not stored twice.
func TestConnectorListsAgainWhenItsPlaceIsRefused(t *testing.T) {
	f, docs := scheduledConnector(t)
	docs.page = 2
	putDocs(docs, "a", "b", "c")
	if n, err := f.svc.RunConnectorSyncs(testCtx, f.work); n != 1 || err != nil {
		t.Fatal(n, err)
	}
	docs.set(func() { docs.stale = "2" })
	f.svc.connectorTimes = connectorTimes{}
	_, err := f.svc.SyncConnector(testCtx, f.human, "testdocs", ConnectorSyncInput{Scope: scopeA})
	if lists, _ := docs.calls(); !errors.Is(err, errConnectorProvider) || !slices.Equal(lists, []string{"", "2", "", "2"}) {
		t.Fatalf("a place that is refused twice: %v %v", err, lists)
	}
	docs.set(func() { docs.page = 0 })
	if got := syncDocs(t, f); got.Stats != (ConnectorStats{Imported: 3}) || got.State != connectorConnected {
		t.Fatalf("listed again %+v", got)
	}
}

// A dry run takes the same steps and stores nothing but its lease.
func TestConnectorDryRunStoresNothing(t *testing.T) {
	f, docs := scheduledConnector(t)
	f.svc.connectorTimes = connectorTimes{}
	putDocs(docs, "a", "b", "c")
	syncDocs(t, f)
	docs.put("a", "Doc a", "Note a says the team ships on Mondays.")
	docs.drop("b")
	putDocs(docs, "c", "d", "e")
	docs.fail = map[string]int{"e": http.StatusInternalServerError}
	before, jobs := storedConnector(t, f), len(f.repo.rows("jobs"))
	got, err := f.svc.SyncConnector(testCtx, f.human, "testdocs", ConnectorSyncInput{Scope: scopeA, DryRun: true})
	if err != nil || !got.DryRun || got.Stats != (ConnectorStats{Imported: 1, Updated: 1, Removed: 1, Unchanged: 1, Skipped: 1}) || len(got.Preview) != 4 {
		t.Fatalf("dry run %+v %v", got, err)
	}
	after := storedConnector(t, f)
	if after.Cursor != before.Cursor || after.Listing || len(after.Queue) != 0 || !maps.Equal(after.Items, before.Items) || len(after.Pending) != 0 || after.Stats != before.Stats || len(f.repo.rows("jobs")) != jobs {
		t.Fatalf("the dry run stored something: %+v", after)
	}
	if v := connectorNow(t, f); v.Running {
		t.Fatal("the dry run keeps the connector")
	}
	docs.set(func() { docs.fail = nil })
	if got = syncDocs(t, f); got.Stats != (ConnectorStats{Imported: 2, Updated: 1, Removed: 1, Unchanged: 1}) {
		t.Fatalf("the run after it %+v", got)
	}
}

// A service may take a refresh token only once. So a renewed grant is stored as soon as it is
// there: on a dry run, and also when the request ends while the service still answers.
func TestConnectorKeepsARenewedGrant(t *testing.T) {
	f, docs := scheduledConnector(t)
	f.svc.connectorTimes = connectorTimes{}
	putDocs(docs, "a")
	docs.set(func() { docs.once, docs.expire = "ref-1", "acc-1" })
	preview := func(ctx context.Context) error {
		_, err := f.svc.SyncConnector(ctx, f.human, "testdocs", ConnectorSyncInput{Scope: scopeA, DryRun: true})
		return err
	}
	before := storedConnector(t, f)
	if err := preview(testCtx); err != nil {
		t.Fatal(err)
	}
	after := storedConnector(t, f)
	if after.SealedToken == before.SealedToken || after.Cursor != "" || len(after.Items) != 0 || after.LastSyncAt != nil {
		t.Fatalf("after the dry run %+v", after)
	}
	docs.set(func() { docs.expire = "acc-2" })
	if got := syncDocs(t, f); got.Stats != (ConnectorStats{Imported: 1}) {
		t.Fatalf("the sync after it %+v", got)
	}

	ctx, cancel := context.WithCancel(testCtx)
	docs.set(func() { docs.expire, docs.onToken = "acc-3", cancel })
	if _ = preview(ctx); ctx.Err() == nil {
		t.Fatal("the grant was not renewed")
	}
	docs.set(func() { docs.expire = "acc-4" })
	if got := syncDocs(t, f); got.Stats != (ConnectorStats{}) {
		t.Fatalf("after a request that ended %+v", got)
	}

	// A person who signs in again meanwhile has the newer grant.
	var signedIn Connector
	docs.set(func() {
		docs.expire, docs.onToken = "acc-5", func() {
			connectTestDocs(t, f)
			signedIn = storedConnector(t, f)
		}
	})
	if err := preview(testCtx); err != nil {
		t.Fatal(err)
	}
	if now := storedConnector(t, f); now.SealedToken != signedIn.SealedToken || now.State != connectorConnected {
		t.Fatalf("the new sign-in was overwritten: %+v", now)
	}
}

// A model answer nobody can read is asked for again, but not for ever; a text that is dearer than
// one text may be goes on with a new budget.
func TestConnectorReadsLostAndDearTextsAgain(t *testing.T) {
	f, docs, llm := modelConnector(t, "no json", "no json", "no json", "no json")
	putDocs(docs, "a")
	for try := 1; try <= 3; try++ {
		got := syncDocs(t, f)
		want, reason := ConnectorStats{Skipped: 1}, "malformed_answer"
		if try == 3 {
			want = ConnectorStats{Imported: 1}
		}
		if got.Stats != want || len(got.Skipped) != 1 || got.Skipped[0].Reason != reason || got.Skipped[0].Locator != "Doc a" || len(llm.prompts) != try {
			t.Fatalf("try %d: %+v, model calls %d", try, got, len(llm.prompts))
		}
	}
	if syncDocs(t, f); len(llm.prompts) != 3 {
		t.Fatalf("asked %d times", len(llm.prompts))
	}

	f, docs, llm = modelConnector(t, slices.Repeat([]string{extractAnswer()}, 9)...)
	f.svc.Wiki = &costlyExtractLLM{fakeWikiLLM: llm, tokens: fileExtractJobTokens / 2}
	docs.put("long", "Handbook", longText(5, 200))
	if got := syncDocs(t, f); got.Stats != (ConnectorStats{Skipped: 1}) || got.Skipped[0].Reason != "model_budget_exceeded" || got.Error != "" || len(llm.prompts) != 2 {
		t.Fatalf("over the text's budget %+v, model calls %d", got, len(llm.prompts))
	}
	syncDocs(t, f)
	if got := syncDocs(t, f); got.Stats != (ConnectorStats{Imported: 1}) || len(llm.prompts) != 5 {
		t.Fatalf("with new budgets %+v, model calls %d", got, len(llm.prompts))
	}
}

// Without the model or with extraction off a sync waits: nothing is read, and the card says why.
func TestConnectorSaysWhatItWaitsFor(t *testing.T) {
	f, docs := scheduledConnector(t)
	f.svc.connectorTimes = connectorTimes{}
	putDocs(docs, "a", "b")
	for _, c := range []struct {
		in   SpaceConfigInput
		code string
	}{{SpaceConfigInput{ExtractionMode: ptr("concise")}, "model_not_configured"},
		{SpaceConfigInput{ExtractionMode: ptr(spaceExtractChunks), ExtractionEnabled: ptr(false)}, "extraction_disabled"},
		{SpaceConfigInput{ExtractionEnabled: ptr(true)}, ""}} {
		c.in.ExpectedRevision = -1
		if _, err := f.svc.PutSpaceConfig(testCtx, f.human, scopeA, c.in, false); err != nil {
			t.Fatal(err)
		}
		got := syncDocs(t, f)
		if got.Error != c.code || got.State != connectorConnected || got.More != (c.code != "") || len(got.Skipped) != 0 {
			t.Fatalf("%s: %+v", c.code, got)
		}
	}
	if v := connectorNow(t, f); v.Stats != (ConnectorStats{Imported: 2}) {
		t.Fatalf("in the end %+v", v)
	}
}

// The worker's other jobs wait while a connector has its turn, so all connectors share one, and one
// with much to do does not keep the others from theirs.
func TestConnectorsShareTheWorkersTurn(t *testing.T) {
	f, docs := scheduledConnector(t)
	second := Scope{WorkspaceID: scopeA.WorkspaceID, ProjectID: "proj-second"}
	if _, err := f.svc.PutSpaceConfig(testCtx, f.human, second, SpaceConfigInput{ExtractionMode: ptr(spaceExtractChunks)}, false); err != nil {
		t.Fatal(err)
	}
	auth, err := f.svc.AuthorizeConnector(testCtx, f.human, "testdocs", WikiScopeInput{Scope: second})
	if err != nil {
		t.Fatal(err)
	}
	if err = completeTestDocs(f, auth); err != nil {
		t.Fatal(err)
	}
	schedule := func(scope Scope, on bool) {
		t.Helper()
		if _, err := f.svc.UpdateConnector(testCtx, f.human, "testdocs", ConnectorInput{Scope: scope, Enabled: &on}); err != nil {
			t.Fatal(err)
		}
	}
	schedule(second, true)
	// The service is down: the first one that finds out ends the turn.
	api := f.svc.connectorURLs["testdocs:api"]
	f.svc.connectorURLs["testdocs:api"] = "http://127.0.0.1:1"
	if n, err := f.svc.RunConnectorSyncs(testCtx, f.work); n != 0 || err != nil {
		t.Fatalf("a failing turn: %d %v", n, err)
	}
	states := []string{}
	for _, r := range f.repo.rows(colConnectors) {
		states = append(states, r.Connector.State)
	}
	if slices.Sort(states); !slices.Equal(states, []string{connectorConnected, connectorError}) {
		t.Fatalf("after a failing turn %v", states)
	}
	f.svc.connectorURLs["testdocs:api"] = api
	putDocs(docs, "a", "b", "c")
	for _, scope := range []Scope{scopeA, second} {
		schedule(scope, false)
		schedule(scope, true)
	}
	for turn := range 4 {
		time.Sleep(2 * time.Millisecond) // saves are ordered by the millisecond
		if n, err := f.svc.RunConnectorSyncs(testCtx, f.work); n != 1 || err != nil {
			t.Fatalf("turn %d ran %d connectors, %v", turn, n, err)
		}
	}
	for _, scope := range []Scope{scopeA, second} {
		if v, err := f.svc.GetConnector(testCtx, f.human, scope, "testdocs"); err != nil || v.Stats.Imported != 1 {
			t.Fatalf("%s after four turns: %+v %v", scope.ProjectID, v, err)
		}
	}
}

// A run stops with its request's or the worker's time, not with an error, and no document counts
// as failed for it.
func TestConnectorRunCutShortFailsNothing(t *testing.T) {
	f, docs := scheduledConnector(t)
	f.svc.connectorTimes = connectorTimes{}
	putDocs(docs, "a", "b")
	ctx, cancel := context.WithCancel(testCtx)
	hold := make(chan struct{})
	docs.set(func() {
		docs.onRead = func(string) {
			cancel()
			held(hold)
		}
	})
	n, err := f.svc.RunConnectorSyncs(ctx, f.work)
	if close(hold); n != 1 || err != nil {
		t.Fatalf("cut short %d %v", n, err)
	}
	v := connectorNow(t, f)
	if v.State != connectorConnected || v.LastError != "" || v.Stats.Skipped != 0 || v.Waiting != 2 || v.Running {
		t.Fatalf("after it %+v", v)
	}
	docs.set(func() { docs.onRead = nil })
	if workerTurns(t, f); connectorNow(t, f).Stats != (ConnectorStats{Imported: 2}) {
		t.Fatalf("in the end %+v", connectorNow(t, f))
	}
}
