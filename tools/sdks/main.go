// Command sdks prueba un SDK de Sentry de verdad contra mothlog: compila
// mothlog, lo arranca con un fichero de SQLite en un directorio temporal, crea
// un proyecto con el nombre del SDK, construye con Docker la app de
// tools/sdks/<sdk>/ y la ejecuta con SENTRY_DSN apuntando al proyecto. La app
// manda sus errores y acaba; después se compara lo guardado, leído con la API,
// con tools/sdks/<sdk>/esperado.json. Ver tools/sdks/README.md.
//
//	go run ./tools/sdks [-salida dir] <sdk>...
//
// Necesita Docker en Linux: el contenedor usa la red del anfitrión para llegar
// a mothlog en 127.0.0.1.
package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

func main() {
	salida := flag.String("salida", "", "directorio donde dejar, por SDK, lo que devolvió la API")
	flag.Usage = func() {
		fmt.Fprintln(os.Stderr, "uso: go run ./tools/sdks [-salida dir] <sdk>...")
		flag.PrintDefaults()
	}
	flag.Parse()
	if flag.NArg() == 0 {
		flag.Usage()
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := ejecutar(ctx, flag.Args(), *salida); err != nil {
		fmt.Fprintln(os.Stderr, "sdks:", err)
		os.Exit(1)
	}
}

func ejecutar(ctx context.Context, sdks []string, salida string) error {
	raiz, err := raizRepo()
	if err != nil {
		return err
	}
	esperados := make(map[string]Esperado, len(sdks))
	for _, sdk := range sdks {
		e, err := leerEsperado(filepath.Join(raiz, "tools", "sdks", sdk))
		if err != nil {
			return err
		}
		esperados[sdk] = e
	}
	tmp, err := os.MkdirTemp("", "mothlog-sdks-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(tmp) }()

	bin := filepath.Join(tmp, "mothlog")
	fmt.Println("== compilando mothlog")
	if err := correr(ctx, raiz, nil, os.Stdout, "go", "build", "-o", bin, "./cmd/mothlog"); err != nil {
		return err
	}
	srv, err := arrancar(ctx, bin, tmp)
	if err != nil {
		return err
	}
	defer srv.parar()

	var fallos []string
	for _, sdk := range sdks {
		fmt.Printf("== %s\n", sdk)
		dir := ""
		if salida != "" {
			dir = filepath.Join(salida, sdk)
			if err := os.MkdirAll(dir, 0o755); err != nil {
				return err
			}
		}
		mal, err := probar(ctx, srv, filepath.Join(raiz, "tools", "sdks", sdk), sdk, esperados[sdk], dir)
		if err != nil {
			return fmt.Errorf("%s: %w", sdk, err)
		}
		for _, m := range mal {
			fallos = append(fallos, sdk+": "+m)
		}
	}
	if len(fallos) > 0 {
		return fmt.Errorf("%d comprobaciones fallaron:\n  %s", len(fallos), strings.Join(fallos, "\n  "))
	}
	fmt.Println("== todo OK")
	return nil
}

// servidor es el mothlog arrancado para la prueba.
type servidor struct {
	bin   string
	env   []string
	url   string
	token string
	cmd   *exec.Cmd
	log   *bytes.Buffer
}

func arrancar(ctx context.Context, bin, tmp string) (*servidor, error) {
	puerto, err := puertoLibre()
	if err != nil {
		return nil, err
	}
	s := &servidor{
		bin: bin,
		url: "http://127.0.0.1:" + puerto,
		log: &bytes.Buffer{},
	}
	s.env = append(os.Environ(),
		"DATABASE_URL=sqlite://"+filepath.Join(tmp, "mothlog.db"),
		"LISTEN_ADDR=127.0.0.1:"+puerto,
		"PUBLIC_URL="+s.url,
	)
	var out bytes.Buffer
	if err := correr(ctx, "", s.env, &out, bin, "tokens", "create", "prueba-sdks"); err != nil {
		return nil, err
	}
	s.token = strings.TrimSpace(strings.SplitN(out.String(), "\n", 2)[0])

	s.cmd = exec.CommandContext(ctx, bin)
	s.cmd.Env = s.env
	s.cmd.Stdout, s.cmd.Stderr = s.log, s.log
	if err := s.cmd.Start(); err != nil {
		return nil, err
	}
	for range 100 {
		if r, err := http.Get(s.url + "/healthz"); err == nil {
			_ = r.Body.Close()
			if r.StatusCode == http.StatusOK {
				return s, nil
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	s.parar()
	return nil, fmt.Errorf("mothlog no arrancó:\n%s", s.log.String())
}

func (s *servidor) parar() {
	if s.cmd.Process != nil {
		_ = s.cmd.Process.Signal(syscall.SIGTERM)
		_ = s.cmd.Wait()
	}
}

// probar crea el proyecto, ejecuta la app del SDK contra él y compara lo guardado.
func probar(ctx context.Context, srv *servidor, dir, sdk string, esp Esperado, salida string) ([]string, error) {
	var out bytes.Buffer
	if err := correr(ctx, "", srv.env, &out, srv.bin, "projects", "create", sdk); err != nil {
		return nil, err
	}
	dsn := strings.TrimSpace(out.String())

	imagen := "mothlog-sdk-" + sdk
	if err := correr(ctx, dir, nil, os.Stdout, "docker", "build", "-t", imagen, "."); err != nil {
		return nil, err
	}
	runCtx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	if err := correr(runCtx, dir, nil, os.Stdout, "docker", "run", "--rm", "--network", "host", "-e", "SENTRY_DSN="+dsn, imagen); err != nil {
		fmt.Fprintf(os.Stderr, "log de mothlog:\n%s\n", srv.log.String())
		return nil, err
	}
	api := &cliente{url: srv.url, token: srv.token, salida: salida}
	return comprobar(ctx, api, sdk, esp)
}

func correr(ctx context.Context, dir string, env []string, stdout io.Writer, nombre string, args ...string) error {
	cmd := exec.CommandContext(ctx, nombre, args...)
	cmd.Dir = dir
	cmd.Env = env
	cmd.Stdout, cmd.Stderr = stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%s %s: %w", nombre, strings.Join(args, " "), err)
	}
	return nil
}

func puertoLibre() (string, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	defer func() { _ = l.Close() }()
	_, p, err := net.SplitHostPort(l.Addr().String())
	return p, err
}

func raizRepo() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir, nil
		}
		padre := filepath.Dir(dir)
		if padre == dir {
			return "", errors.New("no encuentro go.mod: ejecútalo dentro del repositorio")
		}
		dir = padre
	}
}
