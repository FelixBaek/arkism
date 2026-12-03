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

// The queue holds only the two selected version references. Check the human's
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
	selected, refs, err := mergeReferences(in.Assist.Prompt)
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
	if len(page.Items) != 2 {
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

func mergeReferences(prompt string) ([]HandoffTransferSkill, []string, error) {
	var selected []HandoffTransferSkill
	dec := json.NewDecoder(strings.NewReader(prompt))
	dec.DisallowUnknownFields()
	if dec.Decode(&selected) != nil || dec.Decode(new(any)) != io.EOF || len(selected) != 2 || selected[0].SkillID == selected[1].SkillID {
		return nil, nil, ErrInvalid
	}
	refs := make([]string, 2)
	for i, sel := range selected {
		if !validRunLabel(sel.SkillID, 256) || strings.Contains(sel.SkillID, "@") || !validRunLabel(sel.VersionID, 256) || !sourceHashPattern.MatchString(sel.ContentHash) {
			return nil, nil, ErrInvalid
		}
		refs[i] = sel.SkillID + "@latest-approved"
	}
	return selected, refs, nil
}

// Open only the pinned inputs of a live human-requested preview, under the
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
	if r.CreatedByType != roleHuman || r.CrewAssist == nil || r.CrewAssist.LocalPreview || r.CrewAssist.Kind != "merge_skills" || expireAssist(r, time.Now()).CrewAssist.Status != "pending" {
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
