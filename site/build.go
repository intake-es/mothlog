package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"
)

const (
	siteURL = "https://mothlog.intake.es"
	repoURL = "https://github.com/intake-es/mothlog"
)

// page es una página de la web. Path empieza y acaba en barra.
type page struct {
	Path        string
	Title       string // el <title>
	Description string
	Name        string // en la navegación y en las migas
	Image       string // la imagen para compartir, en static/
	Changed     string // AAAA-MM-DD, para el sitemap

	// Solo en la documentación.
	Source     string // su Markdown, respecto a la raíz del repositorio
	Body       template.HTML
	TOC        []heading
	Prev, Next *page
}

func (p *page) URL() string { return siteURL + p.Path }

type data struct {
	*page
	Version string
	Groups  []group
	Docs    []*page
	LD      template.JS
}

func build(src, out, version string) error {
	if err := clean(out); err != nil {
		return err
	}
	as, err := copyAssets("static", out)
	if err != nil {
		return err
	}
	groups, docs, err := loadDocs(src)
	if err != nil {
		return err
	}
	tpl, err := template.New("").Funcs(template.FuncMap{
		"asset": as.url,
		"abs":   func(p string) string { return siteURL + p },
		"repo":  func() string { return repoURL },
		"shot": func(name, alt, class string, eager bool) (template.HTML, error) {
			return shot(as, name, alt, class, eager)
		},
		"code": highlight,
		"include": func(name string) (template.HTML, error) {
			b, err := os.ReadFile(filepath.Join("content", name))
			if err != nil {
				return "", err
			}
			return highlight(strings.TrimPrefix(path.Ext(name), "."), string(b))
		},
	}).ParseGlob("templates/*.html")
	if err != nil {
		return err
	}
	render := func(name, file string, p *page) error {
		ld, err := structured(p, version)
		if err != nil {
			return err
		}
		t, err := tpl.Clone()
		if err != nil {
			return err
		}
		if _, err := t.ParseFiles(filepath.Join("templates", name)); err != nil {
			return err
		}
		var b bytes.Buffer
		if err := t.ExecuteTemplate(&b, "base", data{page: p, Version: version, Groups: groups, Docs: docs, LD: ld}); err != nil {
			return fmt.Errorf("%s: %w", p.Path, err)
		}
		return write(filepath.Join(out, file), b.Bytes())
	}
	all := append([]*page{}, landings...)
	for _, p := range landings {
		p.Changed = lastChange(".", "templates/"+landingFile(p))
		if err := render(landingFile(p), path.Join(p.Path, "index.html"), p); err != nil {
			return err
		}
	}
	for _, p := range docs {
		p.Changed = lastChange(src, p.Source)
		if err := render("doc.html", path.Join(p.Path, "index.html"), p); err != nil {
			return err
		}
		all = append(all, p)
	}
	if err := render("404.html", "404.html", notFound); err != nil {
		return err
	}
	if err := write(filepath.Join(out, "sitemap.xml"), sitemap(all)); err != nil {
		return err
	}
	if err := write(filepath.Join(out, "robots.txt"), []byte("User-agent: *\nAllow: /\n\nSitemap: "+siteURL+"/sitemap.xml\n")); err != nil {
		return err
	}
	return write(filepath.Join(out, "llms.txt"), llms(groups, version))
}

func landingFile(p *page) string {
	if p.Path == "/" {
		return "home.html"
	}
	return strings.Trim(p.Path, "/") + ".html"
}

// clean vacía out sin borrar otra cosa por error: solo una carpeta que haya
// escrito este programa.
func clean(out string) error {
	entries, err := os.ReadDir(out)
	if errors.Is(err, fs.ErrNotExist) || (err == nil && len(entries) == 0) {
		return nil
	}
	if err != nil {
		return err
	}
	if _, err := os.Stat(filepath.Join(out, "sitemap.xml")); err != nil {
		return fmt.Errorf("%s has files that are not a build of the site", out)
	}
	return os.RemoveAll(out)
}

func write(file string, b []byte) error {
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		return err
	}
	return os.WriteFile(file, b, 0o644)
}

func modTime(p string) time.Time {
	if st, err := os.Stat(p); err == nil {
		return st.ModTime()
	}
	return time.Time{}
}

// assets son los ficheros de static/ con su dirección pública. Los que van a
// /assets/ llevan un hash en el nombre, para guardarlos en caché un año.
type assets map[string]string

func (a assets) url(name string) (string, error) {
	if u, ok := a[name]; ok {
		return u, nil
	}
	return "", fmt.Errorf("no such asset: %s", name)
}

func copyAssets(dir, out string) (assets, error) {
	as := assets{}
	var css []string
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		name := filepath.ToSlash(strings.TrimPrefix(p, dir+string(filepath.Separator)))
		if strings.HasSuffix(name, ".css") {
			css = append(css, name)
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		// Los de la raíz tienen nombre fijo: favicon.svg, og.png…
		if !strings.Contains(name, "/") {
			as[name] = "/" + name
			return write(filepath.Join(out, name), b)
		}
		as[name] = hashed(name, b)
		return write(filepath.Join(out, as[name]), b)
	})
	if err != nil {
		return nil, err
	}
	// El CSS, al final: nombra otros ficheros con url(asset:fonts/x.woff2).
	for _, name := range css {
		b, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			return nil, err
		}
		for other, u := range as {
			b = bytes.ReplaceAll(b, []byte("asset:"+other+")"), []byte(u+")"))
		}
		if i := bytes.Index(b, []byte("asset:")); i >= 0 {
			return nil, fmt.Errorf("%s: no such asset: %.60s", name, b[i:])
		}
		as[name] = hashed(name, b)
		if err := write(filepath.Join(out, as[name]), b); err != nil {
			return nil, err
		}
	}
	return as, nil
}

func hashed(name string, b []byte) string {
	sum := sha256.Sum256(b)
	ext := path.Ext(name)
	return "/assets/" + strings.TrimSuffix(path.Base(name), ext) + "." + hex.EncodeToString(sum[:4]) + ext
}

// structured son los datos estructurados de la página (JSON-LD).
func structured(p *page, version string) (template.JS, error) {
	org := map[string]any{"@type": "Organization", "name": "Intake", "url": "https://www.intake.es/en"}
	graph := []any{}
	if p.Path == "/" {
		graph = append(graph,
			map[string]any{"@type": "WebSite", "@id": siteURL + "/#website", "url": siteURL + "/", "name": "Mothlog", "inLanguage": "en", "publisher": org},
			map[string]any{
				"@type": []string{"SoftwareApplication", "SoftwareSourceCode"}, "@id": siteURL + "/#software",
				"name": "Mothlog", "url": siteURL + "/", "description": p.Description,
				"applicationCategory": "DeveloperApplication", "operatingSystem": "Linux, macOS, Docker",
				"softwareVersion": strings.TrimPrefix(version, "v"), "programmingLanguage": "Go",
				"license": "https://www.apache.org/licenses/LICENSE-2.0", "codeRepository": repoURL,
				"downloadUrl": repoURL + "/releases/latest", "softwareHelp": siteURL + "/docs/",
				"image": siteURL + "/og.png", "isAccessibleForFree": true, "author": org,
				"offers": map[string]any{"@type": "Offer", "price": "0", "priceCurrency": "EUR"},
			})
	} else if p != notFound {
		crumbs := []any{crumb(1, "Mothlog", "/")}
		if p.Source != "" && p.Path != "/docs/" {
			crumbs = append(crumbs, crumb(2, "Docs", "/docs/"))
		}
		crumbs = append(crumbs, crumb(len(crumbs)+1, p.Name, p.Path))
		article := map[string]any{
			"@type": "TechArticle", "headline": p.Name, "description": p.Description, "url": p.URL(),
			"inLanguage": "en", "image": siteURL + "/" + p.Image, "author": org, "publisher": org,
			"about": map[string]any{"@type": "SoftwareApplication", "@id": siteURL + "/#software", "name": "Mothlog"},
		}
		if p.Changed != "" {
			article["dateModified"] = p.Changed
		}
		graph = append(graph, article, map[string]any{"@type": "BreadcrumbList", "itemListElement": crumbs})
	}
	if len(graph) == 0 {
		return "", nil
	}
	b, err := json.Marshal(map[string]any{"@context": "https://schema.org", "@graph": graph})
	return template.JS(b), err
}

func crumb(n int, name, p string) map[string]any {
	return map[string]any{"@type": "ListItem", "position": n, "name": name, "item": siteURL + p}
}

func sitemap(pages []*page) []byte {
	var b strings.Builder
	b.WriteString("<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n<urlset xmlns=\"http://www.sitemaps.org/schemas/sitemap/0.9\">\n")
	for _, p := range pages {
		b.WriteString("  <url><loc>" + p.URL() + "</loc>")
		if p.Changed != "" {
			b.WriteString("<lastmod>" + p.Changed + "</lastmod>")
		}
		b.WriteString("</url>\n")
	}
	b.WriteString("</urlset>\n")
	return []byte(b.String())
}
