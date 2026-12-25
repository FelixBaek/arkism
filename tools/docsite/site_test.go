package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeFile(t *testing.T, file, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestRepositoryGuidesBuildWithoutBrokenLinks(t *testing.T) {
	s, err := load(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	if len(s.broken) > 0 {
		t.Fatalf("broken links in the guides:\n%s", strings.Join(s.broken, "\n"))
	}
	out := t.TempDir()
	if err := s.write(out); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"index.html", "llms.txt", "llms-full.txt", "style.css", ".nojekyll", "server.html", "server.md", "docker.html", "remote-mcp.html"} {
		if _, err := os.Stat(filepath.Join(out, name)); err != nil {
			t.Error("missing", name)
		}
	}
	llms, _ := os.ReadFile(filepath.Join(out, "llms.txt"))
	if !strings.HasPrefix(string(llms), "# Arkism\n\n> ") || !strings.Contains(string(llms), "- [Server mode](server.md): ") ||
		!strings.Contains(string(llms), "](docker.md): ") || !strings.Contains(string(llms), "](remote-mcp.md): ") {
		t.Fatalf("llms.txt:\n%s", llms)
	}
}

func TestTwoGuideFoldersShareOneFlatSite(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "guide", "a.md"), "# A\n\n[docker](../docs/guides/d.md#run)\n")
	writeFile(t, filepath.Join(root, "docs", "guides", "d.md"), "# D\n\n## Run\n\n[a](../../guide/a.md) [gone](a.md)\n")
	s, err := load(root)
	if err != nil {
		t.Fatal(err)
	}
	if got := s.byName["a"].html + s.byName["d"].html; !strings.Contains(got, `href="d.html#run"`) || !strings.Contains(got, `href="a.html"`) {
		t.Fatalf("links:\n%s", got)
	}
	if len(s.broken) != 1 || s.broken[0] != "docs/guides/d.md: a.md: no such file" {
		t.Fatalf("broken: %q", s.broken)
	}
	writeFile(t, filepath.Join(root, "docs", "guides", "a.md"), "# Other A\n")
	if _, err := load(root); err == nil || !strings.Contains(err.Error(), "same page name") {
		t.Fatalf("a repeated page name: %v", err)
	}
}

func TestLinksAreRewrittenAndCheckedAsGitHubShowsThem(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "tools", "x.sh"), "")
	writeFile(t, filepath.Join(root, "guide", "images", "a.png"), "")
	writeFile(t, filepath.Join(root, "guide", "b.md"), "# B title\n\nIntro text.\n\n## Set up `memoryd` (v2)\n\n## 서버 설정\n\n## Set up `memoryd` (v2)\n")
	writeFile(t, filepath.Join(root, "guide", "a.md"), strings.Join([]string{
		"# A", "",
		"[ok](b.md#set-up-memoryd-v2) [dup](b.md#set-up-memoryd-v2-1) [ko](b.md#서버-설정) [self](#a)",
		"[tool](../tools/x.sh) [dir](../tools) [web](https://example.com/x.md) ![img](images/a.png)",
		"[gone](missing.md) [nohead](b.md#nope) [selfbad](#nope) [up](../../etc/passwd)", "",
	}, "\n"))
	s, err := load(root)
	if err != nil {
		t.Fatal(err)
	}
	html := s.byName["a"].html
	for _, want := range []string{`href="b.html#set-up-memoryd-v2"`, `href="b.html#set-up-memoryd-v2-1"`, `href="b.html#%EC%84%9C%EB%B2%84-%EC%84%A4%EC%A0%95"`, `href="#a"`,
		`href="` + repoURL + `/blob/main/tools/x.sh"`, `href="` + repoURL + `/tree/main/tools"`, `href="https://example.com/x.md"`, `src="images/a.png"`} {
		if !strings.Contains(html, want) {
			t.Errorf("missing %s in\n%s", want, html)
		}
	}
	got := strings.Join(s.broken, "\n")
	for _, want := range []string{"missing.md: no such file", "b.md#nope: no such heading", "#nope: no such heading in guide/a.md", "../../etc/passwd: outside the repository"} {
		if !strings.Contains(got, want) {
			t.Errorf("not reported: %s\n%s", want, got)
		}
	}
	if len(s.broken) != 4 {
		t.Fatalf("broken: %q", s.broken)
	}
	if b := s.byName["b"]; b.title != "B title" || b.desc != "Intro text." {
		t.Fatalf("title %q desc %q", b.title, b.desc)
	}
}
