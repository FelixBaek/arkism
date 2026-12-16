package skills

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/FelixBaek/arkism/internal/host"
)

type catalogSkill struct {
	requires, description string
	latest                int
	extra                 string // appended to the body
}

func catalogBody(id string, s catalogSkill, n int) string {
	head := "---\nname: " + id + "\n"
	if s.requires != "" {
		head += "requires: [" + s.requires + "]\n"
	}
	return head + "---\nbody of " + id + " v" + strconv.Itoa(n) + s.extra
}

// catalogHub answers resolve for several skills; @latest-approved is the skill's latest, @N is version N.
func catalogHub(t *testing.T, skills map[string]*catalogSkill) (*hubFake, map[string]int) {
	t.Helper()
	h, resolved := newHubFake(t), map[string]int{}
	h.answer = func(p map[string]any) any {
		ref := asList(p["refs"])[0].(string)
		id, v, _ := strings.Cut(ref, "@")
		resolved[id]++
		s := skills[id]
		if s == nil {
			return map[string]any{"items": []any{map[string]any{"ref": ref, "error": "skill_not_found"}}}
		}
		n := s.latest
		if v != "latest-approved" {
			n, _ = strconv.Atoi(v)
		}
		sum := sha256.Sum256([]byte(id + "@" + strconv.Itoa(n)))
		body := catalogBody(id, *s, n)
		return map[string]any{"items": []any{map[string]any{"ref": ref, "skill_id": id, "resolved_version": n, "version_id": "skill-" + hex.EncodeToString(sum[:]),
			"content_hash": digest([]byte(body)), "instructions": body, "name": id, "description": s.description, "validation_status": "active"}}}
	}
	return h, resolved
}

func loadTool(t *testing.T, args map[string]any) (host.Obj, error) {
	t.Helper()
	out, err := callToolSkills("load_skill", args)
	if err != nil {
		return nil, err
	}
	return out.(host.Obj), nil
}

func depSummary(t *testing.T, out host.Obj) []string {
	t.Helper()
	var got []string
	for _, d := range asList(field(out, "dependencies")) {
		got = append(got, pyStr(field(d, "id"))+"@"+pyStr(field(d, "version"))+":"+pyStr(field(d, "included")))
	}
	return got
}

// Without include_dependencies the response is the plain load, byte for byte, even with max_tokens.
func TestLoadSkillDefaultIgnoresDependencies(t *testing.T) {
	swapRouter(t)
	t.Setenv("ARKISM_SESSION_ID", "sess")
	_, resolved := catalogHub(t, map[string]*catalogSkill{"ops/top": {requires: "ops/base", latest: 1}, "ops/base": {latest: 1}})
	plain, err := loadCatalogSkill("ops/top", "")
	if err != nil {
		t.Fatal(err)
	}
	for _, args := range []map[string]any{{"skill_id": "ops/top"}, {"skill_id": "ops/top", "include_dependencies": false, "max_tokens": json.Number("5")}} {
		out, err := loadTool(t, args)
		if err != nil || canon(t, out) != canon(t, plain) {
			t.Fatal(args, canon(t, out), err)
		}
	}
	if resolved["ops/base"] != 0 {
		t.Fatal("a plain load resolved a dependency")
	}
	for _, bad := range []map[string]any{{"skill_id": "ops/top", "include_dependencies": "yes"}, {"skill_id": "ops/top", "max_tokens": json.Number("0")}, {"skill_id": "ops/top", "max_tokens": json.Number("1.5")}} {
		if _, err := loadTool(t, bad); err == nil {
			t.Fatal("accepted", bad)
		}
	}
}

// A diamond loads each shared prerequisite once, prerequisites first and the main skill last.
func TestLoadSkillDependenciesDiamond(t *testing.T) {
	swapRouter(t)
	t.Setenv("ARKISM_SESSION_ID", "sess")
	_, resolved := catalogHub(t, map[string]*catalogSkill{
		"ops/top": {requires: "ops/right, ops/left", latest: 1}, "ops/left": {requires: "ops/base", latest: 1},
		"ops/right": {requires: "ops/base, ops/gone", latest: 1}, "ops/base": {latest: 1}})
	out, err := loadTool(t, map[string]any{"skill_id": "ops/top", "include_dependencies": true})
	if err != nil {
		t.Fatal(err)
	}
	if got := field(out, "dependency_order"); canon(t, got) != `["ops/base","ops/gone","ops/left","ops/right","ops/top"]` {
		t.Fatal(canon(t, got))
	}
	want := []string{"ops/base@1:full", "ops/gone@None:id_only", "ops/left@1:full", "ops/right@1:full"}
	if got := depSummary(t, out); !reflect.DeepEqual(got, want) {
		t.Fatal(got)
	}
	if resolved["ops/base"] != 1 {
		t.Fatal("shared prerequisite resolved", resolved["ops/base"], "times")
	}
	gone := asList(field(out, "dependencies"))[1]
	if field(gone, "error") != "skill_not_found" || field(out, "content") != catalogBody("ops/top", catalogSkill{requires: "ops/right, ops/left"}, 1) {
		t.Fatal(canon(t, gone))
	}
	if _, ok := loadedSkills["ops/base@1"]; !ok {
		t.Fatal("a loaded prerequisite cannot record usage")
	}
}

func TestLoadSkillDependencyCycleIsRefused(t *testing.T) {
	swapRouter(t)
	t.Setenv("ARKISM_SESSION_ID", "sess")
	catalogHub(t, map[string]*catalogSkill{"ops/a": {requires: "ops/b", latest: 1}, "ops/b": {requires: "ops/c", latest: 1}, "ops/c": {requires: "ops/a", latest: 1},
		"ops/self": {requires: "ops/self", latest: 1}})
	if _, err := loadTool(t, map[string]any{"skill_id": "ops/a", "include_dependencies": true}); err == nil || !strings.Contains(err.Error(), "skill_dependency_cycle: ops/a -> ops/b -> ops/c -> ops/a") {
		t.Fatal(err)
	}
	if _, err := loadTool(t, map[string]any{"skill_id": "ops/self", "include_dependencies": true}); err == nil || !strings.Contains(err.Error(), "ops/self -> ops/self") {
		t.Fatal(err)
	}
}

// The main body is always whole; a prerequisite is full at an exact fit, else its summary, else its id.
func TestLoadSkillDependencyBudget(t *testing.T) {
	swapRouter(t)
	t.Setenv("ARKISM_SESSION_ID", "sess")
	skills := map[string]*catalogSkill{"ops/top": {requires: "ops/pre", latest: 1}, "ops/pre": {description: "Build first.", latest: 1, extra: strings.Repeat(" step", 40)}}
	catalogHub(t, skills)
	main := host.EstimateTokens(catalogBody("ops/top", *skills["ops/top"], 1))
	body := host.EstimateTokens(catalogBody("ops/pre", *skills["ops/pre"], 1))
	summary := host.EstimateTokens("Build first.")
	cases := []struct {
		max  int
		want string
		used int
	}{
		{main + body, "full", main + body},
		{main + body - 1, "summary", main + summary},
		{main + summary, "summary", main + summary},
		{main + summary - 1, "id_only", main},
		{1, "id_only", main},
	}
	for _, c := range cases {
		out, err := loadTool(t, map[string]any{"skill_id": "ops/top", "include_dependencies": true, "max_tokens": json.Number(strconv.Itoa(c.max))})
		if err != nil {
			t.Fatal(err)
		}
		dep := asList(field(out, "dependencies"))[0]
		used, _ := pyInt(field(field(out, "token_budget"), "estimated_tokens"))
		if field(dep, "included") != c.want || int(used) != c.used || field(out, "content") == nil {
			t.Fatal(c, canon(t, dep), used)
		}
		_, hasContent := dep.(host.Obj).Get("content")
		_, hasSummary := dep.(host.Obj).Get("summary")
		if hasContent != (c.want == "full") || hasSummary != (c.want == "summary") {
			t.Fatal(c, canon(t, dep))
		}
	}
}

// A prerequisite follows the session pin exactly like a direct load.
func TestLoadSkillDependenciesKeepTheSessionPin(t *testing.T) {
	swapRouter(t)
	t.Setenv("ARKISM_SESSION_ID", "sess")
	skills := map[string]*catalogSkill{"ops/top": {requires: "ops/pre", latest: 1}, "ops/pre": {latest: 1}}
	catalogHub(t, skills)
	if _, err := loadSkill("ops/pre", ""); err != nil {
		t.Fatal(err)
	}
	skills["ops/pre"].latest = 2 // approved mid-session
	out, err := loadTool(t, map[string]any{"skill_id": "ops/top", "include_dependencies": true})
	if err != nil {
		t.Fatal(err)
	}
	dep := asList(field(out, "dependencies"))[0]
	if pyStr(field(dep, "version")) != "1" || !strings.Contains(str(field(dep, "content")), "body of ops/pre v1") {
		t.Fatal(canon(t, dep))
	}
	t.Setenv("ARKISM_SESSION_ID", "next")
	out, _ = loadTool(t, map[string]any{"skill_id": "ops/top", "include_dependencies": true})
	if got := depSummary(t, out); !reflect.DeepEqual(got, []string{"ops/pre@2:full"}) {
		t.Fatal("a new session gets the new version", got)
	}
}
