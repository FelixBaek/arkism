package memory

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"regexp"
	"slices"
	"strconv"
	"time"
)

// A canary is a trial (mode canary) that serves its approved candidate to a fixed share of
// sessions without an explicit trial_id. One canary per skill: a pointer record in the trial
// collection names the current one. The arm is a stable hash of (session, skill), so a session
// keeps its arm, and the router's session pin keeps the version it was first served.
const (
	skillTrialModeCanary = "canary"
	skillCanaryKind      = "skill_canary"
	skillCanaryArmStable = "stable"
	skillCanaryArmCanary = "canary"
)

var canarySessionPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

// SkillCanaryAssignment says which arm served a latest-approved load while a canary ran.
type SkillCanaryAssignment struct {
	TrialID       string `json:"trial_id"`
	Arm           string `json:"arm"`
	TrafficWeight int    `json:"traffic_weight"`
}

func skillCanaryPointerID(scope Scope, skillID string) string {
	return "canary-" + ContentHash(structuredText(scope)+"/"+skillID)
}

// skillCanaryBucket is 0..99, stable for one session and skill.
func skillCanaryBucket(session, skillID string) int {
	sum := sha256.Sum256([]byte(session + "\x00" + skillID))
	return int(binary.BigEndian.Uint64(sum[:8]) % 100)
}

func skillCanaryArm(session, skillID string, weight int) string {
	if skillCanaryBucket(session, skillID) < weight {
		return skillCanaryArmCanary
	}
	return skillCanaryArmStable
}

func validSkillTrialMode(in SkillTrialInput) bool {
	if in.Mode == "" {
		return in.TrafficWeight == 0
	}
	return in.Mode == skillTrialModeCanary && in.TrafficWeight >= 0 && in.TrafficWeight <= 100
}

// liveSkillCanary reports whether the trial a pointer names still runs as a canary.
func liveSkillCanary(ctx context.Context, tx Tx, pointer Record) (Record, bool, error) {
	if pointer.Kind != skillCanaryKind || pointer.Target == nil || pointer.Status != "active" {
		return Record{}, false, nil
	}
	trial, err := tx.Get(ctx, colSkillTrials, pointer.Scope, pointer.Target.ID)
	if errors.Is(err, ErrNotFound) {
		return Record{}, false, nil
	}
	if err != nil {
		return Record{}, false, err
	}
	if trial.SkillTrial == nil || trial.SkillTrial.Mode != skillTrialModeCanary || trial.SkillID != pointer.SkillID {
		return Record{}, false, nil
	}
	state, err := skillTrialTerminal(ctx, tx, trial)
	if err != nil && !trialDomainError(err) {
		return Record{}, false, err
	}
	return trial, err == nil && state == "", nil
}

// pointSkillCanary makes trial the skill's canary; another live canary is a conflict.
func pointSkillCanary(ctx context.Context, tx Tx, trial Record) error {
	id := skillCanaryPointerID(trial.Scope, trial.SkillID)
	now := time.Now().UTC()
	target := Ref{Collection: colSkillTrials, ID: trial.ID, Revision: trial.Revision}
	prior, err := tx.Get(ctx, colSkillTrials, trial.Scope, id)
	if errors.Is(err, ErrNotFound) {
		return tx.Insert(ctx, colSkillTrials, Record{ID: id, Scope: trial.Scope, Kind: skillCanaryKind, Status: "active", Revision: 1, SkillID: trial.SkillID,
			Target: &target, CreatedBy: trial.CreatedBy, CreatedByType: trial.CreatedByType, CreatedAt: now, UpdatedAt: now})
	}
	if err != nil {
		return err
	}
	if running, live, e := liveSkillCanary(ctx, tx, prior); e != nil || live {
		if e != nil {
			return e
		}
		return reasonError{ErrConflict, "canary: skill " + trial.SkillID + " already has a live canary (trial " + running.ID + "); stop that trial or let its evaluation finish first"}
	}
	prev := prior.Revision
	prior.Kind, prior.Status, prior.Target = skillCanaryKind, "active", &target
	prior.Revision++
	prior.UpdatedAt = now
	return tx.Replace(ctx, colSkillTrials, prior, prev)
}

// activeSkillCanary is the skill's running canary for this runtime whose candidate is still eligible.
func activeSkillCanary(ctx context.Context, tx Tx, scope Scope, skillID, runtime string) (Record, bool, error) {
	pointer, err := tx.Get(ctx, colSkillTrials, scope, skillCanaryPointerID(scope, skillID))
	if errors.Is(err, ErrNotFound) {
		return Record{}, false, nil
	}
	if err != nil {
		return Record{}, false, err
	}
	trial, live, err := liveSkillCanary(ctx, tx, pointer)
	if err != nil || !live || trial.SkillTrial.Runtime != runtime {
		return Record{}, false, err
	}
	if _, err = skillTrialCandidate(ctx, tx, scope, skillID, trial.SkillTrial); err != nil {
		if trialDomainError(err) {
			err = nil
		}
		return Record{}, false, err
	}
	return trial, true, nil
}

// resolveSkillCanary is the ordinary resolve, except that a latest-approved ref of a skill
// with a live canary serves the arm the session hashes to.
func resolveSkillCanary(ctx context.Context, tx Tx, in SkillResolveInput, ref string) (ResolvedSkill, error) {
	item, err := resolveSkillRefWithFormats(ctx, tx, in.Scope, ref, in.IncludeFormats)
	id, number, ok := parseSkillRef(ref)
	if err != nil || item.Error != "" || !ok || number != 0 {
		return item, err
	}
	trial, found, err := activeSkillCanary(ctx, tx, in.Scope, id, in.Runtime)
	if err != nil || !found {
		return item, err
	}
	assignment := &SkillCanaryAssignment{TrialID: trial.ID, Arm: skillCanaryArm(in.CanarySession, id, trial.SkillTrial.TrafficWeight), TrafficWeight: trial.SkillTrial.TrafficWeight}
	if assignment.Arm == skillCanaryArmCanary {
		canary, err := resolveCanaryCandidate(ctx, tx, in, id, trial)
		if err != nil {
			return item, err
		}
		if canary.Error == "" {
			canary.Ref, canary.TrialID, canary.TrialStatus = ref, trial.ID, "active"
			item = canary
		} else {
			assignment.Arm = skillCanaryArmStable
		}
	}
	item.Canary = assignment
	return item, nil
}

func resolveCanaryCandidate(ctx context.Context, tx Tx, in SkillResolveInput, id string, trial Record) (ResolvedSkill, error) {
	parent, err := tx.Get(ctx, colSkills, in.Scope, id)
	if err != nil {
		return ResolvedSkill{}, err
	}
	number := slices.Index(skillHistory(parent), trial.SkillTrial.Candidate.ID) + 1
	return resolveSkillRefWithFormats(ctx, tx, in.Scope, id+"@"+strconv.Itoa(number), in.IncludeFormats)
}

// canaryResolveAllowed checks the canary pointer reads before a resolve consults them. A
// caller that may not read them is served as if no canary ran.
func (s *Service) canaryResolveAllowed(ctx context.Context, token string, in SkillResolveInput, actor Decision) bool {
	if in.CanarySession == "" {
		return false
	}
	for _, ref := range in.Refs {
		id, _, valid := parseSkillRef(ref)
		if !valid {
			continue
		}
		d, err := s.authorize(ctx, token, "read:"+colSkillTrials, in.Scope, skillCanaryPointerID(in.Scope, id), "")
		if err != nil || d.PrincipalID != actor.PrincipalID || d.Role != actor.Role {
			return false
		}
	}
	return true
}

func invalidCanaryResolveInput(in SkillResolveInput) bool {
	if in.CanarySession == "" {
		return in.TrialID == "" && in.Runtime != ""
	}
	return in.TrialID != "" || !canarySessionPattern.MatchString(in.CanarySession) || !trialRuntime(in.Runtime)
}
