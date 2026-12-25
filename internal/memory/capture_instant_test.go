package memory

import (
	"errors"
	"testing"
	"time"
)

func (f *fixture) instantSpace(t *testing.T) {
	t.Helper()
	instant := activationInstant
	if _, err := f.svc.PutSpaceConfig(testCtx, f.human, scopeA, SpaceConfigInput{ExpectedRevision: -1, Activation: &instant}, false); err != nil {
		t.Fatal(err)
	}
}

func (f *fixture) instantRuns(t *testing.T) []DreamRunItem {
	t.Helper()
	page, err := f.svc.ListDreamRuns(testCtx, f.human, scopeA, 50)
	if err != nil {
		t.Fatal(err)
	}
	out := []DreamRunItem{}
	for _, item := range page.Items {
		if item.Run.Trigger == instantTrigger {
			out = append(out, item)
		}
	}
	return out
}

func (f *fixture) countStatus(col, status string) int {
	n := 0
	for _, r := range f.repo.store[col] {
		if r.Status == status {
			n++
		}
	}
	return n
}

func TestInstantActivationDefaultUnchanged(t *testing.T) {
	f := newFixture(t)
	view, err := f.svc.EffectiveSpaceConfig(testCtx, f.human, scopeA)
	if err != nil || view.Config.Activation != activationDream || view.Sources["activation"] != spaceSourceServer {
		t.Fatalf("default activation: %q %q %v", view.Config.Activation, view.Sources["activation"], err)
	}
	item := f.capture(f.agent, captureInput(scopeA, "default", explicit("I prefer dark mode in every editor")))[0]
	if item.Status != "candidate" || item.Reason != "review_required" || item.MemoryID != "" {
		t.Fatalf("default capture activated: %+v", item)
	}
	if runs := f.instantRuns(t); len(runs) != 0 {
		t.Fatalf("instant run without the setting: %+v", runs)
	}
	bad := "soon"
	if _, err := f.svc.PutSpaceConfig(testCtx, f.human, scopeA, SpaceConfigInput{ExpectedRevision: -1, Activation: &bad}, false); !errors.Is(err, ErrInvalid) {
		t.Fatal("an unknown activation was accepted", err)
	}
	// The server default follows MEMORY_ACTIVATION.
	t.Setenv("MEMORY_ACTIVATION", activationInstant)
	if item = f.capture(f.agent, captureInput(scopeA, "server-default", explicit("I prefer tabs over spaces")))[0]; item.Status != "accepted" || item.Reason != "instant_activation" {
		t.Fatalf("MEMORY_ACTIVATION=instant ignored: %+v", item)
	}
}

func TestInstantActivationActivatesAndUndoes(t *testing.T) {
	f := newFixture(t)
	f.instantSpace(t)
	item := f.capture(f.agent, captureInput(scopeA, "say", explicit("I prefer dark mode in every editor")))[0]
	if item.Status != "accepted" || item.Reason != "instant_activation" || item.MemoryID != item.CandidateID {
		t.Fatalf("not activated at capture: %+v", item)
	}
	m := f.get(f.human, colMemories, scopeA, item.MemoryID)
	if m.Status != statusActive {
		t.Fatal("memory not active", m.Status)
	}
	runs := f.instantRuns(t)
	if len(runs) != 1 || runs[0].ID != instantRunID(m.ID) || len(runs[0].Run.Changes) != 1 || runs[0].Run.Changes[0].Reason != instantReason || runs[0].Run.Changes[0].Op != "approve" {
		t.Fatalf("instant run: %+v", runs)
	}
	// Usable in the next turn: recall finds it right away.
	hits := f.search(f.agent, SearchInput{Scope: scopeA, Query: m.Text, Modes: []string{"exact", "fts", "vector"}, Limit: 5, MaxChars: 4000})
	if len(hits.Items) == 0 || hits.Items[0].ID != m.ID {
		t.Fatalf("the instant memory is not recalled: %+v", hits.Items)
	}
	// Undo inside the window withdraws it and puts the claim back in review.
	out, err := f.svc.UndoActivation(testCtx, f.human, m.ID, UndoActivationInput{Scope: scopeA})
	if err != nil || len(out.Undone) != 1 {
		t.Fatal("undo", out, err)
	}
	if got := f.get(f.human, colMemories, scopeA, m.ID).Status; got != "rejected" {
		t.Fatal("undone memory still", got)
	}
	if n := f.countStatus("memory_candidates", "candidate"); n != 1 {
		t.Fatal("the claim is not back in review", n)
	}
	// Saying it again finds the claim that waits, instead of storing a second one beside it.
	again := f.capture(f.agent, captureInput(scopeA, "say again", explicit(m.Text)))[0]
	if again.Status != "merged" || again.Reason != "duplicate_claim" || f.countStatus("memory_candidates", "candidate") != 1 || f.countStatus(colMemories, statusActive) != 0 {
		t.Fatalf("the same words made a second claim: %+v", again)
	}
	waiting := f.get(f.human, "memory_candidates", scopeA, again.CandidateID)
	if _, err = f.svc.ReviewCandidate(testCtx, f.human, waiting.ID, CandidateReviewInput{Scope: scopeA, ExpectedRevision: waiting.Revision, Action: "approve"}); err != nil {
		t.Fatal("approve the waiting claim", err)
	}
	third := f.capture(f.agent, captureInput(scopeA, "say a third time", explicit(m.Text)))[0]
	if third.Status != "merged" || third.CandidateID != waiting.ID || f.countStatus(colMemories, statusActive) != 1 {
		t.Fatalf("one fact, two memories: %+v", third)
	}
	// A memory that was not activated instantly has no activation to undo.
	if _, err = f.svc.UndoActivation(testCtx, f.human, "nope", UndoActivationInput{Scope: scopeA}); !errors.Is(err, ErrNotFound) {
		t.Fatal("undo of an unknown activation", err)
	}
	// An agent may not undo: like any dream undo, it is a person's call.
	if _, err = f.svc.UndoActivation(testCtx, f.agent, m.ID, UndoActivationInput{Scope: scopeA}); !errors.Is(err, ErrDenied) {
		t.Fatal("agent undo", err)
	}
}

func TestInstantActivationUndoWindowCloses(t *testing.T) {
	f := newFixture(t)
	f.instantSpace(t)
	t.Setenv("MEMORY_INSTANT_UNDO_WINDOW", "1h")
	item := f.capture(f.agent, captureInput(scopeA, "say", explicit("I prefer dark mode in every editor")))[0]
	if item.Status != "accepted" {
		t.Fatalf("not activated: %+v", item)
	}
	key := recKey(scopeA, instantRunID(item.MemoryID))
	run := f.repo.store[colJobs][key]
	run.DreamRun.StartedAt = time.Now().UTC().Add(-2 * time.Hour)
	f.repo.store[colJobs][key] = run
	if _, err := f.svc.UndoActivation(testCtx, f.human, item.MemoryID, UndoActivationInput{Scope: scopeA}); !errors.Is(err, ErrUndoWindowClosed) {
		t.Fatal("undo after the window", err)
	}
	if _, err := f.svc.UndoDream(testCtx, f.human, instantRunID(item.MemoryID), DreamUndoInput{Scope: scopeA}); !errors.Is(err, ErrUndoWindowClosed) {
		t.Fatal("dream undo after the window", err)
	}
	if code, status := errorResponse(ErrUndoWindowClosed); code != "undo_window_closed" || status != 409 {
		t.Fatal("http", code, status)
	}
	// It stays correctable through the normal paths: the memory is still active and can be forgotten.
	m := f.get(f.human, colMemories, scopeA, item.MemoryID)
	if m.Status != statusActive {
		t.Fatal("memory moved", m.Status)
	}
	if _, err := f.svc.Transition(testCtx, f.human, colMemories, m.ID, ChangeInput{Scope: scopeA, ExpectedRevision: m.Revision, Status: "rejected", ReasonCode: "wrong"}); err != nil {
		t.Fatal("forget after the window", err)
	}
}

func TestInstantActivationLeavesOthersToTheDream(t *testing.T) {
	f := newFixture(t)
	f.instantSpace(t)
	inferred := explicit("The user seems to prefer dark mode")
	inferred.Basis = "inferred"
	ruled := explicit("Always run the linter before a commit")
	ruled.Rule = "always"
	high := explicit("I prefer short answers")
	high.Risk = "high"
	cases := map[string]CaptureClaim{
		"sensitive": explicit("I am allergic to peanuts"),
		"private":   explicit("<private>my partner's name is Kim</private>"),
		"inferred":  inferred,
		"rule":      ruled,
		"risk":      high,
	}
	for name, c := range cases {
		item := f.capture(f.agent, captureInput(scopeA, "case-"+name, c))[0]
		if item.Status == "accepted" || item.MemoryID != "" {
			t.Fatalf("%s activated instantly: %+v", name, item)
		}
	}
	if runs := f.instantRuns(t); len(runs) != 0 {
		t.Fatalf("instant runs for refused claims: %+v", runs)
	}
}

func TestInstantRefusalReasons(t *testing.T) {
	base := Record{Status: "candidate", Kind: "user", Text: "I prefer dark mode", Tags: []string{"basis:explicit_user"}}
	if r := instantRefusal(base); r != "" {
		t.Fatal("eligible claim refused", r)
	}
	cases := map[string]func(*Record){
		"not_user_stated": func(r *Record) { r.Tags = []string{"basis:inferred"} },
		"sensitive":       func(r *Record) { r.Text = "my password is hunter22" },
		"kind":            func(r *Record) { r.Kind = "lesson" },
		"needs_review":    func(r *Record) { r.Tags = append(r.Tags, dreamUndoneTag) },
		"not_low_risk":    func(r *Record) { r.Classification = &CandidateClassification{Risk: "medium"} },
		"not_candidate":   func(r *Record) { r.ConflictID = "rel-1" },
	}
	for want, change := range cases {
		r := base
		r.Tags = append([]string{}, base.Tags...)
		change(&r)
		if got := instantRefusal(r); got != want {
			t.Errorf("%s: got %q", want, got)
		}
	}
}

func TestInstantRunsOutliveThePruning(t *testing.T) {
	now := time.Now().UTC()
	live := Record{DreamRun: &DreamRun{Trigger: instantTrigger, StartedAt: now.Add(-time.Hour)}}
	old := Record{DreamRun: &DreamRun{Trigger: instantTrigger, StartedAt: now.Add(-48 * time.Hour)}}
	dream := Record{DreamRun: &DreamRun{Trigger: "idle", StartedAt: now}}
	if !instantKept(live, now) || instantKept(old, now) || instantKept(dream, now) {
		t.Fatal("instant runs kept wrongly")
	}
}
