//go:build linux || windows

package memory

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
)

func (f *fakeRepo) SpaceCounts(_ context.Context, workspace, after string, collections []string, limit int) ([]SpaceCount, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	counts, spans := map[string]map[string]int64{}, map[[2]string][2]time.Time{}
	for _, col := range collections {
		for _, r := range f.store[col] {
			s := r.Scope
			if s.WorkspaceID != workspace || s.ProjectID <= after {
				continue
			}
			if counts[s.ProjectID] == nil {
				counts[s.ProjectID] = map[string]int64{}
			}
			counts[s.ProjectID][col]++
			spans[[2]string{s.ProjectID, col}] = widenSpan(spans[[2]string{s.ProjectID, col}], r.CreatedAt, r.UpdatedAt)
		}
	}
	projects := make([]string, 0, len(counts))
	for p := range counts {
		projects = append(projects, p)
	}
	slices.Sort(projects)
	out := []SpaceCount{}
	for _, p := range projects[:min(limit, len(projects))] {
		for col, n := range counts[p] {
			span := spans[[2]string{p, col}]
			out = append(out, SpaceCount{ProjectID: p, Collection: col, Count: n, First: span[0], Last: span[1]})
		}
	}
	return out, nil
}

func (f *fakeRepo) SpaceAliasOwners(_ context.Context, workspace, alias string) ([]Record, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := []Record{}
	for _, r := range f.store[colSpaceConfigs] {
		if r.Scope.WorkspaceID == workspace && r.SpaceConfig != nil && slices.Contains(r.SpaceConfig.Aliases, alias) {
			out = append(out, r)
		}
	}
	return out, nil
}

func (f *fakeRepo) SpaceSubScopes(_ context.Context, space Scope, collections []string, limit int) ([]Scope, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := []Scope{}
	for _, col := range collections {
		for _, r := range f.store[col] {
			if r.Scope.WorkspaceID == space.WorkspaceID && r.Scope.ProjectID == space.ProjectID && !slices.Contains(out, r.Scope) {
				out = append(out, r.Scope)
			}
		}
	}
	slices.SortFunc(out, func(a, b Scope) int { return strings.Compare(a.UserID+"\x00"+a.AgentID, b.UserID+"\x00"+b.AgentID) })
	return out[:min(limit, len(out))], nil
}

// The entity repo keeps one set of names whatever the scope; a space export finds it at the shared level.
func (r *entityTestRepo) SpaceCounts(ctx context.Context, workspace, after string, collections []string, limit int) ([]SpaceCount, error) {
	return r.Repository.(spaceStore).SpaceCounts(ctx, workspace, after, collections, limit)
}
func (r *entityTestRepo) SpaceAliasOwners(ctx context.Context, workspace, alias string) ([]Record, error) {
	return r.Repository.(spaceStore).SpaceAliasOwners(ctx, workspace, alias)
}
func (r *entityTestRepo) SpaceSubScopes(ctx context.Context, space Scope, collections []string, limit int) ([]Scope, error) {
	if slices.Contains(collections, spaceSectionEntities) && len(r.ents) > 0 {
		return []Scope{space}, nil
	}
	return r.Repository.(spaceStore).SpaceSubScopes(ctx, space, collections, limit)
}

func waitSpaceJob(t *testing.T, f *fixture, scope Scope, id string) SpaceJobView {
	t.Helper()
	// Hang guard, not a speed check: under -race the fake repo's per-transaction diff makes a
	// 35-record import take ~10s on a shared CI runner.
	for deadline := time.Now().Add(2 * time.Minute); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		job, err := f.svc.GetSpaceJob(testCtx, f.human, scope, id)
		if err != nil {
			t.Fatal(err)
		}
		if job.State != "queued" {
			if job.State != "done" {
				t.Fatalf("job %s failed: %s", id, job.Error)
			}
			return job
		}
	}
	t.Fatal("space job did not finish")
	return SpaceJobView{}
}

func exportBundle(t *testing.T, f *fixture, scope Scope, in SpaceExportInput) string {
	t.Helper()
	job, err := f.svc.ExportSpace(testCtx, f.human, scope, in)
	if err != nil {
		t.Fatal(err)
	}
	waitSpaceJob(t, f, scope, job.ID)
	bundle, err := downloadBundle(f, f.human, scope, job.ID)
	if err != nil {
		t.Fatal(err)
	}
	return bundle
}

func downloadBundle(f *fixture, token string, scope Scope, id string) (string, error) {
	stream, err := f.svc.DownloadSpaceExport(testCtx, token, scope, id)
	if err != nil {
		return "", err
	}
	var out strings.Builder
	err = stream(&out)
	return out.String(), err
}

func importBundle(t *testing.T, f *fixture, scope Scope, bundle, as string) SpaceReport {
	t.Helper()
	job, err := f.svc.ImportSpace(testCtx, f.human, scope, SpaceImportInput{Bundle: bundle, ImportAs: as})
	if err != nil {
		t.Fatal(err)
	}
	return *waitSpaceJob(t, f, scope, job.ID).Report
}

func scopeRecords(f *fixture, col string, scope Scope) []Record {
	rows, _ := f.repo.ListRecords(testCtx, scope, col, 1000)
	return rows
}

func TestSpaceBundleRoundTripKeepsProvenanceAsCandidates(t *testing.T) {
	f := newFixture(t)
	mem := f.activeMemory("prefer tabs over spaces", "style")
	notes := "team notes"
	if _, err := f.svc.PutSpaceConfig(testCtx, f.human, scopeA, SpaceConfigInput{Notes: &notes}, true); err != nil {
		t.Fatal(err)
	}
	bundle := exportBundle(t, f, scopeA, SpaceExportInput{})
	m, lines, err := parseSpaceBundle(bundle)
	if err != nil || len(lines) == 0 || m.Sections[0].Name != spaceSectionConfig {
		t.Fatalf("bundle manifest %+v lines %d err %v", m, len(lines), err)
	}
	report := importBundle(t, f, scopeB, bundle, "")
	if report.Imported != 1 || report.Approved != 0 || report.Config != "applied" {
		t.Fatalf("report = %+v", report)
	}
	cands := scopeRecords(f, "memory_candidates", scopeB)
	if len(cands) != 1 || cands[0].Status != "candidate" || cands[0].Text != mem.Text {
		t.Fatalf("imported candidates = %+v", cands)
	}
	if !strings.Contains(cands[0].Summary, m.BundleID) || !strings.Contains(cands[0].Summary, "memories/"+mem.ID) || !slices.Contains(cands[0].Tags, "event_id:space-import:"+m.BundleID+":0") {
		t.Fatalf("provenance lost: summary %q tags %v", cands[0].Summary, cands[0].Tags)
	}
	if len(scopeRecords(f, colMemories, scopeB)) != 0 {
		t.Fatal("import approved without a person")
	}
	// Re-import is idempotent: the same bundle is the same capture events.
	again := importBundle(t, f, scopeB, bundle, "")
	if again.Imported != 0 || again.Merged != 1 || len(scopeRecords(f, "memory_candidates", scopeB)) != 1 {
		t.Fatalf("re-import = %+v", again)
	}
}

func TestSpaceImportApprovedOnlyForHumansAndApprovedRecords(t *testing.T) {
	f := newFixture(t)
	f.activeMemory("deploy on fridays is forbidden", "deploy")
	bundle := exportBundle(t, f, scopeA, SpaceExportInput{})
	if _, err := f.svc.ImportSpace(testCtx, f.agent, scopeB, SpaceImportInput{Bundle: bundle, ImportAs: "approved"}); !errors.Is(err, ErrDenied) {
		t.Fatalf("agent import err = %v, want denied", err)
	}
	if _, err := f.svc.CloneSpace(testCtx, f.agent, scopeA, SpaceCloneInput{Target: scopeB, ImportAs: "approved"}); !errors.Is(err, ErrDenied) {
		t.Fatalf("agent approved clone err = %v, want denied", err)
	}
	report := importBundle(t, f, scopeB, bundle, "approved")
	if report.Approved != 1 {
		t.Fatalf("report = %+v", report)
	}
	mems := scopeRecords(f, colMemories, scopeB)
	if len(mems) != 1 || mems[0].Status != statusActive || mems[0].Review == nil || mems[0].Review.Action != "approve" || mems[0].Review.By != "human-1" {
		t.Fatalf("approved import must go through the candidate review: %+v", mems)
	}
}

func TestSpaceCloneByAgentArrivesAsCandidate(t *testing.T) {
	f := newFixture(t)
	f.activeMemory("use the staging database for tests", "db")
	job, err := f.svc.CloneSpace(testCtx, f.agent, scopeA, SpaceCloneInput{Target: scopeB})
	if err != nil {
		t.Fatal(err)
	}
	if got := waitSpaceJob(t, f, scopeA, job.ID); got.Report.Imported != 1 {
		t.Fatalf("clone report = %+v", got.Report)
	}
	if len(scopeRecords(f, colMemories, scopeB)) != 0 || len(scopeRecords(f, "memory_candidates", scopeB)) != 1 {
		t.Fatal("clone did not arrive as one candidate")
	}
}

func TestSpaceExportLeavesOutErasedAndPrivate(t *testing.T) {
	f := newFixture(t)
	f.activeMemory("keep commits small", "git")
	erased := f.activeMemory("erased fact", "x")
	erased.ContentErased = true
	private := f.activeMemory("private fact", "y")
	private.Sensitivity = "private"
	for _, r := range []Record{erased, private} {
		if err := f.repo.Replace(testCtx, colMemories, r, r.Revision); err != nil {
			t.Fatal(err)
		}
	}
	bundle := exportBundle(t, f, scopeA, SpaceExportInput{Include: []string{colMemories, "observations", "nonsense"}})
	if strings.Contains(bundle, "erased fact") || strings.Contains(bundle, "private fact") || !strings.Contains(bundle, "keep commits small") {
		t.Fatal("bundle content wrong:", bundle)
	}
	m, _, _ := parseSpaceBundle(bundle)
	reasons := []string{}
	for _, s := range m.Skipped {
		reasons = append(reasons, s.Section+":"+s.Reason)
	}
	for _, want := range []string{"memories:erased", "memories:privacy_excluded", "nonsense:not_exportable"} {
		if !slices.Contains(reasons, want) {
			t.Fatalf("skipped %v lacks %s", reasons, want)
		}
	}
}

func TestSpaceDownloadStreamsFreshAfterErasure(t *testing.T) {
	f := newFixture(t)
	mem := f.activeMemory("short lived", "z")
	job, err := f.svc.ExportSpace(testCtx, f.human, scopeA, SpaceExportInput{Include: []string{colMemories}})
	if err != nil {
		t.Fatal(err)
	}
	if done := waitSpaceJob(t, f, scopeA, job.ID); done.Manifest.Sections[0].Count != 1 {
		t.Fatalf("export counted %+v", done.Manifest)
	}
	mem.ContentErased = true
	if err = f.repo.Replace(testCtx, colMemories, mem, mem.Revision); err != nil {
		t.Fatal(err)
	}
	bundle, err := downloadBundle(f, f.human, scopeA, job.ID)
	if err != nil || strings.Contains(bundle, "short lived") {
		t.Fatalf("download after erasure = %v %q", err, bundle)
	}
	if m, _, err := parseSpaceBundle(bundle); err != nil || m.Sections[0].Count != 0 || m.Skipped[0].Reason != "erased" {
		t.Fatalf("fresh manifest = %+v %v", m, err)
	}
}

func TestSpaceImportRejectsTamperedBundle(t *testing.T) {
	f := newFixture(t)
	f.activeMemory("original wording", "w")
	bundle := exportBundle(t, f, scopeA, SpaceExportInput{})
	tampered := strings.Replace(bundle, "original wording", "altered wording", 1)
	if _, err := f.svc.ImportSpace(testCtx, f.human, scopeB, SpaceImportInput{Bundle: tampered}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("tampered import err = %v", err)
	}
}

func TestSpaceAliasResolution(t *testing.T) {
	f := newFixture(t)
	if _, err := f.svc.SetSpaceAlias(testCtx, f.agent, scopeA, "front", true); !errors.Is(err, ErrDenied) {
		t.Fatalf("agent alias err = %v", err)
	}
	if _, err := f.svc.SetSpaceAlias(testCtx, f.human, scopeA, "front", true); err != nil {
		t.Fatal(err)
	}
	alias := Scope{WorkspaceID: scopeA.WorkspaceID, ProjectID: "@front"}
	if got, err := f.svc.resolveSpace(testCtx, alias); err != nil || got != scopeA {
		t.Fatalf("resolve = %+v %v", got, err)
	}
	if _, err := f.svc.SetSpaceAlias(testCtx, f.human, scopeB, "front", true); !errors.Is(err, ErrHandleTaken) {
		t.Fatalf("duplicate alias err = %v", err)
	}
	if _, err := f.svc.SetSpaceAlias(testCtx, f.human, scopeB, scopeA.ProjectID, true); !errors.Is(err, ErrHandleTaken) {
		t.Fatalf("another space's project id as an alias err = %v", err)
	}
	if view, err := f.svc.SetSpaceAlias(testCtx, f.human, scopeA, "nobody", false); err != nil || view.Revision != 1 {
		t.Fatalf("removing an unknown alias = %+v %v", view, err)
	}
	req := httptest.NewRequest("GET", "/v1/spaces/ws-a/@front/config", nil)
	req.Header.Set("Authorization", "Bearer "+f.human)
	w := httptest.NewRecorder()
	Handler(f.svc).ServeHTTP(w, req)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"project_id":"proj-a"`) {
		t.Fatalf("alias route = %d %s", w.Code, w.Body.String())
	}
	page, err := f.svc.ListSpaces(testCtx, f.human, scopeA, "", 10)
	if err != nil || len(page.Items) != 1 || !slices.Contains(page.Items[0].Config.Aliases, "front") || page.Items[0].Created == nil || page.Items[0].LastActivity == nil || page.Items[0].LastActivity.Before(*page.Items[0].Created) {
		t.Fatalf("list = %+v %v", page, err)
	}
	if _, err = f.svc.SetSpaceAlias(testCtx, f.human, scopeA, "front", false); err != nil {
		t.Fatal(err)
	}
	if _, err = f.svc.resolveSpace(testCtx, alias); !errors.Is(err, ErrNotFound) {
		t.Fatalf("removed alias resolve err = %v", err)
	}
}

func TestSpaceAliasIsNoOtherSpacesID(t *testing.T) {
	f := newFixture(t)
	add := func(scope Scope, alias string) error {
		_, err := f.svc.SetSpaceAlias(testCtx, f.human, scope, alias, true)
		return err
	}
	// An id nothing is stored under is free, also when access records of it are left (after a rename).
	if err := f.repo.Insert(testCtx, "audit_events", Record{ID: "left", Scope: Scope{WorkspaceID: scopeA.WorkspaceID, ProjectID: "old-name"}}); err != nil {
		t.Fatal(err)
	}
	if err := add(scopeA, "old-name"); err != nil {
		t.Fatalf("alias of a free id: %v", err)
	}
	if _, err := f.svc.PutSpaceConfig(testCtx, f.human, scopeB, SpaceConfigInput{}, true); err != nil {
		t.Fatal(err)
	}
	if err := add(scopeA, scopeB.ProjectID); !errors.Is(err, ErrHandleTaken) {
		t.Fatalf("alias that is another space's id: %v", err)
	}
	if err := add(scopeB, scopeB.ProjectID); err != nil {
		t.Fatalf("alias that is the space's own id: %v", err)
	}
	// The app puts an alias first by adding the ones in front of it again. That also has to work for
	// an alias from before a space with that id existed.
	if _, err := f.svc.PutSpaceConfig(testCtx, f.human, Scope{WorkspaceID: scopeA.WorkspaceID, ProjectID: "old-name"}, SpaceConfigInput{}, true); err != nil {
		t.Fatal(err)
	}
	for _, alias := range []string{"front", "old-name"} {
		if err := add(scopeA, alias); err != nil {
			t.Fatalf("alias %s: %v", alias, err)
		}
	}
	view, err := f.svc.GetSpaceConfig(testCtx, f.human, scopeA)
	if err != nil || !slices.Equal(view.Config.Aliases, []string{"front", "old-name"}) {
		t.Fatalf("aliases = %+v %v", view.Config.Aliases, err)
	}
}

func TestRemovingAnUnknownSpaceAliasChangesNothing(t *testing.T) {
	f := newFixture(t)
	remove := func(alias string) SpaceView {
		t.Helper()
		view, err := f.svc.SetSpaceAlias(testCtx, f.human, scopeA, alias, false)
		if err != nil {
			t.Fatal(err)
		}
		return view
	}
	if view := remove("nothere"); view.Revision != 0 || len(f.repo.store[colSpaceConfigs]) != 0 {
		t.Fatalf("a space without settings got some: %+v", view)
	}
	stored, err := f.svc.SetSpaceAlias(testCtx, f.human, scopeA, "front", true)
	if err != nil {
		t.Fatal(err)
	}
	if view := remove("nothere"); view.Revision != stored.Revision || !slices.Equal(view.Config.Aliases, []string{"front"}) {
		t.Fatalf("after removing an alias it does not carry: %+v, stored %+v", view, stored)
	}
	if view := remove("front"); view.Revision != stored.Revision+1 || len(view.Config.Aliases) != 0 {
		t.Fatalf("after removing its alias: %+v", view)
	}
}

// transferAuth grants external transfer only for an external destination, as
// the Postgres authorizer does (external:transfer is checked only then).
type transferAuth struct{ inner *fakeAuth }

func (a transferAuth) Authorize(ctx context.Context, token string, req Authorization) (Decision, error) {
	d, err := a.inner.Authorize(ctx, token, req)
	d.ExternalTransfer = d.ExternalTransfer && strings.HasPrefix(req.Context.Destination, "external:")
	return d, err
}

func TestSpaceExportNeedsExternalTransferGrant(t *testing.T) {
	f := newFixture(t)
	f.svc.Auth = transferAuth{f.auth}
	f.activeMemory("ship small changes", "flow")
	if bundle := exportBundle(t, f, scopeA, SpaceExportInput{}); !strings.Contains(bundle, "ship small changes") {
		t.Fatal("export lost the memory")
	}
	local := testPrincipalToken("tok-local")
	f.auth.actors[local] = actor("human-3", "human", false, allVerbs...)
	if _, err := f.svc.ExportSpace(testCtx, local, scopeA, SpaceExportInput{}); !errors.Is(err, ErrDenied) {
		t.Fatalf("export without external transfer err = %v", err)
	}
}

func TestSpaceLegacyBundleIsDroppedAndDeadJobReported(t *testing.T) {
	f := newFixture(t)
	f.activeMemory("temporary rule", "t")
	job, err := f.svc.ExportSpace(testCtx, f.human, scopeA, SpaceExportInput{Include: []string{colMemories}})
	if err != nil {
		t.Fatal(err)
	}
	waitSpaceJob(t, f, scopeA, job.ID)
	row, _ := f.repo.Get(testCtx, colJobs, scopeA, job.ID)
	legacy := *row.SpaceJob
	legacy.Bundle = "old bundle text"
	row.SpaceJob = &legacy
	if err = f.repo.Replace(testCtx, colJobs, row, row.Revision); err != nil {
		t.Fatal(err)
	}
	if _, err = downloadBundle(f, f.human, scopeA, job.ID); err != nil {
		t.Fatal(err)
	}
	if row, _ = f.repo.Get(testCtx, colJobs, scopeA, job.ID); row.SpaceJob.Bundle != "" {
		t.Fatal("legacy bundle text stayed on the job row")
	}
	old := time.Now().Add(-time.Hour)
	dead := Record{ID: "spj_dead", Scope: scopeA, Kind: spaceJobExport, Status: JobStatusDone, Revision: 1, CreatedAt: old, UpdatedAt: old, SpaceJob: &SpaceJob{Kind: spaceJobExport, State: "queued"}}
	if err = f.repo.Insert(testCtx, colJobs, dead); err != nil {
		t.Fatal(err)
	}
	if got, err := f.svc.GetSpaceJob(testCtx, f.human, scopeA, dead.ID); err != nil || got.State != "failed" || got.Error != "interrupted" {
		t.Fatalf("dead job = %+v %v", got, err)
	}
}

// SpaceAliasOwners queries doc->'space_config'->'aliases' ? alias: the stored
// form must keep aliases as a plain JSON string array under those bson names.
func TestSpaceAliasStoredShapeMatchesSQL(t *testing.T) {
	cfg := defaultSpaceConfig()
	cfg.Aliases = []string{"front"}
	b, err := storeMarshal(Record{ID: spaceConfigID, Scope: scopeA, SpaceConfig: &cfg})
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		SpaceConfig struct {
			Aliases []string `json:"aliases"`
		} `json:"space_config"`
	}
	if err = json.Unmarshal(b, &doc); err != nil || !slices.Equal(doc.SpaceConfig.Aliases, []string{"front"}) {
		t.Fatalf("stored doc %s: %v", b, err)
	}
}

func TestSpaceTemplateCarriesDefinitionsForHumansOnly(t *testing.T) {
	f := newFixture(t)
	in := directiveInput("Units", "Always use metric units.", "both", 7)
	in.Scope = scopeA
	if _, err := f.svc.CreateDirective(testCtx, f.human, in); err != nil {
		t.Fatal(err)
	}
	mm := MentalModelInput{Scope: scopeA, Title: "Deploy habits", Query: "how do we deploy", Refresh: MentalModelRefresh{Mode: "manual"}}
	if _, err := f.svc.CreateMentalModel(testCtx, f.human, mm); err != nil {
		t.Fatal(err)
	}
	bundle := exportBundle(t, f, scopeA, SpaceExportInput{Template: true})
	// An agent may clone a space, but a directive is a human rule and stays behind.
	job, err := f.svc.CloneSpace(testCtx, f.agent, scopeA, SpaceCloneInput{Target: scopeB, Include: []string{colDirectives}})
	if err != nil {
		t.Fatal(err)
	}
	if got := waitSpaceJob(t, f, scopeA, job.ID).Report; got.Imported != 0 || len(scopeRecords(f, colDirectives, scopeB)) != 0 {
		t.Fatalf("agent clone wrote a directive: %+v", got)
	}
	if report := importBundle(t, f, scopeB, bundle, ""); report.Imported != 2 || report.Directives != 1 || report.MentalModels != 1 || report.Candidates != 0 {
		t.Fatalf("human import = %+v", report)
	}
	got := scopeRecords(f, colDirectives, scopeB)
	if len(got) != 1 || got[0].Text != in.Rule || got[0].Directive == nil || got[0].Directive.Priority != 7 || got[0].Directive.AppliesTo != "both" || got[0].Status != "inactive" {
		t.Fatalf("imported directive = %+v", got)
	}
	models := scopeRecords(f, colMentalModels, scopeB)
	if len(models) != 1 || models[0].MentalModel == nil || models[0].MentalModel.Query != mm.Query || models[0].MentalModel.Active != nil {
		t.Fatalf("imported mental model = %+v", models)
	}
}

func TestSpaceImportSwitchesRulesOffAndNeverDoublesThem(t *testing.T) {
	f := newFixture(t)
	f.activeMemory("keep commits small", "git")
	on := directiveInput("Units", "Always use metric units.", "both", 7)
	on.Scope = scopeA
	off := directiveInput("Tone", "Answer in full sentences.", "context", 3)
	off.Scope, off.Active = scopeA, ptr(false)
	for _, in := range []DirectiveInput{on, off} {
		if _, err := f.svc.CreateDirective(testCtx, f.human, in); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := f.svc.CreateMentalModel(testCtx, f.human, MentalModelInput{Scope: scopeA, Title: "Deploy habits", Query: "how do we deploy", Refresh: MentalModelRefresh{Mode: "manual"}}); err != nil {
		t.Fatal(err)
	}
	bundle := exportBundle(t, f, scopeA, SpaceExportInput{})
	states := func(scope Scope) (out []string) {
		for _, r := range scopeRecords(f, colDirectives, scope) {
			out = append(out, r.Directive.Title+" "+r.Status)
		}
		slices.Sort(out)
		return out
	}
	if r := importBundle(t, f, scopeB, bundle, "candidate"); r.Candidates != 1 || r.Directives != 2 || r.MentalModels != 1 || r.Imported != 4 {
		t.Fatalf("import = %+v", r)
	}
	if got := states(scopeB); !slices.Equal(got, []string{"Tone inactive", "Units inactive"}) {
		t.Fatalf("imported rules = %v", got)
	}
	if rules, err := f.svc.directives(testCtx, scopeB, "context"); err != nil || len(rules) != 0 {
		t.Fatalf("an unread rule binds agents: %+v %v", rules, err)
	}
	// The person turns one on and makes it more urgent; the file changes neither it nor the count.
	for _, r := range scopeRecords(f, colDirectives, scopeB) {
		if r.Directive.Title == "Units" {
			edit := on
			edit.Scope, edit.ExpectedRevision, edit.Priority = scopeB, r.Revision, 90
			if _, err := f.svc.UpdateDirective(testCtx, f.human, r.ID, edit); err != nil {
				t.Fatal(err)
			}
		}
	}
	if r := importBundle(t, f, scopeB, bundle, "candidate"); r.Imported != 0 || r.Merged != 4 {
		t.Fatalf("second import = %+v", r)
	}
	if got := states(scopeB); !slices.Equal(got, []string{"Tone inactive", "Units active"}) {
		t.Fatalf("rules after the second import = %v", got)
	}
	if r := importBundle(t, f, scopeA, bundle, "approved"); r.Directives != 0 || len(states(scopeA)) != 2 {
		t.Fatalf("own file doubled the rules: %+v %v", r, states(scopeA))
	}
	// import_as=approved is the person's own approval of what was approved there.
	scopeC := Scope{WorkspaceID: "ws-a", ProjectID: "proj-c"}
	importBundle(t, f, scopeC, bundle, "approved")
	if got := states(scopeC); !slices.Equal(got, []string{"Tone inactive", "Units active"}) {
		t.Fatalf("approved import = %v", got)
	}
}

// Settings rows share one collection keyed by (collection,id): every space
// writes its own id, and a space saved under the legacy shared id keeps it.
func TestSpaceConfigKeyedPerSpaceWithLegacyRow(t *testing.T) {
	f := newFixture(t)
	legacy := defaultSpaceConfig()
	legacy.DisplayName = "old A"
	f.put(colSpaceConfigs, Record{ID: spaceConfigID, Scope: scopeA, Kind: "space_config", Status: statusActive, Revision: 3, SpaceConfig: &legacy})
	if v, err := f.svc.GetSpaceConfig(testCtx, f.human, scopeA); err != nil || v.Config.DisplayName != "old A" || v.Revision != 3 {
		t.Fatalf("legacy read = %+v %v", v, err)
	}
	if v, err := f.svc.GetSpaceConfig(testCtx, f.human, scopeB); err != nil || v.Config.DisplayName != "" || v.Revision != 0 {
		t.Fatalf("legacy row leaked to B = %+v %v", v, err)
	}
	for scope, name := range map[Scope]string{scopeA: "new A", scopeB: "B"} {
		if _, err := f.svc.PutSpaceConfig(testCtx, f.human, scope, SpaceConfigInput{ExpectedRevision: -1, DisplayName: &name}, false); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
	a, errA := f.repo.Get(testCtx, colSpaceConfigs, scopeA, spaceConfigID)
	b, errB := f.repo.Get(testCtx, colSpaceConfigs, scopeB, scopedSingletonID(spaceConfigID, scopeB))
	if errA != nil || a.SpaceConfig.DisplayName != "new A" || a.Revision != 4 || errB != nil || b.SpaceConfig.DisplayName != "B" {
		t.Fatalf("rows a=%+v %v b=%+v %v", a.SpaceConfig, errA, b.SpaceConfig, errB)
	}
	if _, err := f.repo.Get(testCtx, colSpaceConfigs, scopeA, scopedSingletonID(spaceConfigID, scopeA)); !errors.Is(err, ErrNotFound) {
		t.Fatalf("legacy space got a second row: %v", err)
	}
	if scopedSingletonID(spaceConfigID, scopeA) == scopedSingletonID(spaceConfigID, scopeB) {
		t.Fatal("two spaces share one settings id")
	}
}

func TestSpaceBundleRoundTripKeepsMemoryTimes(t *testing.T) {
	f := newFixture(t)
	effective := time.Date(2023, 3, 1, 0, 0, 0, 0, time.UTC)
	expires := time.Now().UTC().Add(48 * time.Hour).Truncate(time.Millisecond)
	cand := f.create(f.human, "memory_candidates", candidateInput(CreateInput{Scope: scopeA, Text: "the office moved in march", Sources: refs(f.source()), EffectiveAt: &effective, ExpiresAt: &expires}))
	approved := f.transition(f.human, "memory_candidates", cand.ID, ChangeInput{Scope: scopeA, ExpectedRevision: cand.Revision, Status: "approved"})
	f.transition(f.human, "memories", approved.ID, ChangeInput{Scope: scopeA, ExpectedRevision: approved.Revision, Status: "active"})
	importBundle(t, f, scopeB, exportBundle(t, f, scopeA, SpaceExportInput{}), "")
	got := scopeRecords(f, "memory_candidates", scopeB)
	if len(got) != 1 || got[0].EffectiveAt == nil || !got[0].EffectiveAt.Equal(effective) || got[0].ExpiresAt == nil || !got[0].ExpiresAt.Equal(expires) {
		t.Fatalf("imported times lost: %+v", got)
	}
}

func TestSpaceBundleRoundTripKeepsLabelsEntitiesAndCreationTime(t *testing.T) {
	f := newFixture(t)
	cand := f.create(f.human, "memory_candidates", candidateInput(CreateInput{Scope: scopeA, Text: "the launch is owned by the platform team", Sources: refs(f.source()),
		Tags: []string{"launch", "meta:team=platform", "event_id:evt-1"}, Entities: []EntityInput{{Name: "platform team"}}}))
	approved := f.transition(f.human, "memory_candidates", cand.ID, ChangeInput{Scope: scopeA, ExpectedRevision: cand.Revision, Status: "approved"})
	active := f.transition(f.human, "memories", approved.ID, ChangeInput{Scope: scopeA, ExpectedRevision: approved.Revision, Status: "active"})
	importBundle(t, f, scopeB, exportBundle(t, f, scopeA, SpaceExportInput{}), "")
	got := scopeRecords(f, "memory_candidates", scopeB)
	if len(got) != 1 {
		t.Fatalf("imported %d candidates", len(got))
	}
	r := got[0]
	if !slices.Contains(r.Tags, "launch") || !slices.Contains(r.Tags, "meta:team=platform") || slices.Contains(r.Tags, "event_id:evt-1") {
		t.Fatalf("labels not carried, or a system tag copied: %v", r.Tags)
	}
	if len(r.Entities) != 1 || r.Entities[0].Name != "platform team" {
		t.Fatalf("entities lost: %+v", r.Entities)
	}
	if r.EffectiveAt == nil || r.EffectiveAt.Sub(active.CreatedAt).Abs() > time.Millisecond { // the bundle keeps milliseconds
		t.Fatalf("creation time lost: %v want %v", r.EffectiveAt, active.CreatedAt)
	}
}

// bundleEntities lists the entities lines of a bundle as name/type/aliases.
func bundleEntities(t *testing.T, bundle string) []string {
	t.Helper()
	_, lines, err := parseSpaceBundle(bundle)
	if err != nil {
		t.Fatal(err)
	}
	got := []string{}
	for _, l := range lines {
		if l.Section != spaceSectionEntities {
			continue
		}
		if l.Entity == nil {
			t.Fatalf("entities line without entity: %+v", l)
		}
		got = append(got, l.Entity.Name+"/"+l.Entity.Type+"/"+strings.Join(l.Entity.Aliases, ","))
	}
	return got
}

// Confirmed entities travel with their type and aliases; proposals, tombstones and
// names known only from private memories stay home, and import merges into the target's entities.
func TestSpaceBundleCarriesConfirmedEntities(t *testing.T) {
	f, repo := entityFixture(t)
	at := time.Now().UTC().Add(-time.Hour)
	shared := Record{ID: "mem-shared", Scope: scopeA, Kind: "decision", Text: "Platform Team owns the launch", Sensitivity: "internal", Status: statusActive,
		ApprovedBy: "human-1", Revision: 1, Sources: refs(f.source()), CreatedAt: at, UpdatedAt: at}
	if err := repo.Insert(testCtx, colMemories, shared); err != nil {
		t.Fatal(err)
	}
	private := Record{ID: "mem-private", Scope: scopeA, Kind: "decision", Text: "Secret Codename is the launch name", Sensitivity: "private", Status: statusActive,
		ApprovedBy: "human-1", Revision: 1, Sources: shared.Sources, CreatedAt: at, UpdatedAt: at}
	if err := repo.Insert(testCtx, colMemories, private); err != nil {
		t.Fatal(err)
	}
	put := func(id, name, typ string, aliases []string, proposed, deleted bool) {
		e := NamedEntity{ID: id, Name: name, Type: typ, Aliases: aliases, Proposed: proposed, Deleted: deleted, CreatedAt: at, UpdatedAt: at}
		e.Keys = entityKeys(e)
		repo.ents[id] = e
	}
	put("e-team", "Platform Team", "organization", []string{"platform squad"}, false, false)
	put("e-free", "Arkism", "product", nil, false, false)
	put("e-prop", "Maybe Thing", "concept", nil, true, false)
	put("e-gone", "Old Name", "concept", nil, false, true)
	put("e-secret", "Secret Codename", "project", nil, false, false)
	repo.edges = []EntityMention{
		{MemoryKind: "memory", MemoryID: shared.ID, EntityID: "e-team", Relation: relMentions, Origin: originHuman, EventAt: at},
		{MemoryKind: "memory", MemoryID: private.ID, EntityID: "e-secret", Relation: relMentions, Origin: originHuman, EventAt: at},
	}
	bundle := exportBundle(t, f, scopeA, SpaceExportInput{})
	if got := bundleEntities(t, bundle); strings.Join(got, ";") != "Arkism/product/;Platform Team/organization/platform squad" {
		t.Fatalf("exported entities = %v", got)
	}
	if strings.Contains(bundle, "unknown_collection") || strings.Contains(bundle, "Secret Codename") {
		t.Fatal("entities section skipped, or a private entity name left")
	}
	// The target space is empty; it already knows the team as a concept with no aliases.
	repo.ents, repo.edges = map[string]NamedEntity{}, nil
	put("t-team", "platform team", "concept", nil, false, false)
	report := importBundle(t, f, scopeB, bundle, "")
	if report.Merged != 1 {
		t.Fatalf("report = %+v", report)
	}
	team, arkism := repo.ents["t-team"], NamedEntity{}
	for _, e := range repo.ents {
		if e.Name == "Arkism" {
			arkism = e
		}
	}
	if team.Type != "organization" || !slices.Contains(team.Aliases, "platform squad") {
		t.Fatalf("merged entity = %+v", team)
	}
	if arkism.ID == "" || arkism.Type != "product" || arkism.Proposed || len(repo.ents) != 2 {
		t.Fatalf("imported entities = %+v", repo.ents)
	}
	// Importing again changes nothing.
	importBundle(t, f, scopeB, bundle, "")
	if len(repo.ents) != 2 {
		t.Fatalf("re-import added entities: %+v", repo.ents)
	}
}
