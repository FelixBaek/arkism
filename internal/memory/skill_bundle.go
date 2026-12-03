package memory

import (
	"encoding/json"
	"path"
	"strings"
	"unicode"
	"unicode/utf8"
)

// SkillBundle contains text companions captured by the importer, never server paths.
// SHA256 commits to sorted path + LF + file SHA256 + LF entries (UTF-8).
// A binary, oversized, over-budget or secret-looking companion is pinned by hash only: Omitted names
// why, Size is its byte length and Content stays empty; the server never serves it.
type SkillBundle struct {
	SHA256 string            `json:"sha256" bson:"sha256"`
	Files  []SkillBundleFile `json:"files" bson:"files"`
}
type SkillBundleFile struct {
	Path    string `json:"path" bson:"path"`
	SHA256  string `json:"sha256" bson:"sha256"`
	Content string `json:"content" bson:"content"`
	Size    int64  `json:"size,omitempty" bson:"size,omitempty"`
	Omitted string `json:"omitted,omitempty" bson:"omitted,omitempty"`
}

const maxSkillBundleEntries = 2048

// A hash-only entry carries no content key at all, so clients can tell it from an empty file.
func (f SkillBundleFile) MarshalJSON() ([]byte, error) {
	if f.Omitted != "" {
		return json.Marshal(struct {
			Path    string `json:"path"`
			SHA256  string `json:"sha256"`
			Size    int64  `json:"size"`
			Omitted string `json:"omitted"`
		}{f.Path, f.SHA256, f.Size, f.Omitted})
	}
	return json.Marshal(struct {
		Path    string `json:"path"`
		SHA256  string `json:"sha256"`
		Content string `json:"content"`
	}{f.Path, f.SHA256, f.Content})
}

// checkedSkillSource returns the read representation without changing the stored record.
func checkedSkillSource(r Record) (Record, error) {
	if r.SkillBundle == nil {
		return r, nil
	}
	if !validSkillBundle(r.SkillBundle) {
		return Record{}, ErrConflict
	}
	safe, err := snapshotSkillBundle(r.SkillBundle, nil, nil)
	if err != nil {
		return Record{}, err
	}
	r.SkillBundle = safe
	return r, nil
}

func skillBundleHash(files []SkillBundleFile) string {
	var manifest strings.Builder
	for _, f := range files {
		manifest.WriteString(f.Path + "\n" + f.SHA256 + "\n")
	}
	return ContentHash(manifest.String())
}

func validSkillBundle(b *SkillBundle) bool {
	if b == nil {
		return true
	}
	if len(b.Files) > maxSkillBundleEntries || b.SHA256 != skillBundleHash(b.Files) || b.Files == nil {
		return false
	}
	total, previous := 0, ""
	for _, f := range b.Files {
		if !validSkillBundlePath(f.Path, previous) {
			return false
		}
		if f.Omitted != "" {
			if !validOmittedSkillBundleFile(f) {
				return false
			}
			previous = f.Path
			continue
		}
		if f.Size != 0 || !utf8.ValidString(f.Content) || strings.ContainsRune(f.Content, 0) || len(f.Content) > maxSkillFileBytes || f.SHA256 != ContentHash(f.Content) {
			return false
		}
		total += len(f.Content)
		if total > maxSkillBundleBytes {
			return false
		}
		previous = f.Path
	}
	return true
}

func validSkillBundlePath(name, previous string) bool {
	if !utf8.ValidString(name) || len(name) > 512 || name <= previous || path.IsAbs(name) || path.Clean(name) != name || strings.ContainsAny(name, "\\:") || strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return false
	}
	for _, part := range strings.Split(name, "/") {
		p := strings.ToLower(part)
		if strings.HasPrefix(p, ".") || p == "node_modules" || p == "__pycache__" || strings.HasSuffix(p, ".key") || strings.HasSuffix(p, ".pem") || strings.HasSuffix(p, ".token") {
			return false
		}
	}
	return true
}

func validOmittedSkillBundleFile(f SkillBundleFile) bool {
	return (f.Omitted == "binary" || f.Omitted == "too_large" || f.Omitted == "limit" || f.Omitted == "secret") && f.Content == "" && f.Size > 0 && crewHashRe.MatchString(f.SHA256)
}

// PinnedCompanionPath resolves a name in a validated version manifest. Legacy
// repository imports may store paths under the skill directory. As in MCP
// reads, both the approved ID and SKILL.md source must name that directory.
// Probe exact keys only and fail closed if two roots are possible.
func PinnedCompanionPath(requested, skillID, sourcePath string, has func(string) bool) string {
	if !validSkillBundlePath(requested, "") {
		return ""
	}
	// Exact entries, including hash-only pins, take precedence.
	if has(requested) {
		return requested
	}
	source, ok := strings.CutSuffix(strings.ReplaceAll(sourcePath, "\\", "/"), "/SKILL.md")
	if !ok {
		return ""
	}
	found := ""
	for dir := skillID; strings.Contains(dir, "/"); {
		name := dir + "/" + requested
		if strings.HasSuffix("/"+source, "/"+dir) && validSkillBundlePath(name, "") && has(name) {
			if found != "" {
				return ""
			}
			found = name
		}
		_, dir, _ = strings.Cut(dir, "/")
	}
	return found
}
