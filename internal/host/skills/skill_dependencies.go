package skills

import (
	"errors"
	"fmt"
	"math"
	"strings"

	"github.com/FelixBaek/arkism/internal/host"
	"github.com/FelixBaek/arkism/internal/memory"
)

// load_skill include_dependencies: the skills the loaded one requires (SKILL.md front matter
// `requires:`), transitively, are loaded too and returned prerequisites first. Each one goes
// through the same load as a direct load_skill, so the session's approved-version pins apply
// to it unchanged. `recommends:` is never loaded. With max_tokens the main body is always kept
// whole; prerequisites take the rest in order: the full body, else its one-line description,
// else only its id. Without include_dependencies the response is exactly the plain load.

// maxDependencyLoads bounds the skills one load_skill call may pull in besides the main one.
const maxDependencyLoads = 64

type dependencyOptions struct {
	include   bool
	maxTokens int
}

// loadDependencyOptions reads include_dependencies and max_tokens; both are optional.
func loadDependencyOptions(args map[string]any) (dependencyOptions, error) {
	var opts dependencyOptions
	if v, present := args["include_dependencies"]; present {
		include, ok := v.(bool)
		if !ok {
			return opts, errors.New("include_dependencies must be a boolean")
		}
		opts.include = include
	}
	if v, present := args["max_tokens"]; present && v != nil {
		n, ok := pyInt(v) // MCP arguments arrive as json.Number
		if !ok || n < 1 || n > math.MaxInt32 {
			return opts, errors.New("max_tokens must be a positive integer")
		}
		opts.maxTokens = int(n)
	}
	return opts, nil
}

// dependencyLoad is one prerequisite: the plain load_skill result, or why it could not be loaded.
type dependencyLoad struct {
	out host.Obj
	err error
}

// loadSkillWithDependencies is load_skill plus its transitive prerequisites.
func loadSkillWithDependencies(skillID, trialID string, opts dependencyOptions) (host.Obj, error) {
	main, err := loadCatalogSkill(skillID, trialID)
	if err != nil {
		return nil, err
	}
	mainID, body := pyStr(field(main, "id")), str(field(main, "content"))
	requires, loads := loadPrerequisites(mainID, body)
	order, err := memory.SkillDependencyOrder(mainID, requires)
	if err != nil {
		cycle, _ := memory.SkillDependencyCycle(mainID, func(id string) ([]string, error) { return requires[id], nil })
		return nil, fmt.Errorf("skill_dependency_cycle: %s; not loaded", strings.Join(cycle, " -> "))
	}
	packed, used := packDependencies(order[:len(order)-1], loads, opts.maxTokens, host.EstimateTokens(body))
	main.Set("dependencies", packed)
	main.Set("dependency_order", stringsAny(order))
	if opts.maxTokens > 0 {
		main.Set("token_budget", host.Obj{{Key: "max_tokens", Value: opts.maxTokens}, {Key: "estimated_tokens", Value: used},
			{Key: "estimator", Value: "approximate: about 4 ASCII characters or 1 other character per token"}})
	}
	return main, nil
}

// loadPrerequisites loads every skill mainID transitively requires, breadth first, and returns
// the requires graph it saw. A skill that cannot be loaded has no known prerequisites.
func loadPrerequisites(mainID, body string) (map[string][]string, map[string]dependencyLoad) {
	requires := map[string][]string{mainID: memory.RequiredSkillIDs(memory.ParseSkillDependencies(body))}
	loads := map[string]dependencyLoad{}
	queue := append([]string(nil), requires[mainID]...)
	for len(queue) > 0 {
		id := queue[0]
		queue = queue[1:]
		if _, seen := loads[id]; seen || id == mainID {
			continue
		}
		if len(loads) >= maxDependencyLoads {
			loads[id] = dependencyLoad{err: fmt.Errorf("dependency_limit: more than %d prerequisite skills", maxDependencyLoads)}
			continue
		}
		out, err := loadCatalogSkill(id, "")
		loads[id] = dependencyLoad{out, err}
		if err == nil {
			requires[id] = memory.RequiredSkillIDs(memory.ParseSkillDependencies(str(field(out, "content"))))
			queue = append(queue, requires[id]...)
		}
	}
	return requires, loads
}

// packDependencies fills the token budget left after the main body with the prerequisites in
// order. maxTokens 0 is no budget: every loaded prerequisite is returned whole.
func packDependencies(order []string, loads map[string]dependencyLoad, maxTokens, mainTokens int) ([]any, int) {
	used := mainTokens
	fits := func(text string) bool { return maxTokens <= 0 || used+host.EstimateTokens(text) <= maxTokens }
	packed := make([]any, 0, len(order))
	for _, id := range order {
		dep := loads[id]
		entry := host.Obj{{Key: "id", Value: id}, {Key: "relation", Value: memory.SkillRequires}}
		if dep.err != nil {
			entry = append(entry, host.KV{Key: "included", Value: "id_only"}, host.KV{Key: "error", Value: dep.err.Error()})
			packed = append(packed, entry)
			continue
		}
		ref := pyStr(field(dep.out, "ref"))
		entry = append(entry, host.KV{Key: "version", Value: field(dep.out, "version")}, host.KV{Key: "ref", Value: ref})
		content, summary := str(field(dep.out, "content")), str(loadedSkills[ref].item["description"])
		switch {
		case fits(content):
			used += host.EstimateTokens(content)
			entry = append(entry, host.KV{Key: "included", Value: "full"}, host.KV{Key: "content", Value: content})
		case summary != "" && fits(summary):
			used += host.EstimateTokens(summary)
			entry = append(entry, host.KV{Key: "included", Value: "summary"}, host.KV{Key: "summary", Value: summary})
		default:
			entry = append(entry, host.KV{Key: "included", Value: "id_only"})
		}
		packed = append(packed, entry)
	}
	return packed, used
}
