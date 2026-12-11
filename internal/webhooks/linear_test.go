package webhooks_test

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/intake-es/mothlog/internal/store"
	"github.com/intake-es/mothlog/internal/webhooks"
	"github.com/intake-es/mothlog/internal/webhooks/fakes"
)

// doneDelivery enlaza un error con su issue de Linear y la pasa allí a Done,
// con el webhook por entregar.
func (w *world) doneDelivery(t *testing.T) (int64, store.IssueLink) {
	t.Helper()
	id := w.newIssue(t, "api-tarea-a-1", "")
	w.settle(t)
	lin := w.linkOf(t, id, store.ProviderLinear, store.LinkIssue)
	if err := w.linear.SetState(lin.ExternalID, "Done", fakes.LinearActor{ID: "user-ana", Name: "Ana Ruiz"}); err != nil {
		t.Fatal(err)
	}
	return id, lin
}

// lastSentBody es el cuerpo del último webhook que ha mandado el servidor falso.
func (w *world) lastSentBody(server string) []byte {
	var body []byte
	for _, e := range w.log.Entries() {
		if e.Server == server && e.Dir == "manda" {
			body = e.Body
		}
	}
	return body
}

func (w *world) missingEntries(t *testing.T, id int64) []store.HistoryEntry {
	t.Helper()
	h, err := w.db.History(context.Background(), id, nil)
	if err != nil {
		t.Fatal(err)
	}
	var out []store.HistoryEntry
	for _, e := range h {
		if e.Type == "link_missing" {
			out = append(out, e)
		}
	}
	return out
}

// Si la API de Linear no encuentra la issue del webhook (se ha borrado o la
// clave no ve su equipo), reintentar no lo arregla: la entrega responde 200,
// no aplica nada, avisa en el log y lo apunta una sola vez en el historial,
// aunque llegue más de una entrega de la issue.
func TestLinearIssueNotFoundRepliesOKAndNotesItOnce(t *testing.T) {
	w := newWorld(t)
	var logged bytes.Buffer
	w.rehook(t, webhooks.Options{Log: slog.New(slog.NewTextHandler(&logged, nil)), LinearState: w.alerter.LinearIssueState})
	id, lin := w.doneDelivery(t)
	// Dos entregas distintas de la misma issue: Done y luego In Progress.
	if err := w.linear.SetState(lin.ExternalID, "In Progress", fakes.LinearActor{ID: "user-luis", Name: "Luis Gil"}); err != nil {
		t.Fatal(err)
	}
	if err := w.linear.Delete(lin.ExternalID); err != nil {
		t.Fatal(err)
	}
	codes, err := w.linear.Flush()
	if err != nil {
		t.Fatal(err)
	}
	if len(codes) != 2 || codes[0] != http.StatusOK || codes[1] != http.StatusOK {
		t.Fatalf("con la issue sin encontrar en Linear: %v; quiero 200 y 200", codes)
	}
	if s := w.status(t, id); s != "open" || len(w.statusChanges(t, id)) != 0 {
		t.Fatalf("se ha aplicado el estado del cuerpo: %s, %+v", s, w.statusChanges(t, id))
	}
	missing := w.missingEntries(t, id)
	if len(missing) != 1 || missing[0].Author != nil || missing[0].Link == nil || missing[0].Link.ExternalID != lin.ExternalID {
		t.Fatalf("entradas de issue no encontrada en el historial = %+v; quiero una", missing)
	}
	out := logged.String()
	if n := strings.Count(out, "level=WARN"); n != 2 || !strings.Contains(out, lin.ExternalID) || strings.Contains(out, "level=ERROR") {
		t.Fatalf("quiero un WARN por entrega con la issue y ningún ERROR:\n%s", out)
	}
	t.Logf("log:\n%s", out)
	t.Logf("historial: %s %s %s", missing[0].Type, missing[0].At.Format(time.RFC3339), missing[0].Link.Identifier)
}

// Un 5xx o un 429 de Linear al leer el estado es pasajero: la entrega responde
// 500 para que Linear la reintente, sin aplicar nada ni tocar el historial.
func TestLinearTransientErrorsReply500(t *testing.T) {
	for _, code := range []int{http.StatusInternalServerError, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusTooManyRequests} {
		t.Run(http.StatusText(code), func(t *testing.T) {
			w := newWorld(t)
			id, _ := w.doneDelivery(t)
			w.linear.FailReads(code)
			codes, err := w.linear.Flush()
			if err != nil {
				t.Fatal(err)
			}
			if len(codes) != 1 || codes[0] != http.StatusInternalServerError {
				t.Fatalf("Linear responde %d: %v; quiero 500", code, codes)
			}
			if s := w.status(t, id); s != "open" || len(w.statusChanges(t, id)) != 0 || len(w.missingEntries(t, id)) != 0 {
				t.Fatalf("Linear responde %d y se ha apuntado algo: %s", code, s)
			}
		})
	}
}

// Si Linear tarda en responder, la consulta se corta a los 4 s y la entrega
// responde 500 antes de los 5 s en que Linear la daría por fallida.
func TestLinearSlowStateReadReplies500BeforeLinearGivesUp(t *testing.T) {
	w := newWorld(t)
	id, _ := w.doneDelivery(t)
	w.linear.SlowReads(8 * time.Second)
	start := time.Now()
	codes, err := w.linear.Flush()
	took := time.Since(start)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("la entrega ha respondido %v en %s", codes, took.Round(time.Millisecond))
	if len(codes) != 1 || codes[0] != http.StatusInternalServerError {
		t.Fatalf("con Linear lento: %v; quiero 500", codes)
	}
	if took >= 5*time.Second || took < webhooks.LinearStateTimeout {
		t.Fatalf("ha respondido en %s; quiero entre %s y 5s", took, webhooks.LinearStateTimeout)
	}
	if s := w.status(t, id); s != "open" || len(w.statusChanges(t, id)) != 0 {
		t.Fatalf("se ha aplicado el estado del cuerpo: %s", s)
	}
	// Cuando Linear vuelve a responder a tiempo, el reintento sí cuenta.
	w.linear.SlowReads(0)
	body := w.lastSentBody("linear")
	headers := map[string]string{"Linear-Signature": webhooks.Sign(linearSecret, body), "Linear-Delivery": "reintento"}
	if code, msg := postText(t, w.hooks.URL+webhooks.LinearPath, headers, body); code != http.StatusOK || msg != "ok" {
		t.Fatalf("el reintento: %d %q", code, msg)
	}
	if s := w.status(t, id); s != "resolved" {
		t.Fatalf("tras el reintento: %s", s)
	}
}
