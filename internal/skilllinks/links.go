// Package skilllinks checks documented dependencies without reading the filesystem.
package skilllinks

import (
	"net/url"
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

// Compare documented file dependencies with the contents that will be available.
func Missing(body string, validPath, exists func(string) bool) []string {
	return missing(body, validPath, exists, 32)
}

// Referenced returns documented dependencies among a bounded set of candidate file paths.
func Referenced(body string, candidates map[string]bool) []string {
	return missing(body, func(name string) bool { return candidates[name] }, func(string) bool { return false }, len(candidates))
}

func missing(body string, validPath, exists func(string) bool, limit int) []string {
	var missing []string
	seen := map[string]bool{}
	check := func(dest string) {
		name := strings.TrimPrefix(dest, "./")
		// Extensionless relative links may refer to directories in the source repository.
		if filepath.Ext(name) == "" {
			return
		}
		if len(missing) >= limit || seen[name] || !validPath(name) || strings.HasSuffix(name, "/") || name == "SKILL.md" {
			return
		}
		seen[name] = true
		if !exists(name) {
			missing = append(missing, name)
		}
	}
	WalkRelative(body, check)
	for _, pattern := range []*regexp.Regexp{rootedSkillScript, inlineRootScript} {
		for _, match := range pattern.FindAllStringSubmatch(body, -1) {
			check(match[1])
		}
	}
	return missing
}

func WalkRelative(body string, visit func(string)) {
	source := []byte(body)
	doc := goldmark.DefaultParser().Parse(text.NewReader(source))
	_ = ast.Walk(doc, func(node ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		var dest []byte
		switch n := node.(type) {
		case *ast.CodeSpan:
			for parent := n.Parent(); parent != nil; parent = parent.Parent() {
				if parent.Kind() == ast.KindLink || parent.Kind() == ast.KindImage {
					return ast.WalkSkipChildren, nil
				}
			}
			if span, ok := n.FirstChild().(*ast.Text); ok && span.NextSibling() == nil {
				name := string(span.Segment.Value(source))
				// Artifact template skills name the root manifest that locates their retained asset.
				if strings.TrimPrefix(name, "./") == "artifact-template.json" || inlineReferenceDoc.MatchString(name) {
					visit(name)
				}
			}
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
