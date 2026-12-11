package ingest

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/intake-es/mothlog/internal/db"
	"github.com/intake-es/mothlog/internal/event"
	"github.com/intake-es/mothlog/internal/store"
)

var byAna = store.MergeChange{Actor: &store.Actor{Name: "ana", Kind: store.ActorUser}, Source: store.SourceUI}

func setStatus(t *testing.T, e *batchEnv, id int64, status string) {
	t.Helper()
	if _, err := e.s.SetIssueStatus(context.Background(), id, status); err != nil {
		t.Fatal(err)
	}
}

func statusOf(t *testing.T, e *batchEnv, id int64) string {
	t.Helper()
	is, err := e.s.Issue(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return is.Status
}

func onlyFingerprint(t *testing.T, e *batchEnv, id int64) string {
	t.Helper()
	fps, err := e.s.MergedFingerprints(context.Background(), id)
	if err != nil || len(fps) != 1 {
		t.Fatalf("huellas fusionadas %+v, %v", fps, err)
	}
	return fps[0].Fingerprint
}

// Fusionar no esconde un error abierto ni hace que los eventos de uno
// silenciado reabran como regresión uno resuelto: si los estados no
// coinciden, el que queda queda abierto. El historial lo dice.
func TestMergeNeverHidesAnOpenIssue(t *testing.T) {
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	ctx := context.Background()
	for _, c := range []struct{ name, target, source, want string }{
		{"abierto en silenciado", "silenced", "open", "open"},
		{"abierto en resuelto", "resolved", "open", "open"},
		{"silenciado en resuelto", "resolved", "silenced", "open"},
		{"resuelto en silenciado", "silenced", "resolved", "open"},
		{"los dos silenciados", "silenced", "silenced", "silenced"},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newBatchEnv(t, now)
			at := func(m int) time.Time { return now.Add(time.Duration(m-60) * time.Minute) }
			target := e.issueOf(t, tracedEvent("exception", "", "", "u1", at(1)))
			source := e.issueOf(t, tracedEvent("service log", "", "", "u2", at(2)))
			setStatus(t, e, target, c.target)
			setStatus(t, e, source, c.source)
			merged, err := e.s.MergeIssues(ctx, target, []int64{source}, byAna)
			if err != nil {
				t.Fatal(err)
			}
			if merged.Status != c.want {
				t.Fatalf("estado tras fusionar: %s, quiero %s", merged.Status, c.want)
			}
			// Un evento nuevo del absorbido ni se esconde ni es una regresión.
			res, errs := e.oneByOne(t, []*event.Event{tracedEvent("service log", "", "", "u3", at(3))}, DefaultLimits())
			if errs[0] != nil || res[0].IssueID != target || res[0].Outcome != Unchanged {
				t.Fatalf("evento del absorbido: %+v, %v", res[0], errs[0])
			}
			if s := statusOf(t, e, target); s != c.want {
				t.Errorf("estado tras el evento: %s, quiero %s", s, c.want)
			}
			h, err := e.s.History(ctx, target, nil)
			if err != nil {
				t.Fatal(err)
			}
			last := h[len(h)-1]
			wantFrom, wantTo := "", ""
			if c.want != c.target {
				wantFrom, wantTo = c.target, c.want
			}
			if last.Type != "merge" || last.From != wantFrom || last.To != wantTo {
				t.Errorf("historial: %+v; quiero %q → %q", last, wantFrom, wantTo)
			}
		})
	}
}

// Al separar, el issue que sale vuelve al estado que tenía al fusionarse, no
// al del que deja. Si mientras estuvo fusionado le llegó un evento que lo
// habría reabierto, con la regla de la ingesta (resuelto a mano; resuelto en
// la siguiente versión y de una release posterior, que no cuenta si ese
// evento es el que crea una release que no es una versión), sale abierto, y
// su historial lo dice como una regresión de cuando llegó ese evento: el
// último cambio de estado acaba en el estado que tiene, y el resumen la pone
// en el periodo en que llegó, no en el de la separación.
func TestUnmergeGivesBackItsStatus(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	arrived := now.Add(-time.Hour)
	ctx := context.Background()
	for _, c := range []struct {
		name   string
		source string
		late   []string // las releases de los eventos que llegan fusionados
		// othersFirst: cada uno llega en un lote detrás del de otro issue con
		// su misma release, que es el que la estrena.
		othersFirst bool
		want        string
	}{
		{"silenciado", "silenced", []string{"web@1.0.0"}, false, "silenced"},
		{"resuelto sin eventos después", "resolved", nil, false, "resolved"},
		{"resuelto con eventos después", "resolved", []string{"web@1.0.0"}, false, "open"},
		{"resuelto en la siguiente, evento de la misma release", "resolved_next", []string{"web@1.0.0"}, false, "resolved_next"},
		{"resuelto en la siguiente, evento de una release posterior", "resolved_next", []string{"web@1.1.0"}, false, "open"},
		// Un SHA no se lee como versión: el evento que lo estrena puede ser de
		// un cliente que no ha actualizado, y no reabre; el siguiente, sí.
		{"resuelto en la siguiente, evento que estrena un SHA", "resolved_next", []string{"c0ffee1"}, false, "resolved_next"},
		{"resuelto en la siguiente, segundo evento del SHA", "resolved_next", []string{"c0ffee1", "c0ffee1"}, false, "open"},
		// En el mismo lote, el SHA lo estrena el evento de otro issue: para la
		// ingesta, el de la huella ya no lo estrena y la reabre.
		{"resuelto en la siguiente, SHA estrenado por otro issue del lote", "resolved_next", []string{"c0ffee1"}, true, "open"},
	} {
		t.Run(c.name, func(t *testing.T) {
			// Los dos llegan hace tres horas, y con ellos su release.
			e := newBatchEnv(t, now.Add(-3*time.Hour))
			target := e.issueOf(t, tracedEvent("exception", "", "", "u1", now.Add(-3*time.Hour)))
			source := e.issueOf(t, tracedEvent("service log", "", "", "u2", now.Add(-3*time.Hour)))
			setStatus(t, e, source, c.source)
			// Se resolvió hace dos horas, después de que llegara su evento.
			for _, q := range []string{
				`UPDATE issues SET resolved_at = $2 WHERE id = $1 AND resolved_at IS NOT NULL`,
				`UPDATE issue_status_changes SET created_at = $2 WHERE issue_id = $1`,
			} {
				if _, err := e.s.Pool().Exec(ctx, q, source, now.Add(-2*time.Hour)); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := e.s.MergeIssues(ctx, target, []int64{source}, byAna); err != nil {
				t.Fatal(err)
			}
			// Los eventos fusionados llegan hace una hora; se separa ahora.
			e.in.now = func() time.Time { return arrived }
			for i, rel := range c.late {
				late := tracedEvent("service log", "", "", fmt.Sprintf("u%d", 3+i), arrived.Add(-time.Minute))
				late.Release = rel
				evs := []*event.Event{late}
				if c.othersFirst {
					other := tracedEvent("another worker", "", "", "u9", arrived.Add(-2*time.Minute))
					other.Release = rel
					evs = []*event.Event{other, late}
				}
				_, errs := e.together(t, evs, DefaultLimits())
				for _, err := range errs {
					if err != nil {
						t.Fatal(err)
					}
				}
			}
			e.in.now = func() time.Time { return now }
			split, err := e.s.UnmergeIssue(ctx, target, onlyFingerprint(t, e, target), byAna, tagsOf)
			if err != nil {
				t.Fatal(err)
			}
			if split.Status != c.want {
				t.Errorf("el separado: %s, quiero %s", split.Status, c.want)
			}
			if s := statusOf(t, e, target); s != "open" {
				t.Errorf("el que queda: %s, quiero open", s)
			}
			h, err := e.s.History(ctx, split.ID, nil)
			if err != nil {
				t.Fatal(err)
			}
			var last *store.HistoryEntry
			for i := range h {
				if h[i].Type == "status" {
					last = &h[i]
				}
			}
			if last == nil || last.To != c.want {
				t.Fatalf("el último cambio de estado del separado: %+v; quiero que acabe en %s", last, c.want)
			}
			regressedIn := func(start, end time.Time) bool {
				t.Helper()
				list, _, err := e.s.DigestRegressions(ctx, 1, start, end, 10)
				if err != nil {
					t.Fatal(err)
				}
				for _, is := range list {
					if is.ID == split.ID {
						return true
					}
				}
				return false
			}
			if c.want != "open" {
				if regressedIn(now.Add(-3*time.Hour), now.Add(time.Hour)) {
					t.Error("el resumen lo cuenta como regresión sin haber vuelto")
				}
				return
			}
			rel := c.late[len(c.late)-1]
			if last.From != c.source || last.Source != store.SourceIngest || last.Author != nil ||
				last.Release == nil || *last.Release != rel || !last.At.Equal(arrived) {
				t.Errorf("la vuelta a abierto: %+v; quiero %s → open de la ingesta con %s a las %s", last, c.source, rel, arrived)
			}
			if split.LastRegression == nil || !split.LastRegression.Equal(arrived) {
				t.Errorf("el separado volvió a las %v; quiero %s", split.LastRegression, arrived)
			}
			if !regressedIn(arrived.Add(-30*time.Minute), arrived.Add(30*time.Minute)) {
				t.Error("el resumen del periodo en que llegó el evento no trae la regresión")
			}
			if regressedIn(now.Add(-time.Minute), now.Add(time.Hour)) {
				t.Error("el resumen del periodo de la separación trae una regresión que fue antes")
			}
		})
	}
}

// El historial de estados y asignaciones y el asignado del absorbido no se
// pierden: no salen en el que queda y vuelven al separar. Sus avisos
// pendientes pasan al que queda.
func TestMergeKeepsHistoryAndAssigneeForSplit(t *testing.T) {
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	ctx := context.Background()
	e := newBatchEnv(t, now)
	target := e.issueOf(t, tracedEvent("exception", "", "", "u1", now.Add(-time.Hour)))
	source := e.issueOf(t, tracedEvent("service log", "", "", "u2", now.Add(-time.Hour)))
	ana := &store.Actor{Name: "ana", Kind: store.ActorUser}
	if _, err := e.s.AssignIssue(ctx, source, ana, store.AssignChange{Actor: ana, Source: store.SourceUI}); err != nil {
		t.Fatal(err)
	}
	for _, st := range []string{"resolved", "open"} {
		if _, err := e.s.ChangeIssueStatus(ctx, source, st, store.StatusChange{Actor: ana, Source: store.SourceUI}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := e.s.Pool().Exec(ctx, `INSERT INTO alert_outbox (issue_id, channel, kind, event_at) VALUES ($1, 'slack', 'new', $2)`,
		source, now); err != nil {
		t.Fatal(err)
	}
	kinds := func(id int64) string {
		t.Helper()
		h, err := e.s.History(ctx, id, nil)
		if err != nil {
			t.Fatal(err)
		}
		out := ""
		for _, x := range h {
			out += x.Type + " "
		}
		return out
	}

	if _, err := e.s.MergeIssues(ctx, target, []int64{source}, byAna); err != nil {
		t.Fatal(err)
	}
	if got := kinds(target); got != "merge " {
		t.Errorf("historial del que queda: %q; lo del absorbido no debe salir", got)
	}
	is, err := e.s.Issue(ctx, target)
	if err != nil || is.Assignee != nil {
		t.Errorf("asignado del que queda: %+v, %v", is.Assignee, err)
	}
	if n := countRows(t, e.s, `SELECT count(*) FROM alert_outbox WHERE issue_id = $1`, target); n != 1 {
		t.Errorf("avisos pendientes del que queda: %d, quiero 1", n)
	}

	split, err := e.s.UnmergeIssue(ctx, target, onlyFingerprint(t, e, target), byAna, tagsOf)
	if err != nil {
		t.Fatal(err)
	}
	if split.Assignee == nil || split.Assignee.Name != "ana" {
		t.Errorf("asignado del separado: %+v", split.Assignee)
	}
	if got := kinds(split.ID); got != "assignment status status unmerge " {
		t.Errorf("historial del separado: %q", got)
	}
	if got := kinds(target); got != "merge unmerge " {
		t.Errorf("historial del que queda tras separar: %q", got)
	}
}

// Con la agrupación versionada, el absorbido puede ser de la versión 1: su
// evento lo busca con la huella de la 1. Si la fusión lo borra mientras tanto,
// el evento no abre un issue con la huella de la versión actual, sino que va
// al que quedó.
func TestCreateIssueAfterMergeOfOldGrouping(t *testing.T) {
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	ctx := context.Background()
	e := newBatchEnv(t, now)
	ev := framelessEvent("timed out after 30s", now)
	g := Group(ev)
	v1 := groupWith(ev, 1)
	if g.Fingerprint == v1.Fingerprint {
		t.Fatal("la huella de la 1 y la de la 2 coinciden: el test no prueba nada")
	}
	absorbed := oldIssue(t, e, v1, now)
	target := e.issueOf(t, tracedEvent("exception", "", "", "u1", now.Add(-time.Hour)))
	if _, err := e.s.MergeIssues(ctx, target, []int64{absorbed}, byAna); err != nil {
		t.Fatal(err)
	}
	err := db.BeginFunc(ctx, e.s.Pool(), func(tx db.Tx) error {
		id, err := createIssue(ctx, tx, 1, g, ev, now.Truncate(time.Hour), now)
		if err != nil {
			return err
		}
		if id != 0 {
			t.Errorf("abre el issue %d con la huella actual de un absorbido de la versión 1", id)
		}
		found, err := findIssue(ctx, tx, 1, g)
		if err != nil {
			return err
		}
		if found == nil || found.id != target || found.merged != v1.Fingerprint {
			t.Errorf("tras no abrirlo, encuentra %+v; quiero %d por la huella de la 1", found, target)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if n := countRows(t, e.s, `SELECT count(*) FROM issues WHERE fingerprint = $1`, g.Fingerprint); n != 0 {
		t.Errorf("quedan %d issues con la huella actual", n)
	}
}

func framelessEvent(msg string, at time.Time) *event.Event {
	return &event.Event{ID: newHexID(), Timestamp: at, Level: "error",
		Exceptions: []event.Exception{{Type: "TimeoutError", Value: msg}}}
}

// oldIssue es un issue abierto con la versión 1 de la agrupación.
func oldIssue(t *testing.T, e *batchEnv, g Grouping, at time.Time) int64 {
	t.Helper()
	var id int64
	if err := e.s.Pool().QueryRow(context.Background(), `
		INSERT INTO issues (project_id, fingerprint, title, first_seen, last_seen, event_count, grouping_version)
		VALUES (1, $1, 'TimeoutError: timed out', $2, $2, 1, 1) RETURNING id`, g.Fingerprint, at).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

// waitLocks espera a que n sentencias estén esperando un bloqueo en Postgres.
func waitLocks(t *testing.T, e *batchEnv, n int) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		var waiting int
		if err := e.s.Pool().QueryRow(context.Background(), `SELECT count(*) FROM pg_stat_activity
			WHERE datname = current_database() AND wait_event_type = 'Lock'`).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting >= n {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("no hay %d sentencias esperando un bloqueo", n)
}

// holdLock bloquea el issue en otra transacción hasta que se llame a la
// función que devuelve.
func holdLock(t *testing.T, e *batchEnv, id int64) func() {
	t.Helper()
	locked, release, done := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	go func() {
		done <- db.BeginFunc(context.Background(), e.s.Pool(), func(tx db.Tx) error {
			if _, err := tx.Exec(context.Background(), `SELECT id FROM issues WHERE id = $1 FOR UPDATE`, id); err != nil {
				close(locked)
				return err
			}
			close(locked)
			<-release
			return nil
		})
	}()
	<-locked
	return func() {
		close(release)
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
}

type ingested struct {
	res Result
	err error
}

func ingestAsync(e *batchEnv, ev *event.Event) chan ingested {
	out := make(chan ingested, 1)
	go func() {
		it, err := e.in.prepare(context.Background(), 1, ev, DefaultLimits())
		if err != nil {
			out <- ingested{err: err}
			return
		}
		res, err := e.in.ingestOne(context.Background(), it)
		out <- ingested{res, err}
	}()
	return out
}

func skipUnlessPostgres(t *testing.T, e *batchEnv) {
	t.Helper()
	if e.s.Pool().Dialect().Name() != "postgres" {
		t.Skip("SQLite no deja dos escrituras a la vez: la carrera solo puede darse con Postgres")
	}
}

// La carrera de verdad: el evento de un absorbido de la versión 1 espera el
// bloqueo de su issue mientras la fusión lo borra.
func TestEventWaitingDuringMergeOfOldGrouping(t *testing.T) {
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	ctx := context.Background()
	e := newBatchEnv(t, now)
	skipUnlessPostgres(t, e)
	ev := framelessEvent("timed out after 30s", now)
	g, v1 := Group(ev), groupWith(ev, 1)
	// El absorbido tiene un id menor: la fusión lo bloquea primero.
	absorbed := oldIssue(t, e, v1, now.Add(-time.Hour))
	target := e.issueOf(t, tracedEvent("exception", "", "", "u1", now.Add(-time.Hour)))

	release := holdLock(t, e, target)
	merged := make(chan error, 1)
	go func() {
		_, err := e.s.MergeIssues(ctx, target, []int64{absorbed}, byAna)
		merged <- err
	}()
	waitLocks(t, e, 1)
	got := ingestAsync(e, ev)
	waitLocks(t, e, 2)
	release()
	if err := <-merged; err != nil {
		t.Fatal(err)
	}
	r := <-got
	if r.err != nil || r.res.IssueID != target || r.res.Outcome == New {
		t.Fatalf("el evento: %+v, %v; quiero el %d sin abrir un issue", r.res, r.err, target)
	}
	if n := countRows(t, e.s, `SELECT count(*) FROM issues WHERE fingerprint = $1`, g.Fingerprint); n != 0 {
		t.Errorf("quedan %d issues con la huella actual", n)
	}
}

// Un evento de una huella fusionada que espera el bloqueo mientras se separa
// va al issue que sale, no se queda en el que deja.
func TestEventWaitingDuringUnmerge(t *testing.T) {
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	ctx := context.Background()
	e := newBatchEnv(t, now)
	skipUnlessPostgres(t, e)
	target := e.issueOf(t, tracedEvent("exception", "", "", "u1", now.Add(-time.Hour)))
	source := e.issueOf(t, tracedEvent("service log", "", "", "u2", now.Add(-time.Hour)))
	if _, err := e.s.MergeIssues(ctx, target, []int64{source}, byAna); err != nil {
		t.Fatal(err)
	}
	fp := onlyFingerprint(t, e, target)

	release := holdLock(t, e, target)
	type split struct {
		issue store.Issue
		err   error
	}
	splitDone := make(chan split, 1)
	go func() {
		is, err := e.s.UnmergeIssue(ctx, target, fp, byAna, tagsOf)
		splitDone <- split{is, err}
	}()
	waitLocks(t, e, 1)
	got := ingestAsync(e, tracedEvent("service log", "", "", "u3", now.Add(-time.Minute)))
	waitLocks(t, e, 2)
	release()
	sp := <-splitDone
	if sp.err != nil {
		t.Fatal(sp.err)
	}
	r := <-got
	if r.err != nil || r.res.IssueID != sp.issue.ID {
		t.Fatalf("el evento: %+v, %v; quiero el separado %d", r.res, r.err, sp.issue.ID)
	}
	if n := countRows(t, e.s, `SELECT count(*) FROM events WHERE issue_id = $1 AND fingerprint = $2`, target, fp); n != 0 {
		t.Errorf("quedan %d eventos con la huella separada en el que deja", n)
	}
}

// Al separar, la primera y la última vez del que queda no dependen de los
// eventos que haya borrado la retención.
func TestUnmergeFirstSeenAfterRetention(t *testing.T) {
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	ctx := context.Background()
	e := newBatchEnv(t, now)
	days := func(n int) time.Time { return now.Add(-time.Duration(n) * 24 * time.Hour) }
	target := e.issueOf(t, tracedEvent("exception", "", "", "u1", days(10)))
	e.issueOf(t, tracedEvent("exception", "", "", "u1", now.Add(-2*time.Hour)))
	source := e.issueOf(t, tracedEvent("service log", "", "", "u2", days(20)))
	e.issueOf(t, tracedEvent("service log", "", "", "u2", now.Add(-time.Hour)))
	if _, err := e.s.MergeIssues(ctx, target, []int64{source}, byAna); err != nil {
		t.Fatal(err)
	}
	// La retención borra los eventos de más de una semana.
	if _, err := e.s.Pool().Exec(ctx, `DELETE FROM events WHERE occurred_at < $1`, days(7)); err != nil {
		t.Fatal(err)
	}
	if _, err := e.s.UnmergeIssue(ctx, target, onlyFingerprint(t, e, target), byAna, tagsOf); err != nil {
		t.Fatal(err)
	}
	is, err := e.s.Issue(ctx, target)
	if err != nil {
		t.Fatal(err)
	}
	if !is.FirstSeen.Equal(days(10)) || !is.LastSeen.Equal(now.Add(-2*time.Hour)) {
		t.Errorf("el que queda: primera %s, última %s; quiero %s y %s", is.FirstSeen, is.LastSeen, days(10), now.Add(-2*time.Hour))
	}
}

// Sin span activo, el span_id es el del contexto de propagación, que dura lo
// que la traza: no basta para decir que dos errores van juntos.
func TestRelatedNeedsAnActiveSpan(t *testing.T) {
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	e := newBatchEnv(t, now)
	withTrace := func(msg, extra string) *event.Event {
		ev := tracedEvent(msg, "", "", "u1", now.Add(-time.Hour))
		ev.Contexts = json.RawMessage(fmt.Sprintf(`{"trace":{"trace_id":%q,"span_id":%q%s}}`, traceA, spanA, extra))
		return ev
	}
	a := e.issueOf(t, withTrace("worker A", ""))
	e.issueOf(t, withTrace("worker B", ""))
	if got := relatedIDs(t, e.s, a); len(got) != 0 {
		t.Errorf("relacionados por el span de propagación: %v", got)
	}
	c := e.issueOf(t, withTrace("request C", `,"op":"http.server"`))
	d := e.issueOf(t, withTrace("request D", `,"origin":"auto.http"`))
	if got := relatedIDs(t, e.s, c); len(got) != 1 || got[0] != d {
		t.Errorf("relacionados con un span activo: %v, quiero %d", got, d)
	}
}

// Cuando fusionar reabre el issue que queda, el cambio de estado se apunta
// como cualquier otro, con origen merge y quien fusionó: el resumen no cuenta
// como resuelto en el periodo lo que una fusión reabrió después, y el
// historial lo enseña una vez, en la fusión.
func TestMergeReopeningIsAStatusChange(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	e := newBatchEnv(t, now)
	target := e.issueOf(t, tracedEvent("exception", "", "", "u1", now.Add(-time.Hour)))
	source := e.issueOf(t, tracedEvent("service log", "", "", "u2", now.Add(-time.Hour)))
	setStatus(t, e, target, "resolved")
	start, end := now.Add(-time.Hour), now.Add(time.Hour)
	resolved := func() int64 {
		t.Helper()
		tot, err := e.s.DigestTotals(ctx, 1, start, end)
		if err != nil {
			t.Fatal(err)
		}
		return tot.Resolved
	}
	if n := resolved(); n != 1 {
		t.Fatalf("resueltos antes de fusionar: %d, quiero 1", n)
	}
	if _, err := e.s.MergeIssues(ctx, target, []int64{source}, byAna); err != nil {
		t.Fatal(err)
	}
	var author, src, from, to string
	if err := e.s.Pool().QueryRow(ctx, `
		SELECT COALESCE(author, ''), source, from_status, to_status FROM issue_status_changes
		WHERE issue_id = $1 AND merged_fingerprint IS NULL ORDER BY created_at DESC, id DESC LIMIT 1`, target).
		Scan(&author, &src, &from, &to); err != nil {
		t.Fatal(err)
	}
	if author != "ana" || src != store.SourceMerge || from != "resolved" || to != "open" {
		t.Errorf("cambio de estado al fusionar: %s %s %s → %s; quiero ana merge resolved → open", author, src, from, to)
	}
	if n := resolved(); n != 0 {
		t.Errorf("resueltos tras reabrirlo al fusionar: %d, quiero 0", n)
	}
	h, err := e.s.History(ctx, target, nil)
	if err != nil {
		t.Fatal(err)
	}
	var reopened int
	for _, x := range h {
		if x.From == "resolved" && x.To == "open" {
			reopened++
			if x.Type != "merge" || x.Author == nil || x.Author.Name != "ana" {
				t.Errorf("la reapertura sale como %+v; quiero la fusión de ana", x)
			}
		}
	}
	if reopened != 1 {
		t.Errorf("el historial enseña la reapertura %d veces, quiero 1: %+v", reopened, h)
	}
	// Resuelto otra vez después, vuelve a contar.
	setStatus(t, e, target, "resolved")
	if n := resolved(); n != 1 {
		t.Errorf("resueltos tras resolverlo otra vez: %d, quiero 1", n)
	}
}

// Dos resueltos en releases distintas no son el mismo estado: el que queda
// pasa a abierto. Si no, un evento del absorbido en una release que está
// entre las dos reabriría el que queda con una regresión falsa (o se
// escondería, al revés). En la misma release, o resueltos a mano, siguen
// resueltos.
func TestMergeResolvedInOtherReleases(t *testing.T) {
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	ctx := context.Background()
	rel := func(v string) *string {
		if v == "" {
			return nil
		}
		return &v
	}
	for _, c := range []struct {
		name, status, target, source string
		want                         string
		// regress: el evento en 1.1 sí reabre el que queda, como habría
		// reabierto los dos.
		regress bool
	}{
		{"resueltos con el despliegue de 1.0 y de 1.2", "resolved", "web@1.0.0", "web@1.2.0", "open", false},
		{"resueltos con el despliegue de 1.2 y de 1.0", "resolved", "web@1.2.0", "web@1.0.0", "open", false},
		{"en la siguiente de 1.0 y de 1.2", "resolved_next", "web@1.0.0", "web@1.2.0", "open", false},
		{"en la siguiente de 1.2 y de 1.0", "resolved_next", "web@1.2.0", "web@1.0.0", "open", false},
		{"los dos con el despliegue de 1.2", "resolved", "web@1.2.0", "web@1.2.0", "resolved", false},
		{"los dos en la siguiente de 1.2", "resolved_next", "web@1.2.0", "web@1.2.0", "resolved_next", false},
		{"los dos a mano", "resolved", "", "", "resolved", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newBatchEnv(t, now)
			at := func(m int) time.Time { return now.Add(time.Duration(m-60) * time.Minute) }
			target := e.issueOf(t, tracedEvent("exception", "", "", "u1", at(1)))
			source := e.issueOf(t, tracedEvent("service log", "", "", "u2", at(2)))
			for _, x := range []struct {
				id      int64
				release string
			}{{target, c.target}, {source, c.source}} {
				resolvedIn, fixedIn := rel(x.release), rel(x.release)
				if c.status == "resolved" {
					// Resuelto a mano o con un despliegue: la release que
					// apunta al resolverse no decide nada.
					resolvedIn = rel("web@0." + fmt.Sprint(x.id) + ".0")
				} else {
					fixedIn = nil
				}
				if _, err := e.s.Pool().Exec(ctx, `UPDATE issues SET status = $2, resolved_in_release = $3, fixed_in_release = $4,
					resolved_at = $5 WHERE id = $1`, x.id, c.status, resolvedIn, fixedIn, at(3)); err != nil {
					t.Fatal(err)
				}
			}
			merged, err := e.s.MergeIssues(ctx, target, []int64{source}, byAna)
			if err != nil {
				t.Fatal(err)
			}
			if merged.Status != c.want {
				t.Fatalf("estado tras fusionar: %s, quiero %s", merged.Status, c.want)
			}
			// Un evento del absorbido en 1.1, entre las dos releases, no es
			// una regresión del que queda; resueltos a mano, sí.
			ev := tracedEvent("service log", "", "", "u3", at(4))
			ev.Release = "web@1.1.0"
			res, errs := e.oneByOne(t, []*event.Event{ev}, DefaultLimits())
			if errs[0] != nil || res[0].IssueID != target || (res[0].Outcome == Regressed) != c.regress {
				t.Fatalf("evento del absorbido en 1.1: %+v, %v", res[0], errs[0])
			}
			want := c.want
			if c.regress {
				want = "open"
			}
			if s := statusOf(t, e, target); s != want {
				t.Errorf("estado tras el evento: %s, quiero %s", s, want)
			}
		})
	}
}

// Al separar, un usuario se queda en el issue que queda si lo tenía ya al
// fusionarse la huella, aunque la retención haya borrado los eventos suyos
// en que salía; también si lo comparte con otra huella que sigue fusionada.
// Los que solo trajo la huella separada, antes o después de fusionarse, se
// van con ella.
func TestUnmergeKeepsUsersOfPurgedEvents(t *testing.T) {
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	ctx := context.Background()
	e := newBatchEnv(t, now)
	days := func(n int) time.Time { return now.Add(-time.Duration(n) * 24 * time.Hour) }
	// El que queda: u1 en un evento que borrará la retención, y u3.
	target := e.issueOf(t, tracedEvent("exception", "", "", "u1", days(20)))
	e.issueOf(t, tracedEvent("exception", "", "", "u3", now.Add(-3*time.Hour)))
	// El que se separará: u1 y u2.
	source := e.issueOf(t, tracedEvent("service log", "", "", "u1", now.Add(-2*time.Hour)))
	e.issueOf(t, tracedEvent("service log", "", "", "u2", now.Add(-2*time.Hour)))
	// Otro que sigue fusionado: u2, en un evento que borrará la retención.
	other := e.issueOf(t, tracedEvent("worker log", "", "", "u2", days(15)))
	if _, err := e.s.MergeIssues(ctx, target, []int64{source}, byAna); err != nil {
		t.Fatal(err)
	}
	if _, err := e.s.MergeIssues(ctx, target, []int64{other}, byAna); err != nil {
		t.Fatal(err)
	}
	sourceFP := ""
	fps, err := e.s.MergedFingerprints(ctx, target)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range fps {
		if f.OriginIssueID == source {
			sourceFP = f.Fingerprint
		}
	}
	// u4 llega después de fusionar, solo con la huella que se separará.
	e.issueOf(t, tracedEvent("service log", "", "", "u4", now.Add(-time.Hour)))
	if got := countsOf(t, e.s, target).users; got != 4 {
		t.Fatalf("usuarios tras fusionar: %d, quiero 4", got)
	}
	if _, err := e.s.Pool().Exec(ctx, `DELETE FROM events WHERE occurred_at < $1`, days(7)); err != nil {
		t.Fatal(err)
	}
	split, err := e.s.UnmergeIssue(ctx, target, sourceFP, byAna, tagsOf)
	if err != nil {
		t.Fatal(err)
	}
	// Quedan u1 (lo tenía antes de fusionar), u2 (de la otra huella) y u3.
	if got := countsOf(t, e.s, target).users; got != 3 {
		t.Errorf("usuarios del que queda: %d, quiero 3", got)
	}
	if got := countRows(t, e.s, `SELECT count(*) FROM issue_users WHERE issue_id = $1`, target); got != 3 {
		t.Errorf("issue_users del que queda: %d, quiero 3", got)
	}
	if got := countsOf(t, e.s, split.ID).users; got != 3 {
		t.Errorf("usuarios del separado: %d, quiero 3 (u1, u2 y u4)", got)
	}
	// Al separar la otra, sin eventos guardados, su usuario compartido se
	// queda: sale en los eventos del que queda que ya borró la retención.
	if _, err := e.s.UnmergeIssue(ctx, target, onlyFingerprint(t, e, target), byAna, tagsOf); err != nil {
		t.Fatal(err)
	}
	if got := countRows(t, e.s, `SELECT count(*) FROM issue_fingerprint_users`); got != 0 {
		t.Errorf("quedan %d usuarios compartidos de huellas ya separadas", got)
	}
}
