package memory

import (
	"archive/zip"
	"bytes"
	"context"
	"io"
	"slices"
	"strings"
)

// SkillZipRepair previews a local archive or submits the same reviewed snapshot.
// Neither branch installs files on disk. No archive-supplied provenance is trusted.
type SkillZipRepair struct {
	BaseVersion    string `json:"base_version"`
	Archive        []byte `json:"archive"`
	ReviewedSHA256 string `json:"reviewed_sha256,omitempty"`
}

func (s *Service) repairSkillZip(ctx context.Context, token string, in ImportSkillInput) (ImportSkillResult, error) {
	var out ImportSkillResult
	repair := in.ZipRepair
	if _, err := s.authorizeSkillImport(ctx, token, in, nil); err != nil {
		return out, err
	}
	resolved, err := s.ResolveSkills(ctx, token, SkillResolveInput{Scope: in.Scope, Refs: []string{in.SkillID + "@latest-approved"}, CheckLinks: true})
	if err != nil {
		return out, err
	}
	item := resolved.Items[0]
	if !repairable(item, repair.BaseVersion) || len(item.MissingLinks) == 0 {
		return out, ErrConflict
	}
	parent, err := s.Get(ctx, token, colSkills, in.Scope, in.SkillID)
	if err != nil {
		return out, err
	}
	active, err := s.Get(ctx, token, colSkillVersions, in.Scope, item.VersionID)
	if err != nil {
		return out, err
	}
	if parent.ActiveVersion != active.ID || active.Kind != importedSkillBaselineKind || active.Analysis == nil || active.ApprovedBy == "" {
		return out, ErrConflict
	}
	bundle, err := repairBundle(repair.Archive, item)
	if err != nil {
		return out, err
	}
	if repair.ReviewedSHA256 == "" {
		return ImportSkillResult{Skill: parent, Record: active, Version: item.Version, RepairPreview: bundle}, nil
	}
	if repair.ReviewedSHA256 != bundle.SHA256 {
		return out, ErrConflict
	}
	// Carry the body's description and compatibility, never attribute the added
	// files to the upstream repository or to a managed folder.
	next := ImportSkillInput{Scope: in.Scope, SkillID: in.SkillID, Path: "reviewed-zip/" + bundle.SHA256 + "/SKILL.md", Content: item.Instructions, Analysis: active.Analysis, Compatibility: active.SkillCompatibility, Bundle: bundle, repairBase: active.ID}
	return s.importSkill(ctx, token, next, nil)
}

func repairable(item ResolvedSkill, id string) bool {
	return id != "" && item.VersionID == id && item.Error == "" && item.LatestApproved && !item.Deprecated &&
		(item.Bundle == nil || len(item.Bundle.Files) == 0)
}

// The guarded import cannot fall back to a first import, reuse an unrelated
// version, or change bases while the user reviews the archive.
func checkRepairBase(ctx context.Context, tx Tx, in ImportSkillInput, versionID string) error {
	if in.repairBase == "" {
		return nil
	}
	item, err := resolveSkillRef(ctx, tx, in.Scope, in.SkillID+"@latest-approved")
	if err != nil {
		return err
	}
	if !repairable(item, in.repairBase) || item.Instructions != in.Content || versionID == item.VersionID {
		return ErrConflict
	}
	return nil
}

func repairBundle(data []byte, item ResolvedSkill) (*SkillBundle, error) {
	if len(data) > 2<<20 {
		return nil, ErrInvalid
	}
	z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil || len(z.File) > 256 {
		return nil, ErrInvalid
	}
	prefix, err := repairRoot(z.File)
	if err != nil {
		return nil, err
	}
	files := []SkillBundleFile{}
	found := false
	total := 0
	for _, f := range z.File {
		if f.FileInfo().IsDir() {
			continue
		}
		name, ok := strings.CutPrefix(f.Name, prefix)
		if !ok {
			return nil, ErrInvalid
		}
		content, err := readRepairText(f)
		if err != nil {
			return nil, err
		}
		if name == "SKILL.md" {
			if content != item.Instructions {
				return nil, ErrConflict
			}
			continue
		}
		total += len(content)
		if total > maxSkillBundleBytes {
			return nil, ErrInvalid
		}
		if containsSecret(name + "\n" + content) {
			return nil, ErrSecretDetected
		}
		found = found || slices.Contains(item.MissingLinks, name)
		files = append(files, SkillBundleFile{Path: name, SHA256: ContentHash(content), Content: content})
	}
	slices.SortFunc(files, func(a, b SkillBundleFile) int { return strings.Compare(a.Path, b.Path) })
	bundle := &SkillBundle{SHA256: skillBundleHash(files), Files: files}
	if !found || !validSkillBundle(bundle) {
		return nil, ErrInvalid
	}
	return bundle, nil
}

func repairRoot(files []*zip.File) (string, error) {
	seen := map[string]bool{}
	doc := ""
	for _, f := range files {
		name := strings.TrimSuffix(f.Name, "/")
		lower := strings.ToLower(name)
		if !validSkillBundlePath(name, "") || seen[lower] || (!f.Mode().IsRegular() && !f.Mode().IsDir()) {
			return "", ErrInvalid
		}
		seen[lower] = true
		if lower == "skill.md" || strings.HasSuffix(lower, "/skill.md") {
			if doc != "" || !strings.HasSuffix(name, "SKILL.md") || !f.Mode().IsRegular() {
				return "", ErrInvalid
			}
			doc = name
		}
	}
	if doc == "" || strings.Count(doc, "/") > 1 {
		return "", ErrInvalid
	}
	return strings.TrimSuffix(doc, "SKILL.md"), nil
}

func readRepairText(f *zip.File) (string, error) {
	if f.UncompressedSize64 > maxSkillFileBytes {
		return "", ErrInvalid
	}
	r, err := f.Open()
	if err != nil {
		return "", ErrInvalid
	}
	b, err := io.ReadAll(io.LimitReader(r, maxSkillFileBytes+1))
	closeErr := r.Close()
	if err != nil || closeErr != nil || len(b) > maxSkillFileBytes {
		return "", ErrInvalid
	}
	return string(b), nil
}
