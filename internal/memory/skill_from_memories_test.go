package memory

import (
	"encoding/json"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"
)

func memorySkillInput(rows ...Record) ImportSkillInput {
	in := ImportSkillInput{Scope: scopeA, SkillID: "from-memories", Path: "/skills/from-memories/SKILL.md", Content: "# Release check\nRun the copied release step.", Analysis: detailedSkillAnalysis()}
	for _, r := range rows {
		in.Memories = append(in.Memories, Ref{Collection: colMemories, ID: r.ID, Revision: r.Revision})
	}
	return in
}

func TestSkillFromMemories(t *testing.T) { checkSkillFromMemories(t, newFixture(t)) }
func TestPostgresSkillFromMemories(t *testing.T) {
	f := newFixture(t)
	f.svc.Repo = isolatedPostgres(t)
	checkSkillFromMemories(t, f)
}

func checkSkillFromMemories(t *testing.T, f *fixture) {
	first, second := f.activeMemory("run the release step"), f.activeMemory("tag after the release step")
	in := memorySkillInput(first, second)
	raw, _ := json.Marshal(in)
	req := httptest.NewRequest("POST", "/v1/skills/import", strings.NewReader(string(raw)))
	req.Header.Set("Authorization", "Bearer "+f.human)
	w := httptest.NewRecorder()
	Handler(f.svc).ServeHTTP(w, req)
	var got ImportSkillResult
	if e := json.Unmarshal(w.Body.Bytes(), &got); w.Code != 200 || e != nil {
		t.Fatal(w.Code, w.Body.String(), e)
	}
	v := got.Record
	if v.Status != statusActive || v.ApprovedBy != "human-1" || got.Skill.ActiveVersion != v.ID || v.Kind != memorySkillKind || len(v.Relations) != 2 || len(v.Sources) != 2 {
		t.Fatalf("version = %+v, skill = %+v", v, got.Skill)
	}
	source, e := f.svc.Get(testCtx, f.human, "sources", scopeA, v.Sources[0].SourceID)
	if e != nil || len(source.Relations) != 2 || len(source.Sources) != 2 {
		t.Fatal("source provenance", source, e)
	}
	in.Memories[0], in.Memories[1] = in.Memories[1], in.Memories[0]
	if again, e := f.svc.ImportSkill(testCtx, f.human, in); e != nil || !again.Reused || again.Record.ID != v.ID {
		t.Fatal("retry in another order", e)
	}
	routed := func() bool {
		t.Helper()
		out, e := f.svc.RouteSkills(testCtx, f.human, SearchInput{Scope: scopeA, Query: in.SkillID, Limit: 5})
		if e != nil {
			t.Fatal("route", e)
		}
		return out.SelectedID == v.ID
	}
	if !routed() {
		t.Fatal("a new skill is not offered at once")
	}
	// A later change of a memory does not stop the skill a person approved.
	f.transition(f.human, colMemories, second.ID, ChangeInput{Scope: scopeA, ExpectedRevision: second.Revision, Status: "expired"})
	active, e := f.svc.Repo.Get(testCtx, colSkillVersions, scopeA, v.ID)
	if e == nil {
		e = checkActiveSkill(testCtx, f.svc.Repo, active)
	}
	if e != nil {
		t.Fatal("applied skill stopped", e)
	}
	if !routed() {
		t.Fatal("skill no longer offered after an edit of its memory")
	}
	// Erasing one does, and it reaches the copied text.
	if e = f.svc.Delete(testCtx, f.human, colMemories, first.ID, ChangeInput{Scope: scopeA, ExpectedRevision: first.Revision}); e != nil {
		t.Fatal("delete", e)
	}
	if e = checkActiveSkill(testCtx, f.svc.Repo, active); e == nil {
		t.Fatal("skill still served after its memory was deleted")
	}
	if routed() {
		t.Fatal("skill still offered after its memory was deleted")
	}
	checkSkillCopyErased(t, f, v.ID, source.ID)
}

// checkSkillCopyErased runs the erasure queue and expects the version and its source to be gone.
func checkSkillCopyErased(t *testing.T, f *fixture, versionID, sourceID string) {
	t.Helper()
	worker := erasureWorker(f)
	for i := range 20 {
		// A conflict is an index job of a record that changed since; only the erasure matters here.
		if e := f.svc.WorkOnce(testCtx, worker); e != nil && !errors.Is(e, ErrNotFound) && !errors.Is(e, ErrConflict) {
			t.Fatal("work", i, e)
		}
	}
	for col, id := range map[string]string{colSkillVersions: versionID, "sources": sourceID} {
		if _, e := f.svc.Repo.Get(testCtx, col, scopeA, id); !errors.Is(e, ErrNotFound) {
			t.Fatalf("%s kept the copied text: %v", col, e)
		}
	}
}

func TestSkillFromMemoriesSecondVersionWaits(t *testing.T) {
	f := newFixture(t)
	first := f.activeMemory("run the release step")
	in := memorySkillInput(first)
	base, e := f.svc.ImportSkill(testCtx, f.human, in)
	if e != nil {
		t.Fatal(e)
	}
	in.Content += "\nMore."
	got, e := f.svc.ImportSkill(testCtx, f.human, in)
	if e != nil || got.Record.Status != "candidate" || got.Record.ApprovedBy != "" || got.Record.BaseVersion != base.Record.ID || got.Skill.ActiveVersion != base.Record.ID || got.Version != 2 {
		t.Fatal(got, e)
	}
	drafts, e := f.svc.ListSkillDrafts(testCtx, f.human, scopeA)
	if e != nil || len(drafts.Items) != 1 || drafts.Items[0].ID != got.Record.ID {
		t.Fatal("review queue", drafts, e)
	}
	// An outdated memory marks the waiting draft and blocks its approval.
	if _, e = f.svc.Supersede(testCtx, f.human, first.ID, SupersedeInput{Scope: scopeA, ExpectedRevision: first.Revision, Reason: "replace", NewContent: "run the new release step", Sources: refs(f.source())}); e != nil {
		t.Fatal(e)
	}
	draft, e := f.svc.Get(testCtx, f.human, colSkillVersions, scopeA, got.Record.ID)
	if e != nil || draft.StaleMark == nil {
		t.Fatal("draft not marked", draft.StaleMark, e)
	}
	if e = checkRelations(testCtx, f.svc.Repo, draft); !errors.Is(e, ErrConflict) {
		t.Fatal("outdated draft can be approved", e)
	}
}

func TestSkillFromMemoriesRefusals(t *testing.T) {
	for name, tc := range map[string]struct {
		change func(*fixture, *ImportSkillInput)
		token  func(*fixture) string
		want   error
	}{
		"agent":     {token: func(f *fixture) string { return f.agent }, want: ErrDenied},
		"stale":     {change: func(_ *fixture, in *ImportSkillInput) { in.Memories[0].Revision++ }, want: ErrConflict},
		"empty":     {change: func(_ *fixture, in *ImportSkillInput) { in.Memories = []Ref{} }, want: ErrInvalid},
		"twice":     {change: func(_ *fixture, in *ImportSkillInput) { in.Memories = append(in.Memories, in.Memories[0]) }, want: ErrInvalid},
		"candidate": {change: func(_ *fixture, in *ImportSkillInput) { in.Memories[0].Collection = "memory_candidates" }, want: ErrInvalid},
		"too many": {change: func(_ *fixture, in *ImportSkillInput) {
			for len(in.Memories) < 17 {
				in.Memories = append(in.Memories, Ref{Collection: colMemories, ID: ID(), Revision: 1})
			}
		}, want: ErrInvalid},
		"other scope": {change: func(f *fixture, in *ImportSkillInput) {
			r, _ := f.svc.Repo.Get(testCtx, colMemories, scopeA, in.Memories[0].ID)
			r.ID, r.Scope = "elsewhere", scopeFar
			if e := f.svc.Repo.Insert(testCtx, colMemories, r); e != nil {
				f.t.Fatal(e)
			}
			in.Memories[0] = Ref{Collection: colMemories, ID: r.ID, Revision: r.Revision}
		}, want: ErrNotFound},
		"inactive": {change: func(f *fixture, in *ImportSkillInput) {
			r := f.transition(f.human, colMemories, in.Memories[0].ID, ChangeInput{Scope: scopeA, ExpectedRevision: in.Memories[0].Revision, Status: "expired"})
			in.Memories[0].Revision = r.Revision
		}, want: ErrConflict},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			in, token := memorySkillInput(f.activeMemory("run the release step")), f.human
			if tc.change != nil {
				tc.change(f, &in)
			}
			if tc.token != nil {
				token = tc.token(f)
			}
			if _, e := f.svc.ImportSkill(testCtx, token, in); !errors.Is(e, tc.want) {
				t.Fatalf("err = %v, want %v", e, tc.want)
			}
			if _, e := f.svc.Repo.Get(testCtx, colSkills, scopeA, in.SkillID); !errors.Is(e, ErrNotFound) {
				t.Fatal("a skill was written", e)
			}
		})
	}
}

func TestSkillFromMemoriesTakesTheStrictestSensitivity(t *testing.T) {
	f := newFixture(t)
	first, second := f.activeMemory("run the release step"), f.activeMemory("tag after the release step")
	second.Sensitivity = "restricted"
	second.Revision++
	if e := f.svc.Repo.Replace(testCtx, colMemories, second, second.Revision-1); e != nil {
		t.Fatal(e)
	}
	got, e := f.svc.ImportSkill(testCtx, f.human, memorySkillInput(first, second))
	if e != nil || got.Record.Sensitivity != "restricted" {
		t.Fatal(got.Record.Sensitivity, e)
	}
}
