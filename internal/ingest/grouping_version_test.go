package ingest

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/intake-es/mothlog/internal/envelope"
	"github.com/intake-es/mothlog/internal/event"
	"github.com/intake-es/mothlog/internal/sourcemap"
	"github.com/intake-es/mothlog/internal/store"
)

// withSourceMaps cambia la ingesta del entorno por una que traduce con los
// source maps guardados en su base.
func (e *testEnv) withSourceMaps() {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	e.ing = NewIngester(e.s.Pool(), sourcemap.New(e.s, log, sourcemap.Options{}), e.notes, log)
	mux := http.NewServeMux()
	mux.Handle(Pattern, NewHandler(e.s, e.ing, NewRateLimiter(1000), e.drops, log))
	e.h = mux
}

// webBuild es web-typeerror-1 como lo mandaría otro build: otra release, otros
// nombres de bundle y otros nombres minificados, con sus mapas subidos.
func webBuild(t *testing.T, e *testEnv, release, chunk, main string, functions ...string) fixture {
	t.Helper()
	read := func(name string) []byte {
		b, err := os.ReadFile(filepath.Join("../../testdata/sourcemaps", name))
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	err := e.s.PutSourceMaps(context.Background(), 2, release, []store.SourceMapFile{
		{File: chunk, Map: read("chunk-Z554BZQ6.js.map")},
		{File: main, Map: read("main-3TO43VUM.js.map")},
	})
	if err != nil {
		t.Fatal(err)
	}
	replace := []string{"fixture-release-1", release, "chunk-Z554BZQ6.js", chunk, "main-3TO43VUM.js", main}
	replace = append(replace, functions...)
	return webVariant(t, replace...)
}

// groupingOf es la agrupación que daría la ingesta al evento del envío, tras
// traducirlo con los mapas del entorno.
func groupingOf(t *testing.T, e *testEnv, f fixture) (ev *event.Event, v1, v2 Grouping) {
	t.Helper()
	env, err := envelope.Parse(f.body)
	if err != nil {
		t.Fatal(err)
	}
	ev, err = event.Parse(env.Events()[0].Payload)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.ing.enricher.Enrich(context.Background(), 2, ev); err != nil {
		t.Fatal(err)
	}
	return ev, groupWith(ev, 1), Group(ev)
}

func TestBrowserErrorAcrossBuildsIsOneIssue(t *testing.T) {
	e := newTestEnv(t, 1000)
	e.withSourceMaps()
	builds := []fixture{
		webBuild(t, e, "build-1", "chunk-Z554BZQ6.js", "main-3TO43VUM.js"),
		webBuild(t, e, "build-2", "chunk-K7Q2M4XD.js", "main-P5WN8RTB.js",
			`"function":"a"`, `"function":"n"`, `"function":"c"`, `"function":"u"`, `"function":"l"`, `"function":"p"`,
			`"function":"HTMLButtonElement.r"`, `"function":"HTMLButtonElement.s"`),
	}
	_, a1, a2 := groupingOf(t, e, builds[0])
	ev, b1, b2 := groupingOf(t, e, builds[1])
	// Los fotogramas traducidos agrupan por el fichero original y el nombre
	// que da el mapa; Function sigue siendo el minificado de su build.
	var mapped int
	for _, f := range ev.Exceptions[0].Frames {
		t.Logf("build-2: %s %q -> %s %q", f.Filename, f.Function, frameOrigin(f), f.OriginalFunction)
		if f.Minified != nil {
			mapped++
		}
	}
	if mapped < 5 {
		t.Fatalf("%d fotogramas traducidos con el mapa, quiero al menos 5", mapped)
	}
	t.Logf("build-1: v1 %s v2 %s", a1.Fingerprint[:12], a2.Fingerprint[:12])
	t.Logf("build-2: v1 %s v2 %s", b1.Fingerprint[:12], b2.Fingerprint[:12])
	if a1.Fingerprint == b1.Fingerprint {
		t.Fatal("con la agrupación 1 los dos builds ya daban la misma huella: el test no prueba nada")
	}
	if a2.Fingerprint != b2.Fingerprint {
		t.Errorf("con la agrupación 2 los dos builds dan huellas distintas")
	}

	for _, f := range builds {
		for range 2 {
			e.sendOK(t, f, f.withEventID(t, newHexID()))
		}
	}
	is := e.issues(t)
	if len(is) != 1 {
		t.Fatalf("%d issues, quiero 1: %+v", len(is), is)
	}
	t.Logf("issue %d: %s, %d eventos", is[0].id, is[0].title, is[0].count)
	if is[0].count != 4 {
		t.Errorf("%d eventos, quiero 4", is[0].count)
	}
	if v := e.count(t, `SELECT grouping_version FROM issues`); v != GroupingVersion {
		t.Errorf("grouping_version %d, quiero %d", v, GroupingVersion)
	}
}

func frameOrigin(f event.Frame) string {
	if f.Minified == nil {
		return "(sin mapa)"
	}
	return f.Minified.Filename
}

// Un issue abierto con la agrupación 1 sigue recibiendo sus eventos con la 2,
// en el lote y uno a uno, aunque la huella nueva sea otra.
func TestVersion1IssueKeepsItsEvents(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Microsecond)
	for _, path := range []string{"lote", "uno a uno"} {
		t.Run(path, func(t *testing.T) {
			e := newBatchEnv(t, now)
			ctx := context.Background()
			// Sin fotogramas: la 1 agrupa solo por el tipo y la 2 también por el mensaje.
			frameless := func(msg string) *event.Event {
				return &event.Event{ID: newHexID(), Timestamp: now, Level: "error",
					Exceptions: []event.Exception{{Type: "TimeoutError", Value: msg}}}
			}
			// Con el hash del bundle en el nombre, que la 2 quita.
			bundled := func(build string) *event.Event {
				return &event.Event{ID: newHexID(), Timestamp: now, Level: "error",
					Exceptions: []event.Exception{{Type: "TypeError", Value: "x is undefined", Frames: []event.Frame{
						{Filename: "https://app.example.com/main-" + build + ".js", Function: "a", Line: 1, Column: 10, InApp: ptr(true)},
					}}}}
			}
			old := map[string]*event.Event{
				"frameless": frameless("timed out after 30s"),
				"bundled":   bundled("3TO43VUM"),
			}
			ids := map[string]int64{}
			for name, ev := range old {
				g := groupWith(ev, 1)
				if g.Fingerprint == Group(ev).Fingerprint {
					t.Fatalf("%s: la huella de la 1 y la de la 2 coinciden: el test no prueba nada", name)
				}
				var id int64
				if err := e.s.Pool().QueryRow(ctx, `
					INSERT INTO issues (project_id, fingerprint, title, first_seen, last_seen, event_count)
					VALUES (1, $1, $2, $3, $3, 1) RETURNING id`, g.Fingerprint, name, now).Scan(&id); err != nil {
					t.Fatal(err)
				}
				ids[name] = id
			}

			evs := []*event.Event{
				frameless("timed out after 30s"), frameless("timed out after 45s"),
				bundled("3TO43VUM"),
				// Otro build: con la 1 tenía otra huella y con la 2 abre un issue nuevo.
				bundled("V7FHULKG"),
			}
			lim := Limits{PerIssuePerHour: 100, SampleRate: 1}
			var res []Result
			var errs []error
			if path == "lote" {
				res, errs = e.together(t, evs, lim)
			} else {
				res, errs = e.oneByOne(t, evs, lim)
			}
			for i, err := range errs {
				if err != nil {
					t.Fatalf("evento %d: %v", i, err)
				}
			}
			want := []int64{ids["frameless"], ids["frameless"], ids["bundled"], 0}
			for i, r := range res {
				t.Logf("evento %d: issue %d, outcome %v", i, r.IssueID, r.Outcome)
				if want[i] != 0 && (r.IssueID != want[i] || r.Outcome == New) {
					t.Errorf("evento %d al issue %d (%v), quiero el %d de la versión 1", i, r.IssueID, r.Outcome, want[i])
				}
			}
			if r := res[3]; r.Outcome != New {
				t.Errorf("el otro build fue al issue %d (%v), quiero uno nuevo", r.IssueID, r.Outcome)
			}
			var v1, v2 int64
			if err := e.s.Pool().QueryRow(ctx, `SELECT
				(SELECT count(*) FROM issues WHERE grouping_version = 1),
				(SELECT count(*) FROM issues WHERE grouping_version = 2)`).Scan(&v1, &v2); err != nil {
				t.Fatal(err)
			}
			if v1 != 2 || v2 != 1 {
				t.Errorf("issues con la versión 1: %d, con la 2: %d; quiero 2 y 1", v1, v2)
			}
			var n int64
			if err := e.s.Pool().QueryRow(ctx, `SELECT event_count FROM issues WHERE id = $1`, ids["frameless"]).Scan(&n); err != nil || n != 3 {
				t.Errorf("el issue sin fotogramas de la versión 1 tiene %d eventos (%v), quiero 3", n, err)
			}
		})
	}
}
