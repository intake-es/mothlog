package webhooks

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/intake-es/mothlog/internal/store"
)

type githubRepo struct {
	FullName string `json:"full_name"`
}

type githubUser struct {
	Login string `json:"login"`
}

type githubIssuesPayload struct {
	Action string `json:"action"`
	Issue  struct {
		Number      int       `json:"number"`
		HTMLURL     string    `json:"html_url"`
		State       string    `json:"state"`
		StateReason string    `json:"state_reason"`
		UpdatedAt   time.Time `json:"updated_at"`
		// PullRequest está en las issues que son PRs.
		PullRequest json.RawMessage `json:"pull_request"`
	} `json:"issue"`
	Repository githubRepo `json:"repository"`
	Sender     githubUser `json:"sender"`
}

type githubPullPayload struct {
	Action      string `json:"action"`
	Number      int    `json:"number"`
	PullRequest struct {
		Number    int       `json:"number"`
		HTMLURL   string    `json:"html_url"`
		State     string    `json:"state"`
		Title     string    `json:"title"`
		Body      string    `json:"body"`
		Merged    bool      `json:"merged"`
		UpdatedAt time.Time `json:"updated_at"`
	} `json:"pull_request"`
	Repository githubRepo `json:"repository"`
	Sender     githubUser `json:"sender"`
}

func (h *Handler) github(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if h.opts.GitHubSecret == "" {
		reply(w, http.StatusServiceUnavailable, "GITHUB_WEBHOOK_SECRET is missing on the server")
		return
	}
	body, ok := readBody(w, r)
	if !ok {
		return
	}
	sig, found := strings.CutPrefix(r.Header.Get("X-Hub-Signature-256"), "sha256=")
	if !found {
		h.opts.Log.WarnContext(ctx, "GitHub webhook rejected", "reason", "no X-Hub-Signature-256")
		reply(w, http.StatusUnauthorized, errSignature.Error())
		return
	}
	if err := verify(h.opts.GitHubSecret, body, sig); err != nil {
		h.opts.Log.WarnContext(ctx, "GitHub webhook rejected", "reason", err)
		reply(w, http.StatusUnauthorized, err.Error())
		return
	}
	// X-GitHub-Delivery no va firmada: sin ella, la entrega se reconoce por su cuerpo.
	event, delivery := r.Header.Get("X-GitHub-Event"), r.Header.Get("X-GitHub-Delivery")
	// GitHub no fecha las entregas: lo firmado más reciente es el updated_at
	// de la issue o el PR. Una más vieja de lo que se guardan las entregas ya
	// no se reconocería como repetida.
	var apply func() error
	var updated time.Time
	switch event {
	case "issues":
		var p githubIssuesPayload
		if err := json.Unmarshal(body, &p); err != nil {
			reply(w, http.StatusBadRequest, "invalid body")
			return
		}
		updated, apply = p.Issue.UpdatedAt, func() error { return h.githubIssue(r, p) }
	case "pull_request":
		var p githubPullPayload
		if err := json.Unmarshal(body, &p); err != nil {
			reply(w, http.StatusBadRequest, "invalid body")
			return
		}
		updated, apply = p.PullRequest.UpdatedAt, func() error { return h.githubPull(r, p) }
	}
	if apply != nil && (updated.IsZero() || h.opts.Now().Sub(updated) > store.WebhookDeliveryRetention) {
		h.opts.Log.WarnContext(ctx, "GitHub webhook rejected", "reason", "stale delivery", "delivery", delivery, "updated_at", updated)
		reply(w, http.StatusUnauthorized, "stale delivery or no updated_at")
		return
	}
	// Una repetida se reconoce por su id o por su cuerpo.
	fresh, err := h.st.RecordWebhookDelivery(ctx, store.ProviderGitHub, delivery, body, event)
	if err != nil {
		h.opts.Log.ErrorContext(ctx, "GitHub webhook", "err", err)
		reply(w, http.StatusInternalServerError, "internal error")
		return
	}
	if !fresh {
		h.opts.Log.WarnContext(ctx, "duplicate GitHub webhook", "delivery", delivery)
		reply(w, http.StatusOK, "already received")
		return
	}
	if apply == nil {
		reply(w, http.StatusOK, "ignored")
		return
	}
	if err := apply(); err != nil {
		h.failed(w, r, store.ProviderGitHub, delivery, body, err)
		return
	}
	reply(w, http.StatusOK, "ok")
}

func githubRef(repo string, number int) string { return repo + "#" + strconv.Itoa(number) }

// githubIssue lleva a los errores enlazados el cierre o la reapertura de la
// issue: cerrada como «no planeada» silencia; cerrada por otro motivo, resuelve.
func (h *Handler) githubIssue(r *http.Request, p githubIssuesPayload) error {
	ctx := r.Context()
	if (p.Action != "closed" && p.Action != "reopened") || p.Issue.Number == 0 || len(p.Issue.PullRequest) > 0 {
		return nil
	}
	links, err := h.st.LinksTo(ctx, store.ProviderGitHub, store.LinkIssue, githubRef(p.Repository.FullName, p.Issue.Number))
	if err != nil {
		return err
	}
	state, status := store.LinkOpen, "open"
	if p.Action == "closed" {
		state, status = store.LinkClosed, "resolved"
		if p.Issue.StateReason == "not_planned" {
			state, status = store.LinkCanceled, "silenced"
		}
	}
	by := githubActor(p.Sender)
	for _, l := range links {
		if err := h.st.SetLinkState(ctx, l.ID, state, p.Issue.State); err != nil {
			return err
		}
		by.LinkID = l.ID
		if err := h.apply(ctx, l.IssueID, status, by); err != nil {
			return err
		}
	}
	return nil
}

// followMerged lleva los ids de los issues que se fusionaron en otro al issue
// que quedó, sin repetir ninguno: la URL de un issue absorbido en un PR
// enlaza y resuelve el que quedó.
func (h *Handler) followMerged(ctx context.Context, ids []int64) []int64 {
	out := make([]int64, 0, len(ids))
	for _, id := range ids {
		if to, err := h.st.ResolveIssueID(ctx, id); err == nil {
			id = to
		}
		if !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	return out
}

// githubPull enlaza el PR a los errores cuya URL lleva en el título o la
// descripción (sola o tras «Fixes»), y al mergearse los deja resueltos en la
// siguiente versión.
func (h *Handler) githubPull(r *http.Request, p githubPullPayload) error {
	ctx := r.Context()
	if !slices.Contains([]string{"opened", "edited", "reopened", "closed"}, p.Action) {
		return nil
	}
	pr := p.PullRequest
	if pr.Number == 0 {
		pr.Number = p.Number
	}
	ids := h.followMerged(ctx, IssueIDsIn(h.base(r).String(), pr.Title+"\n"+pr.Body))
	state := store.LinkOpen
	switch {
	case pr.Merged:
		state = store.LinkMerged
	case pr.State == "closed":
		state = store.LinkClosed
	}
	ref := githubRef(p.Repository.FullName, pr.Number)
	by := githubActor(p.Sender)
	by.PullRequest = true
	// El tope es del PR, no de cada cuerpo: los enlaces de ediciones
	// anteriores siguen contando.
	links, err := h.st.LinksTo(ctx, store.ProviderGitHub, store.LinkPullRequest, ref)
	if err != nil {
		return err
	}
	linked := map[int64]bool{}
	for _, l := range links {
		linked[l.IssueID] = true
	}
	skipped := 0
	for _, id := range ids {
		if !linked[id] && len(linked) >= MaxLinkedIssues {
			skipped++
			continue
		}
		_, err := store.SaveLink(ctx, h.st.Pool(), store.IssueLink{IssueID: id, Provider: store.ProviderGitHub,
			Kind: store.LinkPullRequest, ExternalID: ref, Identifier: ref, URL: pr.HTMLURL, State: state, StateName: state}, false)
		if errors.Is(err, store.ErrNotFound) {
			continue
		}
		if err != nil {
			return err
		}
		linked[id] = true
		if p.Action == "closed" && pr.Merged {
			if err := h.apply(ctx, id, "resolved_next", by); err != nil {
				return err
			}
		}
	}
	if skipped > 0 {
		h.opts.Log.WarnContext(ctx, "PR with too many linked errors", "pr", pr.HTMLURL, "unlinked", skipped, "limit", MaxLinkedIssues)
	}
	return nil
}

// IssueIDsIn saca de text los ids de los errores enlazados con su URL del
// panel, <base>/issues/<id>, por http o https y sin repetir.
func IssueIDsIn(base, text string) []int64 {
	base = strings.TrimRight(base, "/")
	_, rest, ok := strings.Cut(base, "://")
	if !ok || rest == "" {
		return nil
	}
	re := regexp.MustCompile(`(?i)https?://` + regexp.QuoteMeta(rest) + `/issues/(\d+)\b`)
	var out []int64
	for _, m := range re.FindAllStringSubmatch(text, -1) {
		id, err := strconv.ParseInt(m[1], 10, 64)
		if err == nil && id > 0 && !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	return out
}

func githubActor(u githubUser) store.ExternalChange {
	by := store.ExternalChange{Source: store.SourceGitHub, Actor: &store.Actor{Name: "GitHub", Kind: store.ActorUser}}
	if u.Login != "" {
		by.Actor.Name = u.Login
	}
	return by
}
