package memory

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
)

const (
	gitopsSecret = "test-webhook-secret"
	mergeSHA     = "1111111111111111111111111111111111111111"
	mergeSHA2    = "2222222222222222222222222222222222222222"
)

func gitopsEnv(t *testing.T) {
	t.Setenv("ARKISM_SKILLS_REPO", "acme/skills")
	t.Setenv("ARKISM_SKILLS_REPO_BRANCH", "main")
	t.Setenv("ARKISM_SKILLS_REPO_DIR", "skills")
	t.Setenv("ARKISM_GIT_WEBHOOK_SECRET", gitopsSecret)
}

func signGit(body []byte) string {
	mac := hmac.New(sha256.New, []byte(gitopsSecret))
	mac.Write(body)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

func pushBody(ref, after string, paths ...string) []byte {
	b, _ := json.Marshal(map[string]any{"ref": ref, "after": after, "repository": map[string]any{"full_name": "acme/skills"},
		"commits": []any{map[string]any{"added": paths, "modified": []string{}, "removed": []string{}}}})
	return b
}

func deliver(h http.Handler, event string, body []byte, signature string) *httptest.ResponseRecorder {
	req := httptest.NewRequest("POST", "/v1/webhooks/git", strings.NewReader(string(body)))
	req.Header.Set("X-GitHub-Event", event)
	if signature != "" {
		req.Header.Set("X-Hub-Signature-256", signature)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

func TestGitWebhookSignatureAndFilters(t *testing.T) {
	gitopsEnv(t)
	f := newFixture(t)
	h := Handler(f.svc)
	good := pushBody("refs/heads/main", mergeSHA, "skills/demo/SKILL.md")
	cases := []struct {
		name, event, sig string
		body             []byte
		code             int
		reason           string
	}{
		{"missing signature", "push", "", good, 401, ""},
		{"invalid signature", "push", "sha256=" + strings.Repeat("0", 64), good, 401, ""},
		{"signature of another body", "push", signGit([]byte("{}")), good, 401, ""},
		{"wrong branch", "push", "", pushBody("refs/heads/dev", mergeSHA, "skills/demo/SKILL.md"), 202, "ignored_branch"},
		{"paths outside skills", "push", "", pushBody("refs/heads/main", mergeSHA, "docs/readme.md", "skillsets/x"), 202, "ignored_paths"},
		{"other event", "issues", "", good, 202, "ignored_event"},
		{"ping", "ping", "", []byte(`{"zen":"x"}`), 200, "ping"},
	}
	for _, c := range cases {
		sig := c.sig
		if sig == "" && c.code != 401 {
			sig = signGit(c.body)
		}
		w := deliver(h, c.event, c.body, sig)
		if w.Code != c.code || c.reason != "" && !strings.Contains(w.Body.String(), `"reason":"`+c.reason+`"`) {
			t.Errorf("%s: %d %s", c.name, w.Code, w.Body.String())
		}
	}
	if pending := f.svc.skillGitSyncs.list(); len(pending) != 0 {
		t.Fatal("a refused or ignored delivery queued a sync", pending)
	}
	if w := deliver(h, "push", good, signGit(good)); w.Code != 202 || !strings.Contains(w.Body.String(), `"accepted":true`) {
		t.Fatal(w.Code, w.Body.String())
	}
	deliver(h, "push", good, signGit(good)) // a redelivery queues the commit once
	status, err := f.svc.SkillGitopsStatus(testCtx, f.human, scopeA)
	if err != nil || !status.Configured || !status.Webhook || status.Repository != "acme/skills" || len(status.Pending) != 1 || status.Pending[0].Commit != mergeSHA {
		t.Fatal(status, err)
	}
	if _, err := f.svc.SkillGitopsStatus(testCtx, f.agent, scopeA); !errors.Is(err, ErrDenied) {
		t.Fatal("an agent read the GitOps status", err)
	}
}

func TestGitWebhookOffWithoutConfig(t *testing.T) {
	t.Setenv("ARKISM_SKILLS_REPO", "")
	t.Setenv("ARKISM_GIT_WEBHOOK_SECRET", gitopsSecret)
	f := newFixture(t)
	body := pushBody("refs/heads/main", mergeSHA, "skills/demo/SKILL.md")
	if w := deliver(Handler(f.svc), "push", body, signGit(body)); w.Code != 404 {
		t.Fatal(w.Code, w.Body.String())
	}
	if status, err := f.svc.SkillGitopsStatus(testCtx, f.human, scopeA); err != nil || status.Configured || len(status.Pending) != 0 {
		t.Fatal(status, err)
	}
	// A repository without a secret takes no deliveries either.
	t.Setenv("ARKISM_SKILLS_REPO", "acme/skills")
	t.Setenv("ARKISM_GIT_WEBHOOK_SECRET", "")
	if w := deliver(Handler(f.svc), "push", body, signGit(body)); w.Code != 404 {
		t.Fatal(w.Code, w.Body.String())
	}
}

func importGitSkill(t *testing.T, f *fixture, id, body string) ImportSkillResult {
	t.Helper()
	content := "---\nname: " + id + "\ndescription: demo\n---\n" + body
	out, err := f.svc.ImportSkill(testCtx, f.human, ImportSkillInput{Scope: scopeA, SkillID: id, Path: "/repo/skills/" + id + "/SKILL.md", Content: content,
		Analysis: detailedSkillAnalysis(), Origin: &SkillOrigin{SourceType: "import", Repository: "acme/skills", Commit: mergeSHA, OriginalFormat: "skill_md", OriginalRuntime: "generic"}})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func gitMerge(t *testing.T, f *fixture, sha string, activate []SkillGitActivation, retire ...string) SkillGitMergeResult {
	t.Helper()
	out, err := f.svc.ApplySkillGitMerge(testCtx, f.human, SkillGitMergeInput{Scope: scopeA, Repository: "acme/skills", CommitSHA: sha, Activate: activate, Retire: retire})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestGitMergeActivatesWithAuditAndRollsBack(t *testing.T) {
	gitopsEnv(t)
	f := newFixture(t)
	f.svc.skillGitSyncs.add(mergeSHA)
	first := importGitSkill(t, f, "git/demo", "1. first step\n2. second step")
	changed := importGitSkill(t, f, "git/demo", "1. changed step\n2. second step")
	if changed.Record.Status != "candidate" {
		t.Fatal("changed content should wait as a candidate", changed.Record.Status)
	}
	out := gitMerge(t, f, mergeSHA, []SkillGitActivation{{SkillID: "git/demo", VersionID: changed.Record.ID}})
	if len(out.Items) != 1 || out.Items[0].State != "activated" || out.Approver != "git merge "+mergeSHA {
		t.Fatal(out)
	}
	skill, _ := f.repo.Get(testCtx, colSkills, scopeA, "git/demo")
	v, _ := f.repo.Get(testCtx, colSkillVersions, scopeA, changed.Record.ID)
	old, _ := f.repo.Get(testCtx, colSkillVersions, scopeA, first.Record.ID)
	if skill.ActiveVersion != v.ID || v.Status != statusActive || v.ApprovedBy != "git merge "+mergeSHA || v.SkillGitMerge != mergeSHA || old.Status != "superseded" {
		t.Fatal(skill.ActiveVersion, v.Status, v.ApprovedBy, old.Status)
	}
	if !slices.Contains(f.auditKinds("git/demo"), "gitops:apply:skills") {
		t.Fatal("no audit of the merge activation", f.auditKinds("git/demo"))
	}
	if err := f.repo.Transaction(testCtx, func(ctx context.Context, tx Tx) error { return checkActiveSkill(ctx, tx, v) }); err != nil {
		t.Fatal("a merged version is not served", err)
	}
	if len(f.svc.skillGitSyncs.list()) != 0 {
		t.Fatal("the synced push stayed queued")
	}
	if again := gitMerge(t, f, mergeSHA, []SkillGitActivation{{SkillID: "git/demo", VersionID: v.ID}}); again.Items[0].State != "already_active" {
		t.Fatal(again)
	}
	// A later merge replaces it; a person's rollback brings the earlier merged version back.
	third := importGitSkill(t, f, "git/demo", "1. third step\n2. second step")
	gitMerge(t, f, mergeSHA2, []SkillGitActivation{{SkillID: "git/demo", VersionID: third.Record.ID}})
	skill, _ = f.repo.Get(testCtx, colSkills, scopeA, "git/demo")
	back, err := f.svc.ApplySkill(testCtx, f.human, "git/demo", ChangeInput{Scope: scopeA, ExpectedRevision: skill.Revision, VersionID: v.ID}, true)
	if err != nil || back.ActiveVersion != v.ID {
		t.Fatal("rollback to the earlier merge", back.ActiveVersion, err)
	}
}

func TestGitMergeNewSkillIsStampedAndAgentRefused(t *testing.T) {
	gitopsEnv(t)
	f := newFixture(t)
	made := importGitSkill(t, f, "git/new", "1. step\n2. step")
	if _, err := f.svc.ApplySkillGitMerge(testCtx, f.agent, SkillGitMergeInput{Scope: scopeA, Repository: "acme/skills", CommitSHA: mergeSHA,
		Activate: []SkillGitActivation{{SkillID: "git/new", VersionID: made.Record.ID}}}); !errors.Is(err, ErrDenied) {
		t.Fatal("an agent applied a merge", err)
	}
	out := gitMerge(t, f, mergeSHA, []SkillGitActivation{{SkillID: "git/new", VersionID: made.Record.ID}})
	v, _ := f.repo.Get(testCtx, colSkillVersions, scopeA, made.Record.ID)
	if out.Items[0].State != "activated" || v.ApprovedBy != "git merge "+mergeSHA {
		t.Fatal(out, v.ApprovedBy)
	}
	if _, err := f.svc.ApplySkillGitMerge(testCtx, f.human, SkillGitMergeInput{Scope: scopeA, Repository: "acme/skills", CommitSHA: "main"}); !errors.Is(err, ErrInvalid) {
		t.Fatal("a branch name stood in for the merge commit", err)
	}
}

func TestGitMergeRefusesADependencyCycle(t *testing.T) {
	gitopsEnv(t)
	f := newFixture(t)
	if _, err := importDependent(f, "dep/a", "dep/b"); err != nil {
		t.Fatal(err)
	}
	b1, err := importDependent(f, "dep/b", "")
	if err != nil {
		t.Fatal(err)
	}
	b2, err := importDependent(f, "dep/b", "dep/a")
	if err != nil || b2.Record.Status != "candidate" {
		t.Fatal(b2.Record.Status, err)
	}
	out := gitMerge(t, f, mergeSHA, []SkillGitActivation{{SkillID: "dep/b", VersionID: b2.Record.ID}})
	if out.Items[0].State != "refused" || !strings.Contains(out.Items[0].Reason, "skill_dependency_cycle") {
		t.Fatal(out)
	}
	if skill, _ := f.repo.Get(testCtx, colSkills, scopeA, "dep/b"); skill.ActiveVersion != b1.Record.ID {
		t.Fatal("a refused merge changed the active version", skill.ActiveVersion)
	}
}

func TestGitMergeRetiresDeletedSkillsReversibly(t *testing.T) {
	gitopsEnv(t)
	f := newFixture(t)
	importGitSkill(t, f, "git/gone", "1. step\n2. step")
	if _, err := importDependent(f, "local/kept", ""); err != nil {
		t.Fatal(err)
	}
	out := gitMerge(t, f, mergeSHA, nil, "git/gone", "local/kept", "git/missing")
	states := []string{out.Items[0].State, out.Items[1].Reason, out.Items[2].Reason}
	if !slices.Equal(states, []string{"retired", "not_from_repository", "not_found"}) {
		t.Fatal(out)
	}
	skill, _ := f.repo.Get(testCtx, colSkills, scopeA, "git/gone")
	if skill.Status != skillStatusDeprecated || !slices.Contains(f.auditKinds("git/gone"), "gitops:retire:skills") {
		t.Fatal(skill.Status, f.auditKinds("git/gone"))
	}
	if again := gitMerge(t, f, mergeSHA, nil, "git/gone"); again.Items[0].State != "already_retired" {
		t.Fatal(again)
	}
	// The owner's availability switch restores it.
	restored, err := f.svc.SetSkillAvailability(testCtx, f.human, "git/gone", SkillAvailabilityInput{Scope: scopeA, ExpectedRevision: skill.Revision, Status: statusActive})
	if err != nil || restored.Status != statusActive {
		t.Fatal(restored.Status, err)
	}
}

func insertGitDraft(t *testing.T, f *fixture, id, skillID string) Record {
	t.Helper()
	a := detailedSkillAnalysis()
	v := Record{ID: id, Scope: scopeA, Kind: proposedSkillKind, Status: "candidate", Revision: 1, SkillID: skillID, Analysis: a,
		Sources: []SourceRef{{SourceID: "source-" + id}}, Relations: []Ref{{Collection: colMemoryRelations, ID: "rel-1"}},
		Generator: &Generator{Model: "m", PromptVersion: "p", PipelineVersion: "v"}, CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC()}
	if err := f.repo.Insert(testCtx, colSkillVersions, v); err != nil {
		t.Fatal(err)
	}
	return v
}

func TestGitDraftListAndPRRecordIsIdempotent(t *testing.T) {
	f := newFixture(t)
	insertGitDraft(t, f, "skill-draft-1", "dream/one")
	page, err := f.svc.ListSkillGitDrafts(testCtx, f.human, scopeA, 50)
	if err != nil || len(page.Items) != 1 || page.Items[0].VersionID != "skill-draft-1" || len(page.Items[0].Evidence) != 1 || page.Items[0].SourceIDs[0] != "source-skill-draft-1" {
		t.Fatal(page, err)
	}
	in := SkillGitPRInput{Scope: scopeA, URL: "https://github.com/acme/skills/pull/7", Branch: "arkism/skill-dream-one-20261217T000000Z"}
	first, err := f.svc.RecordSkillGitPR(testCtx, f.human, "skill-draft-1", in)
	if err != nil || first.SkillGitPR == nil || first.SkillGitPR.URL != in.URL {
		t.Fatal(first.SkillGitPR, err)
	}
	if again, err := f.svc.RecordSkillGitPR(testCtx, f.human, "skill-draft-1", in); err != nil || again.Revision != first.Revision {
		t.Fatal("recording the same pull request again changed the version", again.Revision, err)
	}
	other := in
	other.URL = "https://github.com/acme/skills/pull/8"
	if _, err := f.svc.RecordSkillGitPR(testCtx, f.human, "skill-draft-1", other); !errors.Is(err, ErrConflict) {
		t.Fatal("a second pull request replaced the first", err)
	}
	if page, _ := f.svc.ListSkillGitDrafts(testCtx, f.human, scopeA, 50); len(page.Items) != 0 {
		t.Fatal("a draft with a pull request is listed again", page)
	}
	bad := in
	bad.Branch = "main"
	if _, err := f.svc.RecordSkillGitPR(testCtx, f.human, "skill-draft-1", bad); !errors.Is(err, ErrInvalid) {
		t.Fatal("a non-arkism branch was recorded", err)
	}
	if _, err := f.svc.ListSkillGitDrafts(testCtx, f.agent, scopeA, 50); !errors.Is(err, ErrDenied) {
		t.Fatal("an agent listed drafts", err)
	}
}
