package memory

import (
	"context"
	"net/http"
	"slices"
	"strconv"
	"time"
)

// Canary evaluation compares the two arms over real recorded runs since the canary started:
// the success rate (a run is one trace of one agent; a cancelled use counts for neither side)
// and the tokens a load injects. With enough runs on both arms the canary is promoted through
// the ordinary apply path when it is not worse beyond the margins, else it is stopped. Both
// decisions are audited and reversible: a promotion by POST /v1/skills/{id}/rollback, a stop
// by starting a new canary.
const (
	skillCanaryMinSamples       = 30
	skillCanaryMargin           = 0.05
	skillCanaryTokenMargin      = 0.25
	skillCanaryPromote          = "promote"
	skillCanaryRollback         = "rollback"
	skillCanaryInsufficient     = "insufficient_samples"
	skillCanaryEvaluateMaxRuns  = 100000
	skillCanaryDefaultTrialSpan = 14 * 24 * time.Hour
)

type SkillCanaryStartInput struct {
	Scope         Scope     `json:"scope"`
	EventID       string    `json:"event_id"`
	CandidateID   string    `json:"candidate_id"`
	Runtime       string    `json:"runtime"`
	TrafficWeight int       `json:"traffic_weight"`
	EndsAt        time.Time `json:"ends_at,omitempty"`
}

type SkillCanaryEvaluateInput struct {
	Scope       Scope    `json:"scope"`
	MinSamples  int      `json:"min_samples,omitempty"`
	Margin      *float64 `json:"margin,omitempty"`
	TokenMargin *float64 `json:"token_margin,omitempty"`
	DryRun      bool     `json:"dry_run,omitempty"`
}

type SkillCanaryArmStats struct {
	VersionID      string  `json:"version_id"`
	Version        int     `json:"version"`
	Runs           int     `json:"runs"`
	Failed         int     `json:"failed"`
	SuccessRate    float64 `json:"success_rate"`
	InjectedTokens int     `json:"injected_tokens"`
}

type SkillCanaryEvaluation struct {
	Authority   string              `json:"authority"`
	SkillID     string              `json:"skill_id"`
	TrialID     string              `json:"trial_id"`
	Stable      SkillCanaryArmStats `json:"stable"`
	Canary      SkillCanaryArmStats `json:"canary"`
	MinSamples  int                 `json:"min_samples"`
	Margin      float64             `json:"margin"`
	TokenMargin float64             `json:"token_margin"`
	Decision    string              `json:"decision"`
	Applied     bool                `json:"applied"`
	Skill       *Ref                `json:"skill,omitempty"`
}

// StartSkillCanary starts a canary trial of an approved candidate at its current revision.
func (s *Service) StartSkillCanary(ctx context.Context, token, skillID string, in SkillCanaryStartInput) (Record, error) {
	if !validScope(in.Scope) || !validRunLabel(skillID, 256) || !validRunLabel(in.CandidateID, 256) {
		return Record{}, ErrInvalid
	}
	if _, err := s.authorize(ctx, token, "read:skill_versions", in.Scope, in.CandidateID, ""); err != nil {
		return Record{}, err
	}
	candidate, err := s.Repo.Get(ctx, colSkillVersions, in.Scope, in.CandidateID)
	if err != nil {
		return Record{}, err
	}
	ends := in.EndsAt
	if ends.IsZero() {
		ends = time.Now().UTC().Add(skillCanaryDefaultTrialSpan)
	}
	return s.StartSkillTrial(ctx, token, SkillTrialInput{Scope: in.Scope, EventID: in.EventID, SkillID: skillID, Runtime: in.Runtime, EndsAt: ends,
		Candidate: Ref{Collection: colSkillVersions, ID: candidate.ID, Revision: candidate.Revision}, Mode: skillTrialModeCanary, TrafficWeight: in.TrafficWeight})
}

func canaryEvaluateSettings(in SkillCanaryEvaluateInput) (int, float64, float64, bool) {
	minSamples, margin, tokenMargin := in.MinSamples, skillCanaryMargin, skillCanaryTokenMargin
	if minSamples == 0 {
		minSamples = skillCanaryMinSamples
	}
	if in.Margin != nil {
		margin = *in.Margin
	}
	if in.TokenMargin != nil {
		tokenMargin = *in.TokenMargin
	}
	ok := minSamples >= 1 && minSamples <= skillCanaryEvaluateMaxRuns && margin >= 0 && margin <= 1 && tokenMargin >= 0 && tokenMargin <= 10
	return minSamples, margin, tokenMargin, ok
}

// decideSkillCanary promotes a canary that is not worse than stable beyond the margins:
// success rate at most margin lower, injected tokens at most tokenMargin (relative) higher.
func decideSkillCanary(stable, canary SkillCanaryArmStats, minSamples int, margin, tokenMargin float64) string {
	if stable.Runs < minSamples || canary.Runs < minSamples {
		return skillCanaryInsufficient
	}
	if canary.SuccessRate+margin < stable.SuccessRate {
		return skillCanaryRollback
	}
	if float64(canary.InjectedTokens) > float64(stable.InjectedTokens)*(1+tokenMargin) {
		return skillCanaryRollback
	}
	return skillCanaryPromote
}

func canaryArmStats(versionID string, number int, instructions string, outcome [2]int) SkillCanaryArmStats {
	arm := SkillCanaryArmStats{VersionID: versionID, Version: number, Runs: outcome[0], Failed: outcome[1], InjectedTokens: estimateTokens(instructions)}
	if arm.Runs > 0 {
		arm.SuccessRate = float64(arm.Runs-arm.Failed) / float64(arm.Runs)
	}
	return arm
}

type skillRunOutcomeCounter interface {
	SkillRunOutcomes(context.Context, Scope, map[string]time.Time) (map[string][2]int, error)
}

// canaryState is what one evaluation reads in a single snapshot.
type canaryState struct {
	trial, parent  Record
	stable, canary ResolvedSkill
}

func readSkillCanary(ctx context.Context, tx Tx, scope Scope, skillID string) (canaryState, error) {
	pointer, err := tx.Get(ctx, colSkillTrials, scope, skillCanaryPointerID(scope, skillID))
	if err != nil {
		return canaryState{}, err
	}
	trial, live, err := liveSkillCanary(ctx, tx, pointer)
	if err != nil {
		return canaryState{}, err
	}
	if !live {
		return canaryState{}, ErrNotFound
	}
	parent, err := tx.Get(ctx, colSkills, scope, skillID)
	if err != nil {
		return canaryState{}, err
	}
	history := skillHistory(parent)
	stable, err := resolveSkillRef(ctx, tx, scope, skillID+"@"+strconv.Itoa(slices.Index(history, trial.SkillTrial.BaselineVersion)+1))
	if err != nil {
		return canaryState{}, err
	}
	canary, err := resolveSkillRef(ctx, tx, scope, skillID+"@"+strconv.Itoa(slices.Index(history, trial.SkillTrial.Candidate.ID)+1))
	if err != nil {
		return canaryState{}, err
	}
	if stable.Error != "" || canary.Error != "" || parent.ActiveVersion != trial.SkillTrial.BaselineVersion {
		return canaryState{}, ErrConflict
	}
	return canaryState{trial: trial, parent: parent, stable: stable, canary: canary}, nil
}

// EvaluateSkillCanary aggregates both arms and, unless dry_run, applies the decision.
func (s *Service) EvaluateSkillCanary(ctx context.Context, token, skillID string, in SkillCanaryEvaluateInput) (SkillCanaryEvaluation, error) {
	minSamples, margin, tokenMargin, ok := canaryEvaluateSettings(in)
	if !ok || !validScope(in.Scope) || !validRunLabel(skillID, 256) {
		return SkillCanaryEvaluation{}, ErrInvalid
	}
	d, err := s.authorize(ctx, token, "apply:skills", in.Scope, skillID, "")
	if err != nil {
		return SkillCanaryEvaluation{}, err
	}
	counter, supported := s.Repo.(skillRunOutcomeCounter)
	if !supported {
		return SkillCanaryEvaluation{}, ErrUnavailable
	}
	var state canaryState
	if err = s.Repo.Transaction(ctx, func(ctx context.Context, tx Tx) error {
		state, err = readSkillCanary(ctx, tx, in.Scope, skillID)
		return err
	}); err != nil {
		return SkillCanaryEvaluation{}, err
	}
	since := state.trial.CreatedAt
	outcomes, err := counter.SkillRunOutcomes(ctx, in.Scope, map[string]time.Time{state.stable.VersionID: since, state.canary.VersionID: since})
	if err != nil {
		return SkillCanaryEvaluation{}, err
	}
	out := SkillCanaryEvaluation{Authority: AuthorityDataOnly, SkillID: skillID, TrialID: state.trial.ID, MinSamples: minSamples, Margin: margin, TokenMargin: tokenMargin,
		Stable: canaryArmStats(state.stable.VersionID, state.stable.Version, state.stable.Instructions, outcomes[state.stable.VersionID]),
		Canary: canaryArmStats(state.canary.VersionID, state.canary.Version, state.canary.Instructions, outcomes[state.canary.VersionID])}
	out.Decision = decideSkillCanary(out.Stable, out.Canary, minSamples, margin, tokenMargin)
	if in.DryRun || out.Decision == skillCanaryInsufficient {
		return out, nil
	}
	return s.applySkillCanaryDecision(ctx, token, d, in.Scope, state, out)
}

// applySkillCanaryDecision promotes through ApplySkill or stops the canary trial, then audits.
func (s *Service) applySkillCanaryDecision(ctx context.Context, token string, d Decision, scope Scope, state canaryState, out SkillCanaryEvaluation) (SkillCanaryEvaluation, error) {
	if out.Decision == skillCanaryPromote {
		skill, err := s.ApplySkill(ctx, token, out.SkillID, ChangeInput{Scope: scope, ExpectedRevision: state.parent.Revision, VersionID: state.canary.VersionID}, false)
		if err != nil {
			return out, err
		}
		out.Skill = &Ref{Collection: colSkills, ID: skill.ID, Revision: skill.Revision}
	} else {
		if _, err := s.StopSkillTrial(ctx, token, state.trial.ID, SkillTrialStopInput{Scope: scope, SkillID: out.SkillID, ExpectedRevision: state.trial.Revision}); err != nil {
			return out, err
		}
	}
	out.Applied = true
	err := s.Repo.Transaction(bindRequestActor(ctx, d), func(ctx context.Context, tx Tx) error {
		return audit(ctx, tx, scope, d.PrincipalID, "evaluate:skill_canary:"+out.Decision, state.trial.ID)
	})
	return out, err
}

func skillCanaryRoutes(mux routeRegistrar, s *Service) {
	mux.HandleFunc("POST /v1/skills/{id}/canary", func(w http.ResponseWriter, r *http.Request) {
		var in SkillCanaryStartInput
		if !decode(w, r, &in) {
			return
		}
		out, e := s.StartSkillCanary(r.Context(), bearer(r), r.PathValue("id"), in)
		respond(w, out, e)
	})
	mux.HandleFunc("POST /v1/skills/{id}/canary/evaluate", func(w http.ResponseWriter, r *http.Request) {
		var in SkillCanaryEvaluateInput
		if !decode(w, r, &in) {
			return
		}
		out, e := s.EvaluateSkillCanary(r.Context(), bearer(r), r.PathValue("id"), in)
		respond(w, out, e)
	})
}
