package memory

import (
	"slices"
	"testing"
	"time"
)

// correctedMemory approves claim, applies set to the memory it became, captures fix as its correction (at the
// given time) and approves that with replace_old, as the app's edit does.
func correctedMemory(t *testing.T, f *fixture, claim, fix CaptureClaim, set func(*Record), review func(*CandidateReviewInput)) (Record, Record) {
	t.Helper()
	old := b1Approve(t, f, b1Candidate(t, f, "carry-old", claim).ID)
	if set != nil {
		set(&old)
		f.repo.store[colMemories][recKey(scopeA, old.ID)] = old
	}
	fix.Supersedes = &Ref{Collection: colMemories, ID: old.ID, Revision: old.Revision}
	in := captureInput(scopeA, "carry-fix", fix)
	in.Generator = &Generator{Model: "user", PromptVersion: "desktop-v1", PipelineVersion: "arkism-desktop"}
	in.Event.Type = "user_corrected_fact"
	items := f.capture(f.human, in)
	if len(items) != 1 || items[0].CandidateID == "" {
		t.Fatalf("want one candidate, got %+v", items)
	}
	c := f.get(f.human, "memory_candidates", scopeA, items[0].CandidateID)
	rel := f.get(f.human, colMemoryRelations, scopeA, c.ConflictID)
	held := f.get(f.human, colMemories, scopeA, old.ID)
	decision := CandidateReviewInput{Scope: scopeA, ExpectedRevision: c.Revision, Action: "approve", OperationID: "carry-review",
		Conflict: &CandidateReviewConflict{ID: rel.ID, ExpectedRevision: rel.Revision, Memory: Ref{Collection: colMemories, ID: held.ID, Revision: held.Revision}, Resolution: "replace_old", Reason: "person agrees"}}
	if review != nil {
		review(&decision)
	}
	next, err := f.svc.ReviewCandidate(testCtx, f.human, c.ID, decision)
	if err != nil {
		t.Fatal(err)
	}
	return old, next
}

func carryClaim(text string) CaptureClaim {
	return CaptureClaim{Subject: "payments", Text: text, Kind: "decision", Basis: "explicit_user", Reason: "said so"}
}

// A project-only memory with labels, dates and entities keeps all of them when a person corrects its text.
func TestCorrectionKeepsWhatWasSetOnTheMemory(t *testing.T) {
	f := newFixture(t)
	ends, due := time.Now().Add(48*time.Hour).UTC().Truncate(time.Millisecond), time.Now().Add(24*time.Hour).UTC().Truncate(time.Millisecond)
	claim := carryClaim("결제 서버 별명은 노란 고래다")
	claim.Tags, claim.Metadata, claim.Repo = []string{"hotel reservation", "배포"}, map[string]string{"team": "pay"}, "acme/shop"
	claim.OccurredFrom, claim.Entities = "2026-01-05", []EntityInput{{Name: "Redis", Type: "technology"}}
	claim.MemoryContext = &MemoryContext{Domains: []string{"work"}, Applicability: "staging only", EvidenceKind: "inference", SemanticKind: "fact"}
	old, next := correctedMemory(t, f, claim, carryClaim("결제 서버 별명은 파란 고래다"), func(r *Record) {
		r.Reach, r.ReachProject, r.ReachOrigin = ReachProject, "acme/shop", reachOriginHuman
		r.Tags = append(slices.Clone(r.Tags), "review:instruction_like", "audience:new")
		r.ExpiresAt, r.ReviewDueAt, r.Sensitivity = &ends, &due, "restricted"
	}, nil)
	if next.Text != "결제 서버 별명은 파란 고래다" || next.Reach != ReachProject || next.ReachProject != "acme/shop" || next.ReachOrigin != reachOriginHuman || next.Sensitivity != "restricted" {
		t.Fatal("limits lost", next.Text, next.Reach, next.ReachProject, next.Sensitivity)
	}
	for _, tag := range []string{"hotel reservation", "배포", "meta:team=pay", "repo:acme/shop", "audience:new"} {
		if !slices.Contains(next.Tags, tag) {
			t.Error("tag lost", tag, next.Tags)
		}
	}
	for _, tag := range []string{"review:instruction_like", "event_id:carry-old"} {
		if slices.Contains(next.Tags, tag) {
			t.Error("the old capture's own mark came along", tag)
		}
	}
	if next.ExpiresAt == nil || !next.ExpiresAt.Equal(ends) || next.ReviewDueAt == nil || !next.ReviewDueAt.Equal(due) || old.Occurred == nil || next.Occurred == nil || !next.Occurred.From.Equal(old.Occurred.From) {
		t.Fatal("dates lost", next.ExpiresAt, next.ReviewDueAt, next.Occurred)
	}
	if len(next.Entities) != 1 || next.Entities[0].Name != "Redis" {
		t.Fatal("entity lost", next.Entities)
	}
	if c := next.MemoryContext; c == nil || c.Applicability != "staging only" || c.EvidenceKind != "user_statement" || !validMemoryContext(c, time.Now()) {
		t.Fatal("the condition it applies under is lost", c)
	}
	recalled := func(project string) bool {
		out := f.search(f.agent, SearchInput{Scope: scopeA, Query: "결제 서버 별명은 파란 고래다", SearchCriteria: SearchCriteria{ProjectKey: project}})
		return slices.ContainsFunc(out.Items, func(h Hit) bool { return h.ID == next.ID })
	}
	if recalled("other/repo") || recalled("") || !recalled("acme/shop") {
		t.Fatal("a corrected project memory must be recalled in its own project only")
	}
}

// What the correction or the reviewer states wins over the old memory.
func TestCorrectionsOwnStatementsWin(t *testing.T) {
	f := newFixture(t)
	claim := carryClaim("Redis를 2026-01-05에 껐다")
	claim.Metadata, claim.Repo, claim.OccurredFrom, claim.Entities = map[string]string{"team": "pay"}, "acme/shop", "2026-01-05", []EntityInput{{Name: "Redis"}, {Name: "Cache team"}}
	fix := carryClaim("Valkey를 2026-01-07에 껐다")
	fix.Metadata, fix.Repo, fix.OccurredFrom = map[string]string{"team": "core"}, "acme/web", "2026-01-07"
	past := time.Now().Add(-time.Hour)
	old, next := correctedMemory(t, f, claim, fix, func(r *Record) {
		r.Reach, r.ReachProject, r.ReviewDueAt = ReachProject, "acme/shop", &past
	}, func(in *CandidateReviewInput) { in.Reach = ReachGeneral })
	if next.Reach != ReachGeneral || next.ReachProject != "" {
		t.Fatal("the reviewer's reach was replaced", next.Reach, next.ReachProject)
	}
	if !slices.Contains(next.Tags, "meta:team=core") || slices.Contains(next.Tags, "meta:team=pay") || !slices.Contains(next.Tags, "repo:acme/web") || slices.Contains(next.Tags, "repo:acme/shop") {
		t.Fatal("two values for one label", next.Tags)
	}
	if next.Occurred == nil || next.Occurred.From.Equal(old.Occurred.From) {
		t.Fatal("the corrected date was replaced", next.Occurred)
	}
	if len(next.Entities) != 1 || next.Entities[0].Name != "Cache team" {
		t.Fatal("want the entity the correction did not take out", next.Entities)
	}
	if next.ReviewDueAt != nil {
		t.Fatal("a review date that has passed came along")
	}
	f = newFixture(t)
	if _, next = correctedMemory(t, f, claim, carryClaim("Redis를 껐다"), nil, func(in *CandidateReviewInput) { in.Occurred = &RecallTimeWindow{} }); next.Occurred != nil {
		t.Fatal("the reviewer cleared the date", next.Occurred)
	}
}

// "어제" in a text retyped later is still the day before the old event; a new date word is read anew.
func TestRetypedTextKeepsItsEventDate(t *testing.T) {
	for _, c := range []struct {
		text string
		same bool
	}{{"어제 결제 서버를 새 랙으로 옮겼다", true}, {"그저께 결제 서버를 옮겼다", false}} {
		f := newFixture(t)
		event := RecallTimeWindow{From: time.Date(2026, 1, 4, 0, 0, 0, 0, time.UTC), To: time.Date(2026, 1, 5, 0, 0, 0, 0, time.UTC), Phrase: "어제"}
		_, next := correctedMemory(t, f, carryClaim("어제 결제 서버를 옮겼다"), carryClaim(c.text), func(r *Record) { r.Occurred = &event }, nil)
		if next.Occurred == nil || next.Occurred.From.Equal(event.From) != c.same {
			t.Error(c.text, next.Occurred)
		}
	}
}

// The direct replacement with new text keeps them too; what the person names in the request wins.
func TestSupersedeWithNewTextKeepsWhatWasSet(t *testing.T) {
	f := newFixture(t)
	src := f.source()
	old := f.activeMemory("old project decision")
	ended := time.Now().Add(-time.Minute)
	old.Reach, old.ReachProject, old.Tags, old.Sensitivity, old.ExpiresAt = ReachProject, "acme/shop", []string{"release", "repo:acme/shop"}, "restricted", &ended
	f.repo.store[colMemories][recKey(scopeA, old.ID)] = old
	out, err := f.svc.Supersede(testCtx, f.human, old.ID, SupersedeInput{Scope: scopeA, ExpectedRevision: old.Revision, Reason: "updated", NewContent: "new project decision", Sources: refs(src), Tags: []string{"plan"}, Sensitivity: "private"})
	if err != nil {
		t.Fatal(err)
	}
	if n := out.New; n.Reach != ReachProject || n.ReachProject != "acme/shop" || !slices.Equal(n.Tags, []string{"plan", "repo:acme/shop"}) || n.Sensitivity != "private" || n.ExpiresAt != nil {
		t.Fatal(n.Reach, n.ReachProject, n.Tags, n.Sensitivity, n.ExpiresAt)
	}
}

func TestCarriedTagsStayWithinTheLimit(t *testing.T) {
	old := make([]string, tagsMax)
	for i := range old {
		old[i] = "tag" + string(rune('A'+i))
	}
	if got := carriedTags(old, []string{"event_id:x"}); len(got) != tagsMax || !validTags(got) {
		t.Fatal(len(got))
	}
}
