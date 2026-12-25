package memory

import (
	"errors"
	"strings"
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

// A question about a skill names the approved version. Its text is not copied into the request: the server
// checks that it may go to a model, and only the runner of the pending request gets it.
func TestExplainApprovedSkill(t *testing.T) {
	f := newFixture(t)
	body := "---\nname: notes\n---\nWrite down who does what until when."
	v, err := f.svc.ImportSkill(testCtx, f.human, ImportSkillInput{Scope: scopeA, SkillID: "notes", Path: "/missing/notes/SKILL.md", Content: body, Analysis: detailedSkillAnalysis()})
	if err != nil {
		t.Fatal(err)
	}
	pin := HandoffTransferSkill{SkillID: "notes", VersionID: v.Record.ID, ContentHash: ContentHash(body)}
	ask := func(token, prompt string) (Record, error) {
		return f.svc.CreateCrewAssist(testCtx, token, CrewAssistInput{Scope: scopeA, Assist: CrewAssist{Kind: "explain_skill", Prompt: prompt}})
	}
	good := structuredText(map[string]any{"skill": pin, "question": "회의가 없으면?", "talk": ""})
	job, err := ask(f.human, good)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(job.CrewAssist.Prompt, "who does what") {
		t.Fatal("the request holds the text of the skill", job.CrewAssist.Prompt)
	}
	docs, err := f.svc.pendingMergeSources(testCtx, f.agent, job.ID, scopeA)
	if err != nil {
		t.Fatal(err)
	}
	if items := docs["items"].([]map[string]any); len(items) != 1 || items[0]["instructions"] != body || items[0]["version_id"] != pin.VersionID {
		t.Fatal(items)
	}
	if _, err := ask(f.agent, good); !errors.Is(err, ErrDenied) {
		t.Fatal("an agent asked", err)
	}
	stale := pin
	stale.ContentHash = ContentHash("another text")
	if _, err := ask(f.human, structuredText(map[string]any{"skill": stale, "question": "?"})); !errors.Is(err, ErrConflict) {
		t.Fatal("a version that is not the current one", err)
	}
	for _, bad := range []string{"Skill name: notes", structuredText(map[string]any{"skill": pin}), structuredText(map[string]any{"skill": pin, "question": " "}),
		structuredText(map[string]any{"skill": pin, "question": "?", "text": body}), structuredText([]HandoffTransferSkill{pin, pin})} {
		if _, err := ask(f.human, bad); !errors.Is(err, ErrInvalid) {
			t.Fatalf("%q: %v", bad, err)
		}
	}
	a := f.auth.actors[f.human]
	a.external = false // this text may not leave for a model
	f.auth.actors[f.human] = a
	if _, err := ask(f.human, good); !errors.Is(err, ErrDenied) {
		t.Fatal("transfer not allowed", err)
	}
}
