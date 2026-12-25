package skills

// Arkism's own skill check: offline, deterministic, no external tools. It runs on every
// scan, alone on a PC without the NVIDIA scanners and next to them where they are installed.
// The rules are in internal/skillscan, which the server uses as well.

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/FelixBaek/arkism/internal/skilllinks"
	"github.com/FelixBaek/arkism/internal/skillscan"
)

const (
	builtinVersion      = skillscan.Version
	builtinKeepFindings = 50
)

// builtinFiles lists the folder's regular files (no links, no .git), at most skillscan.MaxFiles, in path order.
func builtinFiles(folder string) []string {
	var rels []string
	_ = filepath.WalkDir(folder, func(p string, d fs.DirEntry, err error) error { // the callback never fails
		if err != nil {
			return nil
		}
		if d.IsDir() && d.Name() == ".git" && p != folder {
			return filepath.SkipDir
		}
		if d.Type().IsRegular() {
			rel, _ := filepath.Rel(folder, p)
			rels = append(rels, filepath.ToSlash(rel))
		}
		return nil
	})
	sortPaths(rels)
	return rels[:min(len(rels), skillscan.MaxFiles)]
}

// builtinReadText is the file's text, or nil for binaries and files over 1 MB.
func builtinReadText(p string) []byte {
	st, err := os.Stat(p)
	if err != nil || !st.Mode().IsRegular() || st.Size() > skillscan.MaxFileBytes {
		return nil
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		return nil
	}
	return skillscan.Text(raw)
}

// builtinSecurity scans every text file of the folder line by line.
func builtinSecurity(folder string) []skillscan.Finding {
	return skillscan.Scan(builtinFiles(folder), func(rel string) []byte { return builtinReadText(filepath.Join(folder, filepath.FromSlash(rel))) })
}

var reRefPath = regexp.MustCompile("(?:^|[\\s`'\"(\\[])((?:scripts|references|assets)/[A-Za-z0-9._/-]*[A-Za-z0-9_-]\\.[A-Za-z0-9]{1,8})\\b")

// builtinQuality is a 0–100 score for how well-formed the skill folder is, and what cost points.
func builtinQuality(folder string) (float64, []string) {
	raw := builtinReadText(filepath.Join(folder, "SKILL.md"))
	if raw == nil {
		return 0, []string{"SKILL.md 없음"}
	}
	score, issues := 20, []string{}
	keys, body, ok := skillscan.FrontMatter(string(raw))
	name, desc := keys["name"], keys["description"]
	switch {
	case !ok:
		issues = append(issues, "frontmatter 없음")
	default:
		if name != "" {
			score += 15
		} else {
			issues = append(issues, "name 없음")
		}
		if desc != "" {
			score += 10
		} else {
			issues = append(issues, "description 없음")
		}
	}
	switch n := utf8.RuneCountInString(desc); {
	case desc == "":
	case n < 20:
		issues = append(issues, "description이 너무 짧음")
		score += 5
	case n > 1024:
		issues = append(issues, "description이 너무 김")
		score += 5
	default:
		score += 15
	}
	trimmed := strings.TrimSpace(body)
	switch lines := strings.Count(trimmed, "\n") + 1; {
	case trimmed == "":
		issues = append(issues, "본문 없음")
	case utf8.RuneCountInString(trimmed) < 80:
		issues = append(issues, "본문이 너무 짧음")
	case lines > 800 || len(trimmed) > 100<<10:
		issues = append(issues, "본문이 너무 김")
		score += 5
	default:
		score += 20
	}
	exists := func(rel string) bool {
		p := filepath.Clean(filepath.Join(folder, filepath.FromSlash(rel)))
		if r, err := filepath.Rel(folder, p); err != nil || r == ".." || strings.HasPrefix(r, ".."+string(filepath.Separator)) {
			return false
		}
		_, err := os.Stat(p)
		return err == nil
	}
	missingRefs, broken := builtinQualityLinks(body, exists)
	if missingRefs == 0 {
		score += 10
	} else {
		issues = append(issues, "언급한 파일 "+strconv.Itoa(missingRefs)+"개 없음")
	}
	if broken == 0 {
		score += 10
	} else {
		issues = append(issues, "깨진 상대 링크 "+strconv.Itoa(broken)+"개")
	}
	if missingRefs > 0 || broken > 0 {
		score = min(score, 89) // Grade A requires all referenced files and local links.
	}
	return float64(score), issues
}

// builtinQualityLinks counts mentioned files and relative markdown links that do not exist in the folder.
func builtinQualityLinks(body string, exists func(string) bool) (int, int) {
	missingRefs := 0
	for _, m := range reRefPath.FindAllStringSubmatch(body, -1) {
		if !exists(m[1]) {
			missingRefs++
		}
	}
	broken := 0
	skilllinks.WalkRelative(body, func(path string) {
		if !exists(path) {
			broken++
		}
	})
	return missingRefs, broken
}

func builtinGrade(score float64) string {
	switch {
	case score >= 90:
		return "A"
	case score >= 75:
		return "B"
	case score >= 60:
		return "C"
	case score >= 40:
		return "D"
	}
	return "F"
}

func findingsAny(list []skillscan.Finding) []any {
	out := []any{}
	for _, f := range list[:min(len(list), builtinKeepFindings)] {
		out = append(out, map[string]any{"category": f.Category, "pattern": f.Pattern, "severity": f.Severity, "file": f.File, "line": f.Line})
	}
	return out
}

// labelRank is the severity rank of a "category · pattern · severity[ · file:line]" label.
func labelRank(label string) int {
	for _, p := range strings.Split(label, " · ") {
		if r, ok := skillscan.SeverityRank[strings.ToUpper(p)]; ok {
			return r
		}
	}
	return 9
}

// mergeTop keeps the three most severe distinct labels of both scanners.
func mergeTop(a, b []string) []string {
	all := append(append([]string{}, a...), b...)
	sort.SliceStable(all, func(i, j int) bool { return labelRank(all[i]) < labelRank(all[j]) })
	out := []string{}
	for _, l := range all {
		if l != "" && !containsStr(out, l) {
			out = append(out, l)
		}
		if len(out) == 3 {
			break
		}
	}
	return out
}

func worseVerdict(a, b string) string {
	rank := map[string]int{"SAFE": 0, "CAUTION": 1, "DO_NOT_INSTALL": 2}
	if ra, ok := rank[a]; !ok || rank[b] > ra {
		return b
	}
	return a
}
