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

// Compare documented file dependencies with the contents that will be available.
func Missing(body string, validPath, exists func(string) bool) []string {
	var missing []string
	seen := map[string]bool{}
	check := func(dest string) {
		name := strings.TrimPrefix(dest, "./")
		// Extensionless relative links may refer to directories in the source repository.
		if filepath.Ext(name) == "" {
			return
		}
		if len(missing) >= 32 || seen[name] || !validPath(name) || strings.HasSuffix(name, "/") || name == "SKILL.md" {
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
