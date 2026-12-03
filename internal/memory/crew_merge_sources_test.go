package memory

import (
	"errors"
	"testing"
)

func TestMergeApprovedPair(t *testing.T) {
	f := newFixture(t)
	var pair []HandoffTransferSkill
	for _, id := range []string{"merge-one", "merge-two"} {
		body := "---\nname: " + id + "\n---\nFollow the example."
		v, err := f.svc.ImportSkill(testCtx, f.human, ImportSkillInput{Scope: scopeA, SkillID: id, Path: "/missing/" + id + "/SKILL.md", Content: body, Analysis: detailedSkillAnalysis()})
		if err != nil {
			t.Fatal(err)
		}
		pair = append(pair, HandoffTransferSkill{SkillID: id, VersionID: v.Record.ID, ContentHash: ContentHash(body)})
	}
	var job Record
	preview := func() error {
		var err error
		job, err = f.svc.CreateCrewAssist(testCtx, f.human, CrewAssistInput{Scope: scopeA, Assist: CrewAssist{Kind: "merge_skills", Prompt: structuredText(pair)}})
		return err
	}
	if err := preview(); err != nil {
		t.Fatalf("approved pair: %v", err)
	}
	docs, err := f.svc.pendingMergeSources(testCtx, f.agent, job.ID, scopeA)
	if err != nil || len(docs["items"].([]map[string]any)) != 2 {
		t.Fatal(docs, err)
	}
	a := f.auth.actors[f.agent]
	a.external = false
	f.auth.actors[f.agent] = a
	if _, err := f.svc.pendingMergeSources(testCtx, f.agent, job.ID, scopeA); !errors.Is(err, ErrDenied) {
		t.Fatal("revoked external transfer", err)
	}
	if _, err := f.svc.FinishCrewAssist(testCtx, f.agent, job.ID, CrewAssistResult{Scope: scopeA, Status: "failed", Error: "test complete"}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.pendingMergeSources(testCtx, f.agent, job.ID, scopeA); !errors.Is(err, ErrConflict) {
		t.Fatal("finished job returned inputs", err)
	}
	pair[1].ContentHash = pair[0].ContentHash
	if err := preview(); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale digest: %v", err)
	}
	pair[1] = pair[0]
	if err := preview(); !errors.Is(err, ErrInvalid) {
		t.Fatalf("duplicate: %v", err)
	}
}
