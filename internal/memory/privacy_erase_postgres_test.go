package memory

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

func (e *userScopeEnv) erase(t *testing.T, token string, scope Scope, q string, items []PrivacyRecord) PrivacyEraseOutput {
	t.Helper()
	all := PrivacyEraseOutput{}
	for part := range slices.Chunk(items, privacyEraseItems) {
		var out PrivacyEraseOutput
		if code := e.call(t, token, "POST", "/v1/privacy/erase", PrivacyEraseInput{Scope: scope, Query: q, Items: part}, &out); code != 200 {
			t.Fatalf("erase = %d", code)
		}
		all.Erased, all.Deletions, all.Failed = all.Erased+out.Erased, append(all.Deletions, out.Deletions...), append(all.Failed, out.Failed...)
	}
	return all
}

// workUntil lets a worker end the erasures that go on in the background.
func (e *userScopeEnv) workUntil(t *testing.T, done func() bool) {
	t.Helper()
	token := testPrincipalToken("privacy worker")
	e.grant(t, e.project, "arkism:worker", roleService, token, "*")
	ctx := ContextWithPostgresToken(testCtx, token)
	for until := time.Now().Add(time.Minute); !done(); {
		if time.Now().After(until) {
			t.Fatal("the erasure does not end")
		}
		if _, err := e.svc.RunPrivacyRuntimeStep(ctx, token); err != nil {
			t.Fatal(err)
		}
		for range 20 {
			_ = e.svc.WorkOnce(ctx, token) // no embedding service: those jobs fail
		}
	}
}

// saidEverywhere is how many records of every erasable kind sayEverywhere makes that name the person.
var saidEverywhere = map[string]int{"sources": 2, colMemories: 2, "memory_candidates": 2, "memory_relations": 1, colReflections: 1, colDirectives: 1, colWorkCheckpoints: 1,
	colUsageSessions: 1, colSessionArchives: 2, storeEntities: 2, storeRetrievalTraces: 1, colJobs: 4, colWikiPages: 2, colMentalModels: 1, colObservations: 1,
	colTopicDigests: 1, colUserDigests: 1, colMergeProposals: 1, "agent_runs": 1, "tool_calls": 1}

// sayEverywhere names the person in every erasable kind of record, by the API where a person or an agent makes it there.
func (e *userScopeEnv) sayEverywhere(t *testing.T, scope Scope) {
	t.Helper()
	post := func(path string, in, out any) {
		t.Helper()
		if code := e.call(t, e.owner, "POST", path, in, out); code >= 300 {
			t.Fatalf("%s = %d", path, code)
		}
	}
	now, tag := time.Now().UTC().Truncate(time.Millisecond), ID()[:8]
	memory := e.remember(t, e.owner, e.owner, scope, "Hollis Marrow likes the window seat "+tag) // with its source and its candidate
	e.propose(t, e.owner, scope, "Hollis Marrow waits for a review "+tag)                        // with its source
	loose := e.store(t, colMemories, Record{Scope: scope, Kind: "semantic", Text: "Imported: hollis marrow drinks tea"})
	stays := e.store(t, colMemories, Record{Scope: scope, Kind: "semantic", Text: "Nobody is named"})
	e.store(t, "memory_relations", Record{Scope: scope, Kind: "conflicts_with", Text: "Hollis Marrow drinks tea or not", Conflict: &ConflictDetails{Hold: "both"},
		Relations: []Ref{{Collection: colMemories, ID: loose.ID, Revision: 1}, {Collection: colMemories, ID: stays.ID, Revision: 1}}})
	e.store(t, colReflections, Record{Scope: scope, Kind: "reflection", Text: "Ask Hollis Marrow first", Sources: memory.Sources})

	post("/v1/directives", DirectiveInput{Scope: scope, Title: "About Hollis Marrow " + tag, Rule: "Never name Hollis Marrow.", Priority: 10, AppliesTo: "both"}, nil)
	post("/v1/work-checkpoints/save", WorkCheckpointSaveInput{Scope: scope, ID: "work-" + tag, EventID: "event-" + tag,
		Package: WorkCheckpointPackage{Title: "Letter for Hollis Marrow", Goal: "Write to Hollis Marrow", Repository: "letters", Status: "in_progress", Origin: "test", NextSteps: []string{"Call Hollis Marrow"}}}, nil)
	post("/v1/usage/sessions", UsageSessionsInput{Scope: scope, Items: []UsageSession{{Agent: "codex", Device: "test", SessionID: "titled-" + tag, Title: "Letter to Hollis Marrow", StartedAt: now.Add(-time.Hour), EndedAt: now, Messages: 2}}}, nil)
	e.keepConversation(t, e.owner, scope, "titled-"+tag, "jsonl", []byte(`{"role":"user","content":"Write to Hollis Marrow"}`+"\n"), "user: Write to Hollis Marrow")
	e.keepConversation(t, e.owner, scope, "untitled-"+tag, "jsonl", []byte(`{"role":"tool","content":"row 7: Hollis Marrow"}`+"\n"), "user: read the table")
	if err := e.admin.PutNamedEntity(testCtx, scope, NamedEntity{ID: ID(), Name: "Hollis Marrow", Type: "person", Aliases: []string{}}); err != nil {
		t.Fatal(err)
	}
	if err := e.admin.InsertRetrievalTrace(testCtx, RetrievalTrace{ID: ID(), Scope: scope, Kind: "recall", Query: "where does Hollis Marrow sit", CreatedAt: now}); err != nil {
		t.Fatal(err)
	}

	document, first, second := "file-extract-doc-"+ID(), "file-extract-job-"+ID(), "file-extract-job-"+ID()
	upload := func(id, document, previous string) {
		e.store(t, colJobs, Record{ID: id, Scope: scope, Kind: fileExtractJobKind, Status: JobStatusDone, CreatedBy: "team:owner", FileExtract: &FileExtractJob{Label: "notes.txt", Document: document,
			Previous: previous, Chunks: []FileExtractChunk{{Locator: "1", Text: "Hollis Marrow lives in the garden street"}}}})
	}
	upload(first, document, "")
	upload(second, document, first)
	upload("file-extract-job-"+ID(), "file-extract-doc-of-an-older-server", "")
	e.store(t, colJobs, Record{ID: document, Scope: scope, Kind: fileExtractDocKind, Status: JobStatusDone, CreatedBy: "team:owner", Tags: []string{"hollis marrow"}, Target: &Ref{Collection: colJobs, ID: second, Revision: 1}})

	page := func(slug, title, text string, links ...string) {
		body := &WikiBody{Title: title, Text: text, Links: links, By: "team:owner", At: now}
		e.store(t, colWikiPages, Record{ID: wikiPageID(scope, slug), Scope: scope, Kind: "wiki_page", Text: text, Wiki: &WikiRecord{Page: &WikiPage{Slug: slug, Type: "concept", ReviewState: "reviewed", Reviewed: body}}})
	}
	page("hollis-marrow", "Hollis Marrow", "Lives by the [[garden]].", "garden")
	page("garden", "Garden", "Hollis Marrow, see [[hollis-marrow]], has a garden.", "hollis-marrow")
	e.store(t, colMentalModels, Record{ID: "mm_" + ID(), Scope: scope, Kind: mentalModelKind, MentalModel: &MentalModelData{Title: "Hollis Marrow", Query: "Who is Hollis Marrow?"}})
	e.store(t, colObservations, Record{ID: "ob_" + ID(), Scope: scope, Kind: observationKind, Text: "Hollis Marrow is often named", Observation: &ObservationData{SourceMemories: []Ref{{Collection: colMemories, ID: stays.ID, Revision: 1}}}})
	e.store(t, colTopicDigests, Record{Scope: scope, Kind: digestKindTopic, Text: "All about Hollis Marrow", Digest: &DigestData{Title: "Hollis Marrow"}})
	e.store(t, colUserDigests, Record{Scope: scope, Kind: digestKindUser, Text: "Works with Hollis Marrow", Digest: &DigestData{}})
	for _, col := range []string{colMergeProposals, "agent_runs", "tool_calls"} {
		e.store(t, col, Record{Scope: scope, Kind: "note", Text: "Hollis Marrow"})
	}
}

// Every kind of record a search marks as erasable goes, whatever level it is kept at, and nothing of it stays in the
// database. What does not name the person stays.
func TestPostgresErasePersonalDataTakesEveryKind(t *testing.T) {
	e := newInstalledScopeEnv(t)
	e.svc.SessionArchiveKey = bytes.Repeat([]byte{7}, 32)
	own, want := ownersScope(e.project), 0
	for _, scope := range []Scope{e.project, own} {
		e.sayEverywhere(t, scope)
		for _, n := range saidEverywhere {
			want += n
		}
	}
	e.store(t, colHandoffs, Record{Scope: own, Kind: "note", Text: "Hollis Marrow takes over"}) // not erasable here

	found, kinds := e.personalData(t, e.owner, own, personalName), map[string]int{}
	for _, r := range found.records() {
		kinds[r.Collection]++
	}
	for _, kind := range privacyErasableStores {
		if kinds[kind] != 2*saidEverywhere[kind] || kinds[kind] == 0 {
			t.Fatalf("found %d of %s: %v", kinds[kind], kind, found.where())
		}
	}
	if len(found.Items) != want+1 {
		t.Fatalf("found %d of %d: %v", len(found.Items), want+1, found.where())
	}
	out := e.erase(t, e.owner, own, personalName, found.records())
	if out.Erased != want || len(out.Failed) != 0 || len(out.Deletions) < 4 {
		t.Fatalf("%d of %d erased, %d deletions, failed %+v", out.Erased, want, len(out.Deletions), out.Failed)
	}
	left := e.personalData(t, e.owner, own, personalName) // an open conflict loses its words with its memory, in the background
	if len(left.records()) != len(left.records("memory_relations")) || left.Erasing == 0 {
		t.Fatalf("right after: %v, %d still being erased", left.where(), left.Erasing)
	}
	e.workUntil(t, func() bool {
		for _, d := range out.Deletions {
			var status PrivacyDeletionStatus
			level := Scope{WorkspaceID: own.WorkspaceID, ProjectID: own.ProjectID, UserID: d.UserID, AgentID: d.AgentID}
			if code := e.call(t, e.owner, "GET", "/v1/privacy/deletions/"+d.ID+"?"+userScopeQuery(level), nil, &status); code != 200 {
				t.Fatalf("deletion at %q = %d", d.UserID, code)
			}
			if status.PrivacyDeletion.State != privacyWaiting { // until the backups made before it are gone
				return false
			}
		}
		left = e.personalData(t, e.owner, own, personalName)
		return len(left.records()) == 0
	})
	if len(left.Items) != 1 || left.Erasing != 0 {
		t.Fatalf("at the end: %v, %d still being erased", left.where(), left.Erasing)
	}
	if n := storedMarkerRowsIn(t, e.admin, "hollis marrow"); n != 1 {
		t.Fatalf("%d stored records still name the person", n)
	}
	for _, table := range []string{"retrieval_traces", "entities", "source_events", "execution_traces"} {
		var n int
		if err := e.admin.pool.QueryRow(testCtx, `SELECT count(*) FROM `+table+` x WHERE strpos(lower(to_jsonb(x)::text),'hollis marrow')>0`).Scan(&n); err != nil || n != 0 {
			t.Fatalf("%s names the person %d times: %v", table, n, err)
		}
	}
	if pages := pgCollection(t, e.admin, colWikiPages); len(pages) != 0 { // the address of a page is made of its title
		t.Fatalf("%d pages are left", len(pages))
	}
	if n := storedMarkerRowsIn(t, e.admin, "Nobody is named"); n != 2 {
		t.Fatalf("%d records that name nobody are left", n)
	}
}

// One record that cannot go does not keep the others, and only what still names the person goes.
func TestPostgresErasePersonalDataSaysWhatStays(t *testing.T) {
	e := newInstalledScopeEnv(t)
	own := ownersScope(e.project)
	held := e.remember(t, e.owner, e.owner, own, "Hollis Marrow is named in a lawsuit")
	free := e.remember(t, e.owner, e.owner, own, "Hollis Marrow likes tea")
	e.store(t, colJobs, Record{Scope: own, Kind: privacyDeletionKind, Status: JobStatusPending, PrivacyDeletion: &PrivacyDeletion{State: privacyHeld, TargetType: "source_event",
		LegalHoldStatus: privacyHoldHeld, Impact: PrivacyImpact{SourceEventIDs: []string{held.Sources[0].SourceID}}}})
	changed := e.store(t, colMemories, Record{Scope: own, Kind: "semantic", Text: "Someone likes coffee", CreatedBy: personalName}) // said the phrase when it was found
	skill := e.store(t, "sources", Record{Scope: own, Kind: "skill_source", Text: "How Hollis Marrow works"})
	alices := e.store(t, colMemories, Record{Scope: e.aliceS, Kind: "semantic", Text: "Hollis Marrow is my neighbour"})
	at := func(col string, r Record) PrivacyRecord {
		return PrivacyRecord{Collection: col, ID: r.ID, UserID: r.Scope.UserID}
	}
	items := []PrivacyRecord{at(colMemories, held), at(colMemories, free), at(colMemories, changed), at("sources", skill), {Collection: colReflections, ID: "gone", UserID: own.UserID}}

	out := e.erase(t, e.owner, own, personalName, items)
	why := map[string]string{}
	for _, f := range out.Failed {
		why[f.ID] = f.Code
	}
	if out.Erased != 3 || len(why) != 2 || why[held.ID] != privacyCodeHeld || why[skill.ID] != "invalid_request" {
		t.Fatalf("erased %d, failed %v", out.Erased, out.Failed)
	}
	for id, quarantined := range map[string]bool{held.ID: false, free.ID: true, changed.ID: false} {
		if r, err := e.admin.Get(testCtx, colMemories, own, id); err != nil || r.PrivacyQuarantined != quarantined {
			t.Fatalf("%q quarantined %v: %v", r.Text, r.PrivacyQuarantined, err)
		}
	}

	// Another person's record is out of reach for a member; the administrator erases it where it is kept.
	mine := e.store(t, colMemories, Record{Scope: e.bobS, Kind: "semantic", Text: "Hollis Marrow is loud"})
	out = e.erase(t, e.bob, e.bobS, personalName, []PrivacyRecord{at(colMemories, alices), at(colMemories, mine)})
	if out.Erased != 1 || len(out.Failed) != 1 || out.Failed[0].ID != alices.ID || out.Failed[0].Code != "access_denied" {
		t.Fatalf("a member: %+v", out)
	}
	if _, err := e.admin.Get(testCtx, colMemories, e.aliceS, alices.ID); err != nil {
		t.Fatal(err)
	}
	if out = e.erase(t, e.owner, own, personalName, []PrivacyRecord{at(colMemories, alices)}); out.Erased != 1 || len(out.Failed) != 0 {
		t.Fatalf("the administrator: %+v", out)
	}
	if _, err := e.admin.Get(testCtx, colMemories, e.aliceS, alices.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("another person's memory: %v", err)
	}
}

func TestPostgresErasePersonalDataRefusesWhatItCannotTake(t *testing.T) {
	e := newInstalledScopeEnv(t)
	memory := e.store(t, colMemories, Record{Scope: e.aliceS, Kind: "semantic", Text: "Hollis Marrow is my neighbour"})
	item := PrivacyRecord{Collection: colMemories, ID: memory.ID, UserID: e.aliceS.UserID}
	in := func(q string, items ...PrivacyRecord) PrivacyEraseInput {
		return PrivacyEraseInput{Scope: e.aliceS, Query: q, Items: items}
	}
	for name, bad := range map[string]PrivacyEraseInput{
		"no records":                     in(personalName),
		"too many":                       in(personalName, slices.Repeat([]PrivacyRecord{item}, privacyEraseItems+1)...),
		"no phrase":                      in(" ", item),
		"a kind that is not erased here": in(personalName, item, PrivacyRecord{Collection: colHandoffs, ID: "x"}),
		"an unknown kind":                in(personalName, item, PrivacyRecord{Collection: "audit_events", ID: "x"}),
		"no id":                          in(personalName, item, PrivacyRecord{Collection: colMemories}),
	} {
		if code := e.call(t, e.alice, "POST", "/v1/privacy/erase", bad, nil); code != 400 {
			t.Fatalf("%s = %d", name, code)
		}
	}
	e.want(t, 403, e.aliceAI, "POST", "/v1/privacy/erase", in(personalName, item))
	if n := storedMarkerRowsIn(t, e.admin, strings.ToLower(personalName)); n != 1 {
		t.Fatalf("%d records name the person", n)
	}
}

// busyRepo counts its transactions, of which only the first free ones are answered.
type busyRepo struct {
	*Postgres
	free, asked int
}

func (r *busyRepo) Transaction(ctx context.Context, do func(context.Context, Tx) error) error {
	if r.asked++; r.asked > r.free {
		return ErrUnavailable
	}
	return r.Postgres.Transaction(ctx, do)
}

// A server that is too busy is not asked again for every half of a batch, nor for the ones beside a held record.
func TestPostgresErasePersonalDataAsksABusyServerOnce(t *testing.T) {
	e := newInstalledScopeEnv(t)
	own, items := ownersScope(e.project), []PrivacyRecord{}
	for i := range 8 {
		r := e.remember(t, e.owner, e.owner, own, "Hollis Marrow likes seat "+strconv.Itoa(i))
		items = append(items, PrivacyRecord{Collection: colMemories, ID: r.ID, UserID: own.UserID})
	}
	busy := &busyRepo{Postgres: e.app}
	svc := &Service{Repo: busy, Auth: e.svc.Auth}
	for free := range 2 { // busy from the look for held records on, or only when the deletion is asked for
		busy.free, busy.asked = free, 0
		out, err := svc.ErasePersonalData(ContextWithPostgresToken(testCtx, e.owner), e.owner, PrivacyEraseInput{Scope: own, Query: personalName, Items: items})
		if err != nil || out.Erased != 0 || len(out.Failed) != 8 || out.Failed[0].Code != "dependency_unavailable" || busy.asked != free+1 {
			t.Fatalf("%d transactions, %+v %v", busy.asked, out, err)
		}
	}
	held := pgRecord(t, e.admin, colMemories, items[3].ID)
	e.store(t, "jobs", Record{Scope: own, Kind: privacyDeletionKind, Status: JobStatusPending, PrivacyDeletion: &PrivacyDeletion{TargetType: "source_event", State: privacyHeld,
		LegalHoldStatus: privacyHoldHeld, Impact: PrivacyImpact{SourceEventIDs: []string{held.Sources[0].SourceID}}}})
	busy.free, busy.asked = 100, 0
	out, err := svc.ErasePersonalData(ContextWithPostgresToken(testCtx, e.owner), e.owner, PrivacyEraseInput{Scope: own, Query: personalName, Items: items})
	if err != nil || out.Erased != 7 || len(out.Failed) != 1 || out.Failed[0].ID != held.ID || out.Failed[0].Code != privacyCodeHeld || len(out.Deletions) != 1 || busy.asked != 2 {
		t.Fatalf("beside a held one: %d transactions, %+v %v", busy.asked, out, err)
	}
}

// A record that a legal hold or a failed erasure keeps is not reported as going. After a failure it can be erased again.
func TestPostgresPersonalDataOnHoldOrStopped(t *testing.T) {
	e := newInstalledScopeEnv(t)
	own := ownersScope(e.project)
	memory := e.remember(t, e.owner, e.owner, own, "Hollis Marrow is named in a lawsuit")
	items := []PrivacyRecord{{Collection: colMemories, ID: memory.ID, UserID: own.UserID}}
	out := e.erase(t, e.owner, own, personalName, items)
	if out.Erased != 1 || len(out.Deletions) != 1 {
		t.Fatalf("erase = %+v", out)
	}
	id, found := out.Deletions[0].ID, e.personalData(t, e.owner, own, personalName)
	going := found.Erasing
	if len(found.Items) != 0 || going < 2 || found.Held != 0 { // the memory and its source at least
		t.Fatalf("while it goes on: %+v", found)
	}
	if out = e.erase(t, e.owner, own, personalName, items); out.Erased != 1 || len(out.Deletions) != 0 {
		t.Fatalf("a second time: %+v", out)
	}

	job := pgRecord(t, e.admin, colJobs, id)
	hold := PrivacyHoldInput{Scope: own, ExpectedRevision: job.Revision, Reason: "lawsuit", PolicyRef: "case-7"}
	e.want(t, 200, e.owner, "POST", "/v1/privacy/deletions/"+id+"/hold", hold)
	if found = e.personalData(t, e.owner, own, personalName); len(found.Items) != 0 || found.Erasing != 0 || found.Held != going {
		t.Fatalf("on hold: %+v", found)
	}
	if out = e.erase(t, e.owner, own, personalName, items); out.Erased != 0 || len(out.Failed) != 1 || out.Failed[0].Code != privacyCodeHeld {
		t.Fatalf("erase on hold: %+v", out)
	}

	job = pgRecord(t, e.admin, colJobs, id)
	job.Status, job.PrivacyDeletion.State, job.PrivacyDeletion.LegalHoldStatus = JobStatusFailed, privacyFailed, privacyHoldReleased
	job.Revision++
	if err := e.admin.Replace(testCtx, colJobs, job, job.Revision-1); err != nil {
		t.Fatal(err)
	}
	if found = e.personalData(t, e.owner, own, personalName); len(found.Items) != going || found.Erasing+found.Held != 0 {
		t.Fatalf("after a failure: %+v", found)
	}
	out = e.erase(t, e.owner, own, personalName, items)
	if out.Erased != 1 || len(out.Deletions) != 1 || out.Deletions[0].ID == id {
		t.Fatalf("erase again: %+v", out)
	}
	e.workUntil(t, func() bool {
		return pgRecord(t, e.admin, colJobs, out.Deletions[0].ID).PrivacyDeletion.State == privacyWaiting
	})
	if n := storedMarkerRowsIn(t, e.admin, personalName); n != 0 {
		t.Fatalf("%d records still name the person", n)
	}
}

// Before anything goes, a dry run names what else rests on the same sources: here another memory and a skill version.
func TestPostgresErasePersonalDataDryRun(t *testing.T) {
	e := newInstalledScopeEnv(t)
	own := ownersScope(e.project)
	memory := e.remember(t, e.owner, e.owner, own, "Hollis Marrow likes the window seat")
	sibling := e.store(t, colMemories, Record{Scope: own, Kind: "semantic", Text: "The window seat is by the garden", Sources: memory.Sources})
	skill := e.store(t, "skill_versions", Record{Scope: own, Kind: "skill", Text: "Ask before moving seats", SourceEventID: memory.Sources[0].SourceID})
	before := len(pgCollection(t, e.admin, colJobs))
	in := PrivacyEraseInput{Scope: own, Query: personalName, Items: []PrivacyRecord{{Collection: colMemories, ID: memory.ID, UserID: own.UserID}}, DryRun: true}
	var out PrivacyEraseOutput
	if code := e.call(t, e.owner, "POST", "/v1/privacy/erase", in, &out); code != 200 {
		t.Fatalf("dry run = %d", code)
	}
	for _, r := range []PrivacyRecord{{Collection: colMemories, ID: sibling.ID, UserID: own.UserID}, {Collection: "skill_versions", ID: skill.ID, UserID: own.UserID}, {Collection: "sources", ID: memory.Sources[0].SourceID, UserID: own.UserID}} {
		if !slices.Contains(out.Takes, r) {
			t.Errorf("%+v is not named in %+v", r, out.Takes)
		}
	}
	if out.Erased != 1 || len(out.Failed)+len(out.Deletions) != 0 || slices.Contains(out.Takes, in.Items[0]) {
		t.Errorf("dry run = %+v", out)
	}
	if r := pgRecord(t, e.admin, colMemories, memory.ID); r.PrivacyQuarantined || len(pgCollection(t, e.admin, colJobs)) != before {
		t.Error("a dry run changed something")
	}
}

// dryRun is what erasing the records would take, without erasing them.
func (e *userScopeEnv) dryRun(t *testing.T, scope Scope, q string, items ...PrivacyRecord) PrivacyEraseOutput {
	t.Helper()
	var out PrivacyEraseOutput
	if code := e.call(t, e.owner, "POST", "/v1/privacy/erase", PrivacyEraseInput{Scope: scope, Query: q, Items: items, DryRun: true}, &out); code != 200 {
		t.Fatalf("dry run = %d", code)
	}
	return out
}

// What was written from a memory goes with it, whether it rests on a source or not: the dry run names all of it, the
// rule everyone shares among it, and nothing that stays.
func TestPostgresErasePersonalDataDryRunNamesWhatWasWrittenFromAMemory(t *testing.T) {
	e := newInstalledScopeEnv(t)
	own := ownersScope(e.project)
	at := func(col string, r Record) PrivacyRecord {
		return PrivacyRecord{Collection: col, ID: r.ID, UserID: r.Scope.UserID, AgentID: r.Scope.AgentID}
	}
	cites := func(col string, r Record) []Ref { return []Ref{{Collection: col, ID: r.ID, Revision: 1}} }
	rule := func(from Record, text string, independent bool) Record {
		return e.store(t, colDirectives, Record{Scope: e.project, Kind: "directive", Text: text, Proposal: &cites(colMemories, from)[0],
			Directive: &Directive{Title: "Rule", AppliesTo: "both", SourceScope: &from.Scope, SourceRule: "x", Independent: independent}})
	}
	page := func(refs []Ref) Record {
		return e.store(t, colMentalModels, Record{ID: "mm_" + ID(), Scope: own, Kind: mentalModelKind, MentalModel: &MentalModelData{Title: "Seats", Query: "Who sits where?", Active: &DerivedRevision{Version: 1, Text: "By the window", Citations: refs}}})
	}
	bare := e.store(t, colMemories, Record{Scope: own, Kind: "semantic", Text: "Always give Hollis Marrow the window seat"})
	other := e.store(t, colMemories, Record{Scope: own, Kind: "semantic", Text: "The office has windows"})
	merged := e.store(t, colMemories, Record{Scope: own, Kind: "semantic", Text: "Someone sits by the window", DreamDerivedFrom: []string{bare.ID, other.ID}})
	again := e.store(t, "memory_candidates", Record{Scope: own, Kind: "semantic", Status: "candidate", Text: "Windows matter", DreamDerivedFrom: []string{merged.ID}})
	seen := e.store(t, colObservations, Record{ID: "ob_" + ID(), Scope: own, Kind: observationKind, Text: "Seats matter", Observation: &ObservationData{SourceMemories: cites(colMemories, merged)}})
	digest := e.store(t, colTopicDigests, Record{Scope: own, Kind: digestKindTopic, Text: "Seats", Digest: &DigestData{Title: "Seats", Members: cites(colMemories, bare)}})
	goes := []PrivacyRecord{at(colMemories, merged), at("memory_candidates", again), at(colObservations, seen), at(colTopicDigests, digest),
		at(colDirectives, rule(bare, bare.Text, false)), at(colDirectives, rule(merged, merged.Text, true)), at(colMentalModels, page(cites(colObservations, seen)))}
	// What a person wrote anew, and what was made of other memories, stays.
	stays := []PrivacyRecord{at(colDirectives, rule(bare, "Never move seats", true)), at(colDirectives, rule(other, other.Text, false)), at(colMentalModels, page(cites(colMemories, other)))}

	sourced := e.remember(t, e.owner, e.owner, own, "Always greet Hollis Marrow first")
	more := []PrivacyRecord{at(colDirectives, rule(sourced, sourced.Text, false)), at(colMentalModels, page(cites(colMemories, sourced)))}

	named := e.dryRun(t, own, personalName, at(colMemories, bare))
	if len(named.Takes) != len(goes) || slices.ContainsFunc(goes, func(r PrivacyRecord) bool { return !slices.Contains(named.Takes, r) }) {
		t.Fatalf("without a source: %+v instead of %+v", named.Takes, goes)
	}
	named = e.dryRun(t, own, personalName, at(colMemories, sourced))
	for _, r := range more {
		if !slices.Contains(named.Takes, r) {
			t.Fatalf("with a source: %+v is not named in %+v", r, named.Takes)
		}
	}
	if slices.ContainsFunc(slices.Concat(goes, stays), func(r PrivacyRecord) bool { return slices.Contains(named.Takes, r) }) {
		t.Fatalf("with a source: too much is named: %+v", named.Takes)
	}

	// The dry run said the truth.
	if out := e.erase(t, e.owner, own, personalName, []PrivacyRecord{at(colMemories, bare)}); out.Erased != 1 {
		t.Fatalf("erase = %+v", out)
	}
	says := func(r PrivacyRecord) bool {
		rec, err := e.admin.Get(testCtx, r.Collection, Scope{WorkspaceID: own.WorkspaceID, ProjectID: own.ProjectID, UserID: r.UserID, AgentID: r.AgentID}, r.ID)
		return err == nil && (rec.Text != "" || rec.MentalModel != nil && rec.MentalModel.Active != nil)
	}
	for _, r := range goes {
		if says(r) {
			t.Errorf("%+v was named and is still there", r)
		}
	}
	for _, r := range stays {
		if !says(r) {
			t.Errorf("%+v was not named and is gone", r)
		}
	}
}

// A legal hold on something that would go along is named as what it is, and nothing is promised to go.
func TestPostgresErasePersonalDataNamesAHoldOnWhatGoesAlong(t *testing.T) {
	e := newInstalledScopeEnv(t)
	own := ownersScope(e.project)
	memory := e.remember(t, e.owner, e.owner, own, "Hollis Marrow likes the window seat")
	sibling := e.store(t, colMemories, Record{Scope: own, Kind: "semantic", Text: "The window seat is by the garden", Sources: memory.Sources})
	e.store(t, colJobs, Record{Scope: own, Kind: privacyDeletionKind, Status: JobStatusPending, PrivacyDeletion: &PrivacyDeletion{State: privacyHeld, TargetType: "source_event",
		LegalHoldStatus: privacyHoldHeld, Impact: PrivacyImpact{Records: []Ref{{Collection: colMemories, ID: sibling.ID, Revision: 1}}}}})
	item := PrivacyRecord{Collection: colMemories, ID: memory.ID, UserID: own.UserID}
	for name, out := range map[string]PrivacyEraseOutput{"dry run": e.dryRun(t, own, personalName, item), "erase": e.erase(t, e.owner, own, personalName, []PrivacyRecord{item})} {
		if out.Erased != 0 || len(out.Takes) != 0 || len(out.Deletions) != 0 || len(out.Failed) != 1 || out.Failed[0].Code != privacyCodeHeld {
			t.Errorf("%s = %+v", name, out)
		}
	}
}

// A page of a wiki of any size can be erased, and a page that was not written for long loses its link to it.
func TestPostgresErasePersonalDataInALargeWiki(t *testing.T) {
	e := newInstalledScopeEnv(t)
	own, now := ownersScope(e.project), time.Now().UTC().Truncate(time.Millisecond)
	page := func(slug, title, text string, links ...string) Record {
		body := &WikiBody{Title: title, Text: text, Links: links, By: "team:owner", At: now}
		return e.store(t, colWikiPages, Record{ID: wikiPageID(own, slug), Scope: own, Kind: "wiki_page", Text: text, Wiki: &WikiRecord{Page: &WikiPage{Slug: slug, Type: "concept", ReviewState: "reviewed", Reviewed: body}}})
	}
	page("hollis-marrow", "Hollis Marrow", "Lives by the garden.")
	old := page("garden", "Garden", "Ask [[hollis-marrow]].", "hollis-marrow")
	folder := e.store(t, colWikiPages, Record{Scope: own, Kind: "wiki_folder", Wiki: &WikiRecord{Folder: &WikiFolder{Path: "notes"}}})
	if _, err := e.admin.q().Exec(testCtx, `INSERT INTO memory_records(collection,id,workspace_id,project_id,user_id,agent_id,revision,status,kind,payload,doc,updated_at)
 SELECT collection,id||'-'||n,workspace_id,project_id,user_id,agent_id,revision,status,kind,convert_to(replace(convert_from(payload,'UTF8'),id,id||'-'||n),'UTF8'),replace(doc::text,id,id||'-'||n)::jsonb,now()+interval '1 hour' FROM memory_records, generate_series(1,$2) n WHERE id=$1`, folder.ID, wikiListLimit); err != nil {
		t.Fatal(err)
	}
	item := PrivacyRecord{Collection: colWikiPages, ID: wikiPageID(own, "hollis-marrow"), UserID: own.UserID}
	if out := e.dryRun(t, own, personalName, item); out.Erased != 1 || len(out.Failed) != 0 {
		t.Fatalf("dry run = %+v", out)
	}
	if out := e.erase(t, e.owner, own, personalName, []PrivacyRecord{item}); out.Erased != 1 || len(out.Failed) != 0 {
		t.Fatalf("erase = %+v", out)
	}
	if r := pgRecord(t, e.admin, colWikiPages, old.ID); strings.Contains(r.Text, "[[") || len(r.Wiki.Page.Reviewed.Links) != 0 {
		t.Fatalf("the other page still links to it: %q", r.Text)
	}
}
