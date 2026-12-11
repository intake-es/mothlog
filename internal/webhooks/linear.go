package webhooks

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/intake-es/mothlog/internal/alert"
	"github.com/intake-es/mothlog/internal/store"
)

// linearPayload es lo que se usa del cuerpo de un webhook de Linear.
type linearPayload struct {
	Action string `json:"action"`
	Type   string `json:"type"`
	Data   struct {
		ID         string `json:"id"`
		Identifier string `json:"identifier"`
		URL        string `json:"url"`
		State      *struct {
			ID   string `json:"id"`
			Name string `json:"name"`
			Type string `json:"type"`
		} `json:"state"`
	} `json:"data"`
	// UpdatedFrom trae los valores de antes de lo que ha cambiado.
	UpdatedFrom map[string]json.RawMessage `json:"updatedFrom"`
	Actor       *struct {
		Name  string `json:"name"`
		Email string `json:"email"`
		Type  string `json:"type"`
	} `json:"actor"`
	WebhookTimestamp int64  `json:"webhookTimestamp"`
	WebhookID        string `json:"webhookId"`
}

func (h *Handler) linear(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if h.opts.LinearSecret == "" {
		reply(w, http.StatusServiceUnavailable, "LINEAR_WEBHOOK_SECRET is missing on the server")
		return
	}
	body, ok := readBody(w, r)
	if !ok {
		return
	}
	if err := verify(h.opts.LinearSecret, body, r.Header.Get("Linear-Signature")); err != nil {
		h.opts.Log.WarnContext(ctx, "Linear webhook rejected", "reason", err)
		reply(w, http.StatusUnauthorized, err.Error())
		return
	}
	var p linearPayload
	if err := json.Unmarshal(body, &p); err != nil {
		reply(w, http.StatusBadRequest, "invalid body")
		return
	}
	sent := time.UnixMilli(p.WebhookTimestamp)
	if age := h.opts.Now().Sub(sent); p.WebhookTimestamp == 0 || age > MaxAge || age < -MaxAge {
		h.opts.Log.WarnContext(ctx, "Linear webhook rejected", "reason", "stale delivery", "sent", sent)
		reply(w, http.StatusUnauthorized, "stale delivery or no webhookTimestamp")
		return
	}
	delivery := r.Header.Get("Linear-Delivery")
	if delivery == "" {
		delivery = p.WebhookID + ":" + strconv.FormatInt(p.WebhookTimestamp, 10) + ":" + p.Data.ID
	}
	fresh, err := h.st.RecordWebhookDelivery(ctx, store.ProviderLinear, delivery, body, p.Type+"."+p.Action)
	if err != nil {
		h.opts.Log.ErrorContext(ctx, "Linear webhook", "err", err)
		reply(w, http.StatusInternalServerError, "internal error")
		return
	}
	if !fresh {
		reply(w, http.StatusOK, "already received")
		return
	}
	if p.Type != "Issue" || p.Action != "update" || p.Data.ID == "" || p.Data.State == nil {
		reply(w, http.StatusOK, "ignored")
		return
	}
	if _, changed := p.UpdatedFrom["stateId"]; !changed {
		reply(w, http.StatusOK, "no status change")
		return
	}
	links, err := h.st.LinksTo(ctx, store.ProviderLinear, store.LinkIssue, p.Data.ID)
	if err != nil {
		h.failed(w, r, store.ProviderLinear, delivery, body, err)
		return
	}
	// El cuerpo cuenta un cambio que puede ser viejo: llega desordenado o es un
	// reintento. Con LINEAR_API_KEY se aplica el estado que la issue tiene ahora.
	reported := alert.LinearIssueState{ID: p.Data.State.ID, Name: p.Data.State.Name, Type: p.Data.State.Type}
	current := reported
	if h.opts.LinearState != nil && len(links) > 0 {
		// Linear da la entrega por fallida si no responde en 5 s: la consulta
		// acaba antes, y si se agota responde 500 para que la reintente.
		stateCtx, cancel := context.WithTimeout(ctx, LinearStateTimeout)
		current, err = h.opts.LinearState(stateCtx, p.Data.ID)
		cancel()
		// Linear acaba de mandar el webhook de la issue: si su API dice que no
		// existe, se ha borrado o la clave no ve su equipo. Reintentar no lo
		// arregla: no se aplica nada, se responde 200 y queda en el log y,
		// una sola vez, en el historial de cada error enlazado.
		if errors.Is(err, alert.ErrLinearNotFound) {
			h.linearNotFound(ctx, p.Data.ID, delivery, links)
			reply(w, http.StatusOK, "Linear issue not found")
			return
		}
		if err != nil {
			h.failed(w, r, store.ProviderLinear, delivery, body, err)
			return
		}
	}
	// Pasar de un estado abierto a otro (de «Todo» a «In Progress») no reabre:
	// solo salir de uno completado o cancelado.
	wasClosed := false
	for _, k := range []string{"completedAt", "canceledAt"} {
		if v, ok := p.UpdatedFrom[k]; ok && string(v) != "null" {
			wasClosed = true
		}
	}
	// Sin actor (una automatización de Linear), el cambio va a nombre de
	// Linear; y también si la issue ya no está en el estado de la entrega,
	// porque entonces no se sabe quién la ha dejado así.
	by := store.ExternalChange{Source: store.SourceLinear, Actor: &store.Actor{Name: "Linear", Kind: store.ActorUser}}
	if p.Actor != nil && p.Actor.Name != "" && sameLinearState(reported, current) {
		by.Actor.Name = p.Actor.Name
	}
	for _, l := range links {
		if err := h.st.SetLinkState(ctx, l.ID, store.LinearStateCategory(current.Type), current.Name); err != nil {
			h.failed(w, r, store.ProviderLinear, delivery, body, err)
			return
		}
		status := linearStatus(current, wasClosed, l)
		// El eco de un cambio nuestro se reconoce por lo que cuenta la entrega,
		// también cuando lo de ahora no cambia nada aquí: si no, se quedaría
		// esperando y se tomaría por eco un cambio de verdad de después.
		by.Reported = linearStatus(reported, wasClosed, l)
		if status == "" {
			if by.Reported != "" {
				if _, err := h.st.ConsumeEcho(ctx, l.ID, by.Reported); err != nil {
					h.failed(w, r, store.ProviderLinear, delivery, body, err)
					return
				}
			}
			continue
		}
		by.LinkID = l.ID
		if err := h.apply(ctx, l.IssueID, status, by); err != nil {
			h.failed(w, r, store.ProviderLinear, delivery, body, err)
			return
		}
	}
	reply(w, http.StatusOK, "ok")
}

// linearNotFound deja en el log y en el historial de los errores enlazados que
// Linear no encuentra la issue id con LINEAR_API_KEY. Si no se puede apuntar en
// el historial, queda solo en el log: un reintento tampoco lo arreglaría.
func (h *Handler) linearNotFound(ctx context.Context, id, delivery string, links []store.IssueLink) {
	h.opts.Log.WarnContext(ctx, "Linear webhook: the Linear API cannot find the issue; it was deleted or LINEAR_API_KEY cannot see its team, nothing applied",
		"issue", id, "delivery", delivery)
	for _, l := range links {
		if _, err := h.st.MarkLinkMissing(ctx, l.ID); err != nil {
			h.opts.Log.ErrorContext(ctx, "Linear webhook", "issue", id, "link", l.ID, "err", err)
		}
	}
}

// linearStatus es el estado que toma el error enlazado por l con la issue de
// Linear en s; vacío, ninguno. wasClosed: la entrega cuenta que salía de un
// estado completado o cancelado.
func linearStatus(s alert.LinearIssueState, wasClosed bool, l store.IssueLink) string {
	switch category := store.LinearStateCategory(s.Type); {
	case category == store.LinkClosed:
		return "resolved"
	case category == store.LinkCanceled:
		return "silenced"
	case wasClosed || l.State == store.LinkClosed || l.State == store.LinkCanceled:
		return "open"
	}
	return ""
}

func sameLinearState(a, b alert.LinearIssueState) bool {
	if a.ID != "" && b.ID != "" {
		return a.ID == b.ID
	}
	return a.Name == b.Name && a.Type == b.Type
}
