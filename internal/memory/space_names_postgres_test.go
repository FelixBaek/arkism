//go:build linux

package memory

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"
)

// Renaming a space and copying it to a new name, on a database with the rights of a real install:
// nobody holds a grant for a name that no space has yet.

// grants is who may do how much in a space: principal id to the number of allowed actions.
func (e *userScopeEnv) grants(t *testing.T, space Scope) map[string]int {
	t.Helper()
	rows, err := e.admin.q().Query(testCtx, `SELECT m.principal_id,(SELECT count(*) FROM principal_permissions p WHERE p.principal_id=m.principal_id AND p.organization_id=m.organization_id AND p.project_id=m.project_id AND p.allowed)
 FROM project_memberships m WHERE m.organization_id=$1 AND m.project_id=$2 AND m.active`, space.WorkspaceID, space.ProjectID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var id string
		var n int
		if err = rows.Scan(&id, &n); err != nil {
			t.Fatal(err)
		}
		out[id] = n
	}
	return out
}

func (e *userScopeEnv) renameSpace(t *testing.T, token string, from Scope, to string, execute bool) (SpaceRenameReport, int) {
	t.Helper()
	var report SpaceRenameReport
	code := e.call(t, token, "POST", spacePath(from, "/rename"), SpaceRenameInput{ProjectID: to, Execute: execute}, &report)
	return report, code
}

// refusedRename is the code of a refused rename, which the app puts into words.
func (e *userScopeEnv) refusedRename(t *testing.T, to string, execute bool) string {
	t.Helper()
	_, err := e.svc.RenameSpace(ContextWithPostgresToken(testCtx, e.owner), e.owner, e.project, SpaceRenameInput{ProjectID: to, Execute: execute})
	if err == nil {
		t.Fatalf("rename to %s was not refused", to)
	}
	code, _ := errorResponse(err)
	return code
}

func movedLevels(levels map[Scope][]string, project string) map[Scope][]string {
	out := map[Scope][]string{}
	for level, texts := range levels {
		level.ProjectID = project
		out[level] = texts
	}
	return out
}

// The administrator renames a space to a name nobody has: everyone's memories and rights go with it, and
// the old name, its API keys included, opens nothing any more.
func TestPostgresSpaceRenameByItsAdministrator(t *testing.T) {
	e := newInstalledScopeEnv(t)
	worker := testPrincipalToken("space rename worker")
	e.grant(t, e.project, "arkism:worker", "service", worker, "*")
	own := Scope{WorkspaceID: e.project.WorkspaceID, ProjectID: e.project.ProjectID, UserID: "team:owner"}
	e.remember(t, e.owner, e.owner, own, "The owner keeps the quokka budget in euros")
	e.remember(t, e.aliceAI, e.alice, e.aliceS, "Alice keeps her draft OKRs in the quokka notebook")
	e.remember(t, e.owner, e.owner, e.project, "The team quokka board lives in the shared wiki")
	var key APIKeyCreated
	if code := e.call(t, e.owner, "POST", "/v1/api-keys", APIKeyInput{Scope: own, Name: "assistant", Access: "read"}, &key); code != 201 {
		t.Fatalf("api key = %d", code)
	}
	renamed := Scope{WorkspaceID: e.project.WorkspaceID, ProjectID: "team-renamed"}
	before, rights := e.levelRows(t, colMemories, e.project), e.grants(t, e.project)

	if _, code := e.renameSpace(t, e.alice, e.project, renamed.ProjectID, false); code != 403 {
		t.Fatalf("a member's rename = %d", code)
	}
	preview, code := e.renameSpace(t, e.owner, e.project, renamed.ProjectID, false)
	if code != 200 || preview.Executed || preview.Records[colMemories] != 3 || preview.Tables["api_keys"] != 1 || preview.Tables["decision_daily_counts"] == 0 {
		t.Fatalf("preview = %d %+v", code, preview)
	}
	if got := e.grants(t, renamed); len(got) != 0 || !sameLevels(e.levelRows(t, colMemories, e.project), before) {
		t.Fatalf("the preview changed something: %v", got)
	}

	done, code := e.renameSpace(t, e.owner, e.project, renamed.ProjectID, true)
	if code != 200 || !done.Executed || done.Records[colMemories] != 3 || done.Tables["principal_permissions"] != preview.Tables["principal_permissions"] {
		t.Fatalf("rename = %d %+v", code, done)
	}
	if got := e.levelRows(t, colMemories, renamed); !sameLevels(got, movedLevels(before, renamed.ProjectID)) {
		t.Fatalf("memories after the rename = %v, before %v", got, before)
	}
	if got := e.grants(t, renamed); !maps.Equal(got, rights) || len(e.grants(t, e.project)) != 0 {
		t.Fatalf("rights after the rename = %v, before %v; left %v", got, rights, e.grants(t, e.project))
	}
	e.wantNothingLeft(t, e.project)
	alices := e.aliceS
	alices.ProjectID = renamed.ProjectID
	if ids := e.search(t, e.alice, alices); len(ids) != 1 {
		t.Fatalf("Alice finds %v", ids)
	}
	for _, token := range []string{e.owner, e.alice, worker, key.Key} {
		e.want(t, 403, token, "GET", "/v1/memories?"+userScopeQuery(e.project), nil)
	}
	e.want(t, 403, key.Key, "GET", "/v1/memories?"+userScopeQuery(renamed), nil)
	if _, code = e.renameSpace(t, e.owner, e.project, "team-again", false); code != 403 {
		t.Fatalf("rename of the old name = %d", code)
	}
}

// wantNothingLeft checks that no table holds a row of the space, its grants included.
func (e *userScopeEnv) wantNothingLeft(t *testing.T, space Scope) {
	t.Helper()
	if left, err := e.admin.spaceInventory(testCtx, space); !errors.Is(err, ErrNotFound) {
		t.Fatalf("left under %s: %+v %v", space.ProjectID, left, err)
	}
}

// A name somebody uses or used is refused; one the administrator only holds a grant for is not.
func TestPostgresSpaceRenameNeedsAFreeName(t *testing.T) {
	e := newInstalledScopeEnv(t)
	e.remember(t, e.owner, e.owner, e.project, "The team quokka board lives in the shared wiki")
	used := Scope{WorkspaceID: e.project.WorkspaceID, ProjectID: "used"}
	if err := e.admin.Insert(testCtx, colMemories, Record{ID: ID(), Scope: used, Kind: "semantic", Status: statusActive, Revision: 1, Text: "somebody else's"}); err != nil {
		t.Fatal(err)
	}
	granted := Scope{WorkspaceID: e.project.WorkspaceID, ProjectID: "granted"}
	e.grant(t, granted, "team:bob", roleHuman, e.bob, "read:memories")
	mine := Scope{WorkspaceID: e.project.WorkspaceID, ProjectID: "mine"}
	e.grant(t, mine, "team:owner", roleHuman, e.owner, "read:memories")
	for name, want := range map[string]int{used.ProjectID: 409, granted.ProjectID: 409, e.project.ProjectID: 400, mine.ProjectID: 200} {
		if _, code := e.renameSpace(t, e.owner, e.project, name, false); code != want {
			t.Fatalf("preview to %s = %d, want %d", name, code, want)
		}
	}
	for _, name := range []string{used.ProjectID, granted.ProjectID} {
		if code := e.refusedRename(t, name, true); code != "handle_taken" {
			t.Fatalf("rename to %s = %s", name, code)
		}
	}
	rights := e.grants(t, e.project)
	if done, code := e.renameSpace(t, e.owner, e.project, mine.ProjectID, true); code != 200 || !done.Executed {
		t.Fatalf("rename = %d %+v", code, done)
	}
	if got := e.grants(t, mine); !maps.Equal(got, map[string]int{"team:owner": 3, "team:alice": rights["team:alice"], "team:bob": rights["team:bob"], "agent:alice": rights["agent:alice"]}) {
		t.Fatalf("rights = %v, before %v", got, rights)
	}
}

// People reach a space by its project id and by its aliases, so a name never leads to two of them. A space the person
// has no access to is not given away. What changes nothing keeps the revision.
func TestPostgresSpaceNameLeadsToOneSpace(t *testing.T) {
	e := newInstalledScopeEnv(t)
	space := func(id string) Scope { return Scope{WorkspaceID: e.project.WorkspaceID, ProjectID: id} }
	orbit, empty := space("orbit"), space("empty")
	e.grant(t, orbit, "team:owner", roleHuman, e.owner, "*", AsUserAction+"*")
	e.grant(t, empty, "team:owner", roleHuman, e.owner, "*", AsUserAction+"*")
	e.remember(t, e.owner, e.owner, e.project, "The team quokka board lives in the shared wiki")
	e.remember(t, e.owner, e.owner, ownersScope(orbit), "The owner keeps the orbit notes in the quokka notebook")
	if err := e.admin.Insert(testCtx, colMemories, Record{ID: ID(), Scope: space("hidden"), Kind: "semantic", Status: statusActive, Revision: 1, Text: "somebody else's"}); err != nil {
		t.Fatal(err)
	}
	add := func(to Scope, alias string, want int, reason string) {
		t.Helper()
		if code, detail := e.refusal(t, e.owner, "POST", spacePath(to, "/aliases"), `{"alias":"`+alias+`"}`); code != want || !strings.Contains(detail, reason) {
			t.Fatalf("alias %s on %s = %d %q, want %d", alias, to.ProjectID, code, detail, want)
		}
	}
	add(e.project, "orbit", 409, "its project id")
	add(e.project, "front", 200, "")
	add(orbit, "front", 409, "as an alias")
	for _, name := range []string{e.project.ProjectID, empty.ProjectID, "hidden"} {
		add(e.project, name, 200, "")
	}

	stored := func(s Scope, method, rest string) SpaceView {
		t.Helper()
		var view SpaceView
		if code := e.call(t, e.owner, method, spacePath(s, rest), nil, &view); code != 200 {
			t.Fatalf("%s %s = %d", method, rest, code)
		}
		return view
	}
	before := stored(e.project, "GET", "/config")
	add(e.project, "hidden", 200, "") // the last one already
	for _, view := range []SpaceView{stored(e.project, "DELETE", "/aliases/nobody"), stored(e.project, "GET", "/config")} {
		if view.Revision != before.Revision || !slices.Equal(view.Config.Aliases, before.Config.Aliases) || view.Config.Aliases[0] != "front" {
			t.Fatalf("after changing nothing: %+v, before %+v", view, before)
		}
	}
	// The app makes the next alias the first by adding the one in front of it again. That works for one in use since
	// before a space had that id, too.
	e.remember(t, e.owner, e.owner, ownersScope(empty), "The owner keeps the garden notes in the quokka notebook")
	add(orbit, "empty", 409, "")
	for _, alias := range []string{"front", "empty"} {
		add(e.project, alias, 200, "")
	}
	moved := []string{e.project.ProjectID, "hidden", "front", "empty"}
	if view := stored(e.project, "GET", "/config"); view.Revision != before.Revision+2 || !slices.Equal(view.Config.Aliases, moved) {
		t.Fatalf("aliases added again: %+v, before %+v", view, before)
	}
	if view := stored(e.project, "DELETE", "/aliases/front"); view.Revision != before.Revision+3 || slices.Contains(view.Config.Aliases, "front") {
		t.Fatalf("alias taken out: %+v", view)
	}
	if view := stored(empty, "DELETE", "/aliases/nobody"); view.Revision != 0 || len(pgCollection(t, e.admin, colSpaceConfigs)) != 1 {
		t.Fatalf("a space without settings got some: %+v", view)
	}

	// The other way round: a new project id is not another space's alias, but may be the space's own.
	add(orbit, "mars", 200, "")
	e.want(t, 409, e.owner, "POST", spacePath(e.project, "/clone"), SpaceCloneInput{Target: space("mars")})
	e.want(t, 409, e.owner, "POST", spacePath(orbit, "/clone"), SpaceCloneInput{Target: space("mars")})
	if code := e.refusedRename(t, "mars", true); code != "handle_taken" {
		t.Fatalf("rename to an alias = %s", code)
	}
	if done, code := e.renameSpace(t, e.owner, orbit, "mars", true); code != 200 || !done.Executed || stored(space("@mars"), "GET", "/config").ProjectID != "mars" {
		t.Fatalf("rename to the own alias = %d %+v", code, done)
	}
}

// memoryd --space-rename runs as the schema owner, without a person's token.
func TestPostgresSpaceRenameOnTheMaintenanceConnection(t *testing.T) {
	e := newInstalledScopeEnv(t)
	command := &Service{Repo: schemaRolePostgres(t, e.admin, "arkism_init")}
	e.remember(t, e.aliceAI, e.alice, e.aliceS, "Alice keeps her draft OKRs in the quokka notebook")
	renamed, rights := Scope{WorkspaceID: e.project.WorkspaceID, ProjectID: "team-renamed"}, e.grants(t, e.project)
	nothing := Scope{WorkspaceID: e.project.WorkspaceID, ProjectID: "nothing"}
	for _, execute := range []bool{false, true} {
		if report, err := command.MoveSpace(testCtx, nothing, renamed, execute); !errors.Is(err, ErrNotFound) || report.Executed {
			t.Fatalf("rename of no space = %+v %v", report, err)
		}
	}
	job := Record{ID: ID(), Scope: e.project, Kind: "embed", Status: "running", Revision: 1, LeaseUntil: time.Now().Add(time.Minute)}
	if err := e.admin.Insert(testCtx, colJobs, job); err != nil {
		t.Fatal(err)
	}
	if report, err := command.MoveSpace(testCtx, e.project, renamed, true); !errors.Is(err, ErrConflict) || errors.Is(err, ErrHandleTaken) || report.Executed {
		t.Fatalf("rename with a running job = %+v %v", report, err)
	}
	finishWithLease(t, e.admin, job)
	report, err := command.MoveSpace(testCtx, e.project, renamed, true)
	if err != nil || !report.Executed || report.Records[colMemories] != 1 {
		t.Fatalf("rename = %+v %v", report, err)
	}
	if got := e.grants(t, renamed); !maps.Equal(got, rights) {
		t.Fatalf("rights = %v, before %v", got, rights)
	}
	e.wantNothingLeft(t, e.project)
}

// Every write waits while a space moves, so a running server leaves a big one to the command.
func TestPostgresSpaceRenameLeavesABigSpaceToTheCommand(t *testing.T) {
	e := newInstalledScopeEnv(t)
	e.remember(t, e.owner, e.owner, e.project, "The team quokka board lives in the shared wiki")
	add := func(memories int) {
		t.Helper()
		if _, err := e.admin.q().Exec(testCtx, `INSERT INTO memory_records(collection,id,workspace_id,project_id,user_id,agent_id,revision,status,kind,payload,doc)
 SELECT collection,id||'-'||$1::int||'-'||n,workspace_id,project_id,user_id,agent_id,revision,status,kind,payload,doc FROM memory_records, generate_series(1,$1::int) n
 WHERE collection=$2 AND id=(SELECT min(id) FROM memory_records WHERE collection=$2)`, memories, colMemories); err != nil {
			t.Fatal(err)
		}
	}
	add(spaceRenameOnlineRecords/spaceRenameMemoryRecords - 100)
	if _, code := e.renameSpace(t, e.owner, e.project, "big", false); code != 200 {
		t.Fatalf("preview below the limit = %d", code)
	}
	add(100)
	for _, execute := range []bool{false, true} {
		if code := e.refusedRename(t, "big", execute); code != "space_too_large" {
			t.Fatalf("rename above the limit = %s", code)
		}
	}
	command := &Service{Repo: schemaRolePostgres(t, e.admin, "arkism_init")}
	if report, err := command.MoveSpace(testCtx, e.project, Scope{WorkspaceID: e.project.WorkspaceID, ProjectID: "big"}, false); err != nil || report.Records[colMemories] != spaceRenameOnlineRecords/spaceRenameMemoryRecords+1 {
		t.Fatalf("preview of the command = %+v %v", report, err)
	}
	if _, err := command.MoveSpace(testCtx, e.project, Scope{WorkspaceID: e.project.WorkspaceID, ProjectID: "@work"}, false); !errors.Is(err, ErrInvalid) {
		t.Fatalf("a name that a path reads as an alias: %v", err)
	}
}

// The rows outside the memories, the index of a code repository above all, move in the same transaction and count too.
func TestPostgresSpaceRenameCountsTheOtherTables(t *testing.T) {
	e := newInstalledScopeEnv(t)
	e.remember(t, e.owner, e.owner, e.project, "The team quokka board lives in the shared wiki")
	if _, err := e.admin.q().Exec(testCtx, `INSERT INTO retrieval_traces(id,workspace_id,project_id,kind,query,estimated_tokens,latency_ms) SELECT 'trace-'||n,$1,$2,'recall','q',0,0 FROM generate_series(1,$3::int) n`,
		e.project.WorkspaceID, e.project.ProjectID, spaceRenameOnlineRecords); err != nil {
		t.Fatal(err)
	}
	for _, execute := range []bool{false, true} {
		if code := e.refusedRename(t, "big", execute); code != "space_too_large" {
			t.Fatalf("rename above the limit = %s", code)
		}
	}
}

// An import, an export or a copy goes on in the server without a lease. A rename under it would leave half of it under
// the old name, so it waits; a job that never ended does not hold the space for ever.
func TestPostgresSpaceRenameWaitsForAnImportOrACopy(t *testing.T) {
	e := newInstalledScopeEnv(t)
	e.remember(t, e.owner, e.owner, e.project, "The team quokka board lives in the shared wiki")
	other := Scope{WorkspaceID: e.project.WorkspaceID, ProjectID: "other"}
	e.grant(t, other, "team:owner", roleHuman, e.owner, "*")
	for _, r := range []Record{{Scope: e.project, Kind: spaceJobImport, SpaceJob: &SpaceJob{Kind: spaceJobImport}},
		{Scope: e.project, Kind: spaceJobExport, SpaceJob: &SpaceJob{Kind: spaceJobExport}}, {Scope: other, Kind: spaceJobClone, SpaceJob: &SpaceJob{Kind: spaceJobClone, Target: &e.project}}} {
		r.ID, r.Status, r.Revision, r.CreatedAt, r.UpdatedAt, r.SpaceJob.State = "spj_"+ID(), JobStatusDone, 1, time.Now().UTC(), time.Now().UTC(), "queued"
		if err := e.admin.Insert(testCtx, colJobs, r); err != nil {
			t.Fatal(err)
		}
		for _, execute := range []bool{false, true} {
			if code := e.refusedRename(t, "team-renamed", execute); code != "revision_conflict" {
				t.Fatalf("rename during %s = %s", r.Kind, code)
			}
		}
		if _, err := e.admin.q().Exec(testCtx, `UPDATE memory_records SET updated_at=$2 WHERE collection='jobs' AND id=$1`, r.ID, r.UpdatedAt.Add(-spaceJobTimeout-2*time.Minute)); err != nil {
			t.Fatal(err)
		}
		if _, code := e.renameSpace(t, e.owner, e.project, "team-renamed", false); code != 200 {
			t.Fatalf("rename after a %s that never ended = %d", r.Kind, code)
		}
	}
}

// A code an assistant has not redeemed yet names the space it was given for, and must not open it any more.
func TestPostgresSpaceEndsUnredeemedCodes(t *testing.T) {
	e := newInstalledScopeEnv(t)
	client := OAuthClient{ID: "client_abcdefghijklmnopqrstuv", Name: "Assistant", RedirectURIs: []string{"https://assistant.example.com/callback"}}
	if err := e.app.RegisterOAuthClient(testCtx, client, 10); err != nil {
		t.Fatal(err)
	}
	renamed := Scope{WorkspaceID: e.project.WorkspaceID, ProjectID: "team-renamed"}
	for i, end := range []func(space Scope){
		func(space Scope) {
			if done, code := e.renameSpace(t, e.owner, space, renamed.ProjectID, true); code != 200 || !done.Executed {
				t.Fatalf("rename = %d %+v", code, done)
			}
		},
		func(space Scope) {
			e.want(t, 200, e.owner, "DELETE", spacePath(space, "?confirm="+space.ProjectID), nil)
		},
	} {
		space := []Scope{e.project, renamed}[i]
		e.remember(t, e.owner, e.owner, space, "The team quokka board lives in the shared wiki")
		if _, err := e.app.IssueOAuthCode(ContextWithPostgresToken(testCtx, e.owner), OAuthCode{CodeSHA256: oauthDigest("code " + space.ProjectID), ClientID: client.ID, RedirectURI: client.RedirectURIs[0],
			CodeChallenge: oauthS256(oauthPGVerifier), Resource: "https://arkism.example.com/mcp", Scope: space, Access: "write", TTL: oauthCodeTTL}); err != nil {
			t.Fatal(err)
		}
		end(space)
		var left int
		if err := e.admin.pool.QueryRow(testCtx, `SELECT count(*) FROM arkism.oauth_codes`).Scan(&left); err != nil || left != 0 {
			t.Fatalf("%d codes for %s left %v", left, space.ProjectID, err)
		}
	}
}

// Every write waits behind a rename that waits for its lock, so behind a long write the rename gives up.
func TestPostgresSpaceRenameDoesNotQueueBehindALongWrite(t *testing.T) {
	e := newInstalledScopeEnv(t)
	e.remember(t, e.owner, e.owner, e.project, "The team quokka board lives in the shared wiki")
	err := e.app.SessionArchiveTransaction(ContextWithPostgresToken(testCtx, e.owner), func(ctx context.Context, tx Tx) error {
		if err := tx.Insert(ctx, colMemories, Record{ID: ID(), Scope: e.project, Kind: "semantic", Status: statusActive, Revision: 1, Text: "written meanwhile"}); err != nil {
			return err
		}
		waiting, done := context.WithTimeout(ContextWithPostgresToken(testCtx, e.owner), time.Minute)
		defer done()
		_, err := e.svc.RenameSpace(waiting, e.owner, e.project, SpaceRenameInput{ProjectID: "team-renamed", Execute: true})
		if code, status := errorResponse(err); err == nil || code != "revision_conflict" || status != 409 || waiting.Err() != nil {
			t.Errorf("rename behind a long write = %v", err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if done, code := e.renameSpace(t, e.owner, e.project, "team-renamed", true); code != 200 || !done.Executed {
		t.Fatalf("rename after it = %d %+v", code, done)
	}
}

// What the server sealed for a space, and what it finds again by an id made from the space's name, still works
// under the new one: a kept conversation, a webhook, a connector's sign-in, a document, a source, and deletions
// that are finished or still wait. Without a key that sealed something, nothing is renamed.
func TestPostgresSpaceRenameKeepsWhatIsBoundToTheName(t *testing.T) {
	e := newInstalledScopeEnv(t)
	e.svc.BlobDirectory = blobTestDir(t)
	worker := testPrincipalToken("bound to the name worker")
	e.grant(t, e.project, "arkism:worker", "service", worker, "*")
	e.svc.SessionArchiveKey, e.svc.WebhookKey, e.svc.ConnectorKey = bytes.Repeat([]byte{1}, 32), bytes.Repeat([]byte{2}, 32), bytes.Repeat([]byte{3}, 32)
	b := newBoundSpace(t, e)
	before := e.levelRows(t, colMemories, e.project)
	renamed := Scope{WorkspaceID: e.project.WorkspaceID, ProjectID: "team-renamed"}

	for _, key := range []*[]byte{&e.svc.SessionArchiveKey, &e.svc.WebhookKey, &e.svc.ConnectorKey} {
		right := *key
		for _, wrong := range [][]byte{nil, bytes.Repeat([]byte{9}, 32)} {
			*key = wrong
			for _, execute := range []bool{false, true} {
				if code := e.refusedRename(t, renamed.ProjectID, execute); code != "space_sealed" {
					t.Fatalf("rename without a key = %s", code)
				}
			}
		}
		*key = right
	}
	if !sameLevels(e.levelRows(t, colMemories, e.project), before) || len(e.grants(t, renamed)) != 0 {
		t.Fatal("a refused rename changed something")
	}
	// The keys were changed since: what the ones before sealed is sealed with the ones in use.
	e.svc.WebhookKeyBefore, e.svc.ConnectorKeyBefore = e.svc.WebhookKey, e.svc.ConnectorKey
	e.svc.WebhookKey, e.svc.ConnectorKey = bytes.Repeat([]byte{4}, 32), bytes.Repeat([]byte{5}, 32)
	if done, code := e.renameSpace(t, e.owner, e.project, renamed.ProjectID, true); code != 200 || !done.Executed {
		t.Fatalf("rename = %d %+v", code, done)
	}
	e.svc.WebhookKeyBefore, e.svc.ConnectorKeyBefore = nil, nil
	e.wantNothingLeft(t, e.project)
	b.checkSources(t, e, renamed)
	b.check(t, e, renamed, worker)

	// The deleted sources are gone by now, and with them what their pointers were made from.
	for _, next := range []string{"team-again", "team-at-last"} {
		if done, code := e.renameSpace(t, e.owner, renamed, next, true); code != 200 || !done.Executed {
			t.Fatalf("rename to %s = %d %+v", next, code, done)
		}
		e.wantNothingLeft(t, renamed)
		renamed.ProjectID = next
		b.checkSources(t, e, renamed)
	}
}

// boundSpace is a space with one of each thing that is bound to its name.
type boundSpace struct {
	conversation, raw, hook string
	deleted, counted        UsageSession
	doc                     SpaceBundleDocument
	kept, erased, unsourced Record
	sources                 map[string]string // what was said or uploaded: its text to its source, "" for a deleted one
}

// putSource stores a text again as what it was: a turn of a conversation, or an uploaded file with its text.
func (b boundSpace) putSource(e *userScopeEnv, own Scope, text string) (string, error) {
	ctx := ContextWithPostgresToken(testCtx, e.owner)
	if strings.HasPrefix(text, "file") {
		out, err := e.svc.IngestFile(ctx, e.owner, FileIngestInput{Source: sourceInput(CreateInput{Scope: own, Text: text}), Artifact: FileArtifactSpec{Kind: "code", MIME: "text/plain"}}, []byte("package "+text))
		return out.Source.ID, err
	}
	src, err := e.svc.Create(ctx, e.owner, "sources", sourceInput(CreateInput{Scope: own, Kind: conversationSourceKind, Text: text, ConversationOrder: &ConversationOrder{Epoch: "quokka-talk", Index: len(text), Total: 40}}))
	return src.ID, err
}

// checkSources: what is there is found again, and what was deleted does not come back.
func (b boundSpace) checkSources(t *testing.T, e *userScopeEnv, space Scope) {
	t.Helper()
	for text, id := range b.sources {
		got, err := b.putSource(e, ownersScope(space), text)
		if id != "" && (err != nil || got != id) || id == "" && !errors.Is(err, errSourceDeleted) {
			t.Fatalf("%q in %s is stored as %q (%v), before as %q", text, space.ProjectID, got, err, id)
		}
	}
}

func newBoundSpace(t *testing.T, e *userScopeEnv) boundSpace {
	t.Helper()
	ctx, own, now := ContextWithPostgresToken(testCtx, e.owner), ownersScope(e.project), time.Now().UTC().Truncate(time.Millisecond)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	b := boundSpace{conversation: ContentHash("conversation"), raw: `{"role":"user","content":"keep the quokka log"}` + "\n",
		deleted: usageReport("deleted", 1), counted: usageReport("counted", 1),
		doc: SpaceBundleDocument{ID: "doc-1", Ref: "file:rules.txt", Label: "rules.txt", Chunks: []SpaceDocumentChunk{{Locator: "p1", Text: "The quokka rules, page one."}}}}
	chunk, err := e.svc.UploadSessionArchiveChunk(ctx, e.owner, b.chunk(own))
	must(err)
	_, err = e.svc.CommitSessionArchive(ctx, e.owner, SessionArchiveCommitInput{Scope: own, ID: b.conversation, SessionID: "kept", Device: "test", Origin: "codex", Format: "jsonl", ObservedAt: now, SHA256: ContentHash(b.raw), Chunks: []string{chunk.ID}})
	must(err)
	hook, err := e.svc.CreateWebhook(ctx, e.owner, WebhookInput{Scope: e.project, URL: "https://hooks.example.com/x", Events: []string{EventMemoryApproved}, Secret: testWebhookSecret, Headers: map[string]string{"X-Team": "quokka"}})
	must(err)
	b.hook = hook.ID
	grant, err := e.svc.sealGrant(e.project, "testdocs", connectorGrant{Access: "acc-1"})
	must(err)
	must(e.admin.Insert(testCtx, colConnectors, Record{ID: connectorID("testdocs"), Scope: e.project, Kind: connectorKind, Status: statusActive, Revision: 1, Connector: &Connector{Provider: "testdocs", Owner: "team:owner", SealedToken: grant}}))
	_, err = e.svc.RecordUsageSessions(ctx, e.owner, UsageSessionsInput{Scope: own, Items: []UsageSession{b.deleted, b.counted}})
	must(err)
	_, err = e.svc.DeleteSessions(ctx, e.owner, SessionDeleteInput{Scope: own, IDs: []string{usageSessionID(own, b.deleted)}})
	must(err)
	_, err = e.svc.restoreSpaceDocument(ctx, e.owner, Decision{Allowed: true, PrincipalID: "team:owner", Role: roleHuman, Scope: own}, own, "team:owner", b.doc, "")
	must(err)
	b.kept = e.remember(t, e.owner, e.owner, own, "The quokka board meets on Mondays")
	b.erased = e.remember(t, e.owner, e.owner, own, "The owner keeps the quokka budget in euros")
	must(e.svc.Delete(ctx, e.owner, colMemories, b.erased.ID, ChangeInput{Scope: own, ExpectedRevision: b.erased.Revision}))
	b.unsourced = e.remember(t, e.owner, e.owner, own, "The quokka build needs the long timeout")
	must(e.svc.Delete(ctx, e.owner, "sources", b.unsourced.Sources[0].SourceID, ChangeInput{Scope: own, ExpectedRevision: 1}))
	b.sources = map[string]string{"turn that stays": "", "file that stays": "", "turn that was deleted": "", "file that was deleted": ""}
	for text := range b.sources {
		id, err := b.putSource(e, own, text)
		must(err)
		if strings.HasSuffix(text, "stays") {
			b.sources[text] = id
		} else {
			must(e.svc.Delete(ctx, e.owner, "sources", id, ChangeInput{Scope: own, ExpectedRevision: 1}))
		}
	}
	return b
}

func (b boundSpace) chunk(scope Scope) SessionArchiveChunkInput {
	return SessionArchiveChunkInput{Scope: scope, ParentID: b.conversation, SHA256: ContentHash(b.raw), Data: base64.StdEncoding.EncodeToString([]byte(b.raw))}
}

func (b boundSpace) check(t *testing.T, e *userScopeEnv, space Scope, worker string) {
	t.Helper()
	ctx, own := ContextWithPostgresToken(testCtx, e.owner), ownersScope(space)
	if found, err := e.svc.SearchSessionArchiveMessages(ctx, e.owner, ArchiveSearchInput{Scope: own, ArchiveID: b.conversation, Limit: 10}); err != nil || len(found.Items) != 1 || found.Items[0].Text != "keep the quokka log" {
		t.Fatalf("conversation = %+v %v", found.Items, err)
	}
	if _, err := e.svc.UploadSessionArchiveChunk(ctx, e.owner, b.chunk(own)); err != nil || len(e.levelRows(t, colSessionArchiveChunks, space)[own]) != 1 {
		t.Fatalf("the same part of a conversation is stored twice: %v", err)
	}
	hook, err := e.admin.Get(testCtx, colWebhooks, space, b.hook)
	if err != nil {
		t.Fatal(err)
	}
	secret, err := openAEAD(e.svc.WebhookKey, hook.Webhook.SealedKey, webhookSecretAAD(space, b.hook), errWebhookSecret)
	if err != nil || string(secret) != testWebhookSecret {
		t.Fatalf("webhook secret: %v", err)
	}
	if h, err := e.svc.openWebhookHTTP(hook.Webhook, space, b.hook); err != nil || h.Headers["X-Team"] != "quokka" {
		t.Fatalf("webhook headers = %+v %v", h, err)
	}
	connector, err := e.admin.Get(testCtx, colConnectors, space, connectorID("testdocs"))
	if err != nil {
		t.Fatal(err)
	}
	if g, err := e.svc.openGrant(space, "testdocs", connector.Connector.SealedToken); err != nil || g.Access != "acc-1" {
		t.Fatalf("connector sign-in: %v", err)
	}
	if saved, err := e.svc.RecordUsageSessions(ctx, e.owner, UsageSessionsInput{Scope: own, Items: []UsageSession{b.deleted, b.counted}}); err != nil || saved["saved"] != 1 || len(e.levelRows(t, colUsageSessions, space)[own]) != 1 {
		t.Fatalf("a deleted session came back, or another is counted twice: %v %v", saved, err)
	}
	if got, err := e.svc.restoreSpaceDocument(ctx, e.owner, Decision{Allowed: true, PrincipalID: "team:owner", Role: roleHuman, Scope: own}, own, "team:owner", b.doc, ""); err != nil || got != docRestoreMerged {
		t.Fatalf("the same document again = %s %v", got, err)
	}
	if src, err := e.svc.Create(ctx, e.owner, "sources", sourceInput(CreateInput{Scope: own, Text: b.kept.Text + " (source)"})); err != nil || src.ID != b.kept.Sources[0].SourceID {
		t.Fatalf("the same source again = %s %v", src.ID, err)
	}
	work := ContextWithPostgresToken(testCtx, worker)
	for range 40 {
		_, _ = e.svc.RunPrivacyRuntimeStep(work, worker)
		_ = e.svc.WorkOnce(work, worker)
	}
	for _, id := range []string{deletionJobID(colMemories, own, b.erased.ID), sourceMemoryErasureID(own, b.unsourced.Sources[0].SourceID), sourceDeletionID(own, b.unsourced.Sources[0].SourceID)} {
		if job, err := e.admin.Get(testCtx, colJobs, own, id); err != nil || job.Status != JobStatusDone {
			t.Fatalf("deletion %s = %s %v", id, job.Status, err)
		}
	}
	if _, err := e.admin.Get(testCtx, colMemories, own, b.unsourced.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a memory whose source was deleted: %v", err)
	}
	if _, err := e.admin.Get(testCtx, colJobs, own, memoryEvaluationID(own, Ref{Collection: colMemories, ID: b.kept.ID, Revision: b.kept.Revision})); err != nil {
		t.Fatalf("the memory's evaluation: %v", err)
	}
}

// What a writer commits while a rename waits for it moves too: nothing stays under a name nobody may read.
func TestPostgresSpaceRenameTakesAWriteInProgress(t *testing.T) {
	e := newInstalledScopeEnv(t)
	e.remember(t, e.owner, e.owner, e.project, "The team quokka board lives in the shared wiki")
	renamed := Scope{WorkspaceID: e.project.WorkspaceID, ProjectID: "team-renamed"}
	late := Record{ID: ID(), Scope: e.project, Kind: "semantic", Status: statusActive, Revision: 1, Text: "written meanwhile"}
	result := make(chan int, 1)
	err := e.app.SessionArchiveTransaction(ContextWithPostgresToken(testCtx, e.owner), func(ctx context.Context, tx Tx) error {
		if err := tx.Insert(ctx, colMemories, late); err != nil {
			return err
		}
		go func() {
			_, code := e.renameSpace(t, e.owner, e.project, renamed.ProjectID, true)
			result <- code
		}()
		for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
			var waits bool
			if err := e.admin.pool.QueryRow(testCtx, `SELECT EXISTS (SELECT 1 FROM pg_locks l JOIN pg_database d ON d.oid=l.database WHERE d.datname=current_database() AND NOT l.granted)`).Scan(&waits); err != nil || waits {
				return err
			}
		}
		return errors.New("the rename did not wait for the writer")
	})
	if err != nil {
		t.Fatal(err)
	}
	if code := <-result; code != 200 {
		t.Fatalf("rename = %d", code)
	}
	if got := e.levelRows(t, colMemories, renamed)[renamed]; len(got) != 2 {
		t.Fatalf("under the new name: %v", got)
	}
	e.wantNothingLeft(t, e.project)

	// A writer that saw the old rights before the rename and writes after it starts again, and is refused.
	again, tries := Scope{WorkspaceID: renamed.WorkspaceID, ProjectID: "team-again"}, 0
	late.ID, late.Scope = ID(), renamed
	err = e.app.Transaction(ContextWithPostgresToken(testCtx, e.owner), func(ctx context.Context, tx Tx) error {
		if _, err := tx.(*Postgres).ListRecords(ctx, renamed, colMemories, 10); err != nil {
			return err
		}
		if tries++; tries == 1 {
			if _, code := e.renameSpace(t, e.owner, renamed, again.ProjectID, true); code != 200 {
				return errors.New("rename refused")
			}
		}
		return tx.Insert(ctx, colMemories, late)
	})
	if err == nil || tries < 2 {
		t.Fatalf("a write under the old name after %d tries: %v", tries, err)
	}
	e.wantNothingLeft(t, renamed)
}

// The administrator copies a space to a name nobody has. The copy is theirs and the server's workers';
// a member may not start one, and somebody else's name is refused.
func TestPostgresSpaceCopyToANewName(t *testing.T) {
	e := newInstalledScopeEnv(t)
	worker := testPrincipalToken("space copy worker")
	e.grant(t, e.project, "arkism:worker", "service", worker, "*")
	own := Scope{WorkspaceID: e.project.WorkspaceID, ProjectID: e.project.ProjectID, UserID: "team:owner"}
	e.remember(t, e.owner, e.owner, own, "The owner keeps the quokka budget in euros")
	e.remember(t, e.aliceAI, e.alice, e.aliceS, "Alice keeps her draft OKRs in the quokka notebook")
	e.remember(t, e.owner, e.owner, e.project, "The team quokka board lives in the shared wiki")
	before, rights := e.levelRows(t, colMemories, e.project), e.grants(t, e.project)
	copied := Scope{WorkspaceID: e.project.WorkspaceID, ProjectID: "team-copy"}
	in := SpaceCloneInput{Target: copied, ImportAs: "approved"}

	used := Scope{WorkspaceID: e.project.WorkspaceID, ProjectID: "used"}
	e.grant(t, used, "team:bob", roleHuman, e.bob, "*")
	e.want(t, 403, e.alice, "POST", spacePath(e.project, "/clone"), SpaceCloneInput{Target: copied})
	e.want(t, 403, e.aliceAI, "POST", spacePath(e.project, "/clone"), SpaceCloneInput{Target: copied})
	e.want(t, 409, e.owner, "POST", spacePath(e.project, "/clone"), SpaceCloneInput{Target: used})
	e.want(t, 403, e.owner, "POST", spacePath(e.project, "/clone"), SpaceCloneInput{Target: Scope{WorkspaceID: "ws-other", ProjectID: "team"}})
	e.wantNothingLeft(t, copied)

	job := e.spaceJob(t, e.owner, "POST", spacePath(e.project, "/clone"), in)
	if !job.NewTarget || job.Report.Approved != 3 || len(job.Report.Skipped) != 0 {
		t.Fatalf("copy = %+v %+v", job, job.Report)
	}
	if got := e.levelRows(t, colMemories, copied); !sameLevels(got, movedLevels(before, copied.ProjectID)) || !sameLevels(e.levelRows(t, colMemories, e.project), before) {
		t.Fatalf("copy holds %v, source %v", got, before)
	}
	if got := e.grants(t, copied); !maps.Equal(got, map[string]int{"team:owner": rights["team:owner"], "arkism:worker": rights["arkism:worker"]}) {
		t.Fatalf("rights on the copy = %v", got)
	}
	if got := e.grants(t, e.project); !maps.Equal(got, rights) {
		t.Fatalf("rights on the source = %v, before %v", got, rights)
	}
	e.want(t, 403, e.alice, "GET", "/v1/memories?"+userScopeQuery(copied), nil)
	if again := e.spaceJob(t, e.owner, "POST", spacePath(e.project, "/clone"), in); again.NewTarget || again.Report.Imported != 0 {
		t.Fatalf("second copy = %+v %+v", again, again.Report)
	}
}
