package memory

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
)

func testRepairArchive(t *testing.T, pairs ...string) []byte {
	t.Helper()
	var files []archiveFile
	for i := 0; i < len(pairs); i += 2 {
		files = append(files, archiveFile{name: pairs[i], body: []byte(pairs[i+1])})
	}
	raw, err := zipArchive(files)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestSkillZipRepairHTTP(t *testing.T) {
	f := newFixture(t)
	const doc = "# Review\n[Guide](refs/guide.md)"
	in := ImportSkillInput{Scope: scopeA, SkillID: "restore", Path: "detached/SKILL.md", Content: doc, Analysis: detailedSkillAnalysis()}
	first, e := f.svc.ImportSkill(testCtx, f.human, in)
	if e != nil {
		t.Fatal(e)
	}
	in.ZipRepair = &SkillZipRepair{BaseVersion: first.Record.ID, Archive: testRepairArchive(t, "example/SKILL.md", doc, "example/refs/guide.md", "checked", "example/LICENSE", "terms", "example/scripts/helper.py", "password=synthetic-example")}
	post := func(token string, success bool) ImportSkillResult {
		t.Helper()
		b, err := json.Marshal(in)
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest("POST", "/v1/skills/import", bytes.NewReader(b))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		Handler(f.svc).ServeHTTP(w, req)
		if (w.Code == 200) != success {
			t.Fatalf("unexpected %d: %s", w.Code, w.Body.String())
		}
		var got ImportSkillResult
		if success && json.Unmarshal(w.Body.Bytes(), &got) != nil {
			t.Fatal("invalid response")
		}
		return got
	}
	post(f.agent, false)
	in.Scope.ProjectID = "different"
	post(f.human, false)
	in.Scope = scopeA
	preview := post(f.human, true)
	if preview.RepairPreview == nil || len(preview.RepairPreview.Files) != 3 || preview.RepairPreview.Files[2].Omitted != "secret" || preview.RepairPreview.Files[2].Content != "" || preview.Record.ID != first.Record.ID {
		t.Fatal("missing preview")
	}
	in.ZipRepair.ReviewedSHA256 = "stale"
	post(f.human, false)
	in.ZipRepair.ReviewedSHA256 = preview.RepairPreview.SHA256
	in.ZipRepair.BaseVersion = "stale"
	post(f.human, false)
	in.ZipRepair.BaseVersion = first.Record.ID
	made := post(f.human, true)
	if made.Skill.ActiveVersion != first.Record.ID || made.Version != 2 || made.Record.Status != "candidate" || made.Record.ApprovedBy != "" || made.Record.SkillZipRepairBase != first.Record.ID || made.Record.BaseVersion != first.Record.ID {
		t.Fatal("not an inert candidate")
	}
	post(f.human, false)
	got, e := f.svc.ResolveSkills(testCtx, f.human, SkillResolveInput{Scope: scopeA, CheckLinks: true, Refs: []string{"restore@latest-approved", "restore@2"}})
	if e != nil || len(got.Items) != 2 || len(got.Items[0].MissingLinks) != 1 || got.Items[1].Instructions != doc || len(got.Items[1].MissingLinks) != 0 || got.Items[1].Bundle.Files[2].Omitted != "secret" || got.Items[1].Bundle.SHA256 != preview.RepairPreview.SHA256 {
		t.Fatal(got, e)
	}
}

func TestSkillZipRejectsUnsafeRepair(t *testing.T) {
	item := ResolvedSkill{Instructions: "body", MissingLinks: []string{"ref.md"}}
	for _, pairs := range [][]string{
		{"SKILL.md", "changed", "ref.md", "ok"},
		{"SKILL.md", "body", "ref.md", "ok", "../outside", "no"},
		{"SKILL.md", "body", "ref.md", "a", "REF.md", "b"},
		{"SKILL.md", "body", "ref.md", "a", "other/SKILL.md", "b"},
		{"folder/SKILL.md", "body", "ref.md", "outside"},
		{"SKILL.md", "body", "ref.md", "ok", "docs/skill.md", "not linked"},
		{"SKILL.md", "body", "ref.md", "\x00"},
		{"SKILL.md", "body", "ref.md", "password=synthetic-example"},
		{"SKILL.md", "body", "ref.md", strings.Repeat("a", maxSkillFileBytes+1)},
		{"SKILL.md", "body", "unrelated.md", "ok"},
		{"ref.md", "missing body"},
	} {
		if _, e := repairBundle(testRepairArchive(t, pairs...), item); e == nil {
			t.Fatal("accepted invalid archive")
		}
	}
	for _, raw := range [][]byte{nil, make([]byte, (2<<20)+1)} {
		if _, e := repairBundle(raw, item); e == nil {
			t.Fatal("invalid archive")
		}
	}
}

func TestSkillZipRepairNestedDocument(t *testing.T) {
	const body = "[Format](docs/skill.md)"
	item := ResolvedSkill{Instructions: body}
	item.MissingLinks = missingBundleLinks(&item)
	got, err := repairBundle(testRepairArchive(t, "root/SKILL.md", body, "root/docs/skill.md", "A reference document."), item)
	if err != nil || len(got.Files) != 1 || got.Files[0].Path != "docs/skill.md" {
		t.Fatal(got, err)
	}
}

func TestRepairNonTextResponse(t *testing.T) {
	f := newFixture(t)
	const doc = "# Repair\n[guide](refs/guide.md)"
	in := ImportSkillInput{Scope: scopeA, SkillID: "non-text-test", Path: "skill/SKILL.md", Content: doc, Analysis: detailedSkillAnalysis()}
	first, err := f.svc.ImportSkill(testCtx, f.human, in)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, bytes, code, entry string }{
		{"assets/image.png", "\x89PNG\r\n\x1a\n", "zip_repair_non_text", "assets/image.png"},
		{"assets/image\u202e.png", "\x00private bytes", "zip_repair_non_text", ""},
		{"../image.png", "\x00", "invalid_request", ""},
	} {
		in.ZipRepair = &SkillZipRepair{BaseVersion: first.Record.ID, Archive: testRepairArchive(t, "skill/SKILL.md", doc, "skill/refs/guide.md", "valid text", "skill/"+tc.name, tc.bytes)}
		raw, err := json.Marshal(in)
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest("POST", "/v1/skills/import", bytes.NewReader(raw))
		req.Header.Set("Authorization", "Bearer "+f.human)
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		Handler(f.svc).ServeHTTP(w, req)
		var result map[string]string
		if w.Code != 400 || json.Unmarshal(w.Body.Bytes(), &result) != nil || result["code"] != tc.code || result["entry"] != tc.entry || len(result) > 2 {
			t.Fatalf("%q: %d %s", tc.name, w.Code, w.Body.String())
		}
	}
	current, err := f.svc.Get(testCtx, f.human, colSkills, scopeA, in.SkillID)
	if err != nil || current.ActiveVersion != first.Record.ID || len(skillHistory(current)) != 1 {
		t.Fatal("failed preview changed version history", err)
	}
}

func TestSkillZipRepairBeyondDisplayedLinks(t *testing.T) {
	var doc strings.Builder
	for i := 0; i < 32; i++ {
		fmt.Fprintf(&doc, "[note](refs/%d.md)\n", i)
	}
	doc.WriteString("[extra](refs/extra.md)\n[guide](nested/skill.md)")
	item := ResolvedSkill{Instructions: doc.String()}
	item.MissingLinks = missingBundleLinks(&item)
	if len(item.MissingLinks) != 32 {
		t.Fatal("expected capped diagnostic")
	}
	for _, name := range []string{"refs/extra.md", "nested/skill.md"} {
		got, err := repairBundle(testRepairArchive(t, "SKILL.md", item.Instructions, name, "verified text"), item)
		if err != nil || len(got.Files) != 1 || got.Files[0].Path != name {
			t.Fatalf("%s: %v", name, err)
		}
	}
	if _, err := repairBundle(testRepairArchive(t, "SKILL.md", item.Instructions, "another/skill.md", "unreferenced"), item); err == nil {
		t.Fatal("accepted unreferenced nested document")
	}
}

func TestRepairPartialBundlePreservesApprovedFiles(t *testing.T) {
	f := newFixture(t)
	const id = "library/docs/guide"
	const doc = "# Guide\n[Existing](refs/existing.md)\n[Restored](refs/restored.md)"
	baseFiles := []SkillBundleFile{
		{Path: "docs/guide/refs/existing.md", Content: "existing", SHA256: ContentHash("existing")},
		{Path: "refs/media.bin", Omitted: "binary", Size: 3, SHA256: ContentHash("bin")},
	}
	in := ImportSkillInput{Scope: scopeA, SkillID: id, Path: "/original/library/docs/guide/SKILL.md", Content: doc, Analysis: detailedSkillAnalysis(), Bundle: &SkillBundle{Files: baseFiles, SHA256: skillBundleHash(baseFiles)}}
	first, err := f.svc.ImportSkill(testCtx, f.human, in)
	if err != nil {
		t.Fatal(err)
	}
	repair := ImportSkillInput{Scope: scopeA, SkillID: id, ZipRepair: &SkillZipRepair{BaseVersion: first.Record.ID}}
	for _, entries := range [][]string{
		{"refs/existing.md", "shadow", "refs/restored.md", "new"},
		{"library/docs/guide/refs/existing.md", "ambiguous", "refs/restored.md", "new"},
		{"refs/media.bin", "bin", "refs/restored.md", "new"},
		{"docs/guide/refs/existing.md", "changed", "refs/restored.md", "new"},
		{"docs/guide/refs/existing.md", "existing"},
	} {
		repair.ZipRepair.Archive = testRepairArchive(t, append([]string{"SKILL.md", doc}, entries...)...)
		if _, err = f.svc.ImportSkill(testCtx, f.human, repair); err == nil {
			t.Fatal("accepted invalid change", entries[0])
		}
	}
	repair.ZipRepair.Archive = testRepairArchive(t, "SKILL.md", doc, "refs/restored.md", "new")
	preview, err := f.svc.ImportSkill(testCtx, f.human, repair)
	if err != nil || len(preview.RepairPreview.Files) != 3 {
		t.Fatal(preview, err)
	}
	repair.ZipRepair.ReviewedSHA256 = preview.RepairPreview.SHA256
	made, err := f.svc.ImportSkill(testCtx, f.human, repair)
	if err != nil || made.Record.Status != "candidate" || made.Skill.ActiveVersion != first.Record.ID {
		t.Fatal(made, err)
	}
	items, err := f.svc.ResolveSkills(testCtx, f.human, SkillResolveInput{Scope: scopeA, Refs: []string{id + "@1", id + "@2"}, CheckLinks: true})
	if err != nil {
		t.Fatal(err)
	}
	old, candidate := items.Items[0], items.Items[1]
	if len(old.MissingLinks) != 1 || old.MissingLinks[0] != "refs/restored.md" || len(candidate.MissingLinks) != 0 || candidate.Instructions != doc || candidate.Bundle.Files[0] != baseFiles[0] || candidate.Bundle.Files[1] != baseFiles[1] {
		t.Fatal("resolution changed", old.MissingLinks, candidate.MissingLinks)
	}
}

func TestSiblingReferenceRequiresProvenanceAndExactBundleEntry(t *testing.T) {
	const key = "sample/copilot/skills/editor"
	const ref = "skills/editor/references/rules.md"
	const body = "Use `../../../skills/editor/references/rules.md`.\n" +
		"Ignore `../../../../elsewhere/references/secret.md`."
	item := ResolvedSkill{SkillID: key, Instructions: body, Provenance: &SkillProvenanceSummary{SourcePath: "/source/" + key + "/SKILL.md"}}
	item.MissingLinks = missingBundleLinks(&item)
	if len(item.MissingLinks) != 1 || item.MissingLinks[0] != ref {
		t.Fatal(item.MissingLinks)
	}
	item.Bundle = &SkillBundle{Files: []SkillBundleFile{{Path: key + "/" + ref}}}
	if len(missingBundleLinks(&item)) != 1 {
		t.Fatal("unrelated nested file satisfied the sibling link")
	}
	item.Bundle = nil
	got, err := repairBundle(testRepairArchive(t, "SKILL.md", body, ref, "Use the approved rules."), item)
	if err != nil {
		t.Fatal(err)
	}
	item.Bundle = got
	if len(missingBundleLinks(&item)) != 0 {
		t.Fatal("pinned reference not resolved")
	}
	item.Bundle = nil
	item.Provenance.SourcePath = "/other/editor/SKILL.md"
	if len(missingBundleLinks(&item)) != 0 {
		t.Fatal("inferred a repository layout without matching source")
	}
}

func TestSiblingReferenceBackIntoSkillFolder(t *testing.T) {
	const body = "Read `../editor/references/guide.md`."
	const key = "sample/copilot/skills/editor"
	const file = "references/guide.md"
	item := ResolvedSkill{SkillID: key, Instructions: body, Provenance: &SkillProvenanceSummary{SourcePath: key + "/SKILL.md"}}
	item.MissingLinks = missingBundleLinks(&item)
	if len(item.MissingLinks) != 1 || item.MissingLinks[0] != file {
		t.Fatal(item.MissingLinks)
	}
	bundle, err := repairBundle(testRepairArchive(t, "SKILL.md", body, file, "guide"), item)
	if err != nil {
		t.Fatal(err)
	}
	item.Bundle = bundle
	if missing := missingBundleLinks(&item); len(missing) != 0 {
		t.Fatal(missing)
	}
}
