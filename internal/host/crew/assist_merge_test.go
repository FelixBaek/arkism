package crew

import (
	"encoding/json"
	"testing"
	"time"
)

func TestApprovedMergePreviewUsesBothPinnedBodies(t *testing.T) {
	inputs := []string{"# A\n{{SKILL.md:/missing/SKILL.md}}\n", "# B\nKeep line endings.\r\n"}
	refs := []map[string]string{}
	items := []any{}
	for i, id := range []string{"a", "b"} {
		h := digest([]byte(inputs[i]))
		refs = append(refs, map[string]string{"skill_id": id, "version_id": id + "-1", "content_hash": h})
		items = append(items, map[string]any{"ref": id + "@latest-approved", "skill_id": id, "version_id": id + "-1", "latest_approved": true, "name": id, "content_hash": h, "instructions": inputs[i]})
	}
	patch(t, &runnerCall, func(path string, body any, timeout time.Duration) (map[string]any, error) {
		eq(t, path, "/v1/crew/assists/job/merge-inputs")
		eq(t, body, map[string]any{"scope": "example"})
		return map[string]any{"items": items}, nil
	})
	raw, _ := json.Marshal(refs)
	rec := map[string]any{"id": "job", "scope": "example", "crew_assist": map[string]any{"kind": "merge_skills", "prompt": string(raw), "model": "example-1"}}
	calls := 0
	runner := func(spec map[string]any) (map[string]any, error) {
		calls++
		var docs []map[string]string
		if err := json.Unmarshal([]byte(sOr(spec["task"])), &docs); err != nil {
			t.Fatal(err)
		}
		eq(t, docs, []map[string]string{{"name": "a", "instructions": inputs[0]}, {"name": "b", "instructions": inputs[1]}})
		return map[string]any{"ok": true, "output": "# A\nCombined"}, nil
	}
	res, err := answerAssist(rec, runner)
	if err != nil || res["output"] != "# A\nCombined" || res["status"] != "done" {
		t.Fatal(res, err)
	}
	for _, key := range []string{"version_id", "instructions", "latest_approved", "content_hash"} {
		item := obj(items[1])
		old := item[key]
		item[key] = "changed"
		res, err = answerAssist(rec, runner)
		if err != nil || res["status"] != "failed" || calls != 1 {
			t.Fatal(key, res, calls, err)
		}
		item[key] = old
	}
}
