package main

import (
	"bytes"
	"fmt"
	"html/template"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

var layout = template.Must(template.New("page").Parse(`<!doctype html>
<html lang="{{.Lang}}">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>{{.Title}} · Arkism docs</title>
{{if .Desc}}<meta name="description" content="{{.Desc}}">{{end}}
<link rel="stylesheet" href="style.css">
</head>
<body>
<nav>
<a class="home" href="index.html">Arkism docs</a>
<ul>
{{range .Nav}}<li><a href="{{.Href}}"{{if .Current}} aria-current="page"{{end}}>{{.Title}}</a></li>
{{end}}</ul>
<p class="meta"><a href="llms.txt">llms.txt</a> · <a href="https://github.com/FelixBaek/arkism">GitHub</a></p>
</nav>
<main>
{{.Body}}
{{if .Source}}<p class="meta"><a href="{{.Source}}">Edit this page on GitHub</a></p>{{end}}
</main>
</body>
</html>
`))

const style = `:root{color-scheme:light dark;--fg:#1f2328;--bg:#fff;--muted:#59636e;--line:#d1d9e0;--accent:#c2410c;--code:#f6f8fa}
@media (prefers-color-scheme:dark){:root{--fg:#e6edf3;--bg:#0d1117;--muted:#9198a1;--line:#3d444d;--accent:#fb923c;--code:#151b23}}
*{box-sizing:border-box}body{margin:0;display:flex;font:16px/1.6 system-ui,-apple-system,"Segoe UI","Noto Sans KR",sans-serif;color:var(--fg);background:var(--bg)}
nav{width:17rem;flex:none;height:100vh;position:sticky;top:0;overflow:auto;padding:1.25rem 1rem;border-right:1px solid var(--line);font-size:.9rem}
nav ul{list-style:none;padding:0;margin:1rem 0}nav li a{display:block;padding:.2rem .5rem;border-radius:6px;color:var(--fg);text-decoration:none}
nav li a:hover{background:var(--code)}nav li a[aria-current]{color:var(--accent);background:var(--code);font-weight:600}
.home{font-weight:700;color:var(--fg);text-decoration:none}main{flex:1;min-width:0;max-width:52rem;padding:2rem 2.5rem}
a{color:var(--accent)}code,pre{font-family:ui-monospace,Consolas,monospace;font-size:.88em;background:var(--code);border-radius:6px}code{padding:.1em .3em}
pre{padding:1rem;overflow:auto}pre code{padding:0;background:none}table{border-collapse:collapse;display:block;overflow:auto}
th,td{border:1px solid var(--line);padding:.35rem .6rem;vertical-align:top}img{max-width:100%}blockquote{margin:0;padding:0 1rem;color:var(--muted);border-left:3px solid var(--line)}
.meta{color:var(--muted);font-size:.85rem}.index li{margin:.6rem 0}.index span{display:block;color:var(--muted);font-size:.9rem}
@media (max-width:50rem){body{display:block}nav{position:static;width:auto;height:auto;border-right:0;border-bottom:1px solid var(--line)}main{padding:1.25rem}}
`

type navItem struct {
	Href, Title string
	Current     bool
}

type pageData struct {
	Lang, Title, Desc, Source string
	Body                      template.HTML
	Nav                       []navItem
}

// lang guesses the page language: Korean when Hangul outnumbers Latin letters.
func lang(s string) string {
	hangul, latin := 0, 0
	for _, r := range s {
		switch {
		case r >= 0xAC00 && r <= 0xD7A3:
			hangul++
		case r < 0x80 && (r|0x20) >= 'a' && (r|0x20) <= 'z':
			latin++
		}
	}
	if hangul > latin/3 {
		return "ko"
	}
	return "en"
}

func (s *site) nav(current string) []navItem {
	items := make([]navItem, 0, len(s.pages))
	for _, p := range s.pages {
		items = append(items, navItem{Href: p.name + ".html", Title: p.title, Current: p.name == current})
	}
	return items
}

func render(file string, d pageData) error {
	var buf bytes.Buffer
	if err := layout.Execute(&buf, d); err != nil {
		return err
	}
	return os.WriteFile(file, buf.Bytes(), 0o644)
}

// write builds the site into out.
func (s *site) write(out string) error {
	if err := os.MkdirAll(out, 0o755); err != nil {
		return err
	}
	for _, p := range s.pages {
		d := pageData{Lang: lang(string(p.src)), Title: p.title, Desc: p.desc, Body: template.HTML(p.html), Nav: s.nav(p.name),
			Source: repoURL + "/blob/main/guide/" + p.name + ".md"}
		if err := render(filepath.Join(out, p.name+".html"), d); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(out, p.name+".md"), p.src, 0o644); err != nil {
			return err
		}
	}
	steps := []func(string) error{s.writeIndex, s.writeLLMs, s.copyImages, func(out string) error {
		if err := os.WriteFile(filepath.Join(out, "style.css"), []byte(style), 0o644); err != nil {
			return err
		}
		// GitHub Pages serves the files as they are, without Jekyll.
		return os.WriteFile(filepath.Join(out, ".nojekyll"), nil, 0o644)
	}}
	for _, step := range steps {
		if err := step(out); err != nil {
			return err
		}
	}
	return nil
}

func (s *site) writeIndex(out string) error {
	var b strings.Builder
	b.WriteString("<h1>Arkism documentation</h1>\n<p>" + template.HTMLEscapeString(intro) + "</p>\n<ul class=\"index\">\n")
	for _, p := range s.pages {
		fmt.Fprintf(&b, "<li><a href=\"%s.html\">%s</a><span>%s</span></li>\n", p.name, template.HTMLEscapeString(p.title), template.HTMLEscapeString(p.desc))
	}
	b.WriteString("</ul>\n")
	return render(filepath.Join(out, "index.html"), pageData{Lang: "en", Title: "Arkism documentation", Desc: intro, Body: template.HTML(b.String()), Nav: s.nav("")})
}

const intro = "Arkism is an open-source app that lets AI coding agents share memories and skills. These are its guides, built from guide/*.md in the repository."

// writeLLMs writes llms.txt (the index, linking each guide's Markdown source)
// and llms-full.txt (every guide in one file), following llmstxt.org.
func (s *site) writeLLMs(out string) error {
	var idx, full strings.Builder
	idx.WriteString("# Arkism\n\n> " + intro + "\n\nEach link is the guide's Markdown source; llms-full.txt has all of them in one file.\n\n## Guides\n\n")
	full.WriteString("# Arkism documentation\n\n> " + intro + "\n")
	for _, p := range s.pages {
		fmt.Fprintf(&idx, "- [%s](%s.md)", p.title, p.name)
		if p.desc != "" {
			idx.WriteString(": " + p.desc)
		}
		idx.WriteString("\n")
		fmt.Fprintf(&full, "\n---\n\n<!-- guide/%s.md -->\n\n%s", p.name, strings.TrimRight(string(p.src), "\n")+"\n")
	}
	idx.WriteString("\n## Optional\n\n- [Repository](" + repoURL + "): source code, README and roadmap\n")
	if err := os.WriteFile(filepath.Join(out, "llms.txt"), []byte(idx.String()), 0o644); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(out, "llms-full.txt"), []byte(full.String()), 0o644)
}

func (s *site) copyImages(out string) error {
	src := filepath.Join(s.root, "guide", "images")
	return filepath.WalkDir(src, func(file string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(src, file)
		if err != nil {
			return err
		}
		data, err := os.ReadFile(file)
		if err != nil {
			return err
		}
		dst := filepath.Join(out, "images", rel)
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return err
		}
		return os.WriteFile(dst, data, 0o644)
	})
}
