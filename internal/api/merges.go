package api

import (
	"encoding/json"
	"net/http"

	"github.com/intake-es/mothlog/internal/ingest"
	"github.com/intake-es/mothlog/internal/store"
)

func (h *handlers) registerMerges(route func(string, http.HandlerFunc)) {
	route("GET /api/0/issues/{id}/related/{$}", h.related)
	route("GET /api/0/issues/{id}/fingerprints/{$}", h.fingerprints)
	for _, p := range []string{"/api/0/issues/{id}/merge", "/api/0/issues/{id}/merge/{$}"} {
		route("POST "+p, h.merge)
	}
	for _, p := range []string{"/api/0/issues/{id}/unmerge", "/api/0/issues/{id}/unmerge/{$}"} {
		route("POST "+p, h.unmerge)
	}
}

func (h *handlers) related(w http.ResponseWriter, r *http.Request) {
	id, ok := idParam(w, r)
	if !ok {
		return
	}
	out, err := h.st.RelatedIssues(r.Context(), id)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (h *handlers) fingerprints(w http.ResponseWriter, r *http.Request) {
	id, ok := idParam(w, r)
	if !ok {
		return
	}
	out, err := h.st.MergedFingerprints(r.Context(), id)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": out})
}

// merge recibe {"issues": [<id>, …]}: los issues que se fusionan en el de la ruta.
func (h *handlers) merge(w http.ResponseWriter, r *http.Request) {
	id, ok := idParam(w, r)
	if !ok {
		return
	}
	var body struct {
		Issues []int64 `json:"issues"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "the body must be {\"issues\": [<id>, ...]}")
		return
	}
	issue, err := h.st.MergeIssues(r.Context(), id, body.Issues, store.MergeChange{
		Actor: actorFrom(r.Context()), Source: sourceFrom(r.Context()),
	})
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, issue)
}

// unmerge recibe {"fingerprint": "..."}, una de las huellas fusionadas en el
// issue de la ruta, y devuelve el issue que sale.
func (h *handlers) unmerge(w http.ResponseWriter, r *http.Request) {
	id, ok := idParam(w, r)
	if !ok {
		return
	}
	var body struct {
		Fingerprint string `json:"fingerprint"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&body); err != nil || body.Fingerprint == "" {
		writeError(w, http.StatusBadRequest, "the body must be {\"fingerprint\": \"...\"}")
		return
	}
	issue, err := h.st.UnmergeIssue(r.Context(), id, body.Fingerprint, store.MergeChange{
		Actor: actorFrom(r.Context()), Source: sourceFrom(r.Context()),
	}, ingest.Tags)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, issue)
}
