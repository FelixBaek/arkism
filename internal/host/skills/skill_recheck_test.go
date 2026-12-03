package skills

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/FelixBaek/arkism/internal/host"
)

func TestRecheckReportsChangesWithoutLoading(t *testing.T) {
	oldRequest := routerRequest
	t.Cleanup(func() { routerRequest = oldRequest })
	const id = "qa/example"
	before := map[string]any{"ref": id + "@1", "skill_id": id, "resolved_version": 1, "version_id": vid("1"), "validation_status": "superseded", "content_hash": digest([]byte("old")), "requirements": map[string]any{}, "declared_formats": map[string]any{"input": "text", "output": "text"}}
	after := map[string]any{"ref": id + "@latest-approved", "skill_id": id, "resolved_version": 2, "version_id": vid("2"), "validation_status": "active", "latest_approved": true, "content_hash": digest([]byte("new")), "requirements": map[string]any{}, "declared_formats": map[string]any{"input": "text", "output": "JSON"}}
	routerRequest = func(path string, body any) (map[string]any, error) {
		payload := asMap(body)
		refs, _ := payload["refs"].([]string)
		if path != "/v1/skills/resolve" || !slices.Equal(refs, []string{id + "@1", id + "@latest-approved"}) || payload["include_declared_formats"] != true {
			t.Fatalf("unexpected request: %s %v", path, body)
		}
		return map[string]any{"items": []any{before, after}}, nil
	}
	call := func() ([]string, error) {
		out, err := callToolSkills("load_skill", map[string]any{"skill_id": id + "@1", "check_latest": true})
		if err != nil {
			return nil, err
		}
		obj := out.(host.Obj)
		if _, ok := obj.Get("content"); ok {
			t.Fatal("comparison exposed a loadable body")
		}
		v, _ := obj.Get("changed_fields")
		return v.([]string), nil
	}
	got, err := call()
	if err != nil || !slices.Equal(got, []string{"content_hash", "output_format"}) {
		t.Fatal(got, err)
	}
	before["validation_status"] = "candidate"
	if _, err = call(); err == nil {
		t.Fatal("candidate used as approved baseline")
	}
	before["validation_status"] = "superseded"
	delete(after, "declared_formats")
	if _, err = call(); err == nil {
		t.Fatal("old server treated as evidence of unchanged formats")
	}
	denied := errors.New("denied")
	routerRequest = func(string, any) (map[string]any, error) { return nil, denied }
	if _, err = call(); !errors.Is(err, denied) {
		t.Fatal(err)
	}
}

func TestRecheckPreservesSessionStartPin(t *testing.T) {
	swapRouter(t)
	t.Setenv("ARKISM_SESSION_ID", "compare")
	const id = "agent/y"
	if _, err := checkLatestSkill(id, ""); err == nil {
		t.Fatal("created a comparison pin")
	}
	if _, err := routerSessions().Pin("compare", hostPin(id, vid("1"))); err != nil {
		t.Fatal(err)
	}
	routerRequest = func(path string, _ any) (map[string]any, error) {
		switch {
		case strings.HasPrefix(path, "/v1/skill_versions/"):
			return j(t, `{"skill_id":"agent/y","id":"`+vid("1")+`","updated_at":"","analysis":{"version":"1","name":"y","description":"","source_path":""}}`), nil
		case strings.HasPrefix(path, "/v1/skills/agent"):
			return j(t, `{"version_history":["`+vid("1")+`","`+vid("2")+`"]}`), nil
		case path == "/v1/skills/resolve":
			return map[string]any{"items": []any{map[string]any{"error": "skill_unavailable"}, map[string]any{}}}, nil
		}
		t.Fatalf("unexpected request %s", path)
		return nil, nil
	}
	named, err := recheckBaseline(id)
	if err != nil || named.Version != 1 || named.VersionID != vid("1") {
		t.Fatal(named, err)
	}
	raw, err := recheckBaseline(vid("1"))
	if err != nil || raw != named {
		t.Fatal(raw, err)
	}
	out, err := checkLatestSkill(id, "")
	if err == nil || err.Error() != "skill_unavailable" || out != nil {
		t.Fatal(out, err)
	}
	if pin, ok := routerSessions().SkillPin("compare", id); !ok || pin != hostPin(id, vid("1")) {
		t.Fatal("changed stored pin", pin)
	}
}

func TestRecheckRejectsInvalidRequests(t *testing.T) {
	for _, args := range []map[string]any{{"check_latest": "true"}, {"check_latest": true, "skill_id": "x@bad"}, {"check_latest": true, "skill_id": "x", "trial_id": "trial"}} {
		if _, err := callToolSkills("load_skill", args); err == nil {
			t.Fatal("accepted", args)
		}
	}
}
