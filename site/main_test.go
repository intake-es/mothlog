package main

import (
	"html"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"unicode/utf8"
)

// built construye la web con los docs de este repositorio y devuelve sus
// ficheros por dirección: "/docs/" es docs/index.html.
func built(t *testing.T) (pages, files map[string]string) {
	t.Helper()
	out := t.TempDir()
	if err := build("..", out, "v0.0.0"); err != nil {
		t.Fatal(err)
	}
	pages, files = map[string]string{}, map[string]string{}
	err := filepath.WalkDir(out, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		url := filepath.ToSlash(strings.TrimPrefix(p, out))
		files[url] = string(b)
		if strings.HasSuffix(url, ".html") {
			url = strings.TrimSuffix(url, "index.html")
			files[url], pages[url] = string(b), string(b)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return pages, files
}

var (
	links = regexp.MustCompile(`(?:(?:href|src|srcset)="(?:[/#]|` + regexp.QuoteMeta(siteURL) + `)|content="` + regexp.QuoteMeta(siteURL) + `)[^"]*"`)
	ids   = regexp.MustCompile(` id="([^"]+)"`)
)

func TestLinks(t *testing.T) {
	pages, files := built(t)
	anchors := map[string]bool{}
	for url, body := range pages {
		for _, m := range ids.FindAllStringSubmatch(body, -1) {
			anchors[url+"#"+m[1]] = true
		}
	}
	for url, body := range pages {
		for _, m := range links.FindAllString(body, -1) {
			link := strings.Split(m, `"`)[1]
			link = strings.TrimPrefix(html.UnescapeString(link), siteURL)
			file, anchor, _ := strings.Cut(link, "#")
			if file == "" {
				file = url
			}
			if _, ok := files[file]; !ok {
				t.Errorf("%s: %s doesn't exist", url, m)
			} else if anchor != "" && !anchors[file+"#"+anchor] {
				t.Errorf("%s: %s has no such section", url, m)
			}
		}
	}
}

func TestHeads(t *testing.T) {
	pages, files := built(t)
	seen := map[string]string{}
	one := func(url, body, what, re string) string {
		m := regexp.MustCompile(re).FindAllStringSubmatch(body, -1)
		if len(m) != 1 {
			t.Errorf("%s: %d %s", url, len(m), what)
			return ""
		}
		return html.UnescapeString(m[0][1])
	}
	for url, body := range pages {
		one(url, body, "h1", `<h1[ >](.*?)</h1>`)
		title := one(url, body, "title", `<title>(.*?)</title>`)
		description := one(url, body, "description", `<meta name="description" content="(.*?)">`)
		for _, s := range []string{title, description} {
			if other := seen[s]; other != "" {
				t.Errorf("%s and %s share %q", url, other, s)
			}
			seen[s] = url
		}
		if url == "/404.html" {
			if !strings.Contains(body, `<meta name="robots" content="noindex">`) {
				t.Error("/404.html can be indexed")
			}
			continue
		}
		if n := utf8.RuneCountInString(title); n > 72 {
			t.Errorf("%s: a title of %d characters", url, n)
		}
		if n := utf8.RuneCountInString(description); n < 80 || n > 160 {
			t.Errorf("%s: a description of %d characters", url, n)
		}
		if c := one(url, body, "canonical", `<link rel="canonical" href="(.*?)">`); c != siteURL+url {
			t.Errorf("%s: canonical %s", url, c)
		}
		if !strings.Contains(files["/sitemap.xml"], "<loc>"+siteURL+url+"</loc>") {
			t.Errorf("%s isn't in the sitemap", url)
		}
	}
}

func TestDocLink(t *testing.T) {
	for _, c := range []struct{ dest, dir, want string }{
		{"cli.md#projects", "docs", "/docs/cli/#projects"},
		{"docs/deploy.md", ".", "/docs/deploy/"},
		{"../README.md#quick-start", "docs", "/docs/#quick-start"},
		{"../README.md#license", "docs", repoURL + "/blob/main/README.md#license"},
		{"CONTRIBUTING.md", ".", repoURL + "/blob/main/CONTRIBUTING.md"},
		{"#retention", "docs", "#retention"},
		{"https://example.com/a.md", "docs", "https://example.com/a.md"},
	} {
		if got := docLink(c.dest, c.dir); got != c.want {
			t.Errorf("docLink(%q, %q) = %q, want %q", c.dest, c.dir, got, c.want)
		}
	}
}

func TestCleanKeepsOtherFolders(t *testing.T) {
	dir := t.TempDir()
	keep := filepath.Join(dir, "notes.txt")
	if err := os.WriteFile(keep, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := clean(dir); err == nil {
		t.Error("clean accepted a folder that isn't a build")
	}
	if _, err := os.Stat(keep); err != nil {
		t.Error(err)
	}
}
