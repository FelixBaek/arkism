package memory

import (
	"errors"
	"strings"
	"testing"
)

func TestSkillFileReference(t *testing.T) {
	f := newFixture(t)
	first, err := f.svc.ImportSkill(testCtx, f.human, ImportSkillInput{Scope: scopeA, SkillID: "design-review", Path: "/skills/design-review/SKILL.md", Content: "---\nname: design-review\n---\nReview.", Analysis: detailedSkillAnalysis()})
	if err != nil {
		t.Fatal(err)
	}
	parent, version := first.Skill, first.Record
	in := SkillFileReferenceInput{Scope: scopeA, ExpectedRevision: parent.Revision, VersionID: version.ID, ContentHash: version.Analysis.ContentHash, Location: "https://github.com/example/skills/blob/" + strings.Repeat("a", 40) + "/한글%20폴더/SKILL.md"}
	set := func(token string, input SkillFileReferenceInput) (Record, error) {
		return f.svc.SetSkillFileReference(testCtx, token, parent.ID, input)
	}
	if _, err = set(f.agent, in); !errors.Is(err, ErrDenied) {
		t.Fatal("agent write", err)
	}
	wrong := in
	wrong.ContentHash = strings.Repeat("0", 64)
	if _, err = set(f.human, wrong); !errors.Is(err, ErrConflict) {
		t.Fatal("mismatched digest", err)
	}
	saved, err := set(f.human, in)
	if err != nil || saved.SkillFileReference == nil || saved.SkillFileReference.Location != in.Location {
		t.Fatal("save", err)
	}
	replay, err := set(f.human, in)
	if err != nil || replay.Revision != saved.Revision {
		t.Fatal("replay", err)
	}
	reopened, err := f.svc.Get(testCtx, f.human, colSkills, scopeA, parent.ID)
	if err != nil || reopened.SkillFileReference == nil || *reopened.SkillFileReference != *saved.SkillFileReference {
		t.Fatal("read saved location", err)
	}
	page, err := f.svc.ListSkills(testCtx, f.human, scopeA, 100, "")
	if err != nil || len(page.Items) != 1 || page.Items[0].SkillFileReference == nil || *page.Items[0].SkillFileReference != *saved.SkillFileReference {
		t.Fatal("saved reference missing in fresh catalog", err)
	}
	other := version
	other.ID = "new-version"
	if listedFileReference(saved, other) != nil {
		t.Fatal("new version inherited old comparison")
	}
	unchanged, err := f.svc.Get(testCtx, f.human, colSkillVersions, scopeA, version.ID)
	if err != nil || unchanged.Revision != version.Revision || unchanged.Analysis.ContentHash != in.ContentHash {
		t.Fatal("approved version changed", err)
	}
	in.Location = ""
	if _, err = set(f.human, in); !errors.Is(err, ErrConflict) {
		t.Fatal("stale removal", err)
	}
	in.ExpectedRevision = saved.Revision
	cleared, err := set(f.human, in)
	if err != nil || cleared.SkillFileReference != nil {
		t.Fatal("remove", err)
	}
}

func TestSkillFileReferenceLocations(t *testing.T) {
	base := "https://github.com/org/repo/blob/" + strings.Repeat("a", 40)
	for _, v := range []string{base + "/SKILL.md", base + "/nested%20folder/SKILL.md"} {
		if !validSkillFileLocation(v) {
			t.Fatal(v)
		}
	}
	for _, v := range []string{strings.Replace(base, "github.com", "example.com", 1) + "/SKILL.md", base + "/SKILL.md?token=a", base + "/SKILL.md#ref", base + "/%2e%2e/SKILL.md", base + "/a%2fb/SKILL.md", base + "/a%5cb/SKILL.md", base + "/Other.md", "https://github.com/org/repo/blob/main/SKILL.md"} {
		if validSkillFileLocation(v) {
			t.Fatal(v)
		}
	}
}
