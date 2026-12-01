package memory

import (
	"context"
	"path"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"gopkg.in/yaml.v3"
)

// The immutable approved SKILL.md also carries the policy for versions
// imported before the router understood disable-model-invocation.
func (s *Service) filterManualSkillRoutes(ctx context.Context, in SearchInput, candidates []SkillCandidate, versions map[string]Record, known map[string]bool) ([]SkillCandidate, error) {
	ids := make([]string, 0, len(candidates))
	for _, c := range candidates {
		v := versions[c.ID]
		if len(v.Sources) > 0 {
			ids = append(ids, v.Sources[0].SourceID)
		}
	}
	if len(ids) == 0 {
		return candidates, nil
	}
	sources, err := s.Repo.SourceMetadata(ctx, in.Scope, ids, true)
	if err != nil {
		return nil, err
	}
	byID := make(map[string]Record, len(sources))
	for _, src := range sources {
		byID[src.ID] = src
	}
	if in.skillBodyLimit != nil {
		candidates = filterSkillLoadBudget(in.Query, *in.skillBodyLimit, candidates, versions, byID, known)
	}
	return selectManualInvocations(in.Query, candidates, versions, byID, known), nil
}

// A named skill that cannot be loaded must not silently select an unrelated fallback.
func filterSkillLoadBudget(query string, limit int, candidates []SkillCandidate, versions, sources map[string]Record, known map[string]bool) []SkillCandidate {
	namedUnavailable := false
	kept := slices.DeleteFunc(candidates, func(c SkillCandidate) bool {
		refs := versions[c.ID].Sources
		if len(refs) == 0 || utf8.RuneCountInString(sources[refs[0].SourceID].Text) <= limit {
			return false
		}
		namedUnavailable = namedUnavailable || explicitSkillRequest(query, c)
		delete(known, c.ID)
		return true
	})
	return filterExplicitSkills(query, kept, known, namedUnavailable)
}

func selectManualInvocations(query string, candidates []SkillCandidate, versions, byID map[string]Record, known map[string]bool) []SkillCandidate {
	named := map[string]bool{}
	for _, c := range candidates {
		v := versions[c.ID]
		if len(v.Sources) == 0 {
			continue
		}
		src, ok := byID[v.Sources[0].SourceID]
		if !ok || !live(src) || src.ContentErased {
			delete(known, c.ID)
			continue
		}
		policy := skillInvocationPolicy(src.Text)
		if policy.Manual {
			if namesManualSkill(query, c.SkillID) || (policy.Name != "" && namesManualSkill(query, policy.Name)) {
				named[c.ID] = true
			} else {
				delete(known, c.ID)
			}
		}
	}
	return slices.DeleteFunc(candidates, func(c SkillCandidate) bool {
		if len(named) > 0 && !named[c.ID] {
			delete(known, c.ID)
		}
		return !known[c.ID]
	})
}

type invocationPolicy struct {
	Name   string `yaml:"name"`
	Manual bool   `yaml:"disable-model-invocation"`
}

func namesManualSkill(query, id string) bool {
	name := path.Base(id)
	q := strings.TrimSpace(query)
	if strings.EqualFold(q, id) || strings.EqualFold(q, name) {
		return true
	}
	command := skillCommand(q)
	return command != "" && (strings.EqualFold(command, name) || strings.EqualFold(command, id))
}

var skillCommandName = regexp.MustCompile(`^[\pL\pN_-][\pL\pN_.-]*(?:/[\pL\pN_-][\pL\pN_.-]*)*$`)

func skillCommand(query string) string {
	words := strings.Fields(query)
	if len(words) == 0 || len(words[0]) < 2 || !strings.ContainsAny(words[0][:1], "/@$") {
		return ""
	}
	cmd := words[0][1:]
	if len(cmd) > 256 || !skillCommandName.MatchString(cmd) {
		return ""
	}
	return cmd
}

var skillHeaderEnd = regexp.MustCompile(`(?m)^---[ \t]*\r?$`)

func skillInvocationPolicy(text string) invocationPolicy {
	const key = "disable-model-invocation"
	text = strings.TrimPrefix(text, "\ufeff")
	if !strings.Contains(text, key) {
		return invocationPolicy{}
	}
	first, rest, ok := strings.Cut(text, "\n")
	if !ok || strings.TrimSuffix(first, "\r") != "---" {
		return invocationPolicy{}
	}
	end := skillHeaderEnd.FindStringIndex(rest)
	if end == nil || !strings.Contains(rest[:end[0]], key) {
		return invocationPolicy{}
	}
	var policy invocationPolicy
	if yaml.Unmarshal([]byte(rest[:end[0]]), &policy) != nil {
		return invocationPolicy{Manual: true}
	}
	return policy
}
