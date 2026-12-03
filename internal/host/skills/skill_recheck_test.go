package skills

import (
	"errors"
	"slices"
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
