package main

import (
	"bytes"
	"fmt"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"unicode"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/renderer/html"
	"github.com/yuin/goldmark/text"
)

// guideDirs hold the guides, one page per Markdown file. A file name is used
// once across them, because the site is flat.
var guideDirs = []string{"guide", "docs/guides"}

// repoURL is where links to files outside guideDirs point: the site only
// carries the guides.
const repoURL = "https://github.com/FelixBaek/arkism"

type page struct {
	dir   string // the guideDirs entry it is in
	name  string // file name without .md
	src   []byte
	doc   ast.Node
	title string
	desc  string
	ids   map[string]bool
	html  string
}

type site struct {
	root   string
	pages  []*page
	byName map[string]*page
	broken []string
}

func markdown() goldmark.Markdown {
	return goldmark.New(
		goldmark.WithExtensions(extension.GFM),
		goldmark.WithParserOptions(parser.WithAutoHeadingID()),
		// The guides are this repository's own files; their inline HTML is kept.
		goldmark.WithRendererOptions(html.WithUnsafe()),
	)
}

// githubIDs makes heading IDs the way GitHub does, so a #fragment that works
// on GitHub works on the site: lower case, letters, digits, marks, "_" and
// "-" kept, spaces become "-", other characters dropped, repeats get -1, -2.
type githubIDs struct{ seen map[string]int }

func slug(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		switch {
		case r == ' ':
			b.WriteRune('-')
		case unicode.IsLetter(r) || unicode.IsNumber(r) || unicode.IsMark(r) || r == '_' || r == '-':
			b.WriteRune(r)
		}
	}
	return b.String()
}

func (g *githubIDs) Generate(value []byte, _ ast.NodeKind) []byte {
	base := slug(string(value))
	id := base
	if n := g.seen[base]; n > 0 {
		id = fmt.Sprintf("%s-%d", base, n)
	}
	g.seen[base]++
	return []byte(id)
}

func (g *githubIDs) Put(value []byte) { g.seen[string(value)]++ }

// load parses every guide, then resolves and checks every link.
func load(root string) (*site, error) {
	s := &site{root: root, byName: map[string]*page{}}
	md := markdown()
	for _, dir := range guideDirs {
		files, err := filepath.Glob(filepath.Join(root, filepath.FromSlash(dir), "*.md"))
		if err != nil {
			return nil, err
		}
		for _, f := range files {
			p, err := parsePage(md, f)
			if err != nil {
				return nil, err
			}
			p.dir = dir
			if other := s.byName[p.name]; other != nil {
				return nil, fmt.Errorf("%s and %s have the same page name", other.file(), p.file())
			}
			s.pages = append(s.pages, p)
			s.byName[p.name] = p
		}
	}
	if len(s.pages) == 0 {
		return nil, fmt.Errorf("no guides under %s", root)
	}
	sort.Slice(s.pages, func(i, j int) bool { return s.pages[i].name < s.pages[j].name })
	for _, p := range s.pages {
		s.relink(p)
		var buf bytes.Buffer
		if err := md.Renderer().Render(&buf, p.src, p.doc); err != nil {
			return nil, err
		}
		p.html = buf.String()
	}
	return s, nil
}

// file is the page's path in the repository.
func (p *page) file() string { return p.dir + "/" + p.name + ".md" }

func parsePage(md goldmark.Markdown, file string) (*page, error) {
	src, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	src = bytes.ReplaceAll(src, []byte("\r\n"), []byte("\n"))
	ids := &githubIDs{seen: map[string]int{}}
	doc := md.Parser().Parse(text.NewReader(src), parser.WithContext(parser.NewContext(parser.WithIDs(ids))))
	p := &page{name: strings.TrimSuffix(filepath.Base(file), ".md"), src: src, doc: doc, ids: map[string]bool{}}
	_ = ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		switch n := n.(type) {
		case *ast.Heading:
			if id, ok := n.AttributeString("id"); ok {
				p.ids[string(id.([]byte))] = true
			}
			if n.Level == 1 && p.title == "" {
				p.title = plain(n, src)
			}
		case *ast.Paragraph:
			if p.desc == "" && n.Parent() == doc {
				p.desc = summary(plain(n, src))
			}
		}
		return ast.WalkContinue, nil
	})
	if p.title == "" {
		p.title = p.name
	}
	return p, nil
}

// plain is the text of a node without markup.
func plain(n ast.Node, src []byte) string {
	var b strings.Builder
	_ = ast.Walk(n, func(c ast.Node, entering bool) (ast.WalkStatus, error) {
		if entering {
			switch t := c.(type) {
			case *ast.Text:
				b.Write(t.Segment.Value(src))
				if t.SoftLineBreak() {
					b.WriteByte(' ')
				}
			case *ast.String:
				b.Write(t.Value)
			}
		}
		return ast.WalkContinue, nil
	})
	return strings.TrimSpace(b.String())
}

func summary(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > 200 {
		return string(r[:197]) + "..."
	}
	return s
}

// relink rewrites each link of p: another guide becomes its .html page, an
// image under guide/images stays, any other repository file goes to GitHub.
// Missing files and headings are recorded as broken.
func (s *site) relink(p *page) {
	_ = ast.Walk(p.doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		switch l := n.(type) {
		case *ast.Link:
			l.Destination = []byte(s.resolve(p, string(l.Destination)))
		case *ast.Image:
			l.Destination = []byte(s.resolve(p, string(l.Destination)))
		}
		return ast.WalkContinue, nil
	})
}

func external(dest string) bool {
	u, err := url.Parse(dest)
	return err == nil && (u.Scheme != "" || strings.HasPrefix(dest, "//"))
}

func (s *site) brokenLink(p *page, dest, why string) {
	s.broken = append(s.broken, fmt.Sprintf("%s: %s: %s", p.file(), dest, why))
}

func (s *site) resolve(p *page, dest string) string {
	if dest == "" || external(dest) {
		return dest
	}
	target, frag, _ := strings.Cut(dest, "#")
	if target == "" {
		s.checkFragment(p, p, dest, frag)
		return dest
	}
	unescaped, err := url.PathUnescape(target)
	if err != nil {
		s.brokenLink(p, dest, "bad path")
		return dest
	}
	repoPath := path.Clean(path.Join(p.dir, unescaped))
	if strings.HasPrefix(repoPath, "../") || repoPath == ".." {
		s.brokenLink(p, dest, "outside the repository")
		return dest
	}
	if to := s.byName[strings.TrimSuffix(path.Base(repoPath), ".md")]; to != nil && to.file() == repoPath {
		s.checkFragment(p, to, dest, frag)
		return withFragment(to.name+".html", frag)
	}
	info, err := os.Stat(filepath.Join(s.root, filepath.FromSlash(repoPath)))
	if err != nil {
		s.brokenLink(p, dest, "no such file")
		return dest
	}
	if strings.HasPrefix(repoPath, "guide/images/") {
		return withFragment(strings.TrimPrefix(repoPath, "guide/"), frag)
	}
	kind := "blob"
	if info.IsDir() {
		kind = "tree"
	}
	return withFragment(repoURL+"/"+kind+"/main/"+repoPath, frag)
}

func withFragment(target, frag string) string {
	if frag == "" {
		return target
	}
	return target + "#" + frag
}

// checkFragment records a #heading that the target guide does not have.
// GitHub's own line anchors (#L10) are left alone.
func (s *site) checkFragment(from, to *page, dest, frag string) {
	if frag == "" || strings.HasPrefix(frag, "L") && strings.Trim(frag[1:], "0123456789-L") == "" {
		return
	}
	id, err := url.PathUnescape(frag)
	if err != nil || !to.ids[strings.ToLower(id)] {
		s.brokenLink(from, dest, "no such heading in "+to.file())
	}
}
