package memory

import (
	"context"
	"errors"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"gopkg.in/yaml.v3"
)

// Skill dependencies are declared in SKILL.md front matter:
//
//	requires: ["category/name", ...]   prerequisites load_skill can include before the skill
//	recommends: ["category/name", ...] related skills, shown but never loaded automatically
//
// The parsed list is stored on the skill version when it is imported. Making a version active
// (import or apply) refuses a requires cycle; a target that does not exist is allowed and
// reported as missing, since it may be imported later.

const (
	SkillRequires    = "requires"
	SkillRecommended = "recommended"

	maxSkillDependencies   = 32   // per relation
	maxSkillDependencyID   = 256  // bytes
	maxSkillDependencyWalk = 2048 // skills visited by one cycle check
)

// SkillDependency is one declared edge from a skill version to another skill.
type SkillDependency struct {
	SkillID  string `json:"skill_id" bson:"skill_id"`
	Relation string `json:"relation" bson:"relation"`
}

var skillFrontMatterRx = regexp.MustCompile(`(?s)\A\x{FEFF}?---\r?\n(.*?)\r?\n---(?:\r?\n|\z)`)

// ParseSkillDependencies reads requires and recommends from SKILL.md front matter. Only those two
// keys are parsed, so an otherwise loose front matter (an unquoted colon in a description) still
// yields its dependencies. A skill named under both relations is required. Invalid ids are dropped.
func ParseSkillDependencies(text string) []SkillDependency {
	m := skillFrontMatterRx.FindStringSubmatch(text)
	if m == nil {
		return nil
	}
	lines := strings.Split(strings.ReplaceAll(m[1], "\r\n", "\n"), "\n")
	requires := frontMatterList(lines, "requires")
	var out []SkillDependency
	for _, id := range requires {
		out = append(out, SkillDependency{SkillID: id, Relation: SkillRequires})
	}
	for _, id := range frontMatterList(lines, "recommends") {
		if !slices.Contains(requires, id) {
			out = append(out, SkillDependency{SkillID: id, Relation: SkillRecommended})
		}
	}
	return out
}

// frontMatterList is the string list under a top-level key: a flow list, a block list or one string.
func frontMatterList(lines []string, key string) []string {
	var block []string
	for _, line := range lines {
		switch {
		case block == nil && strings.HasPrefix(line, key+":"):
			block = []string{line}
		case block != nil && (line == "" || line[0] == ' ' || line[0] == '\t' || line[0] == '-'):
			block = append(block, line)
		case block != nil:
			return dependencyIDs(block, key)
		}
	}
	return dependencyIDs(block, key)
}

func dependencyIDs(block []string, key string) []string {
	if block == nil {
		return nil
	}
	var doc map[string]any
	if yaml.Unmarshal([]byte(strings.Join(block, "\n")), &doc) != nil {
		return nil
	}
	var raw []any
	switch v := doc[key].(type) {
	case string:
		raw = []any{v}
	case []any:
		raw = v
	}
	var ids []string
	for _, item := range raw {
		id, ok := item.(string)
		id = strings.TrimSpace(id)
		if ok && validDependencyID(id) && !slices.Contains(ids, id) && len(ids) < maxSkillDependencies {
			ids = append(ids, id)
		}
	}
	return ids
}

func validDependencyID(id string) bool {
	if id == "" || len(id) > maxSkillDependencyID || strings.Contains(id, "@") {
		return false
	}
	return !strings.ContainsFunc(id, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) })
}

// RequiredSkillIDs is the requires relation of deps, in declaration order.
func RequiredSkillIDs(deps []SkillDependency) []string {
	var ids []string
	for _, d := range deps {
		if d.Relation == SkillRequires {
			ids = append(ids, d.SkillID)
		}
	}
	return ids
}

// SkillDependencyCycle walks requires edges from root and returns the first cycle it meets as
// a path that starts and ends at the same skill (a -> b -> a), or nil when there is none.
func SkillDependencyCycle(root string, requires func(id string) ([]string, error)) ([]string, error) {
	done := map[string]bool{}
	var stack []string
	var visit func(id string) ([]string, error)
	visit = func(id string) ([]string, error) {
		if at := slices.Index(stack, id); at >= 0 {
			return append(slices.Clone(stack[at:]), id), nil
		}
		if done[id] {
			return nil, nil
		}
		if len(done) >= maxSkillDependencyWalk {
			return nil, invalidf("requires: more than %d skills in the dependency graph", maxSkillDependencyWalk)
		}
		next, err := requires(id)
		if err != nil {
			return nil, err
		}
		stack = append(stack, id)
		for _, dep := range next {
			if cycle, err := visit(dep); cycle != nil || err != nil {
				return cycle, err
			}
		}
		stack = stack[:len(stack)-1]
		done[id] = true
		return nil, nil
	}
	return visit(root)
}

// ErrSkillDependencyCycle is returned by SkillDependencyOrder for a graph that has a cycle.
var ErrSkillDependencyCycle = errors.New("skill_dependency_cycle")

// SkillDependencyOrder sorts root and every skill it transitively requires with Kahn's
// algorithm: prerequisites first, root last, ties by id so the order is stable. Skills absent
// from requires have no prerequisites.
func SkillDependencyOrder(root string, requires map[string][]string) ([]string, error) {
	pending := map[string]int{} // unmet prerequisites of each reachable skill
	dependents := map[string][]string{}
	queue := []string{root}
	for len(queue) > 0 {
		id := queue[0]
		queue = queue[1:]
		if _, seen := pending[id]; seen {
			continue
		}
		deps := slices.Compact(slices.Sorted(slices.Values(requires[id])))
		pending[id] = len(deps)
		for _, dep := range deps {
			dependents[dep] = append(dependents[dep], id)
			queue = append(queue, dep)
		}
	}
	var ready, order []string
	for id, n := range pending {
		if n == 0 {
			ready = append(ready, id)
		}
	}
	for len(ready) > 0 {
		slices.Sort(ready)
		id := ready[0]
		ready = ready[1:]
		order = append(order, id)
		for _, next := range dependents[id] {
			if pending[next]--; pending[next] == 0 {
				ready = append(ready, next)
			}
		}
	}
	if len(order) != len(pending) {
		return order, ErrSkillDependencyCycle
	}
	return order, nil
}

// activeSkillRequires is what the active version of a stored skill requires; nothing for a
// skill that does not exist or has no active version.
func activeSkillRequires(ctx context.Context, tx Tx, scope Scope, id string) ([]string, error) {
	parent, err := tx.Get(ctx, colSkills, scope, id)
	if errors.Is(err, ErrNotFound) || err == nil && parent.ActiveVersion == "" {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	version, err := tx.Get(ctx, colSkillVersions, scope, parent.ActiveVersion)
	if errors.Is(err, ErrNotFound) {
		return nil, nil
	}
	return RequiredSkillIDs(version.SkillDependencies), err
}

// checkSkillDependencies refuses making a version of skillID with deps active when its
// requires would close a cycle with the skills active now.
func checkSkillDependencies(ctx context.Context, tx Tx, scope Scope, skillID string, deps []SkillDependency) error {
	requires := RequiredSkillIDs(deps)
	if len(requires) == 0 {
		return nil
	}
	cycle, err := SkillDependencyCycle(skillID, func(id string) ([]string, error) {
		if id == skillID {
			return requires, nil
		}
		return activeSkillRequires(ctx, tx, scope, id)
	})
	if err != nil {
		return err
	}
	if cycle != nil {
		return reasonError{ErrConflict, "skill_dependency_cycle: " + strings.Join(cycle, " -> ")}
	}
	return nil
}

// missingSkillDependencies lists the declared skills that have no live active version here.
func missingSkillDependencies(ctx context.Context, tx Tx, scope Scope, deps []SkillDependency) ([]string, error) {
	var missing []string
	for _, d := range deps {
		parent, err := tx.Get(ctx, colSkills, scope, d.SkillID)
		if err != nil && !errors.Is(err, ErrNotFound) {
			return nil, err
		}
		if err != nil || parent.ActiveVersion == "" || !live(parent) {
			missing = append(missing, d.SkillID)
		}
	}
	return missing, nil
}
