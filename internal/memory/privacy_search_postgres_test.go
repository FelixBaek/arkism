package memory

import (
	"bytes"
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"maps"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// Finding and erasing one person's data in a whole space, on a database with the rights of a real install. The made-up
// person is Hollis Marrow. team:owner administers the project, team:alice and team:bob are members.

const personalName = "Hollis Marrow"

// personalData reads every answer of a search and joins them.
func (e *userScopeEnv) personalData(t *testing.T, token string, scope Scope, q string) PrivacySearchOutput {
	t.Helper()
	all := PrivacySearchOutput{}
	for cursor, calls := "", 0; calls < 200; calls++ {
		var page PrivacySearchOutput
		if code := e.call(t, token, "POST", "/v1/privacy/search", PrivacySearchInput{Scope: scope, Query: q, Cursor: cursor}, &page); code != 200 {
			t.Fatalf("search for %q = %d", q, code)
		}
		all.add(page)
		if cursor = page.Next; cursor == "" {
			return all
		}
	}
	t.Fatal("the search does not end")
	return all
}

func (out *PrivacySearchOutput) add(page PrivacySearchOutput) {
	out.Items, out.Denied = append(out.Items, page.Items...), append(out.Denied, page.Denied...)
	out.Covers, out.Erasing, out.Held, out.Unreadable = page.Covers, out.Erasing+page.Erasing, out.Held+page.Held, out.Unreadable+page.Unreadable
}

// where counts the records found: store and level to how many.
func (out PrivacySearchOutput) where() map[string]int {
	n := map[string]int{}
	for _, it := range out.Items {
		n[strings.Trim(it.Collection+" "+it.UserID+" "+it.AgentID, " ")]++
	}
	return n
}

func (out PrivacySearchOutput) records(collections ...string) []PrivacyRecord {
	list := []PrivacyRecord{}
	for _, it := range out.Items {
		if it.Erasable && (len(collections) == 0 || slices.Contains(collections, it.Collection)) {
			list = append(list, it.PrivacyRecord)
		}
	}
	return list
}

// store puts a record straight into the database, as the server had written it.
func (e *userScopeEnv) store(t *testing.T, col string, r Record) Record {
	t.Helper()
	r.Status, r.Revision = cmp.Or(r.Status, statusActive), max(r.Revision, 1)
	if r.ID == "" {
		r.ID = ID()
	}
	if err := e.admin.Insert(testCtx, col, r); err != nil {
		t.Fatalf("%s: %v", col, err)
	}
	return r
}

// say puts one record that names the person and one that does not into every store the search reads.
func (e *userScopeEnv) say(t *testing.T, scope Scope) {
	t.Helper()
	for _, col := range privacyStores {
		for _, text := range []string{"About HOLLIS marrow", "Nobody is named"} {
			switch id := ID(); col {
			case storeEntities:
				if err := e.admin.PutNamedEntity(testCtx, scope, NamedEntity{ID: id, Name: text, Type: "person", Aliases: []string{}}); err != nil {
					t.Fatal(err)
				}
			case storeRelations:
				edge := KnowledgeRelation{KnowledgeRelationInput: KnowledgeRelationInput{Scope: scope, Source: GraphEntity{"person", text}, Target: GraphEntity{"task", id}, Relation: "works_on", Evidence: Ref{Collection: colMemories, ID: id, Revision: 1}}, AssertedBy: "hollis marrow"}
				if err := e.admin.PutKnowledgeRelation(testCtx, edge); err != nil {
					t.Fatal(err)
				}
			case storeRetrievalTraces:
				if err := e.admin.InsertRetrievalTrace(testCtx, RetrievalTrace{ID: id, Scope: scope, Kind: "recall", Query: text, CreatedAt: time.Now()}); err != nil {
					t.Fatal(err)
				}
			default:
				e.store(t, col, Record{ID: id, Scope: scope, Kind: "note", Text: text, CreatedBy: "hollis marrow"})
			}
		}
	}
}

// A search names every record of the space that the person may read, in whatever store it is, and no other. It is the
// same when the server has no time at all and hands over after every record.
func TestPostgresPersonalDataSearchReadsEveryStoreAndLevel(t *testing.T) {
	e := newInstalledScopeEnv(t)
	aliceAgent := e.aliceS
	aliceAgent.AgentID = "codex"
	elsewhere := Scope{WorkspaceID: e.project.WorkspaceID, ProjectID: "another"}
	for _, scope := range []Scope{e.project, e.aliceS, aliceAgent, e.bobS, elsewhere} {
		e.say(t, scope)
	}
	want := func(levels ...string) map[string]int {
		out := map[string]int{}
		for _, col := range privacyStores {
			for _, level := range levels {
				out[strings.Trim(col+" "+level, " ")] = 1
			}
		}
		return out
	}
	own := Scope{WorkspaceID: e.project.WorkspaceID, ProjectID: e.project.ProjectID, UserID: "team:owner"}
	for _, c := range []struct {
		name, token string
		scope       Scope
		covers      string
		want        map[string]int
	}{
		{"administrator", e.owner, own, spaceCoversEveryone, want("", "team:alice", "team:alice codex", "team:bob")},
		{"member", e.alice, e.aliceS, spaceCoversOwn, want("", "team:alice", "team:alice codex")},
		{"another member", e.bob, e.bobS, spaceCoversOwn, want("", "team:bob")},
	} {
		got := e.personalData(t, c.token, c.scope, " hollis MARROW ")
		if !maps.Equal(got.where(), c.want) || got.Covers != c.covers || len(got.Denied) != 0 || got.Unreadable != 0 || got.Erasing != 0 {
			t.Fatalf("%s finds %v covers %s, denied %v, %d unreadable, %d erasing", c.name, got.where(), got.Covers, got.Denied, got.Unreadable, got.Erasing)
		}
		hurried, answers := PrivacySearchOutput{}, 0
		for cursor := ""; answers == 0 || cursor != ""; answers++ {
			page, err := e.svc.searchPersonalData(ContextWithPostgresToken(testCtx, c.token), c.token, PrivacySearchInput{Scope: c.scope, Query: personalName, Cursor: cursor}, time.Time{})
			if err != nil || len(page.Items) > 1 || (page.Next == "") != (page.Store == "") {
				t.Fatalf("answer %d: %d items, %v", answers, len(page.Items), err)
			}
			hurried.add(page)
			cursor = page.Next
		}
		if !maps.Equal(hurried.where(), c.want) || answers < len(c.want) {
			t.Fatalf("%s without time finds %v in %d answers", c.name, hurried.where(), answers)
		}
	}
	if got := e.personalData(t, e.owner, own, "nowhere to be found"); len(got.Items) != 0 {
		t.Fatalf("found %v", got.where())
	}
}

// Who searched is kept, what they searched for is not. Only a person who may erase can search, and a store the
// caller may not read is named.
func TestPostgresPersonalDataSearchKeepsToTheCallersRights(t *testing.T) {
	e := newInstalledScopeEnv(t)
	e.say(t, e.project)
	own := ownersScope(e.project)
	clerk, reader, blind := testPrincipalToken("privacy clerk"), testPrincipalToken("privacy reader"), testPrincipalToken("privacy blind")
	e.grant(t, e.project, "team:clerk", roleHuman, clerk, "db:read", "db:write", "delete:sources", "read:sources", "read:memories")
	e.grant(t, e.project, "team:reader", roleHuman, reader, "db:read", "db:write", "read:sources", "read:memories")
	e.grant(t, e.project, "team:blind", roleHuman, blind, "db:write", "delete:sources", "read:sources", "read:memories")
	got := e.personalData(t, clerk, e.project, personalName)
	if !maps.Equal(got.where(), map[string]int{"sources": 1, "memories": 1, storeRelations: 1}) || len(got.Denied) != len(privacyStores)-3 || slices.Contains(got.Denied, "memories") {
		t.Fatalf("a clerk finds %v, denied %v", got.where(), got.Denied)
	}
	in := PrivacySearchInput{Scope: e.project, Query: personalName}
	for name, token := range map[string]string{"one who may not erase": reader, "one the database shows nothing": blind, "an agent": e.aliceAI} {
		if code := e.call(t, token, "POST", "/v1/privacy/search", in, nil); code != 403 {
			t.Fatalf("%s may search: %d", name, code)
		}
	}
	e.want(t, 403, e.bob, "POST", "/v1/privacy/search", PrivacySearchInput{Scope: e.aliceS, Query: personalName})
	e.want(t, 400, e.owner, "POST", "/v1/privacy/search", PrivacySearchInput{Scope: own, Query: "x"})

	// a cursor belongs to one search of one person
	ctx := ContextWithPostgresToken(testCtx, e.owner)
	first, err := e.svc.searchPersonalData(ctx, e.owner, PrivacySearchInput{Scope: own, Query: personalName}, time.Time{})
	if err != nil || first.Next == "" {
		t.Fatalf("first answer = %+v %v", first, err)
	}
	e.want(t, 200, e.owner, "POST", "/v1/privacy/search", PrivacySearchInput{Scope: own, Query: personalName, Cursor: first.Next})
	e.want(t, 400, e.owner, "POST", "/v1/privacy/search", PrivacySearchInput{Scope: own, Query: "someone else", Cursor: first.Next})
	e.want(t, 400, e.alice, "POST", "/v1/privacy/search", PrivacySearchInput{Scope: e.aliceS, Query: personalName, Cursor: first.Next})

	rows, err := e.admin.q().Query(testCtx, `SELECT doc::text FROM memory_records WHERE collection='audit_events' AND doc::text LIKE '%privacy:search%'`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	searches := 0
	for ; rows.Next(); searches++ {
		var doc string
		if err := rows.Scan(&doc); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(strings.ToLower(doc), "hollis") || strings.Contains(doc, "someone else") {
			t.Fatalf("the audit entry says what was searched for: %s", doc)
		}
	}
	if searches != 2 { // the clerk's and the owner's: going on is part of the same search
		t.Fatalf("%d searches in the audit log", searches)
	}
}

// keepConversation stores a conversation original in parts of a megabyte, as the hooks do.
func (e *userScopeEnv) keepConversation(t *testing.T, token string, scope Scope, session, format string, raw []byte, extract string) string {
	t.Helper()
	id, chunks := ContentHash(session+scope.UserID), []string{}
	for part := range slices.Chunk(raw, SessionArchiveChunkSize) {
		var out SessionArchiveChunkOutput
		if code := e.call(t, token, "POST", "/v1/session-archives/chunks", SessionArchiveChunkInput{Scope: scope, ParentID: id, SHA256: ContentHash(string(part)), Data: base64.StdEncoding.EncodeToString(part)}, &out); code >= 300 {
			t.Fatalf("chunk = %d", code)
		}
		chunks = append(chunks, out.ID)
	}
	if code := e.call(t, token, "POST", "/v1/session-archives/commit", SessionArchiveCommitInput{Scope: scope, ID: id, SessionID: session, Device: "test", Origin: "codex", Format: format, ObservedAt: time.Now().UTC().Truncate(time.Millisecond), SHA256: ContentHash(string(raw)), Chunks: chunks, Text: extract}, nil); code >= 300 {
		t.Fatalf("commit = %d", code)
	}
	return id
}

// The record of a conversation shows a short extract. What a tool answered, or what was said early in a long one, is only
// in the kept original, which the search reads to its end, over several answers when it is long.
func TestPostgresPersonalDataSearchReadsKeptConversations(t *testing.T) {
	e := newInstalledScopeEnv(t)
	e.svc.SessionArchiveKey = bytes.Repeat([]byte{7}, 32)
	own := ownersScope(e.project)
	line := func(text string) []byte {
		raw, err := json.Marshal(map[string]string{"role": "tool", "content": text})
		if err != nil {
			t.Fatal(err)
		}
		return append(raw, '\n')
	}
	filler := func(size int) []byte { return bytes.Repeat(line(strings.Repeat("x", 1000)), size/1030) }
	border := func(said string) []byte { // the name lies on the border of the second and the third part
		head := filler(2*SessionArchiveChunkSize - 40<<10)
		pad := 2*SessionArchiveChunkSize - len(head) - len(`{"content":"`) - 6
		return slices.Concat(head, line(strings.Repeat("y", pad)+said), filler(3*SessionArchiveChunkSize))
	}
	kept := map[string]string{
		"tool answer": e.keepConversation(t, e.owner, own, "tool answer", "jsonl", slices.Concat(filler(SessionArchiveChunkSize), line("row 7: Hollis Marrow, garden street")), "user: read the table"),
		"border":      e.keepConversation(t, e.owner, own, "border", "jsonl", border("HOLLIS MARROW"), "user: read the long table"),
		"escaped":     e.keepConversation(t, e.owner, own, "escaped", "jsonl", []byte(`{"role":"user","content":"{\"to\":\"\\u0048ollis Marrow\"}"}`+"\n"), "user: a letter"),
	}
	e.keepConversation(t, e.owner, own, "nobody", "jsonl", border("nobody"), "user: hello")
	names := func(out PrivacySearchOutput) []string {
		ids := []string{}
		for name, id := range kept {
			if slices.ContainsFunc(out.Items, func(it PrivacyFinding) bool { return it.ID == id && it.Collection == colSessionArchives && it.Erasable }) {
				ids = append(ids, name)
			}
		}
		return sortedCopy(ids)
	}
	want := []string{"border", "escaped", "tool answer"}
	if got := e.personalData(t, e.owner, own, personalName); len(got.Items) != 3 || !slices.Equal(names(got), want) {
		t.Fatalf("found %v %v", names(got), got.where())
	}
	hurried, answers, inside := PrivacySearchOutput{}, 0, 0
	for cursor := ""; answers == 0 || cursor != ""; answers++ {
		page, err := e.svc.searchPersonalData(ContextWithPostgresToken(testCtx, e.owner), e.owner, PrivacySearchInput{Scope: own, Query: personalName, Cursor: cursor}, time.Time{})
		if err != nil || answers > 200 {
			t.Fatalf("answer %d: %v", answers, err)
		}
		raw, _ := base64.RawURLEncoding.DecodeString(page.Next)
		var at privacySearchMark
		if _ = json.Unmarshal(raw, &at); at.Part > 0 {
			inside++
		}
		hurried.add(page)
		cursor = page.Next
	}
	if len(hurried.Items) != 3 || !slices.Equal(names(hurried), want) || inside < 4 {
		t.Fatalf("without time: %v, %d answers ended inside a conversation", names(hurried), inside)
	}

	// Without the key that sealed them, the server says how many it could not look into.
	e.svc.SessionArchiveKey = bytes.Repeat([]byte{8}, 32)
	if got := e.personalData(t, e.owner, own, personalName); len(got.Items) != 0 || got.Unreadable != 4 {
		t.Fatalf("with another key: %v, %d unreadable", got.where(), got.Unreadable)
	}
}

// The database cannot read an encrypted space, so the server opens its records to look into them.
func TestPostgresPersonalDataSearchReadsAnEncryptedSpace(t *testing.T) {
	e := newInstalledScopeEnv(t)
	for _, p := range []*Postgres{e.admin, e.app} {
		p.SetSpaceKeys(testSpaceKeys(t, 1))
	}
	own, on := ownersScope(e.project), spaceEncryptionOn
	if _, err := e.svc.PutSpaceConfig(ContextWithPostgresToken(testCtx, e.owner), e.owner, e.project, SpaceConfigInput{ExpectedRevision: -1, Encryption: &on}, false); err != nil {
		t.Fatal(err)
	}
	e.store(t, colMemories, Record{Scope: own, Kind: "semantic", Text: "Hollis Marrow likes tea"})
	e.store(t, colMemories, Record{Scope: own, Kind: "semantic", Text: "Nobody likes coffee"})
	if n := storedMarkerRowsIn(t, e.admin, "hollis"); n != 0 {
		t.Fatalf("%d records are not sealed", n)
	}
	if got := e.personalData(t, e.owner, own, personalName); !maps.Equal(got.where(), map[string]int{"memories team:owner": 1}) || got.Unreadable != 0 {
		t.Fatalf("found %v, %d unreadable", got.where(), got.Unreadable)
	}
	e.app.SetSpaceKeys(testSpaceKeys(t, 2))
	if got := e.personalData(t, e.owner, own, personalName); len(got.Items) != 0 || got.Unreadable != 2 {
		t.Fatalf("with another key: %v, %d unreadable", got.where(), got.Unreadable)
	}
}

// A text that is JSON itself, such as what a tool answered, may write its letters as numbers. They are found all the
// same, shown as letters, and erased.
func TestPostgresPersonalDataInJSONText(t *testing.T) {
	e := newInstalledScopeEnv(t)
	own := ownersScope(e.project)
	once := e.store(t, colMemories, Record{Scope: own, Kind: "semantic", Text: `{"name":"\ud64d\uae38\ub3d9","seat":"window"}`})
	twice := e.store(t, colMemories, Record{Scope: own, Kind: "semantic", Text: `{"answer":"{\"name\":\"\\ud64d\\uae38\\ub3d9\"}"}`})
	e.store(t, colMemories, Record{Scope: own, Kind: "semantic", Text: `{"name":"\ud64d\uae38"}`})
	cyrillic := e.store(t, colMemories, Record{Scope: own, Kind: "semantic", Text: `{"name":"\u0418\u0432\u0430\u043d"}`})
	found := e.personalData(t, e.owner, own, "홍길동")
	if len(found.Items) != 2 {
		t.Fatalf("found %+v", found.Items)
	}
	for _, f := range found.Items {
		if !strings.Contains(f.Passage, "홍길동") {
			t.Errorf("%s is shown as %q", f.ID, f.Passage)
		}
	}
	if found := e.personalData(t, e.owner, own, "Иван"); len(found.Items) != 1 || found.Items[0].ID != cyrillic.ID {
		t.Fatalf("found %+v", found.Items)
	}
	if out := e.erase(t, e.owner, own, "홍길동", found.records()); out.Erased != 2 {
		t.Fatalf("erase = %+v", out)
	}
	for _, r := range []Record{once, twice} {
		if left, err := e.admin.Get(testCtx, colMemories, own, r.ID); err == nil && left.Text != "" {
			t.Errorf("%s still says %q", r.ID, left.Text)
		}
	}
}

// storedMarkerRowsIn counts the stored records whose bytes or searchable columns say marker, audit entries aside.
func storedMarkerRowsIn(t *testing.T, p *Postgres, marker string) int {
	t.Helper()
	var n int
	if err := p.pool.QueryRow(testCtx, `SELECT count(*) FROM memory_records WHERE collection<>'audit_events' AND strpos(lower(convert_from(payload,'UTF8')||doc::text||COALESCE(search_tokens::text,'')),lower($1))>0`, marker).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// planOf runs a statement with EXPLAIN as one caller of the app: row security keeps some indexes out of use.
func (e *userScopeEnv) planOf(t *testing.T, token, sql string, args ...any) (plan string) {
	t.Helper()
	if err := e.app.ReadTransaction(ContextWithPostgresToken(testCtx, token), func(ctx context.Context, tx Tx) error {
		rows, err := tx.(*Postgres).q().Query(ctx, `EXPLAIN (ANALYZE, COSTS OFF, TIMING OFF) `+sql, args...)
		if err != nil {
			return err
		}
		lines, err := pgx.CollectRows(rows, pgx.RowTo[string])
		plan = strings.Join(lines, "\n")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return plan
}

// readsManyRows reports whether a step of the plan reads rows by the hundred to leave them out.
func readsManyRows(plan string) bool {
	return regexp.MustCompile(`Rows Removed by [\w ]+: \d{3}`).MatchString(plan) || strings.Contains(plan, "Seq Scan on memory_records")
}

// A member's search reads the shared level and their own, however much the others keep, and one deletion reads what
// rests on its sources, however much the level holds.
func TestPostgresPersonalDataReadsNoOtherRows(t *testing.T) {
	e := newInstalledScopeEnv(t)
	seed := e.store(t, colMemories, Record{Scope: e.aliceS, Kind: "semantic", Text: "Nobody is named"})
	if _, err := e.admin.q().Exec(testCtx, `INSERT INTO memory_records(collection,id,workspace_id,project_id,user_id,agent_id,revision,status,kind,payload,doc)
 SELECT collection,id||'-'||n,workspace_id,project_id,user_id,agent_id,revision,status,kind,payload,doc FROM memory_records, generate_series(1,1500) n WHERE id=$1`, seed.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.admin.q().Exec(testCtx, `INSERT INTO memory_records(collection,id,workspace_id,project_id,user_id,agent_id,revision,status,kind,payload,doc)
 SELECT 'audit_events',id||'-'||n,workspace_id,project_id,'team:bob',agent_id,revision,status,kind,payload,doc FROM memory_records, generate_series(1,1500) n WHERE id=$1`, seed.ID); err != nil {
		t.Fatal(err)
	}
	mine := e.store(t, colMemories, Record{Scope: e.bobS, Kind: "semantic", Text: "Hollis Marrow is loud"})
	if _, err := e.admin.q().Exec(testCtx, `ANALYZE memory_records`); err != nil {
		t.Fatal(err)
	}
	q := privacyRowsQuery{Store: colMemories, Space: e.bobS, Users: []string{"team:bob", "", "team:bob"}, Phrase: mustPhrase(t, personalName), Limit: 10}
	rows, last, seen, err := e.admin.PrivacyRows(testCtx, q)
	if err != nil || seen != 1 || len(rows) != 1 || rows[0].ID != mine.ID || last != rows[0].privacyKey {
		t.Fatalf("read %d rows to %+v, found %v: %v", seen, last, rows, err)
	}
	user := "team:bob"
	plan := e.planOf(t, e.bob, privacyRowsSQL(colMemories, true, false), e.bobS.WorkspaceID, e.bobS.ProjectID, q.Phrase.stored, user, nil, "", "", "", 10, colMemories, false)
	if readsManyRows(plan) {
		t.Fatalf("the search reads other rows:\n%s", plan)
	}
	plan = e.planOf(t, e.bob, privacyImpactRecordsSQL, e.bobS.WorkspaceID, e.bobS.ProjectID, user, "", []string{"nowhere"}, []string{"no-trace"}, []string{}, privacyCitingStores, 1000)
	if readsManyRows(plan) {
		t.Fatalf("a deletion reads the audit log:\n%s", plan)
	}
	plan = e.planOf(t, e.bob, privacyStillCitingSQL, e.bobS.WorkspaceID, e.bobS.ProjectID, user, "", []string{"nowhere"}, privacyCitingStores)
	if readsManyRows(plan) {
		t.Fatalf("the check of a deletion reads the audit log:\n%s", plan)
	}
}

// slowRows is a database on which more than a few rows take too long.
type slowRows struct {
	*Postgres
	fast  int
	asked []int
}

func (r *slowRows) PrivacyRows(ctx context.Context, q privacyRowsQuery) ([]privacyRow, privacyKey, int, error) {
	if r.asked = append(r.asked, q.Limit); q.Within > 0 && q.Limit > r.fast {
		return nil, q.After, 0, errPrivacySlow
	}
	return r.Postgres.PrivacyRows(ctx, q)
}

func TestPostgresPersonalDataSearchGetsOnWithSlowRows(t *testing.T) {
	e := newInstalledScopeEnv(t)
	own := ownersScope(e.project)
	for range 25 {
		e.store(t, colMemories, Record{Scope: own, Kind: "semantic", Text: "Hollis Marrow likes tea"})
	}
	slow := &slowRows{Postgres: e.app, fast: 10}
	svc := &Service{Repo: slow, Auth: e.svc.Auth}
	found := 0
	for cursor, answers := "", 0; answers == 0 || cursor != ""; answers++ {
		out, err := svc.searchPersonalData(ContextWithPostgresToken(testCtx, e.owner), e.owner, PrivacySearchInput{Scope: own, Query: personalName, Cursor: cursor}, time.Time{})
		if err != nil || answers > 500 {
			t.Fatalf("answer %d: %v", answers, err)
		}
		found += len(out.Items)
		cursor = out.Next
	}
	if found != 25 {
		t.Fatalf("found %d of 25", found)
	}
	if n := len(slow.asked); n > 3*len(privacyStores)+25 { // the cursor remembers how many rows are fast
		t.Fatalf("%d statements", n)
	}

	// The database ends a statement in time.
	tx, err := e.admin.pool.Begin(testCtx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(testCtx) }()
	if _, err := tx.Exec(testCtx, `LOCK TABLE memory_records IN ACCESS EXCLUSIVE MODE`); err != nil {
		t.Fatal(err)
	}
	q := privacyRowsQuery{Store: colMemories, Space: own, Phrase: mustPhrase(t, personalName), Limit: 10, Within: 50 * time.Millisecond}
	if _, _, _, err := e.admin.PrivacyRows(testCtx, q); !errors.Is(err, errPrivacySlow) {
		t.Fatalf("a statement without end = %v", err)
	}
}

// The person sees what a record says before they erase it: the words around the phrase, not a secret or a restricted text.
func TestPostgresPersonalDataSearchShowsPassages(t *testing.T) {
	e := newInstalledScopeEnv(t)
	own := ownersScope(e.project)
	want := map[string]PrivacyFinding{}
	add := func(text, sensitivity string, partial bool, passage string) {
		r := e.store(t, colMemories, Record{Scope: own, Kind: "semantic", Text: text, Sensitivity: sensitivity})
		want[r.ID] = PrivacyFinding{Partial: partial, Passage: passage}
	}
	add("Marie  signs\nthe annual plan", "", false, "Marie signs the annual plan")
	add("Mariella signs it", "", true, "Mariella signs it")
	add("Marie is ill", "restricted", false, "")
	e.store(t, colMemories, Record{Scope: own, Kind: "semantic", Text: "Nobody signs"})
	got := e.personalData(t, e.owner, own, "marie")
	if len(got.Items) != len(want) {
		t.Fatalf("found %+v", got.Items)
	}
	for _, it := range got.Items {
		if w := want[it.ID]; it.Partial != w.Partial || it.Passage != w.Passage {
			t.Errorf("%+v, want %+v", it, w)
		}
	}
	e.store(t, colMemories, Record{Scope: own, Kind: "semantic", Text: "We cannot plan the channel"})
	if got := e.personalData(t, e.owner, own, "Ann"); len(got.Items) != 0 {
		t.Fatalf("Ann is found inside words: %+v", got.Items)
	}
}
