package memory

import (
	"context"
	"encoding/json"
	"io"
	"slices"
	"strconv"
	"strings"
	"time"
)

// namesSkills: the prompt names approved skill versions, whose text the runner reads when it starts.
func (a CrewAssist) namesSkills() bool { return a.Kind == "merge_skills" || a.Kind == "explain_skill" }

// The queue holds only the selected version references. Check the human's
// access before allowing a runner to resolve them with its own credentials.
func (s *Service) resolveMergeSources(ctx context.Context, token string, in CrewAssistInput) ([]ResolvedSkill, error) {
	items, err := s.readMergeSources(ctx, token, in, true)
	if err != nil {
		return nil, err
	}
	for _, item := range items {
		v, err := s.Get(ctx, token, colSkillVersions, in.Scope, item.VersionID)
		if err != nil {
			return nil, err
		}
		if _, err = s.authorizeTransfer(ctx, token, "analyze:skills", in.Scope, item.SkillID, v.Sensitivity, "external:skill-analysis", item.Instructions, v.Sources); err != nil {
			return nil, err
		}
	}
	return items, nil
}

// Viewing a saved draft requires current read access to the pinned sources.
// Viewing alone does not transfer either source to a model.
func (s *Service) readMergeSources(ctx context.Context, token string, in CrewAssistInput, requireLatest bool) ([]ResolvedSkill, error) {
	selected, err := skillAssistPins(in.Assist)
	if err != nil {
		return nil, err
	}
	refs, err := latestSkillRefs(selected)
	if err != nil {
		return nil, err
	}
	if !requireLatest {
		for i, pin := range selected {
			refs[i], err = s.pinnedMergeRef(ctx, token, in.Scope, pin)
			if err != nil {
				return nil, err
			}
		}
	}
	page, err := s.ResolveSkills(ctx, token, SkillResolveInput{Scope: in.Scope, Refs: refs})
	if err != nil {
		return nil, err
	}
	if len(page.Items) != len(selected) {
		return nil, ErrConflict
	}
	for i, item := range page.Items {
		sel := selected[i]
		if item.Error != "" || item.Deprecated || (requireLatest && !item.LatestApproved) || item.SkillID != sel.SkillID || item.VersionID != sel.VersionID || item.ContentHash != sel.ContentHash || item.ContentHash != ContentHash(item.Instructions) {
			return nil, ErrConflict
		}
	}
	return page.Items, nil
}

func (s *Service) pinnedMergeRef(ctx context.Context, token string, scope Scope, pin HandoffTransferSkill) (string, error) {
	parent, err := s.Get(ctx, token, colSkills, scope, pin.SkillID)
	if err != nil {
		return "", err
	}
	index := slices.Index(skillHistory(parent), pin.VersionID)
	if index < 0 {
		return "", ErrConflict
	}
	return pin.SkillID + "@" + strconv.Itoa(index+1), nil
}

// skillAssistPins reads the versions a request names: two different skills to merge, or the one to explain
// together with the question about it.
func skillAssistPins(a CrewAssist) ([]HandoffTransferSkill, error) {
	dec := json.NewDecoder(strings.NewReader(a.Prompt))
	dec.DisallowUnknownFields()
	if a.Kind == "explain_skill" {
		var in struct {
			Skill    HandoffTransferSkill `json:"skill"`
			Question string               `json:"question"`
			Talk     string               `json:"talk"` // the conversation before the question
		}
		if dec.Decode(&in) != nil || dec.Decode(new(any)) != io.EOF || strings.TrimSpace(in.Question) == "" {
			return nil, ErrInvalid
		}
		return []HandoffTransferSkill{in.Skill}, nil
	}
	var pair []HandoffTransferSkill
	if dec.Decode(&pair) != nil || dec.Decode(new(any)) != io.EOF || len(pair) != 2 || pair[0].SkillID == pair[1].SkillID {
		return nil, ErrInvalid
	}
	return pair, nil
}

func latestSkillRefs(selected []HandoffTransferSkill) ([]string, error) {
	refs := make([]string, len(selected))
	for i, sel := range selected {
		if !validRunLabel(sel.SkillID, 256) || strings.Contains(sel.SkillID, "@") || !validRunLabel(sel.VersionID, 256) || !sourceHashPattern.MatchString(sel.ContentHash) {
			return nil, ErrInvalid
		}
		refs[i] = sel.SkillID + "@latest-approved"
	}
	return refs, nil
}

// Open only the pinned inputs of a live human request, under the
// runner's current read and external-transfer permissions.
func (s *Service) pendingMergeSources(ctx context.Context, token, id string, scope Scope) (map[string]any, error) {
	d, err := s.authorize(ctx, token, "write:"+colCrewRuns, scope, id, "")
	if err != nil {
		return nil, err
	}
	if d.Role != roleService && d.Role != roleAgent {
		return nil, ErrDenied
	}
	r, err := s.Repo.Get(ctx, colCrewAssists, scope, id)
	if err != nil {
		return nil, err
	}
	if r.CreatedByType != roleHuman || r.CrewAssist == nil || r.CrewAssist.LocalPreview || !r.CrewAssist.namesSkills() || expireAssist(r, time.Now()).CrewAssist.Status != "pending" {
		return nil, ErrConflict
	}
	items, err := s.resolveMergeSources(ctx, token, CrewAssistInput{Scope: scope, Assist: *r.CrewAssist})
	if err != nil {
		return nil, err
	}
	docs := make([]map[string]any, len(items))
	for i, v := range items {
		docs[i] = map[string]any{"ref": v.Ref, "skill_id": v.SkillID, "version_id": v.VersionID, "latest_approved": v.LatestApproved, "content_hash": v.ContentHash, "name": v.Name, "instructions": v.Instructions}
	}
	return map[string]any{"items": docs}, nil
}
