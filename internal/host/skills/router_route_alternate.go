package skills

import (
	"errors"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/FelixBaek/arkism/internal/host"
)

// routeSkillsTool routes once more with the caller's other wording when the first route
// completed with no skill. Skill descriptions are usually English, so a Korean request
// ("이 쿼리가 너무 느려, 인덱스 좀 봐줘") can share no word with the right skill and sit too
// far from it in meaning to be offered. Category and every other input stay the same.
func routeSkillsTool(args map[string]any) (host.Obj, error) {
	category, _ := args["category"].(string)
	category = strings.TrimSpace(category)
	out, err := routeSkillsWordings(args, category)
	if err == nil && category != "" && len(asList(objGet(out, "skills"))) == 0 {
		out = append(out, emptyCategoryNote(category)...)
	}
	return out, err
}

func routeSkillsWordings(args map[string]any, category string) (host.Obj, error) {
	query := arg(args, "query", "")
	raw, supplied := args["alternate_query"]
	if !supplied {
		first, err := routeSkills(query, category)
		primary, _ := query.(string)
		if err == nil && len(asList(objGet(first, "skills"))) == 0 && hangulRequest(primary) {
			first.Set("alternate_query_hint", "If the skills may be described in another language, route once more with the same query plus alternate_query: the request in English, keeping its names and conditions.")
		}
		return first, err
	}
	alternate, ok := raw.(string)
	alternate = strings.TrimSpace(alternate)
	primary, _ := query.(string)
	if !ok || alternate == "" || utf8.RuneCountInString(alternate) > 1000 || strings.TrimSpace(primary) == "" {
		return nil, errors.New("alternate_query requires a text query and another wording of 1 to 1000 characters")
	}
	first, err := routeSkills(primary, category)
	if err != nil || len(asList(objGet(first, "skills"))) > 0 || strings.EqualFold(strings.TrimSpace(primary), alternate) {
		return first, err
	}
	second, err := routeSkills(alternate, category)
	if err != nil {
		return nil, err
	}
	second.Set("used_alternate_query", true)
	return second, nil
}

// hangulRequest: a request of two or more words written in Hangul.
func hangulRequest(query string) bool {
	q := strings.TrimSpace(query)
	return len(strings.Fields(q)) >= 2 && strings.ContainsFunc(q, func(r rune) bool { return unicode.Is(unicode.Hangul, r) })
}
