package memory

import (
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestParseSkillDependencies(t *testing.T) {
	cases := []struct {
		name, text string
		want       []SkillDependency
	}{
		{"flow list", "---\nname: a\nrequires: [\"ops/build\", ops/test]\n---\nbody", []SkillDependency{{"ops/build", SkillRequires}, {"ops/test", SkillRequires}}},
		{"block list and loose description", "---\ndescription: Use when: deploying\nrequires:\n- ops/build\n- ops/test\nrecommends: ops/lint\n---\n",
			[]SkillDependency{{"ops/build", SkillRequires}, {"ops/test", SkillRequires}, {"ops/lint", SkillRecommended}}},
		{"requires wins, duplicates and invalid ids dropped", "---\r\nrequires: [a/b, a/b, \"has space\", \"x@2\", \"\"]\r\nrecommends: [a/b, c/d]\r\n---",
			[]SkillDependency{{"a/b", SkillRequires}, {"c/d", SkillRecommended}}},
		{"no front matter", "requires: [a/b]\n", nil},
		{"key only in body", "---\nname: a\n---\nrequires: [a/b]\n", nil},
		{"not a list", "---\nrequires: {a: b}\n---\n", nil},
	}
	for _, c := range cases {
		if got := ParseSkillDependencies(c.text); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: got %v want %v", c.name, got, c.want)
		}
	}
}

func graphRequires(g map[string][]string) func(string) ([]string, error) {
	return func(id string) ([]string, error) { return g[id], nil }
}

func TestSkillDependencyCycle(t *testing.T) {
	cases := []struct {
		name  string
		root  string
		graph map[string][]string
		want  []string
	}{
		{"self loop", "a", map[string][]string{"a": {"a"}}, []string{"a", "a"}},
		{"two nodes", "a", map[string][]string{"a": {"b"}, "b": {"a"}}, []string{"a", "b", "a"}},
		{"long ring", "r0", map[string][]string{"r0": {"r1"}, "r1": {"r2"}, "r2": {"r3"}, "r3": {"r4"}, "r4": {"r5"}, "r5": {"r0"}},
			[]string{"r0", "r1", "r2", "r3", "r4", "r5", "r0"}},
		{"ring below the root", "top", map[string][]string{"top": {"a"}, "a": {"b"}, "b": {"a"}}, []string{"a", "b", "a"}},
		{"diamond is not a cycle", "top", map[string][]string{"top": {"l", "r"}, "l": {"base"}, "r": {"base"}}, nil},
		{"missing target", "a", map[string][]string{"a": {"gone"}}, nil},
	}
	for _, c := range cases {
		got, err := SkillDependencyCycle(c.root, graphRequires(c.graph))
		if err != nil || !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: got %v, %v want %v", c.name, got, err, c.want)
		}
	}
}

func TestSkillDependencyOrder(t *testing.T) {
	// Diamond: each shared prerequisite appears once, before everything that needs it.
	g := map[string][]string{"top": {"right", "left"}, "left": {"base"}, "right": {"base", "util"}, "util": {"base"}}
	order, err := SkillDependencyOrder("top", g)
	if err != nil || !reflect.DeepEqual(order, []string{"base", "left", "util", "right", "top"}) {
		t.Fatal(order, err)
	}
	for id, deps := range g {
		for _, d := range deps {
			if slices.Index(order, d) > slices.Index(order, id) {
				t.Fatalf("%s before its prerequisite %s: %v", id, d, order)
			}
		}
	}
	if order, err := SkillDependencyOrder("alone", nil); err != nil || !reflect.DeepEqual(order, []string{"alone"}) {
		t.Fatal(order, err)
	}
	if _, err := SkillDependencyOrder("a", map[string][]string{"a": {"b"}, "b": {"a"}}); !errors.Is(err, ErrSkillDependencyCycle) {
		t.Fatal(err)
	}
}

func importDependent(f *fixture, id, requires string) (ImportSkillResult, error) {
	content := "---\nname: " + id + "\n---\nbody"
	if requires != "" {
		content = "---\nname: " + id + "\nrequires: [" + requires + "]\n---\nbody of " + id
	}
	return f.svc.ImportSkill(testCtx, f.human, ImportSkillInput{Scope: scopeA, SkillID: id, Path: "/skills/" + id + "/SKILL.md", Content: content, Analysis: detailedSkillAnalysis()})
}

func listedSkill(t *testing.T, f *fixture, id string) SkillListItem {
	t.Helper()
	page, err := f.svc.ListSkills(testCtx, f.human, scopeA, 100, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range page.Items {
		if item.ID == id {
			return item
		}
	}
	t.Fatal("not listed", id)
	return SkillListItem{}
}

func TestSkillDependenciesOnImportAndApply(t *testing.T) {
	f := newFixture(t)
	a, err := importDependent(f, "dep/a", "dep/b")
	if err != nil || !reflect.DeepEqual(a.Record.SkillDependencies, []SkillDependency{{"dep/b", SkillRequires}}) {
		t.Fatal("a missing target is allowed", a.Record.SkillDependencies, err)
	}
	if item := listedSkill(t, f, "dep/a"); !reflect.DeepEqual(item.MissingDependencies, []string{"dep/b"}) {
		t.Fatal("missing dependency not reported", item.MissingDependencies)
	}
	if _, err := importDependent(f, "dep/self", "dep/self"); !errors.Is(err, ErrConflict) || !strings.Contains(err.Error(), "skill_dependency_cycle: dep/self -> dep/self") {
		t.Fatal("self loop", err)
	}
	if _, err := importDependent(f, "dep/b", "dep/a"); !errors.Is(err, ErrConflict) || !strings.Contains(err.Error(), "dep/b -> dep/a -> dep/b") {
		t.Fatal("two-node cycle", err)
	}
	if _, err := importDependent(f, "dep/b", ""); err != nil {
		t.Fatal(err)
	}
	if item := listedSkill(t, f, "dep/a"); len(item.MissingDependencies) != 0 || len(item.Dependencies) != 1 {
		t.Fatal("imported target still missing", item)
	}
	// A new approved version of dep/b that requires dep/a cannot be applied.
	next, err := importDependent(f, "dep/b", "dep/a")
	if err != nil || next.Record.Status != "candidate" {
		t.Fatal("a candidate is not checked until it is applied", next.Record.Status, err)
	}
	ev := f.create(f.human2, "evaluations", ratingInput(CreateInput{Scope: scopeA, Text: "independent check passed", Passed: true, Sources: refs(f.source()),
		Target: &Ref{Collection: colSkillVersions, ID: next.Record.ID, Revision: next.Record.Revision}}))
	f.transition(f.human, colSkillVersions, next.Record.ID, ChangeInput{Scope: scopeA, ExpectedRevision: next.Record.Revision, Status: "approved", ValidationID: ev.ID})
	parent := f.get(f.human, colSkills, scopeA, "dep/b")
	if _, err := f.svc.ApplySkill(testCtx, f.human, "dep/b", ChangeInput{Scope: scopeA, ExpectedRevision: parent.Revision, VersionID: next.Record.ID}, false); !errors.Is(err, ErrConflict) || !strings.Contains(err.Error(), "dep/b -> dep/a -> dep/b") {
		t.Fatal("apply closing a cycle", err)
	}
	if f.get(f.human, colSkills, scopeA, "dep/b").ActiveVersion == next.Record.ID {
		t.Fatal("refused version became active")
	}
}
