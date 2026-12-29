package main

import (
	"bytes"
	"fmt"
	"html/template"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"github.com/alecthomas/chroma/v2"
	chromahtml "github.com/alecthomas/chroma/v2/formatters/html"
	"github.com/alecthomas/chroma/v2/lexers"
	"github.com/alecthomas/chroma/v2/styles"
	"github.com/yuin/goldmark"
	highlighting "github.com/yuin/goldmark-highlighting/v2"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	extast "github.com/yuin/goldmark/extension/ast"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/renderer/html"
	"github.com/yuin/goldmark/text"
)

type heading struct {
	ID, Text string
	Level    int
}

type group struct {
	Name  string
	Pages []*page
}

// loadDocs lee el README y docs/ de src y devuelve las guías por grupos y en
// orden. Una guía que no está en guides sale igual, al final, con lo que diga
// su Markdown.
func loadDocs(src string) ([]group, []*page, error) {
	readme, err := os.ReadFile(filepath.Join(src, "README.md"))
	if err != nil {
		return nil, nil, err
	}
	files, err := filepath.Glob(filepath.Join(src, "docs", "*.md"))
	if err != nil {
		return nil, nil, err
	}
	pending := map[string]bool{}
	for _, f := range files {
		pending[strings.TrimSuffix(filepath.Base(f), ".md")] = true
	}
	var groups []group
	var docs []*page
	add := func(g string, p *page) {
		if len(groups) == 0 || groups[len(groups)-1].Name != g {
			groups = append(groups, group{Name: g})
		}
		last := &groups[len(groups)-1]
		last.Pages = append(last.Pages, p)
		docs = append(docs, p)
	}
	for _, g := range guides {
		if g.file == "" {
			p, err := docPage(startMarkdown(string(readme)), "README.md", g)
			if err != nil {
				return nil, nil, err
			}
			add(g.group, p)
			continue
		}
		if !pending[g.file] {
			return nil, nil, fmt.Errorf("docs/%s.md is in guides but not in %s", g.file, src)
		}
		delete(pending, g.file)
		b, err := os.ReadFile(filepath.Join(src, "docs", g.file+".md"))
		if err != nil {
			return nil, nil, err
		}
		p, err := docPage(string(b), "docs/"+g.file+".md", g)
		if err != nil {
			return nil, nil, err
		}
		add(g.group, p)
	}
	for _, f := range files {
		name := strings.TrimSuffix(filepath.Base(f), ".md")
		if !pending[name] {
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			return nil, nil, err
		}
		p, err := docPage(string(b), "docs/"+name+".md", guide{file: name})
		if err != nil {
			return nil, nil, err
		}
		add("More", p)
	}
	for i, p := range docs {
		if i > 0 {
			p.Prev = docs[i-1]
		}
		if i < len(docs)-1 {
			p.Next = docs[i+1]
		}
	}
	return groups, docs, nil
}

// startMarkdown saca del README las secciones de la guía de inicio, sin las
// imágenes, que en la web ya están en la portada.
func startMarkdown(readme string) string {
	var b strings.Builder
	b.WriteString("# Getting started\n\n")
	for _, s := range strings.Split("\n"+readme, "\n## ")[1:] {
		title, _, _ := strings.Cut(s, "\n")
		for _, want := range startSections {
			if title == want {
				b.WriteString("## " + s + "\n")
			}
		}
	}
	return pictures.ReplaceAllString(b.String(), "")
}

var pictures = regexp.MustCompile(`(?s)<p align="center">\s*<picture>.*?</picture>\s*</p>\n?`)

func docPage(md, source string, g guide) (*page, error) {
	p := &page{Source: source, Name: g.name, Title: g.title, Description: g.description, Image: "og.png", Path: "/docs/"}
	if g.file != "" {
		p.Path = "/docs/" + g.file + "/"
	}
	src := []byte(md)
	ctx := parser.NewContext(parser.WithIDs(&githubIDs{seen: map[string]int{}}))
	root := markdown.Parser().Parse(text.NewReader(src), parser.WithContext(ctx))
	err := ast.Walk(root, func(n ast.Node, in bool) (ast.WalkStatus, error) {
		if !in {
			return ast.WalkContinue, nil
		}
		switch n := n.(type) {
		case *ast.Link:
			n.Destination = []byte(docLink(string(n.Destination), path.Dir(source)))
		case *ast.Heading:
			id, _ := n.AttributeString("id")
			h := heading{ID: string(id.([]byte)), Text: plain(n, src), Level: n.Level}
			if n.Level == 1 {
				p.Name = or(p.Name, h.Text)
			} else if n.Level <= 3 {
				p.TOC = append(p.TOC, h)
			}
		case *extast.Table:
			labelCells(n, src)
		case *ast.Paragraph:
			if p.Description == "" {
				p.Description = cut(plain(n, src), 155)
			}
		}
		return ast.WalkContinue, nil
	})
	if err != nil {
		return nil, err
	}
	p.Title = or(p.Title, p.Name) + " | Mothlog docs"
	var b bytes.Buffer
	if err := markdown.Renderer().Render(&b, src, root); err != nil {
		return nil, fmt.Errorf("%s: %w", source, err)
	}
	// Las tablas anchas se desplazan dentro de su caja, no con la página.
	h := headings.ReplaceAllString(b.String(), `<h$1 id="$2">$3 <a class="anchor" href="#$2" aria-label="Link to this section">#</a></h$1>`)
	h = cells.ReplaceAllStringFunc(h, func(cell string) string {
		return code.ReplaceAllStringFunc(cell, breaks.Replace)
	})
	h = strings.ReplaceAll(h, "<table>", `<div class="table" tabindex="0" role="region" aria-label="Table"><table>`)
	p.Body = template.HTML(strings.ReplaceAll(h, "</table>", "</table></div>"))
	return p, nil
}

// labelCells pone en cada celda el título de su columna: en el móvil las filas
// se leen de arriba abajo y la cabecera no se ve.
func labelCells(t *extast.Table, src []byte) {
	var titles []string
	for row := t.FirstChild(); row != nil; row = row.NextSibling() {
		i := 0
		for c := row.FirstChild(); c != nil; c = c.NextSibling() {
			if row.Kind() == extast.KindTableHeader {
				titles = append(titles, plain(c, src))
			} else if i > 0 && i < len(titles) && c.HasChildren() {
				c.SetAttributeString("data-label", []byte(template.HTMLEscapeString(titles[i])))
			}
			i++
		}
	}
}

// En las tablas, las rutas largas se parten por sus barras.
var (
	cells  = regexp.MustCompile(`(?s)<td[^>]*>.*?</td>`)
	code   = regexp.MustCompile(`<code>[^<]*</code>`)
	breaks = strings.NewReplacer("</", "</", "<code>/", "<code>/", "://", "://", "/", "/<wbr>", "&amp;", "&amp;<wbr>")
)

// Cada título, menos el de la página, con un enlace a sí mismo.
var headings = regexp.MustCompile(`<h([2-4]) id="([^"]+)">(.*?)</h[2-4]>`)

// docLink pasa un enlace relativo de un Markdown del repositorio, escrito en la
// carpeta dir, a su dirección en la web o, si no tiene página, en GitHub.
func docLink(dest, dir string) string {
	if strings.HasPrefix(dest, "#") || strings.Contains(dest, "://") || strings.HasPrefix(dest, "mailto:") {
		return dest
	}
	file, anchor, _ := strings.Cut(dest, "#")
	if anchor != "" {
		anchor = "#" + anchor
	}
	file = path.Join(dir, file)
	if name, ok := strings.CutPrefix(file, "docs/"); ok && path.Ext(name) == ".md" {
		return "/docs/" + strings.TrimSuffix(name, ".md") + "/" + anchor
	}
	if file == "README.md" {
		for _, s := range startSections {
			if anchor == "#"+githubSlug(s) {
				return "/docs/" + anchor
			}
		}
	}
	return repoURL + "/blob/main/" + file + anchor
}

var markdown = goldmark.New(
	goldmark.WithExtensions(
		extension.GFM,
		highlighting.NewHighlighting(
			highlighting.WithStyle("bw"),
			highlighting.WithFormatOptions(chromahtml.WithClasses(true)),
		),
	),
	goldmark.WithParserOptions(parser.WithAutoHeadingID()),
	goldmark.WithRendererOptions(html.WithUnsafe()),
)

// highlight colorea un trozo de código de una plantilla.
func highlight(lang, code string) (template.HTML, error) {
	l := lexers.Get(lang)
	if l == nil {
		return "", fmt.Errorf("no lexer for %s", lang)
	}
	it, err := chroma.Coalesce(l).Tokenise(nil, strings.Trim(code, "\n"))
	if err != nil {
		return "", err
	}
	var b strings.Builder
	err = chromahtml.New(chromahtml.WithClasses(true)).Format(&b, styles.Get("bw"), it)
	return template.HTML(b.String()), err
}

// githubIDs da a los títulos las mismas anclas que GitHub, para que valgan los
// enlaces que hay escritos en los Markdown.
type githubIDs struct{ seen map[string]int }

func (g *githubIDs) Generate(value []byte, _ ast.NodeKind) []byte {
	s := githubSlug(string(value))
	n := g.seen[s]
	g.seen[s]++
	if n > 0 {
		s += "-" + strconv.Itoa(n)
	}
	return []byte(s)
}

func (g *githubIDs) Put(value []byte) { g.seen[string(value)]++ }

func githubSlug(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(s)) {
		switch {
		case r == ' ':
			b.WriteByte('-')
		case r == '-' || r == '_' || unicode.IsLetter(r) || unicode.IsNumber(r):
			b.WriteRune(r)
		}
	}
	return b.String()
}

func plain(n ast.Node, src []byte) string {
	var b strings.Builder
	ast.Walk(n, func(c ast.Node, in bool) (ast.WalkStatus, error) {
		if t, ok := c.(*ast.Text); ok && in {
			b.Write(t.Segment.Value(src))
			if t.SoftLineBreak() {
				b.WriteByte(' ')
			}
		}
		return ast.WalkContinue, nil
	})
	return b.String()
}

func cut(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return strings.TrimRight(s[:strings.LastIndex(s[:n], " ")], " ,.;:") + "…"
}

func or(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// llms es el índice de la documentación para un modelo, con los Markdown tal
// cual están en el repositorio.
func llms(groups []group, version string) []byte {
	var b strings.Builder
	b.WriteString("# Mothlog\n\n> " + landings[0].Description + "\n\n")
	b.WriteString("Source code: " + repoURL + " (Apache-2.0). A running Mothlog serves its own /llms.txt, which describes its API and MCP server.\n")
	for _, g := range groups {
		b.WriteString("\n## " + g.Name + "\n\n")
		for _, p := range g.Pages {
			raw := strings.Replace(repoURL, "github.com", "raw.githubusercontent.com", 1) + "/" + version + "/" + p.Source
			fmt.Fprintf(&b, "- [%s](%s): %s\n", p.Name, raw, p.Description)
		}
	}
	return []byte(b.String())
}
