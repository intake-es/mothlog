// Command site construye la web de Mothlog (https://mothlog.intake.es): la
// portada y las páginas de templates/, y la documentación desde los Markdown
// del repositorio. Todo queda en HTML, sin JavaScript para leerlo.
//
//	go run . [-src ..] [-out dist] [-version v0.3.0] [-serve 127.0.0.1:4700]
package main

import (
	"flag"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

func main() {
	src := flag.String("src", "..", "carpeta con el README.md y docs/ de los que sale la documentación")
	out := flag.String("out", "dist", "carpeta donde queda la web")
	version := flag.String("version", "", "versión que se anuncia; vacía, la del último tag")
	serve := flag.String("serve", "", "dirección en la que servir la web después de construirla")
	flag.Parse()

	if *version == "" {
		*version = lastTag(*src)
	}
	if err := build(*src, *out, *version); err != nil {
		fmt.Fprintln(os.Stderr, "site:", err)
		os.Exit(1)
	}
	fmt.Printf("%s: %s\n", *out, *version)
	if *serve != "" {
		fmt.Printf("http://%s\n", *serve)
		if err := http.ListenAndServe(*serve, handler(*out)); err != nil {
			fmt.Fprintln(os.Stderr, "site:", err)
			os.Exit(1)
		}
	}
}

func lastTag(dir string) string {
	b, err := exec.Command("git", "-C", dir, "describe", "--tags", "--abbrev=0", "--match", "v*").Output()
	if err != nil {
		return "dev"
	}
	return strings.TrimSpace(string(b))
}

// lastChange es la fecha del último commit que tocó path, o vacío sin git.
func lastChange(dir, path string) string {
	b, err := exec.Command("git", "-C", dir, "log", "-1", "--format=%cs", "--", path).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// handler sirve dist como lo hace el servidor de verdad: las direcciones acaban
// en barra y lo que no existe da la página 404 con su código.
func handler(dir string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := filepath.Join(dir, filepath.Clean("/"+r.URL.Path))
		if st, err := os.Stat(p); err == nil && st.IsDir() {
			if !strings.HasSuffix(r.URL.Path, "/") {
				http.Redirect(w, r, r.URL.Path+"/", http.StatusMovedPermanently)
				return
			}
			p = filepath.Join(p, "index.html")
		}
		b, err := os.ReadFile(p)
		if err != nil {
			b, _ = os.ReadFile(filepath.Join(dir, "404.html"))
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.WriteHeader(http.StatusNotFound)
			w.Write(b)
			return
		}
		if strings.HasSuffix(p, ".md") {
			w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
		}
		http.ServeContent(w, r, p, modTime(p), strings.NewReader(string(b)))
	})
}
