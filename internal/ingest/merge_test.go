package ingest

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/intake-es/mothlog/internal/event"
	"github.com/intake-es/mothlog/internal/store"
)

// tracedEvent es un evento de mensaje msg con contexts.trace.
func tracedEvent(msg, trace, span, user string, at time.Time) *event.Event {
	ev := &event.Event{Message: msg, Level: "error", Release: "web@1.0.0", Environment: "production", Timestamp: at,
		Tags: map[string]string{"layer": msg}}
	if trace != "" {
		ev.Contexts = json.RawMessage(fmt.Sprintf(`{"trace":{"trace_id":%q,"span_id":%q}}`, trace, span))
	}
	if user != "" {
		ev.User = &event.User{ID: user}
	}
	return ev
}

func (e *batchEnv) issueOf(t *testing.T, ev *event.Event) int64 {
	t.Helper()
	res, errs := e.oneByOne(t, []*event.Event{ev}, DefaultLimits())
	if errs[0] != nil {
		t.Fatal(errs[0])
	}
	return res[0].IssueID
}

func relatedIDs(t *testing.T, s *store.Store, id int64) []int64 {
	t.Helper()
	r, err := s.RelatedIssues(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	var ids []int64
	for _, x := range r.Data {
		ids = append(ids, x.ID)
	}
	return ids
}

const (
	traceA = "4bf92f3577b34da6a3ce929d0e0e4736"
	spanA  = "00f067aa0ba902b7"
	spanB  = "b7ad6b7169203331"
)

func TestRelatedByTraceAndSpan(t *testing.T) {
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	e := newBatchEnv(t, now)
	exc := e.issueOf(t, tracedEvent("exception", traceA, spanA, "", now.Add(-3*time.Minute)))
	worker := e.issueOf(t, tracedEvent("worker log", traceA, spanA, "", now.Add(-2*time.Minute)))
	// La misma traza, pero otro span: en un worker sin transacciones la traza
	// dura todo el proceso y junta fallos sin relación.
	other := e.issueOf(t, tracedEvent("unrelated", traceA, spanB, "", now.Add(-time.Minute)))
	// Sin traza no se relaciona con nada.
	e.issueOf(t, tracedEvent("untraced", "", "", "", now))

	if got := relatedIDs(t, e.s, exc); !slices.Equal(got, []int64{worker}) {
		t.Errorf("relacionados de la excepción = %v, quiero solo %d", got, worker)
	}
	if got := relatedIDs(t, e.s, worker); !slices.Equal(got, []int64{exc}) {
		t.Errorf("relacionados del log del worker = %v, quiero solo %d", got, exc)
	}
	if got := relatedIDs(t, e.s, other); len(got) != 0 {
		t.Errorf("el de otro span tiene relacionados %v; con la misma traza sola no basta", got)
	}

	// Coinciden en otro span más: together cuenta spans distintos.
	e.issueOf(t, tracedEvent("exception", traceA, spanB, "", now))
	r, err := e.s.RelatedIssues(context.Background(), exc)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Data) != 2 || r.Data[0].ID != worker && r.Data[0].ID != other {
		t.Fatalf("relacionados = %+v", r.Data)
	}
	for _, x := range r.Data {
		if x.Together != 1 {
			t.Errorf("issue %d coincidió %d veces, quiero 1", x.ID, x.Together)
		}
	}
	if r.Pending {
		t.Error("pending sin eventos de antes")
	}
}

// Los eventos guardados antes de la migración no tienen traza hasta que el
// relleno en segundo plano llega a ellos; mientras, nada falla.
func TestRelatedWithEventsBeforeTheTrace(t *testing.T) {
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	e := newBatchEnv(t, now)
	ctx := context.Background()
	a := e.issueOf(t, tracedEvent("exception", traceA, spanA, "u1", now.Add(-2*time.Minute)))
	b := e.issueOf(t, tracedEvent("worker log", traceA, spanA, "u1", now.Add(-time.Minute)))
	if _, err := e.s.Pool().Exec(ctx, `UPDATE events SET trace_id = NULL, span_id = NULL`); err != nil {
		t.Fatal(err)
	}
	r, err := e.s.RelatedIssues(ctx, a)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Data) != 0 || !r.Pending {
		t.Fatalf("antes de rellenar: %+v, quiero ninguno y pending", r)
	}
	// Fusionar y separar con eventos sin traza tampoco falla.
	if _, err := e.s.MergeIssues(ctx, a, []int64{b}, store.MergeChange{Source: store.SourceCLI}); err != nil {
		t.Fatal(err)
	}
	fps, err := e.s.MergedFingerprints(ctx, a)
	if err != nil || len(fps) != 1 {
		t.Fatalf("huellas %v, %v", fps, err)
	}
	split, err := e.s.UnmergeIssue(ctx, a, fps[0].Fingerprint, store.MergeChange{Source: store.SourceCLI}, tagsOf)
	if err != nil {
		t.Fatal(err)
	}
	b = split.ID

	n, err := e.s.FillEventTraces(ctx, store.FillTraceOptions{Batch: 1})
	if err != nil || n != 2 {
		t.Fatalf("rellenados %d, %v; quiero 2", n, err)
	}
	if left := countRows(t, e.s, `SELECT count(*) FROM events WHERE trace_id IS NULL`); left != 0 {
		t.Errorf("quedan %d eventos sin rellenar", left)
	}
	if n, err := e.s.FillEventTraces(ctx, store.DefaultFillTraceOptions(nil)); err != nil || n != 0 {
		t.Errorf("la segunda pasada rellena %d, %v", n, err)
	}
	r, err = e.s.RelatedIssues(ctx, a)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Data) != 1 || r.Data[0].ID != b || r.Pending {
		t.Fatalf("después de rellenar: %+v, quiero %d", r, b)
	}
}

func tagsOf(ev *event.Event) []store.TagPair { return Tags(ev) }

func countRows(t *testing.T, s *store.Store, q string, args ...any) int64 {
	t.Helper()
	var n int64
	if err := s.Pool().QueryRow(context.Background(), q, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

type issueCounts struct {
	events, users int64
	stats, tags   string
}

func countsOf(t *testing.T, s *store.Store, id int64) issueCounts {
	t.Helper()
	ctx := context.Background()
	var c issueCounts
	if err := s.Pool().QueryRow(ctx, `SELECT event_count, user_count FROM issues WHERE id = $1`, id).Scan(&c.events, &c.users); err != nil {
		t.Fatal(err)
	}
	rows, err := s.Pool().Query(ctx, `SELECT release || '/' || environment || '=' || CAST(event_count AS text) FROM issue_stats
		WHERE issue_id = $1 ORDER BY release, environment`, id)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			t.Fatal(err)
		}
		c.stats += v + " "
	}
	rows.Close()
	rows, err = s.Pool().Query(ctx, `SELECT key || ':' || value || '=' || CAST(count AS text) FROM issue_tag_values
		WHERE issue_id = $1 AND key = 'layer' ORDER BY key, value`, id)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			t.Fatal(err)
		}
		c.tags += v + " "
	}
	rows.Close()
	return c
}

func TestMergeAndUnmerge(t *testing.T) {
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	ctx := context.Background()
	for _, path := range []string{"lote", "uno a uno"} {
		t.Run(path, func(t *testing.T) {
			e := newBatchEnv(t, now)
			ingest := func(evs ...*event.Event) []Result {
				t.Helper()
				var res []Result
				var errs []error
				if path == "lote" {
					res, errs = e.together(t, evs, DefaultLimits())
				} else {
					res, errs = e.oneByOne(t, evs, DefaultLimits())
				}
				for _, err := range errs {
					if err != nil {
						t.Fatal(err)
					}
				}
				return res
			}
			at := func(m int) time.Time { return now.Add(time.Duration(m-60) * time.Minute) }
			res := ingest(
				tracedEvent("exception", traceA, spanA, "u1", at(1)),
				tracedEvent("exception", traceA, spanA, "u2", at(2)),
				tracedEvent("exception", "", "", "u3", at(3)),
				tracedEvent("service log", traceA, spanA, "u1", at(4)),
				tracedEvent("service log", "", "", "u4", at(5)),
				tracedEvent("worker log", traceA, spanA, "", at(6)),
			)
			target, svc, worker := res[0].IssueID, res[3].IssueID, res[5].IssueID
			before := map[int64]issueCounts{target: countsOf(t, e.s, target), svc: countsOf(t, e.s, svc)}
			if before[target].events != 3 || before[svc].events != 2 || before[target].users != 3 || before[svc].users != 2 {
				t.Fatalf("antes: %+v", before)
			}

			admin := &store.Actor{Name: "agent-1", Kind: store.ActorToken}
			merged, err := e.s.MergeIssues(ctx, target, []int64{svc, worker}, store.MergeChange{Actor: admin, Source: store.SourceMCP})
			if err != nil {
				t.Fatal(err)
			}
			// u1 está en los dos: cuenta una vez.
			got := countsOf(t, e.s, target)
			want := issueCounts{events: 6, users: 4, stats: "web@1.0.0/production=6 ",
				tags: "layer:exception=3 layer:service log=2 layer:worker log=1 "}
			if got != want || merged.Count != 6 {
				t.Errorf("fusionado = %+v, quiero %+v", got, want)
			}
			if n := countRows(t, e.s, `SELECT count(*) FROM issues WHERE id IN ($1, $2)`, svc, worker); n != 0 {
				t.Errorf("quedan %d issues absorbidos", n)
			}
			if n := countRows(t, e.s, `SELECT count(*) FROM events WHERE issue_id = $1`, target); n != 6 {
				t.Errorf("el que queda tiene %d eventos, quiero 6", n)
			}
			fps, err := e.s.MergedFingerprints(ctx, target)
			if err != nil || len(fps) != 2 {
				t.Fatalf("huellas fusionadas %+v, %v", fps, err)
			}
			var svcFP string
			for _, f := range fps {
				if f.OriginIssueID == svc {
					svcFP = f.Fingerprint
					if f.Count != 2 || f.Title != "service log" {
						t.Errorf("huella del servicio %+v", f)
					}
				}
			}
			// Ya no son relacionados: son el mismo issue.
			if got := relatedIDs(t, e.s, target); len(got) != 0 {
				t.Errorf("relacionados tras fusionar: %v", got)
			}

			// Los eventos nuevos de una huella fusionada van al que queda.
			res = ingest(tracedEvent("service log", "", "", "u5", at(7)), tracedEvent("exception", "", "", "u1", at(8)))
			if res[0].IssueID != target || res[1].IssueID != target || res[0].Outcome != Unchanged {
				t.Fatalf("eventos tras fusionar: %+v", res)
			}
			if got := countsOf(t, e.s, target); got.events != 8 || got.users != 5 {
				t.Errorf("tras eventos nuevos: %+v", got)
			}
			if n := countRows(t, e.s, `SELECT count(*) FROM events WHERE issue_id = $1 AND fingerprint = $2`, target, svcFP); n != 3 {
				t.Errorf("eventos con la huella del servicio: %d, quiero 3", n)
			}

			// Separar devuelve la huella, con sus eventos, a su issue y a su id.
			split, err := e.s.UnmergeIssue(ctx, target, svcFP, store.MergeChange{Actor: admin, Source: store.SourceMCP}, tagsOf)
			if err != nil {
				t.Fatal(err)
			}
			if split.ID != svc || split.Title != "service log" {
				t.Errorf("separado = %d %q, quiero %d", split.ID, split.Title, svc)
			}
			got = countsOf(t, e.s, svc)
			want = issueCounts{events: 3, users: 3, stats: "web@1.0.0/production=3 ", tags: "layer:service log=3 "}
			if got != want {
				t.Errorf("separado = %+v, quiero %+v", got, want)
			}
			got = countsOf(t, e.s, target)
			want = issueCounts{events: 5, users: 3, stats: "web@1.0.0/production=5 ", tags: "layer:exception=4 layer:worker log=1 "}
			if got != want {
				t.Errorf("el que queda = %+v, quiero %+v", got, want)
			}
			if n := countRows(t, e.s, `SELECT count(*) FROM events WHERE issue_id = $1`, svc); n != 3 {
				t.Errorf("el separado tiene %d eventos, quiero 3", n)
			}
			if fps, _ := e.s.MergedFingerprints(ctx, target); len(fps) != 1 || fps[0].OriginIssueID != worker {
				t.Errorf("quedan fusionadas %+v, quiero solo la del worker", fps)
			}
			// Vuelven a ser relacionados, y lo nuevo de su huella va a él.
			if got := relatedIDs(t, e.s, svc); !slices.Equal(got, []int64{target}) {
				t.Errorf("relacionados del separado: %v", got)
			}
			res = ingest(tracedEvent("service log", "", "", "u5", at(9)))
			if res[0].IssueID != svc {
				t.Errorf("tras separar, el evento va a %d, quiero %d", res[0].IssueID, svc)
			}
			if got := countsOf(t, e.s, svc); got.events != 4 {
				t.Errorf("el separado tras un evento nuevo: %+v", got)
			}

			// Ni su propia huella ni una que no está fusionada se separan.
			if _, err := e.s.UnmergeIssue(ctx, target, svcFP, store.MergeChange{Source: store.SourceAPI}, tagsOf); err == nil {
				t.Error("separa una huella que ya no está fusionada")
			}
			var own string
			if err := e.s.Pool().QueryRow(ctx, `SELECT fingerprint FROM issues WHERE id = $1`, target).Scan(&own); err != nil {
				t.Fatal(err)
			}
			if _, err := e.s.UnmergeIssue(ctx, target, own, store.MergeChange{Source: store.SourceAPI}, tagsOf); err == nil {
				t.Error("separa la huella propia del issue")
			}
		})
	}
}

func TestMergeRejects(t *testing.T) {
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	e := newBatchEnv(t, now)
	ctx := context.Background()
	a := e.issueOf(t, tracedEvent("a", "", "", "", now))
	b := e.issueOf(t, tracedEvent("b", "", "", "", now))
	by := store.MergeChange{Source: store.SourceAPI}
	for name, c := range map[string]struct {
		target  int64
		sources []int64
		by      store.MergeChange
	}{
		"en sí mismo":    {a, []int64{a}, by},
		"sin issues":     {a, nil, by},
		"no existe":      {a, []int64{b, 999}, by},
		"origen raro":    {a, []int64{b}, store.MergeChange{Source: "linear"}},
		"autor a medias": {a, []int64{b}, store.MergeChange{Source: store.SourceAPI, Actor: &store.Actor{Name: "x"}}},
	} {
		if _, err := e.s.MergeIssues(ctx, c.target, c.sources, c.by); err == nil {
			t.Errorf("%s: fusiona", name)
		}
	}
	if n := countRows(t, e.s, `SELECT count(*) FROM issues`); n != 2 {
		t.Errorf("quedan %d issues, quiero 2", n)
	}
}
