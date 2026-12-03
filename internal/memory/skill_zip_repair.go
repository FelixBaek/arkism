package memory

import (
	"archive/zip"
	"bytes"
	"context"
	"io"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/FelixBaek/arkism/internal/skilllinks"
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
	next := ImportSkillInput{Scope: in.Scope, SkillID: in.SkillID, Path: repairedSkillPath(item, bundle.SHA256), Content: item.Instructions, Analysis: active.Analysis, Compatibility: active.SkillCompatibility, Bundle: bundle, repairBase: active.ID}
	return s.importSkill(ctx, token, next, nil)
}

func repairable(item ResolvedSkill, id string) bool {
	return id != "" && item.VersionID == id && item.Error == "" && item.LatestApproved && !item.Deprecated
}

// Preserve only the validated skill-directory suffix used for legacy relative
// file resolution. The reviewed archive still has its own source identity.
func repairedSkillPath(item ResolvedSkill, hash string) string {
	root := "reviewed-zip/" + hash
	if item.Provenance != nil {
		old := strings.ReplaceAll(item.Provenance.SourcePath, "\\", "/")
		for dir := item.SkillID; strings.Contains(dir, "/"); {
			if validSkillBundlePath(dir, "") && strings.HasSuffix("/"+old, "/"+dir+"/SKILL.md") {
				return root + "/" + dir + "/SKILL.md"
			}
			_, dir, _ = strings.Cut(dir, "/")
		}
	}
	return root + "/SKILL.md"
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
	// Match the validated archive
	// entries against the approved instructions, including references beyond
	// the bounded diagnostic returned by ResolveSkills.
	names := make(map[string]bool, len(z.File))
	for _, entry := range z.File {
		if name, ok := strings.CutPrefix(entry.Name, prefix); ok && !entry.FileInfo().IsDir() {
			names[name] = true
		}
	}
	linked := skilllinks.Referenced(item.Instructions, skillRepositoryDir(item.SkillID, item.sourcePath()), names)
	incoming, err := collectRepairBundle(z.File, prefix, item.Instructions, linked)
	if err != nil || item.Bundle == nil || len(item.Bundle.Files) == 0 {
		return incoming, err
	}
	return extendRepairBundle(item, incoming, linked)
}

// Existing entries, including withheld files, are immutable in a repair.
func extendRepairBundle(item ResolvedSkill, incoming *SkillBundle, linked []string) (*SkillBundle, error) {
	base := item.Bundle
	if !validSkillBundle(base) {
		return nil, ErrConflict
	}
	files := slices.Clone(base.Files)
	byName := make(map[string]SkillBundleFile, len(files))
	for _, f := range files {
		key := strings.ToLower(f.Path)
		if _, exists := byName[key]; exists {
			return nil, ErrConflict
		}
		byName[key] = f
	}
	has := func(name string) bool { f, ok := byName[strings.ToLower(name)]; return ok && f.Path == name }
	source := ""
	if item.Provenance != nil {
		source = item.Provenance.SourcePath
	}
	gained := false
	for _, f := range incoming.Files {
		if old, ok := byName[strings.ToLower(f.Path)]; ok {
			if old != f {
				return nil, ErrConflict
			}
			continue
		}
		if PinnedCompanionPath(f.Path, item.SkillID, source, has) != "" {
			return nil, ErrConflict
		}
		if f.Omitted == "" && slices.Contains(linked, f.Path) {
			gained = true
		}
		files = append(files, f)
	}
	if !gained {
		return nil, ErrInvalid
	}
	slices.SortFunc(files, func(a, b SkillBundleFile) int { return strings.Compare(a.Path, b.Path) })
	merged := &SkillBundle{Files: files, SHA256: skillBundleHash(files)}
	if !validSkillBundle(merged) {
		return nil, ErrInvalid
	}
	if !preservesRepairAliases(item, source, has, merged) {
		return nil, ErrConflict
	}
	return merged, nil
}

func preservesRepairAliases(item ResolvedSkill, source string, has func(string) bool, merged *SkillBundle) bool {
	// A second legacy directory must not make an old short reference ambiguous.
	mergedNames := make(map[string]bool, len(merged.Files))
	for _, f := range merged.Files {
		mergedNames[f.Path] = true
	}
	after := func(name string) bool { return mergedNames[name] }
	nextSource := repairedSkillPath(item, merged.SHA256)
	for _, f := range item.Bundle.Files {
		for dir := item.SkillID; strings.Contains(dir, "/"); {
			if short, ok := strings.CutPrefix(f.Path, dir+"/"); ok && PinnedCompanionPath(short, item.SkillID, source, has) == f.Path && PinnedCompanionPath(short, item.SkillID, nextSource, after) != f.Path {
				return false
			}
			_, dir, _ = strings.Cut(dir, "/")
		}
	}
	return true
}

func collectRepairBundle(entries []*zip.File, prefix, instructions string, linked []string) (*SkillBundle, error) {
	files := []SkillBundleFile{}
	total := 0
	for _, f := range entries {
		if f.FileInfo().IsDir() {
			continue
		}
		name, ok := strings.CutPrefix(f.Name, prefix)
		if !ok || !validNestedRepairDoc(name, linked) {
			return nil, ErrInvalid
		}
		content, err := readRepairText(f, name)
		if err != nil {
			return nil, err
		}
		if name == "SKILL.md" {
			if content != instructions {
				return nil, ErrConflict
			}
			continue
		}
		total += len(content)
		if total > maxSkillBundleBytes {
			return nil, ErrInvalid
		}
		files = append(files, SkillBundleFile{Path: name, SHA256: ContentHash(content), Content: content})
	}
	slices.SortFunc(files, func(a, b SkillBundleFile) int { return strings.Compare(a.Path, b.Path) })
	bundle := &SkillBundle{SHA256: skillBundleHash(files), Files: files}
	if !validSkillBundle(bundle) {
		return nil, ErrInvalid
	}
	return safeRepairSnapshot(bundle, linked)
}

func safeRepairSnapshot(bundle *SkillBundle, missing []string) (*SkillBundle, error) {
	// Apply the same secret withholding before any preview reaches a client.
	safe, err := snapshotSkillBundle(bundle, &Inspection{}, new(string))
	if err != nil {
		return nil, err
	}
	for _, f := range safe.Files {
		if f.Omitted == "" && slices.Contains(missing, f.Path) {
			return safe, nil
		}
	}
	return nil, ErrInvalid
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
		if lower == "skill.md" || (strings.HasSuffix(lower, "/skill.md") && !strings.HasSuffix(name, "/skill.md")) {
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

// A lowercase skill.md below the selected root may be a reference document.
// It is inert text, accepted only at the exact path cited by the approved body.
func validNestedRepairDoc(name string, links []string) bool {
	return !strings.HasSuffix(name, "/skill.md") || slices.Contains(links, name)
}

// The relative entry name is optional. Do not echo control characters,
// formatting marks, markup, or unusually long names in the diagnostic.
var displayRepairPath = regexp.MustCompile(`^[\p{L}\p{N} _./-]{1,128}$`)

type repairNonText struct{ path string }

func (e repairNonText) Error() string { return "zip_repair_non_text" }
func (e repairNonText) Unwrap() error { return ErrInvalid }

func readRepairText(f *zip.File, name string) (string, error) {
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
	if !utf8.Valid(b) || bytes.IndexByte(b, 0) >= 0 {
		if !displayRepairPath.MatchString(name) {
			name = ""
		}
		return "", repairNonText{path: name}
	}
	return string(b), nil
}
