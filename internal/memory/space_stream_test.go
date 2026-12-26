//go:build linux || windows

package memory

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// spaceHistoryFixture: memories past one import chunk, an observation, and a model-call trace with text.
func spaceHistoryFixture(t *testing.T) (*fixture, Record) {
	f := newFixture(t)
	var mem Record
	for i := range spaceImportChunk + 3 {
		mem = f.activeMemory("fact number "+strconv.Itoa(i), "facts")
	}
	obs := mem
	obs.ID, obs.Kind, obs.Text, obs.Status = "obs-1", "observation", "the team ships on fridays", statusActive
	now := time.Now().UTC().Truncate(time.Millisecond)
	trace := Record{ID: timeOrderedID(now.UnixMilli()), Scope: scopeA, Kind: llmRequestKind, Status: "ok", Revision: 1, CreatedAt: now, UpdatedAt: now,
		LLMRequest: &LLMRequest{Operation: "reflect", PromptChars: 9, Prompt: "the prompt words", Response: "the answer words", Status: "ok"}}
	for col, r := range map[string]Record{colObservations: obs, colLLMRequests: trace} {
		if err := f.repo.Insert(testCtx, col, r); err != nil {
			t.Fatal(err)
		}
	}
	return f, mem
}

func bundleSkips(r SpaceReport) map[string]int {
	out := map[string]int{}
	for _, s := range r.Skipped {
		out[s.Section+":"+s.Reason] += s.Count
	}
	return out
}

func TestSpaceStreamBundleCarriesPartsAndHistoryWithoutText(t *testing.T) {
	f, _ := spaceHistoryFixture(t)
	bundle := exportBundle(t, f, scopeA, SpaceExportInput{Parts: []string{"history", "data", colObservations}})
	lines := strings.Split(strings.TrimSpace(bundle), "\n")
	if !strings.Contains(lines[len(lines)-1], `"end":`) || !strings.Contains(bundle, "the team ships on fridays") ||
		!strings.Contains(bundle, `"llm_request":`) || !strings.Contains(bundle, `"audit":`) || strings.Contains(bundle, "the prompt words") {
		t.Fatalf("bundle parts wrong:\n%s", bundle)
	}
	m, _, err := parseSpaceBundle(bundle)
	if err != nil || m.FormatVersion != spaceBundleVersion || m.Sections[0].Name != colMemories || m.Sections[len(m.Sections)-1].Name != colLLMRequests {
		t.Fatalf("manifest = %+v %v", m, err)
	}
	// A cut transfer has no trailer; an appended line after it is refused too.
	cut := strings.Join(lines[:len(lines)-1], "\n") + "\n"
	for _, bad := range []string{cut, bundle + lines[1] + "\n"} {
		if _, _, err := parseSpaceBundle(bad); !errors.Is(err, ErrInvalid) {
			t.Fatalf("damaged bundle err = %v", err)
		}
	}
	// An agent downloads no history.
	if _, err := validAgentExport(f); err != nil {
		t.Fatal(err)
	}
}

func validAgentExport(f *fixture) (string, error) {
	job, err := f.svc.ExportSpace(testCtx, f.agent, scopeA, SpaceExportInput{Parts: []string{"history"}})
	if err != nil {
		return "", err
	}
	waitSpaceJob(f.t.(*testing.T), f, scopeA, job.ID)
	bundle, err := downloadBundle(f, f.agent, scopeA, job.ID)
	if err == nil && (strings.Contains(bundle, `"audit":`) || !strings.Contains(bundle, "not_human")) {
		return "", errors.New("agent got history: " + bundle)
	}
	return bundle, err
}

func TestSpaceStreamImportSpoolsVerifiesAndChunks(t *testing.T) {
	f, _ := spaceHistoryFixture(t)
	bundle := exportBundle(t, f, scopeA, SpaceExportInput{Parts: []string{"data", colObservations, "history"}})
	if _, err := f.svc.ImportSpaceStream(testCtx, f.human, scopeB, SpaceImportInput{}, strings.NewReader(strings.Replace(bundle, "fact number 1", "fact number X", 1))); !errors.Is(err, ErrInvalid) {
		t.Fatalf("tampered stream err = %v", err)
	}
	job, err := f.svc.ImportSpaceStream(testCtx, f.human, scopeB, SpaceImportInput{}, strings.NewReader(bundle))
	if err != nil {
		t.Fatal(err)
	}
	report := *waitSpaceJob(t, f, scopeB, job.ID).Report
	skips := bundleSkips(report)
	// 35 memories and the observation arrive as candidates over two capture events; uploaded history is never written.
	if report.Imported != spaceImportChunk+4 || skips[colLLMRequests+":history_archive_only"] != 1 || skips["audit_events:history_archive_only"] == 0 {
		t.Fatalf("report = %+v", report)
	}
	cands := scopeRecords(f, "memory_candidates", scopeB)
	events := map[string]bool{}
	for _, c := range cands {
		for _, tag := range c.Tags {
			if strings.HasPrefix(tag, "event_id:space-import:") {
				events[tag] = true
			}
		}
	}
	if len(cands) != spaceImportChunk+4 || len(events) != 2 || len(reflectTraces(f, scopeB)) != 0 {
		t.Fatalf("candidates %d events %v", len(cands), events)
	}
	if _, err = f.svc.ImportSpaceStream(testCtx, f.human, scopeB, SpaceImportInput{Bundle: bundle}, strings.NewReader(bundle)); !errors.Is(err, ErrInvalid) {
		t.Fatalf("stream with bundle field err = %v", err)
	}
}

func TestSpaceV1BundleStillImports(t *testing.T) {
	f := newFixture(t)
	rec := SpaceBundleRecord{ID: "m1", Kind: "semantic", Status: "active", Approved: true, Text: "old format fact", CreatedAt: time.Now().UTC()}
	body, _ := json.Marshal(spaceBundleLine{Section: colMemories, Record: &rec})
	b := string(body) + "\n"
	head, _ := json.Marshal(spaceBundleLine{Manifest: &SpaceManifest{Format: spaceBundleFormat, FormatVersion: 1, BundleID: "sb_v1", SHA256: ContentHash(b)}})
	report := importBundle(t, f, scopeB, string(head)+"\n"+b, "")
	if report.Imported != 1 {
		t.Fatalf("v1 report = %+v", report)
	}
}

func TestSpaceCloneHistoryPartIsHumanOnlyAndCopiesTraces(t *testing.T) {
	f, _ := spaceHistoryFixture(t)
	in := SpaceCloneInput{Target: scopeB, Parts: []string{spaceSectionConfig, "history"}}
	if _, err := f.svc.CloneSpace(testCtx, f.agent, scopeA, in); !errors.Is(err, ErrDenied) {
		t.Fatalf("agent history clone err = %v", err)
	}
	if _, err := f.svc.CloneSpace(testCtx, f.human, scopeA, SpaceCloneInput{Target: scopeB, Parts: []string{"bogus"}}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("bad part err = %v", err)
	}
	// One act that decided several memories: how many shows in the list and comes along.
	one := f.put("audit_events", Record{ID: ID(), Kind: "decision:memory_deleted", CreatedBy: "human-1", Audit: &AuditMetadata{Decision: "allow", ReasonCode: "cleared", Count: 12}})
	if view, err := f.svc.GetAuditEvent(testCtx, f.human, scopeA, one.ID); err != nil || view.Count != 12 {
		t.Fatalf("audit entry = %+v %v", view, err)
	}
	job, err := f.svc.CloneSpace(testCtx, f.human, scopeA, in)
	if err != nil {
		t.Fatal(err)
	}
	done := waitSpaceJob(t, f, scopeA, job.ID)
	traces := reflectTraces(f, scopeB)
	if len(traces) != 1 || traces[0].LLMRequest.Operation != "reflect" || traces[0].LLMRequest.Prompt != "" || len(scopeRecords(f, colMemories, scopeB)) != 0 {
		t.Fatalf("cloned traces %+v report %+v", traces, done.Report)
	}
	cloned := 0
	for _, a := range scopeRecords(f, "audit_events", scopeB) {
		if strings.HasPrefix(a.Kind, "cloned:") {
			cloned++
		}
		if a.Kind == "cloned:"+one.Kind && a.Audit.Count != 12 {
			t.Errorf("the copied entry stands for %d memories", a.Audit.Count)
		}
	}
	if cloned == 0 || done.Manifest.Sections[len(done.Manifest.Sections)-1].Count != 1 {
		t.Fatalf("cloned audit rows %d manifest %+v", cloned, done.Manifest)
	}
}

// brokenRepo lets the store fail on the nth read of one collection of the source space, and like the
// real store it does nothing for a caller whose time is up.
type brokenRepo struct {
	*fakeRepo
	// down makes the reads of one row fail as well, from the first document of an import on.
	down  func(context.Context) error
	col   string
	nth   int64
	reads atomic.Int64 // the clone works beside the caller that asks for its state
	fail  func(context.Context) error
}

func (r *brokenRepo) ListCatalogRecords(ctx context.Context, scope Scope, col, after string, limit int) ([]Record, error) {
	if col == r.col && scope == scopeA {
		if r.reads.Add(1) == r.nth {
			return nil, r.fail(ctx)
		}
	}
	return r.fakeRepo.ListCatalogRecords(ctx, scope, col, after, limit)
}

func (r *brokenRepo) Get(ctx context.Context, col string, scope Scope, id string) (Record, error) {
	if r.down != nil && strings.HasPrefix(id, "file-extract-doc-") {
		r.reads.Add(1)
	}
	if r.reads.Load() > 0 && r.down != nil {
		if err := r.down(ctx); err != nil {
			return Record{}, err
		}
	}
	return r.fakeRepo.Get(ctx, col, scope, id)
}

func (r *brokenRepo) Transaction(ctx context.Context, fn func(context.Context, Tx) error) error {
	if ctx.Err() != nil {
		return ErrUnavailable
	}
	return r.fakeRepo.Transaction(ctx, fn)
}

func brokenClone(t *testing.T, repo *brokenRepo) (*fixture, SpaceJobView) {
	t.Helper()
	f, _ := spaceHistoryFixture(t)
	repo.fakeRepo, repo.col = f.repo, colObservations
	f.svc.Repo = repo
	job, err := f.svc.CloneSpace(testCtx, f.human, scopeA, SpaceCloneInput{Target: scopeB, Parts: []string{"data", colObservations}})
	if err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(2 * time.Minute); job.State == "queued" && time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		if job, err = f.svc.GetSpaceJob(testCtx, f.human, scopeA, job.ID); err != nil {
			t.Fatal(err)
		}
	}
	return f, job
}

func TestSpaceCloneThatCannotReadTheSourceWritesNothing(t *testing.T) {
	f, job := brokenClone(t, &brokenRepo{nth: 1, fail: func(context.Context) error { return ErrInvalid }})
	if job.State != "failed" || job.Error != ErrInvalid.Error() || len(scopeRecords(f, "memory_candidates", scopeB))+len(scopeRecords(f, colSpaceConfigs, scopeB)) != 0 {
		t.Fatalf("clone = %s %s, target holds %d", job.State, job.Error, len(scopeRecords(f, "memory_candidates", scopeB)))
	}
}

func TestSpaceCloneThatRunsOutOfTimeSaysHowFarItGot(t *testing.T) {
	defer func(d time.Duration) { spaceJobTimeout = d }(spaceJobTimeout)
	var job SpaceJobView
	written := 0
	// A slow computer may need more time than the first tries give to get as far as the held read.
	for spaceJobTimeout = 3 * time.Second; written < spaceImportChunk && spaceJobTimeout < 2*time.Minute; spaceJobTimeout *= 4 {
		var f *fixture
		f, job = brokenClone(t, &brokenRepo{nth: 2, fail: func(ctx context.Context) error { <-ctx.Done(); return ErrUnavailable }})
		written = len(scopeRecords(f, "memory_candidates", scopeB))
	}
	if job.State != "failed" || job.Report == nil || written != spaceImportChunk || job.Report.Imported != written {
		t.Fatalf("clone = %s %s %+v, target holds %d", job.State, job.Error, job.Report, written)
	}
}

// Documents and files are restored one by one; when the time is up or the store is gone in between, the import did not
// finish, and it must not say so.
func TestSpaceImportThatStopsAmongTheDocumentsHasFailed(t *testing.T) {
	defer func(d time.Duration) { spaceJobTimeout = d }(spaceJobTimeout)
	for name, down := range map[string]func(context.Context) error{
		"time":  func(ctx context.Context) error { <-ctx.Done(); return ErrUnavailable },
		"store": func(ctx context.Context) error { return ErrUnavailable },
	} {
		t.Run(name, func(t *testing.T) {
			f, _ := wikiFixture(t, extractAnswer(extractRuleClaim))
			extractUpload(t, f, "The first rule.", "The second rule.")
			bundle := exportBundle(t, f, scopeA, SpaceExportInput{Parts: []string{spaceSectionDocuments}})
			spaceJobTimeout = time.Second
			d := Decision{Allowed: true, PrincipalID: "human-1", Role: roleHuman, Scope: scopeB}
			m, _, err := parseSpaceBundle(bundle)
			if err != nil {
				t.Fatal(err)
			}
			f.svc.Repo = &brokenRepo{fakeRepo: f.repo, down: down}
			ctx, cancel := context.WithTimeout(testCtx, spaceJobTimeout)
			defer cancel()
			lines := func(yield func(spaceBundleLine) error) error {
				_, err := readSpaceBundle(strings.NewReader(bundle), yield)
				return err
			}
			if r, err := f.svc.runSpaceImport(ctx, &spaceImporter{s: f.svc, token: f.human, d: d, scope: scopeB, m: m}, lines); !errors.Is(err, ErrUnavailable) || r.Imported != 0 {
				t.Fatalf("import = %+v %v", r, err)
			}
		})
	}
}

func TestSpaceImportAsTemplateKeepsOnlySettingsAndDefinitions(t *testing.T) {
	f := newFixture(t)
	f.activeMemory("not part of a template", "x")
	notes := "shared setup"
	if _, err := f.svc.PutSpaceConfig(testCtx, f.human, scopeA, SpaceConfigInput{Notes: &notes}, true); err != nil {
		t.Fatal(err)
	}
	bundle := exportBundle(t, f, scopeA, SpaceExportInput{})
	job, err := f.svc.ImportSpace(testCtx, f.human, scopeB, SpaceImportInput{Bundle: bundle, AsTemplate: true})
	if err != nil {
		t.Fatal(err)
	}
	report := *waitSpaceJob(t, f, scopeB, job.ID).Report
	if report.Config != "applied" || bundleSkips(report)[colMemories+":template_only"] != 1 || len(scopeRecords(f, "memory_candidates", scopeB)) != 0 {
		t.Fatalf("template report = %+v", report)
	}
	if _, err = f.svc.ImportSpace(testCtx, f.human, scopeB, SpaceImportInput{Bundle: bundle, AsTemplate: true}); !errors.Is(err, ErrConflict) {
		t.Fatalf("second template err = %v", err)
	}
}

func TestSpaceStreamHTTPRoutes(t *testing.T) {
	f, _ := spaceHistoryFixture(t)
	bundle := exportBundle(t, f, scopeA, SpaceExportInput{})
	var req *http.Request
	var w *httptest.ResponseRecorder
	// The bundle itself as the body: by its content type, or by raw=true from a client that cannot set one.
	for query, contentType := range map[string]string{"import_as=candidate": "application/x-ndjson", "import_as=candidate&raw=true": "application/json"} {
		req = httptest.NewRequest("POST", "/v1/spaces/ws-a/proj-b/import?"+query, strings.NewReader(bundle))
		req.Header.Set("Authorization", "Bearer "+f.human)
		req.Header.Set("Content-Type", contentType)
		w = httptest.NewRecorder()
		Handler(f.svc).ServeHTTP(w, req)
		var job SpaceJobView
		if w.Code != 202 || json.Unmarshal(w.Body.Bytes(), &job) != nil || job.Kind != spaceJobImport {
			t.Fatalf("%s import as %s = %d %s", query, contentType, w.Code, w.Body.String())
		}
		waitSpaceJob(t, f, scopeB, job.ID)
	}
	exp, err := f.svc.ExportSpace(testCtx, f.human, scopeA, SpaceExportInput{})
	if err != nil {
		t.Fatal(err)
	}
	waitSpaceJob(t, f, scopeA, exp.ID)
	req = httptest.NewRequest("GET", "/v1/spaces/exports/"+exp.ID+"/download?workspace_id=ws-a&project_id=proj-a", nil)
	req.Header.Set("Authorization", "Bearer "+f.human)
	w = httptest.NewRecorder()
	Handler(f.svc).ServeHTTP(w, req)
	if w.Code != 200 || w.Header().Get("Content-Type") != "application/x-ndjson" || !strings.Contains(w.Body.String(), `"end":`) {
		t.Fatalf("download = %d %s", w.Code, w.Body.String())
	}
}

// reflectTraces leaves out the embed traces the import's own capture writes.
func reflectTraces(f *fixture, scope Scope) []Record {
	out := []Record{}
	for _, r := range scopeRecords(f, colLLMRequests, scope) {
		if r.LLMRequest != nil && r.LLMRequest.Operation == "reflect" {
			out = append(out, r)
		}
	}
	return out
}

func TestRepairSpacePreviewsThenStalesOrphansAndClearsLegacyBundles(t *testing.T) {
	f, llm, ms := obsFixture(t)
	llm.answers = []string{obsAnswer(t, obsDraft("Staging deploys need the staging flag.", ms[0].ID, ms[1].ID, ms[2].ID))}
	out, err := f.consolidate(f.human, false)
	if err != nil || len(out.Proposed) != 1 {
		t.Fatal(err)
	}
	// A source erased behind the cascade's back (an older release) leaves an orphan.
	gone, _ := f.repo.Get(testCtx, colMemories, scopeA, ms[0].ID)
	gone.ContentErased = true
	legacy := Record{ID: "spj_old", Scope: scopeA, Kind: spaceJobExport, Status: JobStatusDone, Revision: 1, CreatedAt: time.Now(), UpdatedAt: time.Now(),
		SpaceJob: &SpaceJob{Kind: spaceJobExport, State: "done", Bundle: "old bundle text"}}
	if err = f.repo.Replace(testCtx, colMemories, gone, gone.Revision); err != nil {
		t.Fatal(err)
	}
	if err = f.repo.Insert(testCtx, colJobs, legacy); err != nil {
		t.Fatal(err)
	}
	preview, err := f.svc.RepairSpace(testCtx, scopeA, false)
	obs, _ := f.repo.Get(testCtx, colObservations, scopeA, out.Proposed[0].ID)
	job, _ := f.repo.Get(testCtx, colJobs, scopeA, legacy.ID)
	if err != nil || preview.StaleObservations != 1 || preview.LegacyBundles != 1 || obs.Status != obsProposed || job.SpaceJob.Bundle == "" {
		t.Fatalf("preview %+v %v changed something: %s %q", preview, err, obs.Status, job.SpaceJob.Bundle)
	}
	done, err := f.svc.RepairSpace(testCtx, scopeA, true)
	obs, _ = f.repo.Get(testCtx, colObservations, scopeA, out.Proposed[0].ID)
	job, _ = f.repo.Get(testCtx, colJobs, scopeA, legacy.ID)
	if err != nil || done.StaleObservations != 1 || obs.Status != obsStale || job.SpaceJob.Bundle != "" {
		t.Fatalf("execute %+v %v: %s %q", done, err, obs.Status, job.SpaceJob.Bundle)
	}
	if again, _ := f.svc.RepairSpace(testCtx, scopeA, false); again.StaleObservations != 0 || again.LegacyBundles != 0 {
		t.Fatalf("repair not idempotent: %+v", again)
	}
	if _, err = f.svc.RepairSpace(testCtx, Scope{WorkspaceID: "ws-a"}, false); !errors.Is(err, ErrInvalid) {
		t.Fatalf("bad scope err = %v", err)
	}
}
