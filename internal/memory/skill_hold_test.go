package memory

import (
	"context"
	"errors"
	"slices"
	"testing"
)

// A first import its own scan judged DO_NOT_INSTALL is kept but not offered to an agent until a person turns it
// on for that agent.
func TestRiskyFirstImportWaitsForAPerson(t *testing.T) {
	f := newFixture(t)
	check := &SkillSecurityCheck{Verdict: "DO_NOT_INSTALL", TopFindings: []string{"destructive · rm_rf_root_or_home · CRITICAL · SKILL.md:7"}}
	imported := func(id, body string, c *SkillSecurityCheck) ImportSkillResult {
		t.Helper()
		out, err := f.svc.ImportSkill(testCtx, f.human, ImportSkillInput{Scope: scopeA, SkillID: id, Path: "/skills/" + id + "/SKILL.md", Content: "---\nname: " + id + "\n---\n" + body, Analysis: detailedSkillAnalysis(), SecurityCheck: c})
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	imported("in-use", "Review.", nil)
	first := imported("wipe", "Review.", check)
	if first.Record.Status != statusActive || first.Record.SkillSecurityCheck == nil {
		t.Fatalf("the import was not kept: %+v", first.Record)
	}
	var seen []string
	f.svc.Router = judgeFunc(func(_ context.Context, _ string, c []SkillCandidate) (RouteResult, error) {
		for _, x := range c {
			seen = append(seen, x.SkillID)
		}
		return RouteResult{SelectedID: c[0].ID, Provider: "test", Judgments: []SkillJudgment{{ID: c[0].ID, Suitability: 3, Confidence: 1}}}, nil
	})
	same := func(got *[]string, risky bool, enabled []string) bool {
		return risky == (got != nil) && (!risky || slices.Equal(*got, enabled))
	}
	resolved := func(step, ref string, risky bool, enabled ...string) {
		t.Helper()
		out, err := f.svc.ResolveSkills(testCtx, f.human, SkillResolveInput{Scope: scopeA, Refs: []string{ref}})
		if err != nil || out.Items[0].Error != "" || !same(out.Items[0].EnabledAfterScan, risky, enabled) {
			t.Fatalf("%s: resolve %+v %v", step, out.Items, err)
		}
	}
	expect := func(step, id string, risky bool, enabled ...string) {
		t.Helper()
		for _, runtime := range []string{"", "claude_code", "codex", "hermes"} {
			seen = nil
			if _, err := f.svc.RouteSkills(testCtx, f.human, SearchInput{Scope: scopeA, Query: "design review", Runtime: runtime}); err != nil {
				t.Fatal(err)
			}
			if on := !risky || slices.Contains(enabled, runtime) || runtime == "" && len(enabled) > 0; slices.Contains(seen, id) != on {
				t.Fatalf("%s: routing for %q offered %v", step, runtime, seen)
			}
		}
		resolved(step, id+"@latest-approved", risky, enabled...)
		page, err := f.svc.ListSkills(testCtx, f.human, scopeA, 50, "")
		if err != nil {
			t.Fatal(err)
		}
		i := slices.IndexFunc(page.Items, func(x SkillListItem) bool { return x.ID == id })
		if got := page.Items[i].EnabledAfterScan; !same(got, risky, enabled) {
			t.Fatalf("%s: list says turned on for %v, want %v", step, got, enabled)
		}
	}
	expect("skill imported before", "in-use", false)
	expect("first import", "wipe", true)
	// The same content sent again changes nothing for a skill already in use.
	if again := imported("in-use", "Review.", check); !again.Reused {
		t.Fatal("same content was not reused")
	}
	expect("same content again", "in-use", false)
	// Changed content of a skill in use waits as a candidate; the version in use stays.
	if next := imported("in-use", "Review more.", check); next.Record.Status != "candidate" {
		t.Fatal(next.Record.Status)
	}
	expect("changed content", "in-use", false)
	// Naming a version does not get around its check.
	resolved("the version in use", "in-use@1", false)
	resolved("the version that waits", "in-use@2", true)

	parent, err := f.svc.Get(testCtx, f.human, colSkills, scopeA, "wipe")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.svc.SetSkillAvailability(testCtx, f.human, "wipe", SkillAvailabilityInput{Scope: scopeA, ExpectedRevision: parent.Revision, Status: statusActive, Compatibility: map[string]string{"codex": "supported", "claude_code": "unsupported"}}); err != nil {
		t.Fatal(err)
	}
	expect("turned on", "wipe", true, "codex")

	// Approving another version says nothing about the one its scan judged.
	first = imported("reset", "Review.", check)
	next := imported("reset", "Review safely.", nil).Record
	pass := true
	ev := f.create(f.human2, "evaluations", CreateInput{Scope: scopeA, Text: "Read it", Sources: refs(f.source()), Target: &Ref{Collection: colSkillVersions, ID: next.ID, Revision: next.Revision}, Evaluation: &Evaluation{EvalType: "user_rating", Passed: &pass}})
	next = f.transition(f.human, colSkillVersions, next.ID, ChangeInput{Scope: scopeA, ExpectedRevision: next.Revision, Status: "approved", ValidationID: ev.ID})
	parent = f.get(f.human, colSkills, scopeA, "reset")
	f.apply(f.human, "reset", ChangeInput{Scope: scopeA, ExpectedRevision: parent.Revision, VersionID: next.ID}, false)
	if old := f.get(f.human, colSkillVersions, scopeA, first.Record.ID); old.Status != "superseded" {
		t.Fatal(old.Status)
	}
	expect("approved version", "reset", false)
	resolved("the version it replaced", "reset@1", true)

	in := ImportSkillInput{Scope: scopeA, SkillID: "odd", Path: "/skills/odd/SKILL.md", Content: "---\nname: odd\n---\nReview.", Analysis: detailedSkillAnalysis(), SecurityCheck: &SkillSecurityCheck{Verdict: "MAYBE"}}
	if _, err := f.svc.ImportSkill(testCtx, f.human, in); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
}
