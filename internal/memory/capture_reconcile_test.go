package memory

import (
	"context"
	"math"
	"slices"
	"strings"
	"testing"
	"time"
)

func reconcileClaim(text string) CaptureClaim {
	return CaptureClaim{Subject: "memory", Text: text, Kind: "decision", Basis: "inferred"}
}

// reconcileCapture captures one inferred claim as the agent, with reconcile mode (empty: the server default).
func (f *fixture) reconcileCapture(event, text, mode string) CaptureItem {
	f.t.Helper()
	in := captureInput(scopeA, event, reconcileClaim(text))
	in.Reconcile = mode
	return f.capture(f.agent, in)[0]
}

// agentMemory is an active memory an agent wrote and a person approved: the reconcile may retire it.
func (f *fixture) agentMemory(t *testing.T, text string) Record {
	t.Helper()
	cand := f.create(f.agent, "memory_candidates", candidateInput(CreateInput{Scope: scopeA, Text: text, Keywords: []string{"deploy"}, Sources: refs(f.source()), Generator: &Generator{Model: "m", PromptVersion: "v1", PipelineVersion: "v1"}}))
	m, err := f.svc.ReviewCandidate(testCtx, f.human, cand.ID, CandidateReviewInput{Scope: scopeA, ExpectedRevision: cand.Revision, Action: "approve"})
	if err != nil || m.Status != statusActive || m.CreatedByType != roleAgent {
		t.Fatal("agent memory", m.Status, m.CreatedByType, err)
	}
	return m
}

// reconcileModel serves the dream model with a fixed verdict (ids picked by text from the prompt).
func reconcileModel(t *testing.T, f *fixture, action string, confidence float64, targets ...string) {
	t.Helper()
	f.auth.actors[f.agent] = actor("agent-1", roleAgent, true, append(slices.Clone(allVerbs), "generate")...)
	dreamModelServer(t, f, func(system, user string) string {
		if !strings.Contains(system, "long-term memory consistent") {
			return ""
		}
		ids := idsOf(user, targets...)
		if len(targets) > 0 && len(ids) == 0 {
			ids = targets // an id the prompt never offered
		}
		return structuredText(map[string]any{"action": action, "target_ids": ids, "confidence": confidence})
	})
}

func (f *fixture) syncRuns(t *testing.T) []DreamRunItem {
	t.Helper()
	page, err := f.svc.ListDreamRuns(testCtx, f.human, scopeA, 50)
	if err != nil {
		t.Fatal(err)
	}
	out := []DreamRunItem{}
	for _, item := range page.Items {
		if item.Run.Trigger == reconcileSync {
			out = append(out, item)
		}
	}
	return out
}

func (f *fixture) auditKinds(id string) []string {
	out := []string{}
	for _, r := range f.repo.store["audit_events"] {
		if r.Target != nil && r.Target.ID == id {
			out = append(out, r.Kind)
		}
	}
	return out
}

func TestReconcileDefaultStaysAsync(t *testing.T) {
	f := newFixture(t)
	old := f.agentMemory(t, "The deploy window is 9am")
	item := f.reconcileCapture("async-default", "The deploy window is 9am", "")
	if item.Reconcile != nil || item.Status != "candidate" || item.Reason != "review_required" {
		t.Fatalf("default capture changed: %+v", item)
	}
	if got := f.get(f.human, colMemories, scopeA, old.ID).Status; got != statusActive {
		t.Fatal("the memory moved without a reconcile", got)
	}
	// The option overrides the server default both ways.
	t.Setenv("MEMORY_RECONCILE", "sync")
	if item = f.reconcileCapture("async-asked", "The deploy window is 9am!", reconcileAsync); item.Reconcile != nil || item.Status != "candidate" {
		t.Fatalf("async request reconciled: %+v", item)
	}
	if item = f.reconcileCapture("sync-default", "The deploy window, is 9am", ""); item.Reconcile == nil || item.Reconcile.Action != reconcileNoop {
		t.Fatalf("MEMORY_RECONCILE=sync ignored: %+v", item)
	}
	in := captureInput(scopeA, "bad-mode", reconcileClaim("x"))
	in.Reconcile = "later"
	if _, err := f.svc.Capture(testCtx, f.agent, in); err == nil {
		t.Fatal("an unknown reconcile mode was accepted")
	}
}

func TestReconcileWithoutModelDropsOnlyDuplicates(t *testing.T) {
	f := newFixture(t)
	old := f.agentMemory(t, "The deploy window is 9am")
	item := f.reconcileCapture("dup", "the deploy window is 9AM.", reconcileSync)
	if item.Status != "merged" || item.MemoryID != old.ID || item.Reconcile.Action != reconcileNoop || !slices.Equal(item.Reconcile.TargetIDs, []string{old.ID}) || item.Reconcile.Reason != "duplicate" {
		t.Fatalf("duplicate not dropped: %+v %+v", item, item.Reconcile)
	}
	if got := f.get(f.human, "memory_candidates", scopeA, item.CandidateID).Status; got != "rejected" {
		t.Fatal("the duplicate candidate stays", got)
	}
	if !slices.Contains(f.auditKinds(item.CandidateID), "review:memory_candidates:reject") {
		t.Fatal("no audit of the rejection", f.auditKinds(item.CandidateID))
	}
	runs := f.syncRuns(t)
	if len(runs) != 1 || len(runs[0].Run.Changes) != 1 || runs[0].Run.Changes[0].Op != "reject" || runs[0].Run.Outcome != "ok" {
		t.Fatalf("no sync dream run logged: %+v", runs)
	}
	// A new statement is added; without a model nothing is ever invalidated.
	add := f.reconcileCapture("new", "The deploy window moved to 2pm", reconcileSync)
	if add.Status != "candidate" || add.Reconcile.Action != reconcileAdd || len(add.Reconcile.TargetIDs) != 0 || add.Reconcile.Reason != "no_duplicate" {
		t.Fatalf("no-model change not added: %+v %+v", add, add.Reconcile)
	}
	if got := f.get(f.human, colMemories, scopeA, old.ID).Status; got != statusActive {
		t.Fatal("no-model reconcile retired a memory", got)
	}
	unrelated := f.reconcileCapture("other", "Lunch is at noon", reconcileSync)
	if unrelated.Reconcile.Action != reconcileAdd || unrelated.Reconcile.Reason != "no_similar_memory" {
		t.Fatalf("unrelated claim: %+v", unrelated.Reconcile)
	}
	// A person undoes the write-time decision like any dream change.
	out, err := f.svc.UndoDream(testCtx, f.human, runs[0].ID, DreamUndoInput{Scope: scopeA})
	if err != nil || len(out.Undone) != 1 {
		t.Fatal("undo", out, err)
	}
}

// expectSuperseded checks the history links between the retired memory and the one that replaced it.
func (f *fixture) expectSuperseded(t *testing.T, oldID, nextID string) {
	t.Helper()
	next := f.get(f.human, colMemories, scopeA, nextID)
	was := f.get(f.human, colMemories, scopeA, oldID)
	linked := slices.ContainsFunc(next.Supersedes, func(r Ref) bool { return r.ID == oldID })
	if next.Status != statusActive || was.Status != "superseded" || was.SupersededBy == nil || was.SupersededBy.ID != nextID || !linked {
		t.Fatalf("lineage: new %s %v, old %s %v", next.Status, next.Supersedes, was.Status, was.SupersededBy)
	}
}

func TestReconcileModelUpdatesAndInvalidates(t *testing.T) {
	for _, action := range []string{reconcileUpdate, reconcileInvalidate} {
		t.Run(action, func(t *testing.T) {
			f := newFixture(t)
			old := f.agentMemory(t, "The deploy window is 9am")
			reconcileModel(t, f, action, 0.95, old.Text)
			item := f.reconcileCapture("change", "The deploy window moved to 2pm", reconcileSync)
			if item.Status != "accepted" || item.Reconcile.Action != action || !slices.Equal(item.Reconcile.TargetIDs, []string{old.ID}) || item.MemoryID != item.CandidateID {
				t.Fatalf("not applied: %+v %+v", item, item.Reconcile)
			}
			f.expectSuperseded(t, old.ID, item.MemoryID)
			if !slices.Contains(f.auditKinds(item.CandidateID), "review:memory_candidates:approve") {
				t.Fatal("no audit of the approval", f.auditKinds(item.CandidateID))
			}
			runs := f.syncRuns(t)
			if len(runs) != 1 || runs[0].Run.Changes[0].Op != "supersede" || runs[0].Run.Model != "dream-model" || runs[0].Run.ModelCalls != 1 {
				t.Fatalf("sync run: %+v", runs)
			}
			if _, err := f.svc.UndoDream(testCtx, f.human, runs[0].ID, DreamUndoInput{Scope: scopeA}); err != nil {
				t.Fatal(err)
			}
			if got := f.get(f.human, colMemories, scopeA, old.ID).Status; got != statusActive {
				t.Fatal("undo did not restore the old memory", got)
			}
		})
	}
}

// A correction the model applied is recalled where the memory it replaces was, like one a person approves.
func TestReconcileKeepsTheReachOfTheMemory(t *testing.T) {
	for name, tc := range map[string]struct{ first, second, want string }{
		"personal": {ReachPersonal, ReachPersonal, ReachPersonal},
		"mixed":    {ReachPersonal, ReachGeneral, ""}, // no reach is right for both
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			olds := []Record{f.agentMemory(t, "The deploy window is 9am"), f.agentMemory(t, "The deploy window opens at 9am sharp")}
			for i, reach := range []string{tc.first, tc.second} {
				olds[i] = f.editRecord(colMemories, olds[i].ID, func(r *Record) { r.Reach, r.ReachOrigin = reach, reachOriginHuman })
			}
			reconcileModel(t, f, reconcileUpdate, 0.95, olds[0].Text, olds[1].Text)
			in := captureInput(scopeA, "change", reconcileClaim("The deploy window moved to 2pm"))
			in.Reconcile = reconcileSync
			item := f.capture(f.agent, in)[0]
			if item.Status != "accepted" || len(item.Reconcile.TargetIDs) != 2 {
				t.Fatalf("not applied: %+v %+v", item, item.Reconcile)
			}
			for _, old := range olds {
				f.expectSuperseded(t, old.ID, item.MemoryID)
			}
			if got := f.get(f.human, colMemories, scopeA, item.MemoryID); got.Reach != tc.want || (got.ReachOrigin == reachOriginHuman) != (tc.want != "") {
				t.Fatalf("reach %q (%s), want %q", got.Reach, got.ReachOrigin, tc.want)
			}
		})
	}
}

func TestReconcileModelNoopAddAndBadAnswers(t *testing.T) {
	cases := []struct {
		name, action, want, reason string
		confidence                 float64
		target                     string
	}{
		{"noop", reconcileNoop, reconcileNoop, "model", 0.9, "The deploy window is 9am"},
		{"add", reconcileAdd, reconcileAdd, "model", 0.9, ""},
		{"unknown id", reconcileUpdate, reconcileAdd, "model_invalid", 0.95, "mem-not-offered"},
		{"unknown action", "MERGE", reconcileAdd, "model_invalid", 0.95, "The deploy window is 9am"},
		{"low confidence", reconcileUpdate, reconcileAdd, "low_confidence", 0.6, "The deploy window is 9am"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t)
			old := f.agentMemory(t, "The deploy window is 9am")
			targets := []string{}
			if c.target != "" {
				targets = append(targets, c.target)
			}
			reconcileModel(t, f, c.action, c.confidence, targets...)
			item := f.reconcileCapture("model", "The 9am deploy window is when deploys happen", reconcileSync)
			if item.Reconcile.Action != c.want || item.Reconcile.Reason != c.reason {
				t.Fatalf("got %+v, want %s %s", item.Reconcile, c.want, c.reason)
			}
			wantOld := statusActive
			if got := f.get(f.human, colMemories, scopeA, old.ID).Status; got != wantOld {
				t.Fatal("old memory", got)
			}
			if c.want == reconcileNoop && (item.Status != "merged" || item.MemoryID != old.ID) {
				t.Fatalf("noop: %+v", item)
			}
			if c.want == reconcileAdd && item.Status != "candidate" {
				t.Fatalf("add: %+v", item)
			}
		})
	}
}

func TestReconcileTimeoutFallsBackToAdd(t *testing.T) {
	f := newFixture(t)
	old := f.agentMemory(t, "The deploy window is 9am")
	t.Setenv("MEMORY_RECONCILE_TIMEOUT", "200ms")
	f.auth.actors[f.agent] = actor("agent-1", roleAgent, true, append(slices.Clone(allVerbs), "generate")...)
	dreamModelServer(t, f, func(string, string) string {
		time.Sleep(time.Second)
		return structuredText(map[string]any{"action": reconcileUpdate, "target_ids": []string{old.ID}, "confidence": 0.99})
	})
	started := time.Now()
	item := f.reconcileCapture("slow", "The deploy window moved to 2pm", reconcileSync)
	if item.Status != "candidate" || item.Reconcile.Action != reconcileAdd || item.Reconcile.Reason != "timeout" {
		t.Fatalf("timeout: %+v %+v", item, item.Reconcile)
	}
	if elapsed := time.Since(started); elapsed > 900*time.Millisecond {
		t.Fatal("the capture waited for the model", elapsed)
	}
	if got := f.get(f.human, colMemories, scopeA, old.ID).Status; got != statusActive {
		t.Fatal("old memory", got)
	}
	if len(f.syncRuns(t)) != 0 {
		t.Fatal("a fallback stored a dream run")
	}
}

// The remember tool lets an agent mark a claim as the user's own words (basis explicit_user, no
// memory context). That lowers the confidence a sync reconcile asks, but never lets the agent retire
// a memory a person wrote: the person must decide.
func TestReconcileAgentStatedClaimNeverRetiresAPersonsMemory(t *testing.T) {
	f := newFixture(t)
	written := f.activeMemory("The deploy window is 9am", "deploy")
	reconcileModel(t, f, reconcileInvalidate, 0.95, written.Text)
	claim := reconcileClaim("The deploy window moved to 2pm")
	claim.Basis = "explicit_user"
	in := captureInput(scopeA, "stated", claim)
	in.Reconcile = reconcileSync
	item := f.capture(f.agent, in)[0]
	if item.Status != "candidate" || item.Reconcile == nil || item.Reconcile.Action != reconcileAdd || item.Reconcile.Reason != "needs_person" {
		t.Fatalf("an agent's explicit_user claim retired a person's memory: %+v %+v", item, item.Reconcile)
	}
	if got := f.get(f.human, colMemories, scopeA, written.ID).Status; got != statusActive {
		t.Fatal("person's memory moved", got)
	}
}

func TestReconcileRespectsWhoMayRetire(t *testing.T) {
	f := newFixture(t)
	written := f.activeMemory("The deploy window is 9am", "deploy") // a person wrote and approved it
	reconcileModel(t, f, reconcileInvalidate, 0.95, written.Text)
	item := f.reconcileCapture("pinned", "The deploy window moved to 2pm", reconcileSync)
	if item.Status != "candidate" || item.Reconcile.Action != reconcileAdd || item.Reconcile.Reason != "needs_person" {
		t.Fatalf("agent retired a person's memory: %+v %+v", item, item.Reconcile)
	}
	if got := f.get(f.human, colMemories, scopeA, written.ID).Status; got != statusActive {
		t.Fatal("pinned memory moved", got)
	}
	proposals := 0
	for _, r := range f.repo.store[colMaintenance] {
		if r.Maintenance != nil && r.Maintenance.Type == invalidationType && r.Maintenance.Memory != nil && r.Maintenance.Memory.ID == written.ID && r.Maintenance.Reason == "incorrect" {
			proposals++
		}
	}
	if proposals != 1 {
		t.Fatal("no invalidation proposal left for a person", proposals)
	}

	// With MEMORY_DREAM=manual every change waits for a person, the reconcile's too.
	g := newFixture(t)
	old := g.agentMemory(t, "The deploy window is 9am")
	t.Setenv("MEMORY_DREAM", "manual")
	item = g.reconcileCapture("manual", "the deploy window is 9am", reconcileSync)
	if item.Status != "candidate" || item.Reconcile.Action != reconcileAdd || item.Reconcile.Reason != "not_permitted" {
		t.Fatalf("manual mode: %+v %+v", item, item.Reconcile)
	}
	if got := g.get(g.human, colMemories, scopeA, old.ID).Status; got != statusActive {
		t.Fatal(got)
	}
}

// A person's own capture may still retire a memory a person wrote: the dream's guard on a person's
// memory (retireRefusal) leaves the reconcile to its own refusal, which knows a person asked.
func TestReconcileByAPersonRetiresAPersonsMemory(t *testing.T) {
	f := newFixture(t)
	written := f.activeMemory("The deploy window is 9am", "deploy")
	reconcileModel(t, f, reconcileInvalidate, 0.95, written.Text)
	f.auth.actors[f.human] = actor("human-1", roleHuman, true, append(slices.Clone(allVerbs), "generate")...)
	in := captureInput(scopeA, "person", reconcileClaim("The deploy window moved to 2pm"))
	in.Reconcile = reconcileSync
	item := f.capture(f.human, in)[0]
	if item.Reconcile == nil || item.Reconcile.Action != reconcileInvalidate {
		t.Fatalf("a person's reconcile was refused: %+v %+v", item, item.Reconcile)
	}
	if got := f.get(f.human, colMemories, scopeA, written.ID).Status; got != "superseded" {
		t.Fatal("the person's own change did not retire the memory", got)
	}
}

func TestReconcileVerdictValidation(t *testing.T) {
	offered := map[string]bool{"a": true, "b": true}
	for _, c := range []struct {
		v    reconcileVerdict
		want bool
	}{
		{reconcileVerdict{Action: reconcileAdd, TargetIDs: nil, Confidence: 0.5}, true},
		{reconcileVerdict{Action: reconcileAdd, TargetIDs: []string{"a"}}, false},
		{reconcileVerdict{Action: reconcileNoop, TargetIDs: []string{"a"}}, true},
		{reconcileVerdict{Action: reconcileNoop, TargetIDs: []string{"a", "b"}}, false},
		{reconcileVerdict{Action: reconcileUpdate, TargetIDs: []string{"a", "b"}, Confidence: 1}, true},
		{reconcileVerdict{Action: reconcileUpdate, TargetIDs: []string{"a", "a"}}, false},
		{reconcileVerdict{Action: reconcileInvalidate, TargetIDs: []string{}}, false},
		{reconcileVerdict{Action: reconcileInvalidate, TargetIDs: []string{"c"}}, false},
		{reconcileVerdict{Action: reconcileUpdate, TargetIDs: []string{"a"}, Confidence: 1.5}, false},
		{reconcileVerdict{Action: "update", TargetIDs: []string{"a"}}, false},
	} {
		if got := validReconcileVerdict(c.v, offered); got != c.want {
			t.Errorf("%+v = %v, want %v", c.v, got, c.want)
		}
	}
}

func TestReconcileStopsAtTheRequestBudget(t *testing.T) {
	f := newFixture(t)
	f.agentMemory(t, "The deploy window is 9am")
	f.svc.CaptureGateBudget = time.Nanosecond // spent before the first claim is reconciled
	item := f.reconcileCapture("budget", "The deploy window is 9am", reconcileSync)
	if item.Status != "candidate" || item.Reconcile.Action != reconcileAdd || item.Reconcile.Reason != "timeout" {
		t.Fatalf("request budget ignored: %+v %+v", item, item.Reconcile)
	}
}

// promptedEmbedder places each text at an angle and turns a question by one radian, like a model that
// reads questions with a prompt of their own.
type promptedEmbedder struct {
	*fakeEmbedder
	angle map[string]float64
}

func (e *promptedEmbedder) Embed(ctx context.Context, texts []string, inputType string) ([]Embedding, error) {
	out, err := e.fakeEmbedder.Embed(ctx, texts, inputType)
	for i := range out {
		at := e.angle[strings.TrimSpace(texts[i])]
		if inputType == embedInputQuery {
			at--
		}
		out[i].Vector = make([]float64, e.dim)
		out[i].Vector[0], out[i].Vector[1] = math.Cos(at), math.Sin(at)
	}
	return out, err
}

// A claim that changes a memory reaches the model: both are compared as documents, at the limit of the model
// that embedded them.
func TestReconcileComparesClaimAndMemoryAsDocuments(t *testing.T) {
	const claim = "The deploy window moved to 2pm"
	for _, tc := range []struct{ name, space, similarity, action, reason string }{
		{"default model", "ollama:" + OllamaDefaultModel + ":1024d:test", "", reconcileUpdate, ""},
		{"another model", "other:model:1024d", "", reconcileAdd, "no_similar_memory"},
		{"the setting wins", "ollama:" + OllamaDefaultModel + ":1024d:test", "0.72", reconcileAdd, "no_similar_memory"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("MEMORY_RECONCILE_SIMILARITY", tc.similarity)
			f := newFixture(t)
			f.emb.space = tc.space
			old, other := f.agentMemory(t, "The deploy window is 9am"), f.agentMemory(t, "The deploy window has a checklist")
			// 0.8 radians are a similarity of 0.70 and 1.1 of 0.45; as a question the claim is at -0.23 or less from both.
			f.svc.Embedder = &promptedEmbedder{f.emb, map[string]float64{claim: 0, old.Text: 0.8, other.Text: 1.1}}
			f.embedAll()
			f.auth.actors[f.agent] = actor("agent-1", roleAgent, true, append(slices.Clone(allVerbs), "generate")...)
			offered := ""
			dreamModelServer(t, f, func(system, user string) string {
				if !strings.Contains(system, "long-term memory consistent") {
					return ""
				}
				offered = user
				return structuredText(map[string]any{"action": reconcileUpdate, "target_ids": idsOf(user, old.Text), "confidence": 0.95})
			})
			item := f.reconcileCapture("change", claim, reconcileSync)
			if item.Reconcile.Action != tc.action || tc.reason != "" && item.Reconcile.Reason != tc.reason {
				t.Fatalf("got %+v", item.Reconcile)
			}
			if tc.action == reconcileAdd {
				return
			}
			f.expectSuperseded(t, old.ID, item.MemoryID)
			if strings.Contains(offered, other.Text) {
				t.Fatal("a memory below the limit was offered to the model")
			}
		})
	}
}

// Without a document vector of the claim the model is not asked: it is added like after any search failure. The
// same words need no vector to count as a duplicate.
func TestReconcileAddsWhenTheClaimCannotBeEmbedded(t *testing.T) {
	f := newFixture(t)
	old := f.agentMemory(t, "The deploy window is 9am")
	f.embedAll()
	reconcileModel(t, f, reconcileUpdate, 0.95, old.Text)
	f.emb.onEmbed = func() {
		f.emb.mu.Lock()
		defer f.emb.mu.Unlock()
		if last := f.emb.calls[len(f.emb.calls)-1]; strings.HasPrefix(last, embedInputQuery+":") {
			f.emb.err = ErrUnavailable // the search went through, the next call does not
		}
	}
	item := f.reconcileCapture("change", "The deploy window moved to 2pm", reconcileSync)
	if item.Status != "candidate" || item.Reconcile.Action != reconcileAdd || item.Reconcile.Reason != "search_unavailable" {
		t.Fatalf("got %+v %+v", item, item.Reconcile)
	}
	f.emb.err = nil
	if item = f.reconcileCapture("same", old.Text, reconcileSync); item.Reconcile.Action != reconcileNoop || item.MemoryID != old.ID {
		t.Fatalf("the same words: %+v %+v", item, item.Reconcile)
	}
}
