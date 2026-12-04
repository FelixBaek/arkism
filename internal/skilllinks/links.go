// Package skilllinks checks documented dependencies without reading the filesystem.
package skilllinks

import (
	"net/url"
	"path"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/text"
)

// A script invoked from a skill root may be documented only inside a command.
const skillRootScriptPath = `\$\{(?:SKILL_ROOT|CLAUDE_SKILL_DIR)\}/(scripts/[A-Za-z0-9_./-]+\.(?:py|sh|js|cjs|mjs))`

var rootedSkillScript = regexp.MustCompile(`(?m)(?:^|[[:space:]\x60])(?:python3?|bash|sh|node)[ \t]+["']?` + skillRootScriptPath + `(?:"|'|[[:space:]\x60]|$)`)
var inlineRootScript = regexp.MustCompile(`\x60` + skillRootScriptPath + `\x60`)

// A literal reference-document path in inline code is common in skill instructions and tables.
var inlineReferenceDoc = regexp.MustCompile(`^(?:\./)?references/(?:[\pL\pN_-][\pL\pN_. -]*/)*[\pL\pN_-][\pL\pN_. -]*\.md$`)

var siblingReferenceDoc = regexp.MustCompile(`^(?:\.\./)+(?:[\pL\pN_-][\pL\pN_.-]*/)*references/(?:[\pL\pN_-][\pL\pN_. -]*/)*[\pL\pN_-][\pL\pN_. -]*\.md$`)

// Compare documented file dependencies with the contents that will be available.
func Missing(body string, validPath, exists func(string) bool) []string {
	return missing(body, validPath, exists, nil, 32, "")
}

// Referenced returns documented dependencies among a bounded set of candidate file paths.
func Referenced(body, dir string, candidates map[string]bool) []string {
	absent := func(string) bool { return false }
	return missing(body, func(name string) bool { return candidates[name] }, absent, absent, len(candidates), dir)
}

// MissingInRepository checks a known source layout exclusively against immutable manifest keys.
func MissingInRepository(body, dir string, validPath, exists, repoExists func(string) bool) []string {
	return missing(body, validPath, exists, repoExists, 32, dir)
}

// AllMissingInRepository checks every distinct path in a size-limited skill snapshot.
func AllMissingInRepository(body, dir string, validPath, exists, repoExists func(string) bool) []string {
	return missing(body, validPath, exists, repoExists, len(body), dir)
}

func bundleReference(dest, dir string) (name string, sibling bool) {
	name = strings.TrimPrefix(dest, "./")
	if dir == "" || !strings.HasPrefix(name, "../") {
		return name, false
	}
	if !siblingReferenceDoc.MatchString(name) {
		return "", false
	}
	name = path.Join(dir, name)
	if name == ".." || strings.HasPrefix(name, "../") {
		return "", false
	}
	if local, ok := strings.CutPrefix(name, dir+"/"); ok {
		return local, false
	}
	return name, true
}

func missing(body string, validPath, exists, repoExists func(string) bool, limit int, dir string) []string {
	var missing []string
	seen := map[string]bool{}
	check := func(dest string) {
		name, sibling := bundleReference(dest, dir)
		present := exists
		if sibling {
			present = repoExists
		}
		// Extensionless relative links may refer to directories in the source repository.
		if filepath.Ext(name) == "" {
			return
		}
		if len(missing) >= limit || seen[name] || !validPath(name) || strings.HasSuffix(name, "/") || name == "SKILL.md" {
			return
		}
		if !present(name) {
			seen[name] = true
			missing = append(missing, name)
		}
	}
	walkRelative(body, check, dir != "")
	for _, pattern := range []*regexp.Regexp{rootedSkillScript, inlineRootScript} {
		for _, match := range pattern.FindAllStringSubmatch(body, -1) {
			check(match[1])
		}
	}
	return missing
}

func WalkRelative(body string, visit func(string)) {
	walkRelative(body, visit, false)
}

func walkRelative(body string, visit func(string), repository bool) {
	source := []byte(body)
	doc := goldmark.DefaultParser().Parse(text.NewReader(source))
	_ = ast.Walk(doc, func(node ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		var dest []byte
		switch n := node.(type) {
		case *ast.CodeSpan:
			visitCodeReference(n, source, repository, visit)
			return ast.WalkSkipChildren, nil
		case *ast.Link:
			dest = n.Destination
		case *ast.Image:
			dest = n.Destination
		default:
			return ast.WalkContinue, nil
		}
		u, err := url.Parse(string(dest))
		if err == nil && u.Scheme == "" && u.Host == "" && u.Path != "" && !strings.HasPrefix(u.Path, "/") && !strings.HasPrefix(u.Path, "~") {
			visit(u.Path)
		}
		return ast.WalkContinue, nil
	})
}

func visitCodeReference(n *ast.CodeSpan, source []byte, repository bool, visit func(string)) {
	for parent := n.Parent(); parent != nil; parent = parent.Parent() {
		if parent.Kind() == ast.KindLink || parent.Kind() == ast.KindImage {
			return
		}
	}
	span, ok := n.FirstChild().(*ast.Text)
	if !ok || span.NextSibling() != nil {
		return
	}
	name := string(span.Segment.Value(source))
	if strings.TrimPrefix(name, "./") == "artifact-template.json" || inlineReferenceDoc.MatchString(name) || (repository && siblingReferenceDoc.MatchString(name)) {
		visit(name)
	}
}
