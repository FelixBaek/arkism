package memory

import (
	"context"
	"errors"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/FelixBaek/arkism/internal/host"
)

// Skill GitOps: a configured Git repository's skills directory holds the reviewed skills. Merging a
// pull request on its branch is the approval (V3 plan, decision 5). The host (`arkism skill-gitops`)
// does the Git work, since gh and its credentials live there: push opens a pull request for each
// draft listed by ListSkillGitDrafts and records it with RecordSkillGitPR; pull imports the merged
// SKILL.md files and calls ApplySkillGitMerge, which activates them with approver "git merge <sha>".
// The webhook only queues that pull. Without ARKISM_SKILLS_REPO the webhook answers 404.

// SkillGitopsConfig is the configured skills repository; the webhook secret is never returned.
type SkillGitopsConfig struct {
	Repository string
	Branch     string
	Dir        string
	secret     string
}

func skillGitopsConfig() (SkillGitopsConfig, bool) {
	repo := strings.TrimSpace(host.Env("ARKISM_SKILLS_REPO", ""))
	if repo == "" {
		return SkillGitopsConfig{}, false
	}
	dir := strings.Trim(strings.TrimSpace(host.Env("ARKISM_SKILLS_REPO_DIR", "skills")), "/")
	return SkillGitopsConfig{Repository: repo, Branch: strings.TrimSpace(host.Env("ARKISM_SKILLS_REPO_BRANCH", "main")), Dir: dir,
		secret: host.Env("ARKISM_GIT_WEBHOOK_SECRET", "")}, true
}

// SkillGitPR is the pull request (or, for a local repository, the branch) that carries a draft.
type SkillGitPR struct {
	URL        string    `json:"url,omitempty" bson:"url,omitempty"`
	Branch     string    `json:"branch" bson:"branch"`
	RecordedAt time.Time `json:"recorded_at" bson:"recorded_at"`
}

// SkillGitSyncRequest is one queued push of the skills branch.
type SkillGitSyncRequest struct {
	Commit     string    `json:"commit"`
	ReceivedAt time.Time `json:"received_at"`
}

const skillGitQueueMax = 64

// skillGitQueue holds the pushes the webhook accepted until the host syncs. It is kept in memory: a
// restart loses at most a minute of latency, since the host's periodic pull still finds the commit.
type skillGitQueue struct {
	mu      sync.Mutex
	pending []SkillGitSyncRequest
}

func (q *skillGitQueue) add(commit string) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if slices.ContainsFunc(q.pending, func(r SkillGitSyncRequest) bool { return r.Commit == commit }) {
		return
	}
	q.pending = append(q.pending, SkillGitSyncRequest{Commit: commit, ReceivedAt: time.Now().UTC()})
	if len(q.pending) > skillGitQueueMax {
		q.pending = slices.Clone(q.pending[len(q.pending)-skillGitQueueMax:])
	}
}

func (q *skillGitQueue) list() []SkillGitSyncRequest {
	q.mu.Lock()
	defer q.mu.Unlock()
	return append([]SkillGitSyncRequest{}, q.pending...)
}

func (q *skillGitQueue) clear() {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.pending = nil
}

// SkillGitopsStatus is what the host asks before a pull: the server's repository settings and the
// pushes queued since the last sync.
type SkillGitopsStatus struct {
	Configured bool                  `json:"configured"`
	Repository string                `json:"repository,omitempty"`
	Branch     string                `json:"branch,omitempty"`
	Dir        string                `json:"dir,omitempty"`
	Webhook    bool                  `json:"webhook"`
	Pending    []SkillGitSyncRequest `json:"pending"`
}

func (s *Service) SkillGitopsStatus(ctx context.Context, token string, scope Scope) (SkillGitopsStatus, error) {
	if _, err := s.humanSkillGitops(ctx, token, "read:skills", scope, ""); err != nil {
		return SkillGitopsStatus{}, err
	}
	cfg, ok := skillGitopsConfig()
	out := SkillGitopsStatus{Configured: ok, Pending: s.skillGitSyncs.list()}
	if ok {
		out.Repository, out.Branch, out.Dir, out.Webhook = cfg.Repository, cfg.Branch, cfg.Dir, cfg.secret != ""
	}
	return out, nil
}

// humanSkillGitops authorizes one GitOps call: only a person (the owner token the host uses) may.
func (s *Service) humanSkillGitops(ctx context.Context, token, action string, scope Scope, id string) (Decision, error) {
	if !validScope(scope) {
		return Decision{}, ErrInvalid
	}
	d, err := s.authorize(ctx, token, action, scope, id, "")
	if err != nil {
		return d, err
	}
	if d.Role != roleHuman {
		return d, ErrDenied
	}
	return d, nil
}

// SkillGitDraft is a drafted skill version waiting for a pull request.
type SkillGitDraft struct {
	VersionID   string     `json:"version_id"`
	SkillID     string     `json:"skill_id"`
	Status      string     `json:"status"`
	Name        string     `json:"name"`
	Description string     `json:"description"`
	Problem     string     `json:"problem,omitempty"`
	BaseVersion string     `json:"base_version,omitempty"`
	Generator   *Generator `json:"generator,omitempty"`
	// Evidence are the lesson relations and sources the draft cites (ids only, never their text).
	Evidence  []Ref     `json:"evidence,omitempty"`
	SourceIDs []string  `json:"source_ids,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

// SkillGitDraftPage lists drafts, oldest first.
type SkillGitDraftPage struct {
	Items []SkillGitDraft `json:"items"`
}

const skillGitDraftScan = 500

// ListSkillGitDrafts lists the drafted versions that have no pull request yet: candidates a lesson
// proposal or the dream made and nothing activated. With ARKISM_SKILLS_GITOPS_DRAFTS=all, versions the
// dream activated on its own are listed too, so every draft is reviewed in Git.
func (s *Service) ListSkillGitDrafts(ctx context.Context, token string, scope Scope, limit int) (SkillGitDraftPage, error) {
	if _, err := s.humanSkillGitops(ctx, token, "read:skill_versions", scope, ""); err != nil {
		return SkillGitDraftPage{}, err
	}
	statuses := []string{"candidate"}
	if host.Env("ARKISM_SKILLS_GITOPS_DRAFTS", "") == "all" {
		statuses = append(statuses, statusActive)
	}
	out := SkillGitDraftPage{Items: []SkillGitDraft{}}
	for _, status := range statuses {
		rows, err := s.Repo.ListRecordsByStatus(ctx, scope, colSkillVersions, status, skillGitDraftScan)
		if err != nil {
			return out, err
		}
		for _, v := range rows {
			if gitDraftListed(v) && s.readableSkillVersion(ctx, token, scope, v) {
				out.Items = append(out.Items, skillGitDraft(v))
			}
		}
	}
	slices.SortFunc(out.Items, func(a, b SkillGitDraft) int { return a.CreatedAt.Compare(b.CreatedAt) })
	out.Items = out.Items[:min(limit, len(out.Items))]
	return out, nil
}

func gitDraftListed(v Record) bool {
	if v.SkillGitPR != nil || v.ContentErased || v.PrivacyQuarantined || v.Analysis == nil || len(v.Sources) == 0 {
		return false
	}
	if v.Status == statusActive {
		return v.DreamPromoted != ""
	}
	return v.Kind == proposedSkillKind
}

func (s *Service) readableSkillVersion(ctx context.Context, token string, scope Scope, v Record) bool {
	_, err := s.authorize(ctx, token, "read:skill_versions", scope, v.ID, "")
	return err == nil
}

func skillGitDraft(v Record) SkillGitDraft {
	d := SkillGitDraft{VersionID: v.ID, SkillID: v.SkillID, Status: v.Status, Name: v.Analysis.Name, Description: v.Analysis.Description,
		Problem: v.Analysis.Problem, BaseVersion: v.BaseVersion, Generator: v.Generator, Evidence: v.Relations, CreatedAt: v.CreatedAt}
	for _, ref := range v.Sources {
		d.SourceIDs = append(d.SourceIDs, ref.SourceID)
	}
	return d
}

// SkillGitPRInput records the pull request the host opened for a draft.
type SkillGitPRInput struct {
	Scope  Scope  `json:"scope"`
	URL    string `json:"url"`
	Branch string `json:"branch"`
}

var skillGitBranchRe = regexp.MustCompile(`^arkism/skill-[A-Za-z0-9._-]{1,180}$`)

func validSkillGitPR(in SkillGitPRInput) bool {
	if !validScope(in.Scope) || !skillGitBranchRe.MatchString(in.Branch) || strings.Contains(in.Branch, "..") {
		return false
	}
	if in.URL == "" {
		return true
	}
	return len(in.URL) <= 512 && strings.HasPrefix(in.URL, "https://") && strings.IndexFunc(in.URL, unicode.IsSpace) < 0 && !containsSecret(in.URL)
}

// RecordSkillGitPR stores the pull request on the draft version. Recording the same one again is a
// no-op, so a host that retries never opens a second pull request for the version.
func (s *Service) RecordSkillGitPR(ctx context.Context, token, id string, in SkillGitPRInput) (Record, error) {
	if !validSkillGitPR(in) || !validRunLabel(id, 256) {
		return Record{}, ErrInvalid
	}
	d, err := s.humanSkillGitops(ctx, token, "write:skill_versions", in.Scope, id)
	if err != nil {
		return Record{}, err
	}
	var out Record
	err = s.Repo.Transaction(ctx, func(ctx context.Context, tx Tx) error {
		v, err := tx.Get(ctx, colSkillVersions, in.Scope, id)
		if err != nil {
			return err
		}
		if v.SkillGitPR != nil {
			out = v
			if v.SkillGitPR.Branch != in.Branch || v.SkillGitPR.URL != in.URL {
				return ErrConflict
			}
			return nil
		}
		prev := v.Revision
		v.SkillGitPR = &SkillGitPR{URL: in.URL, Branch: in.Branch, RecordedAt: time.Now().UTC()}
		v.Revision, v.UpdatedAt = prev+1, time.Now().UTC()
		if err = tx.Replace(ctx, colSkillVersions, v, prev); err != nil {
			return err
		}
		out = v
		return audit(ctx, tx, in.Scope, d.PrincipalID, "gitops:pr:skill_versions", v.SkillID)
	})
	return out, err
}

// SkillGitActivation names a version the host imported from the merged branch.
type SkillGitActivation struct {
	SkillID   string `json:"skill_id"`
	VersionID string `json:"version_id"`
}

// SkillGitMergeInput is one sync of the skills branch at a commit: the versions it imported and
// the skills whose folders the branch no longer has.
type SkillGitMergeInput struct {
	Scope      Scope                `json:"scope"`
	Repository string               `json:"repository"`
	CommitSHA  string               `json:"commit_sha"`
	Activate   []SkillGitActivation `json:"activate"`
	Retire     []string             `json:"retire"`
}

// SkillGitMergeItem is what happened to one skill: activated, already_active, retired,
// already_retired or refused (reason says why; a refused item stays as it was).
type SkillGitMergeItem struct {
	SkillID   string `json:"skill_id"`
	VersionID string `json:"version_id,omitempty"`
	State     string `json:"state"`
	Reason    string `json:"reason,omitempty"`
}

// SkillGitMergeResult reports every item of one merge sync.
type SkillGitMergeResult struct {
	Commit   string              `json:"commit"`
	Approver string              `json:"approver"`
	Items    []SkillGitMergeItem `json:"items"`
}

var fullGitSHA = regexp.MustCompile(`^[0-9a-f]{40}$`)

const skillGitMergeMax = 500

func invalidSkillGitMerge(in SkillGitMergeInput) bool {
	if !validScope(in.Scope) || !fullGitSHA.MatchString(in.CommitSHA) || !validRunLabel(in.Repository, 512) || containsSecret(in.Repository) {
		return true
	}
	if len(in.Activate) > skillGitMergeMax || len(in.Retire) > skillGitMergeMax {
		return true
	}
	for _, a := range in.Activate {
		if !validRunLabel(a.SkillID, 256) || !validRunLabel(a.VersionID, 256) {
			return true
		}
	}
	return slices.ContainsFunc(in.Retire, func(id string) bool { return !validRunLabel(id, 256) })
}

// ApplySkillGitMerge makes the merged versions active and retires the skills whose folders were
// deleted. A merge is the approval, so no evaluation is asked for; the dependency check still runs
// and a refused item is reported, not activated. Every change is audited (gitops:apply:skills,
// gitops:retire:skills) and stays reversible: rollback to the version it replaced, or the skill's
// availability switch. The queued webhook pushes are cleared once the sync is in.
func (s *Service) ApplySkillGitMerge(ctx context.Context, token string, in SkillGitMergeInput) (SkillGitMergeResult, error) {
	if invalidSkillGitMerge(in) {
		return SkillGitMergeResult{}, ErrInvalid
	}
	d, err := s.humanSkillGitops(ctx, token, "apply:skills", in.Scope, "")
	if err != nil {
		return SkillGitMergeResult{}, err
	}
	out := SkillGitMergeResult{Commit: in.CommitSHA, Approver: skillGitApprover(in.CommitSHA), Items: []SkillGitMergeItem{}}
	for _, a := range in.Activate {
		item, err := s.gitActivate(ctx, token, d, in, a)
		if err != nil {
			return out, err
		}
		out.Items = append(out.Items, item)
	}
	for _, id := range in.Retire {
		item, err := s.gitRetire(ctx, token, d, in, id)
		if err != nil {
			return out, err
		}
		out.Items = append(out.Items, item)
	}
	s.skillGitSyncs.clear()
	return out, nil
}

func skillGitApprover(sha string) string { return "git merge " + sha }

// gitRefusal turns an expected refusal into a reported item; any other error stops the sync.
func gitRefusal(item SkillGitMergeItem, err error) (SkillGitMergeItem, error) {
	var reason reasonError
	switch {
	case errors.As(err, &reason):
		item.State, item.Reason = "refused", reason.detail
	case errors.Is(err, ErrNotFound):
		item.State, item.Reason = "refused", "not_found"
	case errors.Is(err, ErrDenied):
		item.State, item.Reason = "refused", "access_denied"
	case errors.Is(err, ErrConflict):
		item.State, item.Reason = "refused", "conflict"
	default:
		return item, err
	}
	return item, nil
}

func (s *Service) gitActivate(ctx context.Context, token string, d Decision, in SkillGitMergeInput, a SkillGitActivation) (SkillGitMergeItem, error) {
	item := SkillGitMergeItem{SkillID: a.SkillID, VersionID: a.VersionID}
	if _, err := s.authorize(ctx, token, "apply:skills", in.Scope, a.SkillID, ""); err != nil {
		return gitRefusal(item, err)
	}
	err := s.Repo.Transaction(ctx, func(ctx context.Context, tx Tx) error {
		state, err := gitActivateInTx(ctx, tx, d, in, a)
		item.State = state
		return err
	})
	if err != nil {
		return gitRefusal(item, err)
	}
	return item, nil
}

// gitActivateInTx activates one merged version. A version the import already made active (a new
// skill) is stamped with the merge; a candidate replaces the active version.
func gitActivateInTx(ctx context.Context, tx Tx, d Decision, in SkillGitMergeInput, a SkillGitActivation) (string, error) {
	skill, v, err := gitMergeTarget(ctx, tx, in.Scope, a)
	if err != nil {
		return "", err
	}
	approver := skillGitApprover(in.CommitSHA)
	if skill.ActiveVersion == v.ID && skill.Status == statusActive && v.ApprovedBy == approver {
		return "already_active", nil
	}
	if v.Status != "candidate" && skill.ActiveVersion != v.ID {
		return "", reasonError{ErrConflict, "version_not_candidate"}
	}
	if err = checkSkillDependencies(ctx, tx, in.Scope, a.SkillID, v.SkillDependencies); err != nil {
		return "", err
	}
	if skill.ActiveVersion != "" && skill.ActiveVersion != v.ID {
		if err = supersedeSkillVersion(ctx, tx, in.Scope, skill.ActiveVersion); err != nil {
			return "", err
		}
	}
	if err = stampGitMergeVersion(ctx, tx, v, in.CommitSHA); err != nil {
		return "", err
	}
	if err = activateGitSkillHeader(ctx, tx, d, skill, v.ID); err != nil {
		return "", err
	}
	return "activated", audit(ctx, tx, in.Scope, d.PrincipalID, "gitops:apply:skills", a.SkillID)
}

func gitMergeTarget(ctx context.Context, tx Tx, scope Scope, a SkillGitActivation) (Record, Record, error) {
	skill, err := tx.Get(ctx, colSkills, scope, a.SkillID)
	if err != nil {
		return skill, Record{}, err
	}
	v, err := tx.Get(ctx, colSkillVersions, scope, a.VersionID)
	if err != nil {
		return skill, v, err
	}
	if v.SkillID != a.SkillID || v.Analysis == nil || v.ContentErased || v.PrivacyQuarantined {
		return skill, v, reasonError{ErrConflict, "version_mismatch"}
	}
	if skill.PrivacyQuarantined || skill.Status != statusActive && skill.Status != skillStatusDeprecated {
		return skill, v, reasonError{ErrConflict, "skill_unavailable"}
	}
	return skill, v, nil
}

func stampGitMergeVersion(ctx context.Context, tx Tx, v Record, sha string) error {
	prev := v.Revision
	v.Status, v.ApprovedBy, v.SkillGitMerge = statusActive, skillGitApprover(sha), sha
	v.Revision, v.UpdatedAt = prev+1, time.Now().UTC()
	if err := tx.Replace(ctx, colSkillVersions, v, prev); err != nil {
		return err
	}
	return enqueue(ctx, tx, colSkillVersions, v)
}

// activateGitSkillHeader points the skill at the merged version, restoring a skill whose folder a
// previous merge had removed.
func activateGitSkillHeader(ctx context.Context, tx Tx, d Decision, skill Record, versionID string) error {
	prev, restored := skill.Revision, skill.Status == skillStatusDeprecated
	skill.Status, skill.ActiveVersion = statusActive, versionID
	if !slices.Contains(skillHistory(skill), versionID) {
		skill.VersionHistory = append(skillHistory(skill), versionID)
	}
	skill.Revision, skill.UpdatedAt = prev+1, time.Now().UTC()
	if err := tx.Replace(ctx, colSkills, skill, prev); err != nil {
		return err
	}
	if restored {
		return recordDecision(ctx, tx, skill.Scope, d.PrincipalID, "skill_restored", skill.ID, "", "")
	}
	return nil
}

func (s *Service) gitRetire(ctx context.Context, token string, d Decision, in SkillGitMergeInput, id string) (SkillGitMergeItem, error) {
	item := SkillGitMergeItem{SkillID: id}
	if _, err := s.authorize(ctx, token, "apply:skills", in.Scope, id, ""); err != nil {
		return gitRefusal(item, err)
	}
	err := s.Repo.Transaction(ctx, func(ctx context.Context, tx Tx) error {
		state, err := gitRetireInTx(ctx, tx, d, in, id)
		item.State = state
		return err
	})
	if err != nil {
		return gitRefusal(item, err)
	}
	return item, nil
}

// gitRetireInTx retires (deprecates) a skill whose folder the merge deleted. Only a skill whose
// active version came from this repository is retired; the availability switch restores it.
func gitRetireInTx(ctx context.Context, tx Tx, d Decision, in SkillGitMergeInput, id string) (string, error) {
	skill, err := tx.Get(ctx, colSkills, in.Scope, id)
	if err != nil {
		return "", err
	}
	if skill.Status == skillStatusDeprecated {
		return "already_retired", nil
	}
	if skill.PrivacyQuarantined || skill.Status != statusActive || skill.ActiveVersion == "" {
		return "", reasonError{ErrConflict, "skill_unavailable"}
	}
	active, err := tx.Get(ctx, colSkillVersions, in.Scope, skill.ActiveVersion)
	if err != nil {
		return "", err
	}
	if active.SkillOrigin == nil || active.SkillOrigin.Repository != in.Repository {
		return "", reasonError{ErrConflict, "not_from_repository"}
	}
	prev := skill.Revision
	skill.Status, skill.Revision, skill.UpdatedAt = skillStatusDeprecated, prev+1, time.Now().UTC()
	if err = tx.Replace(ctx, colSkills, skill, prev); err != nil {
		return "", err
	}
	if err = recordDecision(ctx, tx, in.Scope, d.PrincipalID, "skill_trashed", id, "", ""); err != nil {
		return "", err
	}
	return "retired", audit(ctx, tx, in.Scope, d.PrincipalID, "gitops:retire:skills", id)
}

// gitMergeApprovedWithoutEvaluation: a merged version is served without an evaluation, like a
// dream-promoted one; the merge stands for the review.
func gitMergeApprovedWithoutEvaluation(r Record) bool {
	return r.SkillGitMerge != "" && r.ValidationID == "" && r.ApprovedBy == skillGitApprover(r.SkillGitMerge) && validAnalysis(r.Analysis)
}

// gitMergedVersion: a person's rollback goes back to a version a skills repository merge approved
// without asking for an evaluation, as the merge was its review (skill_gitops.go).
func (s *Service) gitMergedVersion(ctx context.Context, in ChangeInput, skillID string) bool {
	if in.VersionID == "" {
		return false
	}
	v, err := s.Repo.Get(ctx, colSkillVersions, in.Scope, in.VersionID)
	return err == nil && v.SkillID == skillID && gitMergeApprovedWithoutEvaluation(v)
}
