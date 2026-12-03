package memory

import (
	"context"
	"errors"
	"strings"
	"testing"
)

type mergePreviewRecorder struct {
	calls int
	model string
}

func (m *mergePreviewRecorder) Generator() Generator {
	return Generator{Model: m.model, PromptVersion: "one", PipelineVersion: "one"}
}
func (m *mergePreviewRecorder) Complete(_ context.Context, _ string, input string, _ int) (string, ProviderUsage, error) {
	m.calls++
	if !strings.Contains(input, "Preserve red") || !strings.Contains(input, "Preserve blue") {
		return "", ProviderUsage{}, ErrInvalid
	}
	return "---\nname: red\n---\nPreserve red and blue.", ProviderUsage{Model: m.model, Requests: 1, TotalTokens: 12, InputTokens: 8, OutputTokens: 4}, nil
}
func TestEngineMergePreviewDispatch(t *testing.T) {
	f := newFixture(t)
	model := &mergePreviewRecorder{model: "openai/test-preview:latest"}
	f.svc.Analyzer = &ChatSkillAnalyzer{TextModel: model}
	pair := importTestMergeSources(t, f)
	var requestID string
	create := func() (Record, Record) {
		requestID = ContentHash(ID())[:32]
		t.Helper()
		r, err := f.svc.CreateCrewAssist(testCtx, f.human, CrewAssistInput{Scope: scopeA, RequestID: requestID, Assist: CrewAssist{Kind: "merge_skills", Prompt: structuredText(pair)}})
		if err != nil || !r.CrewAssist.LocalPreview {
			t.Fatal(err)
		}
		job, err := f.repo.Get(testCtx, colJobs, scopeA, "preview-"+r.ID)
		if err != nil {
			t.Fatal(err)
		}
		return r, job
	}
	r, job := create()
	queue, err := f.svc.PendingCrewAssists(testCtx, f.agent, scopeA, true)
	if err != nil || len(queue.Items) != 0 {
		t.Fatal("host queue", err)
	}
	if _, err = f.svc.pendingMergeSources(testCtx, f.agent, r.ID, scopeA); !errors.Is(err, ErrConflict) {
		t.Fatal("host input", err)
	}
	if _, err = f.svc.FinishCrewAssist(testCtx, f.agent, r.ID, CrewAssistResult{Scope: scopeA, Status: "done", Output: "other runner"}); !errors.Is(err, ErrConflict) {
		t.Fatal("host completion", err)
	}
	if err = f.svc.runLocalPreview(testCtx, f.work, job); !errors.Is(err, ErrDenied) || model.calls != 0 {
		t.Fatal("unauthorized dispatch", err)
	}
	for range 2 {
		if err = f.svc.runLocalPreview(testCtx, f.agent, job); err != nil {
			t.Fatal(err)
		}
	}
	view, err := f.svc.GetCrewAssist(testCtx, f.human, scopeA, r.ID)
	if err != nil || view.CrewAssist.Status != "done" || view.CrewAssist.Model != model.Generator().Model || !strings.Contains(view.CrewAssist.Output, "red and blue") || model.calls != 1 {
		t.Fatal(view.CrewAssist, model.calls, err)
	}
	checkMergeDraftReadAccess(t, f, r, requestID)
	r, job = create()
	checkInterruptedMergePreview(t, f, r, job, model)
}

func TestMergePreviewRejectsInvalidProviderBeforeCall(t *testing.T) {
	f := newFixture(t)
	model := &mergePreviewRecorder{model: "invalid\nprovider"}
	f.svc.Analyzer = &ChatSkillAnalyzer{TextModel: model}
	pair := importTestMergeSources(t, f)
	r, err := f.svc.CreateCrewAssist(testCtx, f.human, CrewAssistInput{Scope: scopeA, Assist: CrewAssist{Kind: "merge_skills", Prompt: structuredText(pair)}})
	if err != nil {
		t.Fatal(err)
	}
	job, err := f.repo.Get(testCtx, colJobs, scopeA, "preview-"+r.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err = f.svc.runLocalPreview(testCtx, f.agent, job); err != nil {
		t.Fatal(err)
	}
	view, err := f.svc.GetCrewAssist(testCtx, f.human, scopeA, r.ID)
	if err != nil || view.CrewAssist.Status != "failed" || model.calls != 0 {
		t.Fatal("invalid model", err, model.calls)
	}
}

func TestMergeDraftRemainsReadableAfterSourceUpdate(t *testing.T) {
	f := newFixture(t)
	pair := importTestMergeSources(t, f)
	in := CrewAssistInput{Scope: scopeA, RequestID: ContentHash(ID())[:32], Assist: CrewAssist{Kind: "merge_skills", Prompt: structuredText(pair)}}
	r, err := f.svc.CreateCrewAssist(testCtx, f.human, in)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.svc.FinishCrewAssist(testCtx, f.agent, r.ID, CrewAssistResult{Scope: scopeA, Status: "done", Output: "Saved comparison"}); err != nil {
		t.Fatal(err)
	}
	v, err := f.svc.ImportSkill(testCtx, f.human, ImportSkillInput{Scope: scopeA, SkillID: "red", Path: "/missing/red/SKILL.md", Content: "---\nname: red\n---\nUpdated instructions.", Analysis: detailedSkillAnalysis()})
	if err != nil {
		t.Fatal(err)
	}
	eval := f.create(f.human2, "evaluations", ratingInput(CreateInput{Scope: scopeA, Text: "independent validation", Passed: true, Sources: refs(f.source()), Target: &Ref{Collection: colSkillVersions, ID: v.Record.ID, Revision: v.Record.Revision}}))
	f.transition(f.human, colSkillVersions, v.Record.ID, ChangeInput{Scope: scopeA, ExpectedRevision: v.Record.Revision, Status: "approved", ValidationID: eval.ID})
	f.apply(f.human, "red", ChangeInput{Scope: scopeA, ExpectedRevision: v.Skill.Revision, VersionID: v.Record.ID}, false)
	view, err := f.svc.GetCrewAssist(testCtx, f.human, scopeA, r.ID)
	if err != nil || view.CrewAssist.Output != "Saved comparison" {
		t.Fatal("saved draft", err)
	}
	checkMergeDraftReadAccess(t, f, r, in.RequestID)
	if _, err = f.svc.resolveMergeSources(testCtx, f.agent, in); !errors.Is(err, ErrConflict) {
		t.Fatal("stale dispatch", err)
	}
}

func checkMergeDraftReadAccess(t *testing.T, f *fixture, r Record, requestID string) {
	t.Helper()
	actor := f.auth.actors[f.human]
	actor.external = false
	f.auth.actors[f.human] = actor
	if _, err := f.svc.GetCrewAssistByRequest(testCtx, f.human, scopeA, requestID); err != nil {
		t.Fatal("local read did not require a model call", err)
	}
	actor.verbs["!read:skills"] = true
	for _, read := range []func() (Record, error){
		func() (Record, error) { return f.svc.GetCrewAssist(testCtx, f.human, scopeA, r.ID) },
		func() (Record, error) { return f.svc.GetCrewAssistByRequest(testCtx, f.human, scopeA, requestID) },
	} {
		hidden, err := read()
		if !errors.Is(err, ErrDenied) || hidden.CrewAssist != nil {
			t.Fatal("revoked source access", hidden.ID, err)
		}
	}
	delete(actor.verbs, "!read:skills")
	actor.external = true
	f.auth.actors[f.human] = actor
}

func importTestMergeSources(t *testing.T, f *fixture) []HandoffTransferSkill {
	t.Helper()
	var pair []HandoffTransferSkill
	for _, id := range []string{"red", "blue"} {
		body := "---\nname: " + id + "\n---\nPreserve " + id
		imported, err := f.svc.ImportSkill(testCtx, f.human, ImportSkillInput{Scope: scopeA, SkillID: id, Path: "/missing/" + id + "/SKILL.md", Content: body, Analysis: detailedSkillAnalysis()})
		if err != nil {
			t.Fatal(err)
		}
		pair = append(pair, HandoffTransferSkill{SkillID: id, VersionID: imported.Record.ID, ContentHash: ContentHash(body)})
	}
	return pair
}

func checkInterruptedMergePreview(t *testing.T, f *fixture, r, job Record, model *mergePreviewRecorder) {
	t.Helper()
	r.Revision++
	if err := f.repo.Replace(testCtx, colCrewAssists, r, 1); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.runLocalPreview(testCtx, f.agent, job); err != nil {
		t.Fatal(err)
	}
	view, err := f.svc.GetCrewAssist(testCtx, f.human, scopeA, r.ID)
	if err != nil || view.CrewAssist.Status != "failed" || model.calls != 1 {
		t.Fatal("interrupted dispatch", view.CrewAssist, model.calls, err)
	}
}
