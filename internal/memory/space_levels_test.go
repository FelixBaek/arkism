//go:build linux

package memory

import (
	"context"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// levelAuth reaches another person's level only for an administrator, as the PostgreSQL authorizer does.
type levelAuth struct {
	inner *fakeAuth
	admin string
}

func (a levelAuth) Authorize(ctx context.Context, token string, req Authorization) (Decision, error) {
	d, err := a.inner.Authorize(ctx, token, req)
	d.Allowed = d.Allowed && (req.Scope.UserID == "" || req.Scope.UserID == d.PrincipalID || d.PrincipalID == a.admin)
	return d, err
}

func level(space Scope, user, agent string) Scope {
	space.UserID, space.AgentID = user, agent
	return space
}

// spaceLevelsFixture: a space with a shared memory, two of human-1 (one of them from a named agent), one
// of human-2, and human-1's waiting candidate. Only human-1 administers it.
func spaceLevelsFixture(t *testing.T) *fixture {
	t.Helper()
	f := newFixture(t)
	f.svc.Auth = levelAuth{f.auth, "human-1"}
	mem := f.activeMemory("shared fact", "office")
	for i, l := range []struct{ user, agent, text string }{{"human-1", "", "own fact"}, {"human-1", "codex", "agent fact"}, {"human-2", "", "neighbour fact"}} {
		r := mem
		r.ID, r.Scope, r.Text = "mem-"+strconv.Itoa(i), level(scopeA, l.user, l.agent), l.text
		f.put(colMemories, r)
	}
	wait := mem
	wait.ID, wait.Scope, wait.Text, wait.Status = "cand-own", level(scopeA, "human-1", ""), "own waiting fact", "candidate"
	f.put("memory_candidates", wait)
	return f
}

func levelTexts(f *fixture, col string, scope Scope) string {
	out := []string{}
	for _, r := range scopeRecords(f, col, scope) {
		out = append(out, r.Text)
	}
	slices.Sort(out)
	return strings.Join(out, ";")
}

func exportBundleAs(t *testing.T, f *fixture, token string, scope Scope, in SpaceExportInput) (string, SpaceManifest) {
	t.Helper()
	job, err := f.svc.ExportSpace(testCtx, token, scope, in)
	if err != nil {
		t.Fatal(err)
	}
	waitSpaceJob(t, f, scope, job.ID)
	bundle, err := downloadBundle(f, token, scope, job.ID)
	if err != nil {
		t.Fatal(err)
	}
	m, _, err := parseSpaceBundle(bundle)
	if err != nil {
		t.Fatal(err)
	}
	return bundle, m
}

func importBundleAs(t *testing.T, f *fixture, token string, scope Scope, bundle, as string) SpaceReport {
	t.Helper()
	job, err := f.svc.ImportSpace(testCtx, token, scope, SpaceImportInput{Bundle: bundle, ImportAs: as})
	if err != nil {
		t.Fatal(err)
	}
	return *waitSpaceJob(t, f, scope, job.ID).Report
}

// The app and the agents keep memories in the person's own level, so a file without them is empty, and
// what one person restores must land where that person's memories are read.
func TestSpaceBundleCarriesEveryLevelAndRestoresIt(t *testing.T) {
	f := spaceLevelsFixture(t)
	bundle, m := exportBundleAs(t, f, f.human, scopeA, SpaceExportInput{})
	if m.Covers != spaceCoversEveryone || m.ExportedBy != "human-1" || m.Sections[1].Count != 4 || m.Sections[2].Count != 1 {
		t.Fatalf("administrator's manifest = %+v", m)
	}
	r := importBundleAs(t, f, f.human, scopeB, bundle, "")
	if r.Imported != 5 || len(r.Skipped) != 0 {
		t.Fatalf("import = %+v", r)
	}
	for at, want := range map[Scope]string{scopeB: "shared fact", level(scopeB, "human-1", ""): "own fact;own waiting fact", level(scopeB, "human-1", "codex"): "agent fact", level(scopeB, "human-2", ""): "neighbour fact"} {
		if got := levelTexts(f, "memory_candidates", at); got != want {
			t.Fatalf("level %+v holds %q, want %q", at, got, want)
		}
	}
	if again := importBundleAs(t, f, f.human, scopeB, bundle, ""); again.Imported != 0 || again.Merged != 5 {
		t.Fatalf("second import = %+v", again)
	}

	// The same file imported by a person who does not administer the target: the exporter's own lines become
	// that person's, and lines of anybody else are reported, not written.
	human3 := testPrincipalToken("tok-human3")
	f.auth.actors[human3] = actor("human-3", roleHuman, true, allVerbs...)
	scopeC := Scope{WorkspaceID: "ws-a", ProjectID: "proj-c"}
	r = importBundleAs(t, f, human3, scopeC, bundle, "")
	if r.Imported != 4 || bundleSkips(r)["memories:other_user"] != 1 {
		t.Fatalf("other person's import = %+v", r)
	}
	if got := levelTexts(f, "memory_candidates", level(scopeC, "human-3", "")); got != "own fact;own waiting fact" {
		t.Fatalf("own level of the importer holds %q", got)
	}
	if len(scopeRecords(f, "memory_candidates", level(scopeC, "human-1", ""))) != 0 || len(scopeRecords(f, "memory_candidates", level(scopeC, "human-2", ""))) != 0 {
		t.Fatal("an import wrote into another person's level")
	}
}

func TestSpaceExportOfAMemberSaysWhatItLeavesOut(t *testing.T) {
	f := spaceLevelsFixture(t)
	bundle, m := exportBundleAs(t, f, f.human2, scopeA, SpaceExportInput{})
	if m.Covers != spaceCoversOwn || m.Sections[1].Count != 2 || strings.Contains(bundle, "own fact") || strings.Contains(bundle, "agent fact") || !strings.Contains(bundle, "neighbour fact") {
		t.Fatalf("member's bundle = %+v\n%s", m, bundle)
	}
	skips := bundleSkips(SpaceReport{Skipped: m.Skipped})
	if skips["memories:other_user"] != 2 || skips["memory_candidates:other_user"] != 1 {
		t.Fatalf("left out without a word: %v", skips)
	}
}

func TestSpaceCloneCarriesTheOwnLevel(t *testing.T) {
	f := spaceLevelsFixture(t)
	f.svc.CandidateDailyLimit = 2 // a person's own copy is not model writing
	job, err := f.svc.CloneSpace(testCtx, f.human, scopeA, SpaceCloneInput{Target: scopeB, ImportAs: "approved"})
	if err != nil {
		t.Fatal(err)
	}
	done := waitSpaceJob(t, f, scopeA, job.ID)
	if done.Report.Imported != 5 || done.Report.Approved != 4 || done.Manifest.Covers != spaceCoversEveryone {
		t.Fatalf("clone = %+v %+v", done.Report, done.Manifest)
	}
	if got := levelTexts(f, colMemories, level(scopeB, "human-1", "")); got != "own fact" {
		t.Fatalf("cloned own memories = %q", got)
	}
	if got := levelTexts(f, "memory_candidates", level(scopeB, "human-1", "")); !strings.Contains(got, "own waiting fact") {
		t.Fatalf("cloned waiting candidates = %q", got)
	}
}

// An agent's clone carries the shared level only, and still counts against its daily limit.
func TestSpaceCloneByAgentKeepsToTheSharedLevel(t *testing.T) {
	f := spaceLevelsFixture(t)
	job, err := f.svc.CloneSpace(testCtx, f.agent, scopeA, SpaceCloneInput{Target: scopeB})
	if err != nil {
		t.Fatal(err)
	}
	done := waitSpaceJob(t, f, scopeA, job.ID)
	if done.Report.Imported != 1 || bundleSkips(SpaceReport{Skipped: done.Manifest.Skipped})["memories:other_user"] != 3 {
		t.Fatalf("agent clone = %+v %+v", done.Report, done.Manifest)
	}
}

// A file the previous release wrote names no levels: everything in it goes back to the shared level,
// under the events the previous release used, so a second import still adds nothing.
func TestSpaceBundleOfThePreviousReleaseImports(t *testing.T) {
	f := newFixture(t)
	raw, err := os.ReadFile("testdata/space_bundle_v2.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	r := importBundle(t, f, scopeB, string(raw), "")
	if r.Imported != 2 || r.Rejected != 0 {
		t.Fatalf("import = %+v", r)
	}
	cands := scopeRecords(f, "memory_candidates", scopeB)
	if len(cands) != 2 || !slices.Contains(cands[0].Tags, "event_id:space-import:sb_b6192241db749f33f518b767b1e8fb4b:0") {
		t.Fatalf("candidates = %+v", cands)
	}
	if again := importBundle(t, f, scopeB, string(raw), ""); again.Merged != 2 || len(scopeRecords(f, "memory_candidates", scopeB)) != 2 {
		t.Fatalf("second import = %+v", again)
	}
}

// Whatever the store may hold comes back: a long text, the context of a memory the person stated, and every keyword.
func TestSpaceBundleRestoresLongTextContextAndKeywords(t *testing.T) {
	f := newFixture(t)
	own := level(scopeA, "human-1", "")
	at := time.Now().UTC().Add(-time.Hour).Truncate(time.Millisecond)
	f.put(colMemories, Record{ID: "mem-long", Scope: own, Kind: "semantic", Status: statusActive, Sensitivity: "internal", Revision: 1, Text: "handbook " + strings.Repeat("long page ", 600), Keywords: []string{"handbook", "office", "desk"},
		MemoryContext: &MemoryContext{Domains: []string{"work"}, EvidenceKind: "user_statement", SemanticKind: "fact", Applicability: "only in the Seoul office"}, CreatedAt: at, UpdatedAt: at})
	r := importBundle(t, f, scopeB, exportBundle(t, f, scopeA, SpaceExportInput{}), "approved")
	if r.Imported != 1 || r.Approved != 1 || r.Rejected != 0 {
		t.Fatalf("import = %+v", r)
	}
	got := scopeRecords(f, colMemories, level(scopeB, "human-1", ""))
	if len(got) != 1 || len(got[0].Text) < 6000 || got[0].MemoryContext == nil || got[0].MemoryContext.Applicability != "only in the Seoul office" || got[0].MemoryContext.EvidenceKind != "inference" ||
		!slices.Equal(got[0].Keywords, []string{"handbook", "office", "desk"}) {
		t.Fatalf("restored = %+v", got)
	}
}

// Directives bind the whole space and stay shared; a page rule, an observation and history follow the level rule.
func TestSpaceBundleLevelsOfTheOtherParts(t *testing.T) {
	f := spaceLevelsFixture(t)
	own := level(scopeA, "human-1", "")
	in := directiveInput("Units", "Always use metric units.", "both", 7)
	in.Scope = scopeA
	if _, err := f.svc.CreateDirective(testCtx, f.human, in); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.CreateMentalModel(testCtx, f.human, MentalModelInput{Scope: own, Title: "Deploy habits", Query: "how do we deploy", Refresh: MentalModelRefresh{Mode: "manual"}}); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Millisecond)
	f.put(colObservations, Record{ID: "obs-own", Scope: own, Kind: "observation", Status: statusActive, Sensitivity: "internal", Revision: 1, Text: "ships on fridays", CreatedAt: now, UpdatedAt: now})
	f.put("audit_events", Record{ID: "audit-own", Scope: own, Kind: "read:memories", Status: "active", Revision: 1, CreatedAt: now, UpdatedAt: now, Audit: &AuditMetadata{RequestID: "r1", Decision: "allowed"}})
	bundle, m := exportBundleAs(t, f, f.human, scopeA, SpaceExportInput{Parts: []string{"data", colObservations, "history"}})
	if skips := bundleSkips(SpaceReport{Skipped: m.Skipped}); skips["audit_events:personal_history"] == 0 || strings.Contains(bundle, `"id":"audit-own"`) {
		t.Fatalf("a person's own history left silently or at all: %v", skips)
	}
	r := importBundleAs(t, f, f.human, scopeB, bundle, "")
	if r.Directives != 1 || r.MentalModels != 1 || len(scopeRecords(f, colDirectives, scopeB)) != 1 || len(scopeRecords(f, colMentalModels, level(scopeB, "human-1", ""))) != 1 {
		t.Fatalf("definitions = %+v", r)
	}
	if got := levelTexts(f, "memory_candidates", level(scopeB, "human-1", "")); !strings.Contains(got, "ships on fridays") {
		t.Fatalf("own observation arrived as %q", got)
	}
}

// A template is handed to others, so what a person keeps for themselves is neither written into one nor read from a
// file that is used as one.
func TestSpaceTemplateHoldsNoPersonalLevel(t *testing.T) {
	f := spaceLevelsFixture(t)
	for at, title := range map[Scope]string{scopeA: "Team habits", level(scopeA, "human-1", ""): "Own habits", level(scopeA, "human-2", ""): "Neighbour habits"} {
		token := f.human
		if at.UserID == "human-2" {
			token = f.human2
		}
		if _, err := f.svc.CreateMentalModel(testCtx, token, MentalModelInput{Scope: at, Title: title, Query: "how do we work", Refresh: MentalModelRefresh{Mode: "manual"}}); err != nil {
			t.Fatal(err)
		}
	}
	template, m := exportBundleAs(t, f, f.human, scopeA, SpaceExportInput{Template: true})
	skips := bundleSkips(SpaceReport{Skipped: m.Skipped})
	if !strings.Contains(template, "Team habits") || strings.Contains(template, "Own habits") || strings.Contains(template, "Neighbour habits") || strings.Contains(template, `"user_id"`) || m.Covers != "" || skips["mental_models:personal"] != 2 {
		t.Fatalf("template = %+v\n%s", m, template)
	}
	full, _ := exportBundleAs(t, f, f.human, scopeA, SpaceExportInput{})
	job, err := f.svc.ImportSpace(testCtx, f.human, scopeB, SpaceImportInput{Bundle: full, AsTemplate: true})
	if err != nil {
		t.Fatal(err)
	}
	r := *waitSpaceJob(t, f, scopeB, job.ID).Report
	if r.MentalModels != 1 || bundleSkips(r)["mental_models:template_only"] != 2 || len(scopeRecords(f, colMentalModels, scopeB)) != 1 {
		t.Fatalf("a whole file used as a template = %+v", r)
	}
}

// What waits in a conflict waits for the person like any other suggestion, so a file or a copy without it would lose
// it; a memory held in one goes along as a suggestion too.
func TestSpaceExportTakesWhatWaitsInAConflict(t *testing.T) {
	f := spaceLevelsFixture(t)
	f.editRecord(colMemories, scopeRecords(f, colMemories, scopeA)[0].ID, func(r *Record) { r.Status = "conflicted" })
	held := scopeRecords(f, "memory_candidates", level(scopeA, "human-1", ""))[0]
	held.ID, held.Text, held.Status = "cand-held", "own held fact", "conflicted"
	f.put("memory_candidates", held)
	bundle, m := exportBundleAs(t, f, f.human, scopeA, SpaceExportInput{})
	if m.Sections[1].Count != 4 || m.Sections[2].Count != 2 || len(m.Skipped) != 1 || m.Skipped[0].Count != 1 { // the suggestion that became the shared fact
		t.Fatalf("manifest = %+v", m)
	}
	r := importBundleAs(t, f, f.human, scopeB, bundle, "approved")
	if r.Imported != 6 || r.Approved != 3 || levelTexts(f, colMemories, scopeB) != "" || levelTexts(f, "memory_candidates", scopeB) != "shared fact" {
		t.Fatalf("import = %+v", r)
	}
	if got := levelTexts(f, "memory_candidates", level(scopeB, "human-1", "")); !strings.Contains(got, "own held fact") || strings.Contains(levelTexts(f, colMemories, level(scopeB, "human-1", "")), "own held fact") {
		t.Fatalf("own suggestions = %q", got)
	}
}

// An import that ended before its approvals is finished by the same import again, and an approval that is refused is
// counted.
func TestSpaceImportApprovesWhatAnEarlierOneLeftWaiting(t *testing.T) {
	f := spaceLevelsFixture(t)
	bundle, _ := exportBundleAs(t, f, f.human, scopeA, SpaceExportInput{})
	verbs := f.auth.actors[f.human].verbs
	verbs["!transition:memory_candidates"] = true
	if r := importBundleAs(t, f, f.human, scopeB, bundle, "approved"); r.Imported != 5 || r.Approved != 0 || r.ApprovalFailed != 4 {
		t.Fatalf("refused approvals = %+v", r)
	}
	delete(verbs, "!transition:memory_candidates")
	if r := importBundleAs(t, f, f.human, scopeB, bundle, "approved"); r.Merged != 5 || r.Approved != 4 || r.ApprovalFailed != 0 {
		t.Fatalf("second import = %+v", r)
	}
	if got := levelTexts(f, colMemories, level(scopeB, "human-1", "")); got != "own fact" {
		t.Fatalf("own memories = %q", got)
	}
	if r := importBundleAs(t, f, f.human, scopeB, bundle, "approved"); r.Merged != 5 || r.Approved != 0 || r.ApprovalFailed != 0 {
		t.Fatalf("third import = %+v", r)
	}
}
