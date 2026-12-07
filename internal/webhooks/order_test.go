package webhooks_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/intake-es/mothlog/internal/alert"
	"github.com/intake-es/mothlog/internal/store"
	"github.com/intake-es/mothlog/internal/webhooks"
	"github.com/intake-es/mothlog/internal/webhooks/fakes"
)

// rehook cambia el servidor de los webhooks por uno con las opciones de o.
func (w *world) rehook(t *testing.T, o webhooks.Options) {
	t.Helper()
	o.LinearSecret, o.GitHubSecret, o.PublicURL = linearSecret, githubSecret, publicURLBase
	if o.Log == nil {
		o.Log = quiet()
	}
	mux := http.NewServeMux()
	webhooks.New(w.db.Store, o).Register(mux)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	w.hooks = srv
	w.linear.WebhookURL = srv.URL + webhooks.LinearPath
	w.gh.WebhookURL = srv.URL + webhooks.GitHubPath
}

// doneThenInProgress enlaza un error con su issue de Linear, la pasa allí a
// Done y luego a In Progress, y deja sus dos webhooks por entregar al revés.
func (w *world) doneThenInProgress(t *testing.T) (int64, store.IssueLink) {
	t.Helper()
	id := w.newIssue(t, "api-tarea-a-1", "")
	w.settle(t)
	lin := w.linkOf(t, id, store.ProviderLinear, store.LinkIssue)
	if err := w.linear.SetState(lin.ExternalID, "Done", fakes.LinearActor{ID: "user-ana", Name: "Ana Ruiz"}); err != nil {
		t.Fatal(err)
	}
	if err := w.linear.SetState(lin.ExternalID, "In Progress", fakes.LinearActor{ID: "user-luis", Name: "Luis Gil"}); err != nil {
		t.Fatal(err)
	}
	if n := w.linear.PendingWebhooks(); n != 2 {
		t.Fatalf("webhooks de Linear por entregar: %d", n)
	}
	w.linear.ReverseWebhooks()
	return id, lin
}

// Linear entrega «In Progress» antes que el «Done» de antes: el error se
// queda abierto, como la issue en Linear, y el Done viejo no se apunta.
func TestLinearDeliveriesOutOfOrderApplyTheCurrentState(t *testing.T) {
	w := newWorld(t)
	id, lin := w.doneThenInProgress(t)
	mark := len(w.log.Entries())
	codes, err := w.linear.Flush()
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range codes {
		if c != http.StatusOK {
			t.Fatalf("un webhook ha respondido %d", c)
		}
	}
	if li, _ := w.linear.Issue(lin.ExternalID); li.StateID != "state-progress" {
		t.Fatalf("Linear: %s", li.StateID)
	}
	if s := w.status(t, id); s != "open" {
		t.Fatalf("el Done viejo ha cambiado el error: %s; quiero open, como en Linear", s)
	}
	if h := w.statusChanges(t, id); len(h) != 0 {
		t.Fatalf("historial con el cambio viejo: %+v", h)
	}
	if l := w.linkOf(t, id, store.ProviderLinear, store.LinkIssue); l.State != store.LinkOpen || l.StateName != "In Progress" {
		t.Fatalf("enlace: %+v", l)
	}
	// Una lectura del estado por entrega y ninguna escritura.
	if n, m := w.mutations("linear", mark), w.requests("linear", mark); n != 0 || m != 2 {
		t.Fatalf("peticiones a Linear = %d, escrituras = %d; quiero 2 y 0", m, n)
	}
	w.settle(t)
	if s := w.status(t, id); s != "open" || len(w.statusChanges(t, id)) != 0 {
		t.Fatalf("al final: %s, %+v", s, w.statusChanges(t, id))
	}
}

// Sin LINEAR_API_KEY se aplica el estado del cuerpo, como antes: el Done
// viejo, que llega el último, deja el error resuelto.
func TestLinearWithoutAPIKeyAppliesTheBody(t *testing.T) {
	w := newWorld(t)
	w.rehook(t, webhooks.Options{})
	id, _ := w.doneThenInProgress(t)
	if _, err := w.linear.Flush(); err != nil {
		t.Fatal(err)
	}
	if s := w.status(t, id); s != "resolved" {
		t.Fatalf("sin clave: %s", s)
	}
	h := w.statusChanges(t, id)
	if len(h) != 1 || h[0].Author == nil || h[0].Author.Name != "Ana Ruiz" {
		t.Fatalf("historial: %+v", h)
	}
}

// Si no se puede leer el estado en Linear, la entrega falla para que Linear
// la reintente y no se aplica el estado del cuerpo; el reintento sí cuenta.
func TestLinearStateReadFailsAndTheRetryApplies(t *testing.T) {
	w := newWorld(t)
	down := true
	w.rehook(t, webhooks.Options{LinearState: func(ctx context.Context, id string) (alert.LinearIssueState, error) {
		if down {
			return alert.LinearIssueState{}, errors.New("linear: 503 Service Unavailable")
		}
		return w.alerter.LinearIssueState(ctx, id)
	}})
	id := w.newIssue(t, "api-tarea-a-1", "")
	w.settle(t)
	lin := w.linkOf(t, id, store.ProviderLinear, store.LinkIssue)
	if err := w.linear.SetState(lin.ExternalID, "Done", fakes.LinearActor{ID: "user-ana", Name: "Ana Ruiz"}); err != nil {
		t.Fatal(err)
	}
	codes, err := w.linear.Flush()
	if err != nil {
		t.Fatal(err)
	}
	if len(codes) != 1 || codes[0] != http.StatusInternalServerError {
		t.Fatalf("con Linear caído: %v; quiero 500", codes)
	}
	if s := w.status(t, id); s != "open" || len(w.statusChanges(t, id)) != 0 {
		t.Fatalf("se ha aplicado el estado del cuerpo: %s", s)
	}
	// Linear reintenta la misma entrega, con el mismo cuerpo firmado.
	var body []byte
	for _, e := range w.log.Entries() {
		if e.Server == "linear" && e.Dir == "manda" {
			body = e.Body
		}
	}
	headers := map[string]string{"Linear-Signature": webhooks.Sign(linearSecret, body), "Linear-Delivery": "reintento"}
	down = false
	if code, msg := postText(t, w.hooks.URL+webhooks.LinearPath, headers, body); code != 200 || msg != "ok" {
		t.Fatalf("el reintento: %d %q", code, msg)
	}
	h := w.statusChanges(t, id)
	if s := w.status(t, id); s != "resolved" || len(h) != 1 || h[0].Source != store.SourceLinear || h[0].Author == nil || h[0].Author.Name != "Ana Ruiz" {
		t.Fatalf("tras el reintento: %s, %+v", s, h)
	}
}

// Cuando la issue ya no está en el estado de la entrega, no se sabe quién la
// ha dejado así: el cambio va a nombre de Linear.
func TestLinearStateNewerThanDeliveryGoesToLinear(t *testing.T) {
	w := newWorld(t)
	id := w.newIssue(t, "api-tarea-a-1", "")
	w.settle(t)
	lin := w.linkOf(t, id, store.ProviderLinear, store.LinkIssue)
	if err := w.linear.SetState(lin.ExternalID, "Done", fakes.LinearActor{ID: "user-ana", Name: "Ana Ruiz"}); err != nil {
		t.Fatal(err)
	}
	if err := w.linear.SetState(lin.ExternalID, "Canceled", fakes.LinearActor{ID: "user-luis", Name: "Luis Gil"}); err != nil {
		t.Fatal(err)
	}
	w.settle(t)
	h := w.statusChanges(t, id)
	if s := w.status(t, id); s != "silenced" || len(h) != 1 || h[0].To != "silenced" || h[0].Author == nil || h[0].Author.Name != "Linear" {
		t.Fatalf("estado %s, historial %+v", s, h)
	}
}

// Nuestros dos cambios llegan de Linear al revés: ninguno se aplica, los dos
// cuentan como eco, y el cierre que hace luego una persona en Linear sí cuenta.
func TestOwnLinearEchoesOutOfOrderAreConsumed(t *testing.T) {
	w := newWorld(t)
	id := w.newIssue(t, "api-tarea-a-1", "")
	w.settle(t)
	lin := w.linkOf(t, id, store.ProviderLinear, store.LinkIssue)
	w.setStatus(t, id, "resolved")
	w.syncOnly(t)
	w.setStatus(t, id, "open")
	w.syncOnly(t)
	if n := w.linear.PendingWebhooks(); n != 2 {
		t.Fatalf("webhooks de Linear por entregar: %d", n)
	}
	w.linear.ReverseWebhooks()
	w.settle(t)
	if s, h := w.status(t, id), w.statusChanges(t, id); s != "open" || len(h) != 2 {
		t.Fatalf("tras los ecos: %s, %+v", s, h)
	}
	if err := w.linear.SetState(lin.ExternalID, "Done", fakes.LinearActor{ID: "user-ana", Name: "Ana Ruiz"}); err != nil {
		t.Fatal(err)
	}
	w.settle(t)
	h := w.statusChanges(t, id)
	if s := w.status(t, id); s != "resolved" || len(h) != 3 || h[2].Source != store.SourceLinear || h[2].Author.Name != "Ana Ruiz" {
		t.Fatalf("el cierre en Linear se ha tomado por un eco: %s, %+v", s, h)
	}
}

// Si la API de Linear dice que la issue del webhook no existe, lo normal es
// que la clave no vea su equipo: la entrega falla para que Linear la
// reintente, no aplica el cuerpo y lo deja en el log.
func TestLinearIssueNotFoundFailsAndLogs(t *testing.T) {
	w := newWorld(t)
	var logged bytes.Buffer
	w.rehook(t, webhooks.Options{Log: slog.New(slog.NewTextHandler(&logged, nil)),
		LinearState: func(ctx context.Context, id string) (alert.LinearIssueState, error) {
			return alert.LinearIssueState{}, alert.ErrLinearNotFound
		}})
	id := w.newIssue(t, "api-tarea-a-1", "")
	w.settle(t)
	lin := w.linkOf(t, id, store.ProviderLinear, store.LinkIssue)
	if err := w.linear.SetState(lin.ExternalID, "Done", fakes.LinearActor{ID: "user-ana", Name: "Ana Ruiz"}); err != nil {
		t.Fatal(err)
	}
	codes, err := w.linear.Flush()
	if err != nil {
		t.Fatal(err)
	}
	if len(codes) != 1 || codes[0] != http.StatusInternalServerError {
		t.Fatalf("con la issue sin encontrar en Linear: %v; quiero 500", codes)
	}
	if s := w.status(t, id); s != "open" || len(w.statusChanges(t, id)) != 0 {
		t.Fatalf("se ha aplicado el estado del cuerpo: %s", s)
	}
	if out := logged.String(); !strings.Contains(out, "level=ERROR") || !strings.Contains(out, lin.ExternalID) ||
		!strings.Contains(out, "LINEAR_API_KEY") {
		t.Fatalf("el log no lo cuenta:\n%s", out)
	}
}
