package memory

// One dream on demand (memoryd -consolidate): the worker principal runs one scope's dream now, under
// the same per-scope lock as the scheduled one, and gets its run report back. A dry run writes nothing:
// it lists, by id, what the deterministic stages would change (expiry, archiving), the episode groups
// the consolidate stage would hand the model, and how many proposals and review entries wait.
// The whole space (workspace/project) also covers its user and agent scopes holding memories,
// review entries or cleanup proposals that the worker may transition, each under its own lock.

import (
	"context"
	"errors"
	"time"
)

// ConsolidateReport is what memoryd -consolidate prints. Ids, counts and scores only, never memory text.
type ConsolidateReport struct {
	Scope  Scope `json:"scope"`
	DryRun bool  `json:"dry_run"`
	// Model is the dream model; "" means the generative stages (consolidate, insights, skills) do not run.
	Model           string             `json:"model"`
	OpenProposals   int                `json:"open_proposals"`
	Candidates      int                `json:"candidates"`
	Expire          []string           `json:"expire"`
	EpisodeClusters [][]string         `json:"episode_clusters"`
	Archive         []ArchiveCandidate `json:"archive"`
	// Run is the stored run report (execute only); undo it with POST /v1/dream_runs/{id}/undo.
	RunID string    `json:"run_id,omitempty"`
	Run   *DreamRun `json:"run,omitempty"`
	// SubScopes is one report per user or agent scope of a whole-space run, SkippedScopes those the
	// worker may not transition (reason access_denied) or whose run failed.
	SubScopes     []ConsolidateReport `json:"sub_scopes,omitempty"`
	SkippedScopes []ConsolidateSkip   `json:"skipped_scopes,omitempty"`
}

// ConsolidateSkip is a sub-scope a whole-space run left out, and why.
type ConsolidateSkip struct {
	Scope  Scope  `json:"scope"`
	Reason string `json:"reason"`
}

// consolidateCollections are the collections a dream reads; a sub-scope with none of them has nothing to tidy.
var consolidateCollections = []string{colMemories, "memory_candidates", colMaintenance}

// Consolidate runs the scope's dream once (dryRun false) or reports what it would change (dryRun true).
// Only a service principal (the worker) may: the same grants the scheduled dream needs.
func (s *Service) Consolidate(ctx context.Context, token string, scope Scope, dryRun bool) (ConsolidateReport, error) {
	out, err := s.consolidateOne(ctx, token, scope, dryRun)
	if err != nil || scope.UserID != "" || scope.AgentID != "" {
		return out, err
	}
	return out, s.consolidateSubScopes(ctx, token, scope, dryRun, &out)
}

// consolidateSubScopes runs (or plans) the dream of each user and agent scope of the space the worker
// may transition. A store that cannot list sub-scopes leaves the space's own report as it is.
func (s *Service) consolidateSubScopes(ctx context.Context, token string, space Scope, dryRun bool, out *ConsolidateReport) error {
	store, ok := s.Repo.(spaceStore)
	if !ok {
		return nil
	}
	subs, err := store.SpaceSubScopes(ctx, space, consolidateCollections, spaceSubScopeMax+1)
	if err == nil && len(subs) > spaceSubScopeMax {
		err = ErrUnavailable
	}
	if err != nil {
		return err
	}
	for _, sub := range subs {
		if sub.UserID == "" && sub.AgentID == "" {
			continue // the space's own scope ran above
		}
		report, e := s.consolidateOne(ctx, token, sub, dryRun)
		switch {
		case e == nil:
			out.SubScopes = append(out.SubScopes, report)
		case errors.Is(e, ErrDenied):
			out.SkippedScopes = append(out.SkippedScopes, ConsolidateSkip{Scope: sub, Reason: "access_denied"})
		case errors.Is(e, errDreamBusy):
			out.SkippedScopes = append(out.SkippedScopes, ConsolidateSkip{Scope: sub, Reason: "busy"})
		default:
			return e
		}
	}
	return nil
}

// consolidateOne runs or plans one scope's dream.
func (s *Service) consolidateOne(ctx context.Context, token string, scope Scope, dryRun bool) (ConsolidateReport, error) {
	out := ConsolidateReport{Scope: scope, DryRun: dryRun, Expire: []string{}, EpisodeClusters: [][]string{}, Archive: []ArchiveCandidate{}}
	if !validScope(scope) || s.Repo == nil {
		return out, ErrInvalid
	}
	who, err := s.authorize(ctx, token, "transition:"+colMemories, scope, "", "")
	if err != nil {
		return out, err
	}
	if who.Role != roleService {
		return out, ErrDenied
	}
	if s.DreamModel.Configured() && dreamConfig().modelCalls > 0 {
		out.Model = s.DreamModel.Model
	}
	if dryRun {
		return out, s.consolidatePlan(ctx, scope, &out)
	}
	err = s.withDreamLock(ctx, scope, func() error { return s.consolidateNow(ctx, token, scope, &out) })
	return out, err
}

// consolidateNow runs one dream with what the scheduled job remembers (skips already logged, the last
// full pass), so it repeats neither; the job itself is left to its schedule.
func (s *Service) consolidateNow(ctx context.Context, token string, scope Scope, out *ConsolidateReport) error {
	set := dreamConfig()
	set.auto = true // an operator asked for this run
	run := &DreamRun{Trigger: "manual", StartedAt: time.Now().UTC()}
	if job, err := s.Repo.Get(ctx, colJobs, scope, dreamJobID(scope)); err == nil && job.Dream != nil {
		run.seen, run.since = job.Dream.Skipped, job.Dream.Since
	}
	done, err := s.dream(ctx, token, scope, set, run)
	if err != nil {
		return err
	}
	out.Run, out.RunID = done, done.id
	return nil
}

// consolidatePlan fills the dry-run report from reads only.
func (s *Service) consolidatePlan(ctx context.Context, scope Scope, out *ConsolidateReport) error {
	now := archiveClock().UTC()
	proposals, err := s.Repo.ListRecordsByStatus(ctx, scope, colMaintenance, maintenanceOpen, maintenanceListLimit)
	if err != nil {
		return err
	}
	candidates, err := s.Repo.ListRecordsByStatus(ctx, scope, "memory_candidates", "candidate", dreamScanMax)
	if err != nil {
		return err
	}
	active, err := s.Repo.ListRecordsByStatus(ctx, scope, colMemories, statusActive, dreamScanMax)
	if err != nil {
		return err
	}
	out.OpenProposals, out.Candidates = len(proposals), len(candidates)
	pool := []Record{}
	for _, r := range active {
		if r.ExpiresAt != nil && !r.ExpiresAt.After(now) && r.ConflictID == "" {
			out.Expire = append(out.Expire, r.ID)
		}
		if dreamable(r, now) {
			pool = append(pool, r)
		}
	}
	out.EpisodeClusters = episodeIDs(episodeClusters(pool, now))
	out.Archive, err = s.archiveCandidates(ctx, scope, archiveConfig(), now)
	return err
}
