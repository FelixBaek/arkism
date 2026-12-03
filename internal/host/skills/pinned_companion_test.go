package skills

import "testing"

func TestPinnedCompanionUsesApprovedDirectory(t *testing.T) {
	const rel = "refs/guide.md"
	const folder = "skills/design"
	item := map[string]any{"skill_id": "team/" + folder, "provenance_summary": map[string]any{"source_path": "C:\\team\\skills\\design\\SKILL.md"}}
	nested := map[string]any{"path": folder + "/" + rel}
	omitted := map[string]any{"path": rel, "omitted": "large"}
	file := func(path string) map[string]any { return map[string]any{"path": path} }
	for _, tc := range []struct {
		name, requested, want string
		files                 []map[string]any
	}{
		{"legacy relative", rel, folder + "/" + rel, []map[string]any{nested}},
		{"original path", folder + "/" + rel, folder + "/" + rel, []map[string]any{nested}},
		{"omission takes precedence", rel, rel, []map[string]any{nested, omitted}},
		{"ambiguous", rel, "", []map[string]any{nested, file("team/" + folder + "/" + rel)}},
		{"sibling", rel, "", []map[string]any{file("skills/other/" + rel)}},
		{"invalid", "../" + rel, "", []map[string]any{nested}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := pinnedCompanion(tc.files, tc.requested, item)
			if (got == nil && tc.want != "") || (got != nil && got["path"] != tc.want) {
				t.Fatalf("got %v, want %q", got, tc.want)
			}
		})
	}
	item["skill_id"] = "team/another"
	if pinnedCompanion([]map[string]any{nested}, rel, item) != nil {
		t.Fatal("skill identity mismatch")
	}
}

func TestPinnedNestedReadWithoutLocalDirectory(t *testing.T) {
	s := newPinned(t)
	const id = "team/repo/skills/writing/editor"
	const stored = "skills/writing/editor/scripts/run.py"
	s.item["skill_id"] = id
	s.item["provenance_summary"] = map[string]any{"source_path": "/approved/" + id + "/SKILL.md"}
	s.file["path"] = stored
	s.bundle["sha256"] = bundleHash([]any{s.file})
	loaded := mustLoad(t, id, "")
	got, err := readSkillFile(refOf(loaded), "scripts/run.py")
	if err != nil || field(got, "stored_path") != stored || field(got, "content") != s.file["content"] {
		t.Fatal(got, err)
	}
}

func TestLoadedSkillReportsRepositorySiblingUntilAvailable(t *testing.T) {
	s := newPinned(t)
	const id = "team/copilot/skills/editor"
	const ref = "skills/editor/references/rules.md"
	const body = "Read `../../../skills/editor/references/rules.md`."
	s.item["skill_id"] = id
	s.item["instructions"], s.item["content_hash"] = body, digest([]byte(body))
	s.item["provenance_summary"] = map[string]any{"source_path": "/source/" + id + "/SKILL.md"}
	delete(s.item, "bundle")
	before := mustLoad(t, id, "")
	if got := canon(t, field(before, "links_missing_from_approved_bundle")); got != `["skills/editor/references/rules.md"]` {
		t.Fatal(got)
	}
	s.file["path"] = ref
	s.bundle["sha256"] = bundleHash([]any{s.file})
	s.item["bundle"] = s.bundle
	after := mustLoad(t, id, "")
	if field(after, "links_missing_from_approved_bundle") != nil {
		t.Fatal("repaired sibling still reported missing")
	}
	got, err := readSkillFile(refOf(after), ref)
	if err != nil || field(got, "content") != s.file["content"] {
		t.Fatal(got, err)
	}
}

func TestInstallPreviewReportsSiblingOutsideSelectedSkill(t *testing.T) {
	const dir = "copilot/skills/editor"
	const file = "skills/editor/references/rules.md"
	const body = "Read `../../../skills/editor/references/rules.md` and `../editor/notes.md`."
	files := map[string]repoFile{dir + "/SKILL.md": {data: []byte(body)}, file: {data: []byte("not installed")}}
	folder := foundSkill{dir: dir, files: []string{dir + "/SKILL.md", dir + "/notes.md"}}
	got := previewMissingLinks(folder, files)
	if len(got) != 1 || got[0] != file {
		t.Fatalf("preview did not match installed directory: %v", got)
	}
}
