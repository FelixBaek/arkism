package skills

import (
	"strings"
	"testing"
)

const emptyRoute = `{"selected_id":"","provider":"rules","judgments":[],"degraded":[]}`

// A Korean request the English skill catalog cannot match routes once more in English.
func TestRouteSkillsAlternateQueryAfterEmptyRoute(t *testing.T) {
	swapRouter(t)
	calls := fakeRequest(t, emptyRoute, `{"selected_id":"skill-v1","provider":"rules","judgments":[],"degraded":[]}`, versionReply)
	out := structured(t, call(t, "route_skills", `{"query":"이 쿼리가 너무 느려, 인덱스 좀 봐줘","alternate_query":"This query is too slow, check the indexes","category":"db"}`))
	if len(*calls) != 3 || field(out, "used_alternate_query") != true || field(asList(field(out, "skills"))[0], "id") != "agent/example" {
		t.Fatal(out, *calls)
	}
	first, second := asMap((*calls)[0].payload), asMap((*calls)[1].payload)
	if (*calls)[1].path != "/v1/skills/route" || first["query"] != "이 쿼리가 너무 느려, 인덱스 좀 봐줘" || second["query"] != "This query is too slow, check the indexes" || first["category"] != second["category"] {
		t.Fatal(first, second)
	}
}

func TestRouteSkillsAlternateQueryOnlyAfterEmptyRoute(t *testing.T) {
	for _, tc := range []struct {
		name, first, alternate string
		want                   int
	}{
		{"primary match", `{"selected_id":"skill-v1","provider":"rules","judgments":[],"degraded":[]}`, "번역", 2}, // route + its version read
		{"same wording", emptyRoute, "  QUESTION  ", 1},
		{"both empty", emptyRoute, "번역", 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			swapRouter(t)
			calls := fakeRequest(t, tc.first, versionReply)
			if tc.name != "primary match" {
				calls = fakeRequest(t, tc.first)
			}
			out, err := routeSkillsTool(map[string]any{"query": "question", "alternate_query": tc.alternate})
			retried := tc.name == "both empty"
			if err != nil || len(*calls) != tc.want || (field(out, "used_alternate_query") == true) != retried {
				t.Fatal(out, err, *calls)
			}
		})
	}
}

func TestRouteSkillsAlternateQueryRejectsBadWording(t *testing.T) {
	swapRouter(t)
	calls := fakeRequest(t)
	for _, a := range []map[string]any{
		{"query": "q", "alternate_query": " "},
		{"query": "q", "alternate_query": 1},
		{"query": " ", "alternate_query": "word"},
		{"query": "q", "alternate_query": strings.Repeat("긴", 1001)},
	} {
		if _, err := routeSkillsTool(a); err == nil {
			t.Fatal(a)
		}
	}
	if len(*calls) != 0 {
		t.Fatal(*calls)
	}
}

// An empty route of a Korean request says how to retry; an English one does not.
func TestRouteSkillsSuggestsAlternateQueryForHangul(t *testing.T) {
	swapRouter(t)
	fakeRequest(t, emptyRoute)
	if out := structured(t, call(t, "route_skills", `{"query":"이 쿼리가 너무 느려"}`)); field(out, "alternate_query_hint") == nil {
		t.Fatal(out)
	}
	if out := structured(t, call(t, "route_skills", `{"query":"this query is slow"}`)); field(out, "alternate_query_hint") != nil {
		t.Fatal(out)
	}
}
