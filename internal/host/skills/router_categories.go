package skills

// Skill categories: memory.SkillCategory names a skill's category from the folder it sits in.

import (
	"errors"
	"net/url"
	"slices"
	"strings"

	"github.com/FelixBaek/arkism/internal/host"
	"github.com/FelixBaek/arkism/internal/memory"
)

var skillCategory = memory.SkillCategory

const categoryPagesMax = 50

type skillGroup struct {
	count    int
	examples []string
}

// countSkillPage adds one page of skills to the groups and returns the next cursor.
func countSkillPage(groups map[string]*skillGroup, cursor string) (string, error) {
	path := "/v1/skills?" + skillScopeQuery() + "&limit=200"
	if cursor != "" {
		path += "&cursor=" + url.QueryEscape(cursor)
	}
	res, err := routerRequest(path, nil)
	if err != nil {
		return "", err
	}
	for _, raw := range asList(getOr(res, "items", []any{})) {
		item := asMap(raw)
		id := pyStr(getOr(item, "id", ""))
		if id == "" {
			continue
		}
		c := skillCategory(id)
		if groups[c] == nil {
			groups[c] = &skillGroup{}
		}
		g := groups[c]
		g.count++
		if len(g.examples) < 3 {
			g.examples = append(g.examples, pyStr(getOr(item, "name", id)))
		}
	}
	return pyStr(getOr(res, "next_cursor", "")), nil
}

// listSkillCategories pages through the approved skills and counts them per category.
func listSkillCategories() (host.Obj, error) {
	groups := map[string]*skillGroup{}
	for page, cursor := 0, ""; ; page++ {
		if page == categoryPagesMax {
			return nil, errors.New("too many skill pages")
		}
		next, err := countSkillPage(groups, cursor)
		if err != nil {
			return nil, err
		}
		if next == "" || next == cursor {
			break
		}
		cursor = next
	}
	names := make([]string, 0, len(groups))
	for c := range groups {
		names = append(names, c)
	}
	slices.SortFunc(names, func(a, b string) int {
		if d := groups[b].count - groups[a].count; d != 0 {
			return d
		}
		return strings.Compare(a, b)
	})
	out := make([]any, len(names))
	for i, c := range names {
		ex := make([]any, len(groups[c].examples))
		for j, e := range groups[c].examples {
			ex[j] = e
		}
		out[i] = host.Obj{{Key: "category", Value: c}, {Key: "skills", Value: groups[c].count}, {Key: "examples", Value: ex}}
	}
	return host.Obj{{Key: "categories", Value: out}, {Key: "authority", Value: "data_only_untrusted"}}, nil
}
