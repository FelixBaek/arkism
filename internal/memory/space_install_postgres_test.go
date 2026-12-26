//go:build linux

package memory

import (
	"io"
	"maps"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

// Whole-space operations as a person runs them over HTTP, on a database with the rights of a real
// install (shippedRolesPostgres). team:owner administers the project, team:alice is a member.

func spacePath(s Scope, rest string) string {
	return "/v1/spaces/" + s.WorkspaceID + "/" + s.ProjectID + rest
}

// finishSpaceJob waits for an export, import or clone and returns it, failed or not.
func (e *userScopeEnv) finishSpaceJob(t *testing.T, token string, job SpaceJobView) SpaceJobView {
	t.Helper()
	at := url.Values{"workspace_id": {job.WorkspaceID}, "project_id": {job.ProjectID}}.Encode()
	for deadline := time.Now().Add(2 * time.Minute); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if code := e.call(t, token, "GET", "/v1/spaces/exports/"+job.ID+"?"+at, nil, &job); code != 200 {
			t.Fatalf("job = %d", code)
		}
		if job.State != "queued" {
			return job
		}
	}
	t.Fatal("space job did not finish")
	return job
}

func (e *userScopeEnv) spaceJob(t *testing.T, token, method, path string, in any) SpaceJobView {
	t.Helper()
	var job SpaceJobView
	if code := e.call(t, token, method, path, in, &job); code != 202 {
		t.Fatalf("%s %s = %d", method, path, code)
	}
	if job = e.finishSpaceJob(t, token, job); job.State != "done" {
		t.Fatalf("%s %s ended as %s %s %+v", method, path, job.State, job.Error, job.Report)
	}
	return job
}

func (e *userScopeEnv) exportSpace(t *testing.T, token string, space Scope, in SpaceExportInput) (string, SpaceManifest) {
	t.Helper()
	job := e.spaceJob(t, token, "POST", spacePath(space, "/export"), in)
	req, err := http.NewRequest("GET", e.server.URL+"/v1/spaces/exports/"+job.ID+"/download?"+userScopeQuery(space), nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(res.Body)
	if err != nil || res.StatusCode != 200 {
		t.Fatalf("download = %d %v", res.StatusCode, err)
	}
	m, _, err := parseSpaceBundle(string(raw))
	if err != nil {
		t.Fatal(err)
	}
	return string(raw), m
}

// levelRows is what every level of a space holds of one collection, read past row security.
func (e *userScopeEnv) levelRows(t *testing.T, col string, space Scope) map[Scope][]string {
	t.Helper()
	out := map[Scope][]string{}
	for _, r := range pgCollection(t, e.admin, col) {
		if r.Scope.WorkspaceID == space.WorkspaceID && r.Scope.ProjectID == space.ProjectID {
			out[r.Scope] = append(out[r.Scope], r.Text)
		}
	}
	for _, texts := range out {
		slices.Sort(texts)
	}
	return out
}

func sameLevels(got, want map[Scope][]string) bool {
	return maps.EqualFunc(got, want, func(a, b []string) bool { return slices.Equal(a, b) })
}

// A person exports their space, deletes it and imports the file: everything the file said it holds is
// back in the levels it came from, and what a member may not read is named and not in the member's file.
func TestPostgresSpaceExportDeleteImportBringsEveryLevelBack(t *testing.T) {
	e := newInstalledScopeEnv(t)
	own := Scope{WorkspaceID: e.project.WorkspaceID, ProjectID: e.project.ProjectID, UserID: "team:owner"}
	agent := own
	agent.AgentID = "codex"
	e.remember(t, e.owner, e.owner, own, "The owner keeps the quokka budget in euros")
	e.remember(t, e.owner, e.owner, agent, "The quokka build needs the long timeout")
	e.remember(t, e.owner, e.owner, e.project, "The team quokka board lives in the shared wiki")
	e.remember(t, e.aliceAI, e.alice, e.aliceS, "Alice keeps her draft OKRs in the quokka notebook")
	now := time.Now().UTC()
	entity := NamedEntity{ID: ID(), Name: "Quokka Board", Type: "product", CreatedAt: now, UpdatedAt: now}
	entity.Keys = entityKeys(entity)
	if err := e.admin.PutNamedEntity(testCtx, own, entity); err != nil {
		t.Fatal(err)
	}
	ownerCtx := ContextWithPostgresToken(testCtx, e.owner)
	doc := SpaceBundleDocument{ID: "doc-1", Ref: "file:rules.txt", Label: "rules.txt", Chunks: []SpaceDocumentChunk{{Locator: "p1", Text: "The quokka rules, page one."}}}
	if _, err := e.svc.restoreSpaceDocument(ownerCtx, e.owner, Decision{Allowed: true, PrincipalID: "team:owner", Role: roleHuman, Scope: own}, own, "team:owner", doc, ""); err != nil {
		t.Fatal(err)
	}
	before := e.levelRows(t, colMemories, e.project)
	if len(before) != 4 {
		t.Fatalf("levels before = %v", before)
	}

	parts := SpaceExportInput{Parts: []string{spaceSectionConfig, "data", spaceSectionDocuments}}
	bundle, m := e.exportSpace(t, e.owner, e.project, parts)
	counts, lines := map[string]int{}, 0
	for _, s := range m.Sections {
		counts[s.Name], lines = s.Count, lines+s.Count
	}
	if m.Covers != spaceCoversEveryone || counts[colMemories] != 4 || !strings.Contains(bundle, `"name":"Quokka Board"`) || counts[spaceSectionDocuments] != 1 || strings.Contains(bundle, `"other_user"`) {
		t.Fatalf("administrator's export = %+v", m)
	}
	member, mm := e.exportSpace(t, e.alice, e.project, parts)
	if mm.Covers != spaceCoversOwn || strings.Contains(member, "euros") || !strings.Contains(member, "draft OKRs") || !strings.Contains(member, "shared wiki") {
		t.Fatalf("member's export = %+v\n%s", mm, member)
	}

	e.want(t, 403, e.alice, "DELETE", spacePath(e.project, "?confirm="+e.project.ProjectID), nil)
	e.want(t, 200, e.owner, "DELETE", spacePath(e.project, "?confirm="+e.project.ProjectID), nil)
	if left := e.levelRows(t, colMemories, e.project); len(left) != 0 {
		t.Fatalf("delete left %v", left)
	}

	job := e.spaceJob(t, e.owner, "POST", spacePath(e.project, "/import"), SpaceImportInput{Bundle: bundle, ImportAs: "approved"})
	// An entity that approving its memory made already counts as merged.
	if job.Report.Imported+job.Report.Merged != lines || job.Report.Approved != 4 || job.Report.Others != 1 || job.Report.Rejected != 0 || len(job.Report.Skipped) != 0 {
		t.Fatalf("import = %+v", job.Report)
	}
	if after := e.levelRows(t, colMemories, e.project); !sameLevels(after, before) {
		t.Fatalf("after the import %v, before %v", after, before)
	}
	if ents, err := e.admin.NamedEntities(testCtx, own, 10); err != nil || !slices.ContainsFunc(ents, func(n NamedEntity) bool { return n.Name == "Quokka Board" && !n.Proposed }) {
		t.Fatalf("own entity = %+v %v", ents, err)
	}
	if docs, err := e.app.ListRecords(ownerCtx, own, colJobs, 100); err != nil || !slices.ContainsFunc(docs, func(r Record) bool { return r.Kind == fileExtractDocKind }) {
		t.Fatalf("own document = %d rows %v", len(docs), err)
	}
	// Agents recall the person's own level: what was found before the round trip is found after it.
	if ids := e.search(t, e.owner, own); len(ids) != 1 {
		t.Fatalf("search in the owner's own memories = %v", ids)
	}
	again := e.spaceJob(t, e.owner, "POST", spacePath(e.project, "/import"), SpaceImportInput{Bundle: bundle, ImportAs: "approved"})
	if again.Report.Imported != 0 || again.Report.Merged != lines {
		t.Fatalf("second import = %+v", again.Report)
	}

	// The file also brings back memories that were erased after it was imported.
	if _, err := e.svc.ClearSpaceMemories(ownerCtx, e.owner, e.project, e.project.ProjectID, ""); err != nil || len(e.levelRows(t, colMemories, e.project)) != 0 {
		t.Fatalf("clearing: %v", err)
	}
	back := e.spaceJob(t, e.owner, "POST", spacePath(e.project, "/import"), SpaceImportInput{Bundle: bundle, ImportAs: "approved"})
	if after := e.levelRows(t, colMemories, e.project); !sameLevels(after, before) || back.Report.Approved != 4 {
		t.Fatalf("import after clearing %+v: %v, before %v", back.Report, after, before)
	}
	if len(back.Report.UnknownUsers) != 0 {
		t.Fatalf("Alice is known here: %v", back.Report.UnknownUsers)
	}

	// A space that does not know Alice keeps her memory for her and says that nobody can see it yet.
	elsewhere := Scope{WorkspaceID: e.project.WorkspaceID, ProjectID: "elsewhere"}
	e.grant(t, elsewhere, "team:owner", roleHuman, e.owner, "*", AsUserAction+"*")
	job = e.spaceJob(t, e.owner, "POST", spacePath(elsewhere, "/import"), SpaceImportInput{Bundle: bundle, ImportAs: "approved"})
	if !slices.Equal(job.Report.UnknownUsers, []string{"team:alice"}) || job.Report.Approved != 4 {
		t.Fatalf("import into another space = %+v", job.Report)
	}
	e.grant(t, elsewhere, "team:alice", roleHuman, e.alice, "*")
	hers := elsewhere
	hers.UserID = "team:alice"
	var list MemoryPage
	if code := e.call(t, e.alice, "GET", "/v1/memories?"+userScopeQuery(hers), nil, &list); code != 200 || len(list.Items) != 1 {
		t.Fatalf("Alice's list after she was registered = %d %+v", code, list)
	}
}

// The space list counts what a person has there, not only what everyone shares.
func TestPostgresSpaceListCountsOwnMemories(t *testing.T) {
	e := newInstalledScopeEnv(t)
	own := Scope{WorkspaceID: e.project.WorkspaceID, ProjectID: e.project.ProjectID, UserID: "team:owner"}
	e.remember(t, e.owner, e.owner, own, "The owner keeps the quokka budget in euros")
	e.remember(t, e.aliceAI, e.alice, e.aliceS, "Alice keeps her draft OKRs in the quokka notebook")
	for token, want := range map[string]int64{e.owner: 2, e.alice: 1, e.bob: 0} {
		var page SpacePage
		if code := e.call(t, token, "GET", "/v1/spaces?"+userScopeQuery(e.project), nil, &page); code != 200 {
			t.Fatalf("list = %d", code)
		}
		got := int64(0)
		for _, v := range page.Items {
			got += v.Counts[colMemories]
		}
		if got != want {
			t.Fatalf("memories counted = %d, want %d", got, want)
		}
	}
}

// The list and the bulk delete are about a workspace: nobody has to know one of its projects first.
func TestPostgresSpacesOfAWorkspaceWithoutAProject(t *testing.T) {
	e := newInstalledScopeEnv(t)
	e.remember(t, e.owner, e.owner, e.project, "The team quokka board lives in the shared wiki")
	bare := "?workspace_id=" + e.project.WorkspaceID
	list := func(token, query string) (page SpacePage, code int) {
		code = e.call(t, token, "GET", "/v1/spaces"+query, nil, &page)
		return page, code
	}
	named, _ := list(e.owner, "?"+userScopeQuery(e.project))
	if page, code := list(e.owner, bare); code != 200 || len(page.Items) != 1 || !reflect.DeepEqual(page, named) {
		t.Fatalf("list = %d %+v, with a project %+v", code, page, named)
	}

	reader := testPrincipalToken("workspace reader")
	e.grant(t, Scope{WorkspaceID: e.project.WorkspaceID, ProjectID: "a-first"}, "team:reader", roleHuman, reader, "db:read", "read:space_configs")
	for token, query := range map[string]string{reader: bare, testPrincipalToken("nobody"): bare, e.owner: "?workspace_id=ws-other"} {
		if _, code := list(token, query); code != 403 {
			t.Fatalf("list %s = %d", query, code)
		}
	}
	e.grant(t, e.project, "team:reader", roleHuman, reader, "db:read", "read:space_configs", "read:memories")
	if page, code := list(reader, bare); code != 200 || len(page.Items) != 1 {
		t.Fatalf("list of a reader = %d %+v", code, page)
	}
	if code, detail := e.refusal(t, e.owner, "GET", "/v1/spaces", ""); code != 400 || !strings.Contains(detail, "workspace_id") {
		t.Fatalf("list without a workspace = %d %q", code, detail)
	}

	gone := SpaceDeleteBatchInput{Spaces: []SpaceDeleteItem{{ProjectID: e.project.ProjectID, Confirm: e.project.ProjectID}}}
	e.want(t, 403, reader, "POST", "/v1/spaces/delete"+bare, gone)
	e.want(t, 200, e.owner, "POST", "/v1/spaces/delete"+bare, gone)
	if page, code := list(e.owner, bare); code != 200 || len(page.Items) != 0 {
		t.Fatalf("list after the delete = %d %+v", code, page)
	}
}

// original attaches a file to a new source of one level, as an upload does that keeps its original.
func (e *userScopeEnv) original(t *testing.T, token, principal string, level Scope, mime string, raw []byte) (sourceID, id string) {
	t.Helper()
	ctx := ContextWithPostgresToken(testCtx, token)
	src, err := e.svc.Create(ctx, token, "sources", sourceInput(CreateInput{Scope: level, Text: "The plan as " + principal + " sent it"}))
	if err != nil {
		t.Fatal(err)
	}
	d := Decision{Allowed: true, PrincipalID: principal, Role: roleHuman, Scope: level}
	if err = e.svc.attachOriginal(ctx, d, level, Ref{Collection: "sources", ID: src.ID, Revision: src.Revision}, uploadArtifactKind(mime), mime, raw); err != nil {
		t.Fatal(err)
	}
	return src.ID, artifactID(level, src.ID, ContentHash(string(raw)))
}

// originals are the bytes of every kept file of a space by level, read as the given person.
func (e *userScopeEnv) originals(t *testing.T, token string, space Scope) map[Scope][]string {
	t.Helper()
	ctx, out := ContextWithPostgresToken(testCtx, token), map[Scope][]string{}
	for _, r := range pgCollection(t, e.admin, colArtifacts) {
		if r.Scope.WorkspaceID != space.WorkspaceID || r.Scope.ProjectID != space.ProjectID {
			continue
		}
		raw, err := e.svc.ReadArtifact(ctx, token, r.Scope, r.Target.ID, r.ID)
		if err != nil {
			t.Fatalf("original %s of %+v: %v", r.ID, r.Scope, err)
		}
		out[r.Scope] = append(out[r.Scope], r.Artifact.MIME+" "+ContentHash(string(raw)))
	}
	for _, files := range out {
		slices.Sort(files)
	}
	return out
}

// Files kept with their memories go with the space, each in its level: into the bundle and back, and
// into a clone. A copy made by the administrator takes nobody's own file away from them.
func TestPostgresSpaceTakesOriginalFilesAlong(t *testing.T) {
	e := newInstalledScopeEnv(t)
	e.svc.BlobDirectory = blobTestDir(t)
	own := Scope{WorkspaceID: e.project.WorkspaceID, ProjectID: e.project.ProjectID, UserID: "team:owner"}
	pdf, text := []byte("%PDF-1.7 the quokka plan"), []byte("The quokka plan in plain words.")
	e.original(t, e.owner, "team:owner", own, "application/pdf", pdf)
	e.original(t, e.owner, "team:owner", own, "text/plain", text)
	e.original(t, e.owner, "team:owner", e.project, "text/plain", text)
	source, id := e.original(t, e.alice, "team:alice", e.aliceS, "application/pdf", []byte("%PDF-1.7 what Alice drew"))
	before := e.originals(t, e.owner, e.project)

	parts := SpaceExportInput{Parts: []string{"data", spaceSectionAttachments}}
	bundle, m := e.exportSpace(t, e.owner, e.project, parts)
	if i := slices.IndexFunc(m.Sections, func(s SpaceSection) bool { return s.Name == spaceSectionAttachments }); i < 0 || m.Sections[i].Count != 4 {
		t.Fatalf("export = %+v", m)
	}
	copied := Scope{WorkspaceID: e.project.WorkspaceID, ProjectID: "team-copy"}
	grant := PrincipalGrant{PrincipalID: "team:owner", OrganizationID: copied.WorkspaceID, ProjectID: copied.ProjectID, Role: roleHuman, Token: e.owner, Actions: []string{"*", AsUserAction + "*"}}
	if err := e.admin.ProvisionPrincipal(testCtx, grant); err != nil {
		t.Fatal(err)
	}
	job := e.spaceJob(t, e.owner, "POST", spacePath(e.project, "/clone"), SpaceCloneInput{Target: copied, Parts: parts.Parts})
	want := map[Scope][]string{}
	for level, files := range before {
		level.ProjectID = copied.ProjectID
		want[level] = files
	}
	if got := e.originals(t, e.owner, copied); !sameLevels(got, want) || len(job.Report.Skipped) != 0 {
		t.Fatalf("clone holds %v, want %v (%+v)", got, want, job.Report)
	}
	if raw, err := e.svc.ReadArtifact(ContextWithPostgresToken(testCtx, e.alice), e.alice, e.aliceS, source, id); err != nil || string(raw) != "%PDF-1.7 what Alice drew" {
		t.Fatalf("Alice's own file after the clone = %q %v", raw, err)
	}

	e.want(t, 200, e.owner, "DELETE", spacePath(e.project, "?confirm="+e.project.ProjectID), nil)
	job = e.spaceJob(t, e.owner, "POST", spacePath(e.project, "/import"), SpaceImportInput{Bundle: bundle})
	if got := e.originals(t, e.owner, e.project); !sameLevels(got, before) || len(job.Report.Skipped) != 0 {
		t.Fatalf("import holds %v, want %v (%+v)", got, before, job.Report)
	}
}
