package memory

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type skillReadCounter struct {
	*fakeRepo
	reads int
}

func (r *skillReadCounter) Get(ctx context.Context, col string, scope Scope, id string) (Record, error) {
	if col == colSkills {
		r.reads++
	}
	return r.fakeRepo.Get(ctx, col, scope, id)
}

// The app asks for the queue every few seconds, so the reads do not grow with the number of skills in it. A version
// whose skill is gone is still listed, as one that can no longer be applied.
func TestSkillDraftsReadTheirSkillsTogether(t *testing.T) {
	c := canarySkillFixture(t)
	repo := &skillReadCounter{fakeRepo: c.f.repo}
	c.f.svc.Repo = repo
	gone := c.proposed.Record
	gone.ID, gone.SkillID = "gone-v1", "gone"
	if err := c.f.repo.Insert(testCtx, colSkillVersions, gone); err != nil {
		t.Fatal(err)
	}
	drafts, err := c.f.svc.ListSkillDrafts(testCtx, c.f.human, scopeA)
	if err != nil || len(drafts.Items) != 2 {
		t.Fatal(drafts, err)
	}
	for _, d := range drafts.Items {
		if d.Stale != (d.SkillID == "gone") {
			t.Fatalf("%+v", d)
		}
	}
	if repo.reads != 0 {
		t.Fatal("skills read one by one:", repo.reads)
	}
}

// The review queue lists the candidate versions waiting for a person and then the live canary,
// to people only.
func TestSkillReviewQueueListsDraftsAndLiveCanaries(t *testing.T) {
	c := canarySkillFixture(t)
	f := c.f
	drafts, err := f.svc.ListSkillDrafts(testCtx, f.human, scopeA)
	if err != nil || len(drafts.Items) != 1 || drafts.Items[0].ID != c.proposed.Record.ID || drafts.Items[0].SkillID != c.skillID || drafts.Authority != AuthorityDataOnly {
		t.Fatalf("drafts = %+v, %v", drafts, err)
	}
	none, err := f.svc.ListSkillCanaries(testCtx, f.human, scopeA)
	if err != nil || len(none.Items) != 0 {
		t.Fatalf("canaries before one started = %+v, %v", none, err)
	}
	c.approve(t)
	if after, err := f.svc.ListSkillDrafts(testCtx, f.human, scopeA); err != nil || len(after.Items) != 0 {
		t.Fatalf("an approved version is still a draft: %+v, %v", after, err)
	}
	trial := c.startCanary(t, "queue-canary", 25)
	live, err := f.svc.ListSkillCanaries(testCtx, f.human, scopeA)
	if err != nil || len(live.Items) != 1 {
		t.Fatalf("canaries = %+v, %v", live, err)
	}
	got := live.Items[0]
	if got.SkillID != c.skillID || got.TrialID != trial.ID || got.TrafficWeight != 25 || got.Runtime != "codex" || got.Candidate.ID != c.approved.ID || got.EndsAt.IsZero() {
		t.Fatalf("canary = %+v", got)
	}
	for _, read := range []func() error{
		func() error { _, e := f.svc.ListSkillCanaries(testCtx, f.agent, scopeA); return e },
		func() error { _, e := f.svc.ListSkillDrafts(testCtx, f.agent, scopeA); return e },
	} {
		if err := read(); !errors.Is(err, ErrDenied) {
			t.Fatal("an agent read the review queue", err)
		}
	}
	if _, err := f.svc.ListSkillDrafts(testCtx, f.human, Scope{}); !errors.Is(err, ErrInvalid) {
		t.Fatal("no scope", err)
	}
	mux := http.NewServeMux()
	skillReviewQueueRoutes(mux, f.svc)
	for _, path := range []string{"/v1/skill-canaries", "/v1/skill-drafts"} {
		req := httptest.NewRequest(http.MethodGet, path+"?workspace_id="+scopeA.WorkspaceID+"&project_id="+scopeA.ProjectID, nil)
		req.Header.Set("Authorization", "Bearer "+f.human)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"items"`) {
			t.Fatalf("%s = %d %s", path, rec.Code, rec.Body.String())
		}
	}
}

// A draft names its skill, and says when the skill has moved on without it: nobody can apply that one any more.
func TestSkillDraftsSayWhichCanNoLongerBeApplied(t *testing.T) {
	f := newFixture(t)
	_, second := skillWithCandidate(t, f, "echo two\n")
	third := importChecked(t, f, "helper", checkedSkillText+"Then stop.\n", "echo three\n", nil).Record
	stale := func(want map[string]bool) {
		t.Helper()
		drafts, err := f.svc.ListSkillDrafts(testCtx, f.human, scopeA)
		if err != nil || len(drafts.Items) != len(want) {
			t.Fatalf("drafts = %+v, %v", drafts, err)
		}
		for _, item := range drafts.Items {
			if expected, known := want[item.ID]; !known || item.Stale != expected || item.Name == "" || item.SourcePath == "" {
				t.Errorf("draft %+v, want stale %v", item, expected)
			}
		}
	}
	stale(map[string]bool{second.ID: false, third.ID: false})
	evaluation, err := confirmCheck(t, f, f.human, third.ID, false)
	if err != nil {
		t.Fatal(err)
	}
	f.transition(f.human, colSkillVersions, third.ID, ChangeInput{Scope: scopeA, ExpectedRevision: third.Revision, Status: "approved", ValidationID: evaluation.ID})
	f.apply(f.human, "helper", ChangeInput{Scope: scopeA, ExpectedRevision: f.get(f.human, colSkills, scopeA, "helper").Revision, VersionID: third.ID}, false)
	stale(map[string]bool{second.ID: true})
	fourth := importChecked(t, f, "helper", checkedSkillText+"Then go on.\n", "echo four\n", nil).Record
	stale(map[string]bool{second.ID: true, fourth.ID: false})
	if _, err = f.svc.SetSkillAvailability(testCtx, f.human, "helper", SkillAvailabilityInput{Scope: scopeA, ExpectedRevision: f.get(f.human, colSkills, scopeA, "helper").Revision, Status: skillStatusDeprecated}); err != nil {
		t.Fatal(err)
	}
	stale(map[string]bool{second.ID: true, fourth.ID: true})
}
