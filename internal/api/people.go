package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/intake-es/mothlog/internal/store"
)

// registerPeople añade quién soy, las personas y sus roles, y los tokens de
// la API.
func (h *handlers) registerPeople(route func(string, http.HandlerFunc)) {
	route("GET /api/0/me/{$}", h.me)
	route("GET /api/0/people/{$}", h.people)
	route("PATCH /api/0/people/{login}/{$}", h.setRole)
	route("POST /api/0/people/{login}/revoke/{$}", h.revokePerson)
	// Una sesión gestiona sus tokens; un token, solo si es admin. Lo comprueba
	// canManageTokens.
	route("GET /api/0/tokens/{$}", h.tokens)
	route("POST /api/0/tokens/{$}", h.createToken)
	route("DELETE /api/0/tokens/{id}/{$}", h.revokeToken)
}

type meJSON struct {
	Kind string `json:"kind"`
	Name string `json:"name"`
	// Scope es lo que puede hacer: read, write o admin.
	Scope string `json:"scope"`
	// Role es el de la persona, con sesión.
	Role string `json:"role,omitempty"`
	// Projects son los proyectos que ve; null, todos.
	Projects []int64 `json:"projects"`
}

func (h *handlers) me(w http.ResponseWriter, r *http.Request) {
	p, _ := PrincipalFrom(r.Context())
	out := meJSON{Kind: p.Kind, Name: p.Name, Scope: p.Scope, Projects: p.Projects}
	if p.Kind == "session" {
		out.Role = store.RoleMember
		if p.Scope == store.ScopeAdmin {
			out.Role = store.RoleAdmin
		}
	}
	writeJSON(w, http.StatusOK, out)
}

func (h *handlers) people(w http.ResponseWriter, r *http.Request) {
	ps, err := h.st.People(r.Context())
	if err != nil {
		h.fail(w, r, err)
		return
	}
	if ps == nil {
		ps = []store.Person{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": ps})
}

// setRole recibe {"role": "admin|member"}.
func (h *handlers) setRole(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Role string `json:"role"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<12)).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, `the body must be {"role": "admin"} or {"role": "member"}`)
		return
	}
	login, err := h.st.SetRole(r.Context(), r.PathValue("login"), body.Role)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"login": login, "role": body.Role})
}

// revokePerson cierra sus sesiones y revoca sus aplicaciones del MCP y los
// tokens que creó.
func (h *handlers) revokePerson(w http.ResponseWriter, r *http.Request) {
	login, grants, tokens, err := h.st.RevokePerson(r.Context(), r.PathValue("login"), time.Now())
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"login": login, "grants": grants, "tokens": tokens})
}

type tokenJSON struct {
	store.Token
	Expired bool `json:"expired"`
}

// canManageTokens: con sesión, cualquiera gestiona los suyos; con token,
// solo uno admin.
func canManageTokens(p Principal) bool {
	return p.Kind == "session" || p.Scope == store.ScopeAdmin
}

// ownsToken dice si p puede ver y revocar t: un administrador, los que no
// ven más proyectos que él (con sesión, todos); los demás, los que crearon.
// Un token limitado a unos proyectos no ve así los de otros proyectos ni los
// que ven todos.
func ownsToken(p Principal, t store.Token) bool {
	if p.Scope == store.ScopeAdmin {
		return projectsWithin(t.Projects, p.Projects)
	}
	return p.Kind == "session" && t.CreatedBy != nil && *t.CreatedBy == p.Name
}

// projectsWithin dice si los proyectos have (nil, todos) caben en limit
// (nil, sin límite).
func projectsWithin(have, limit []int64) bool {
	if limit == nil {
		return true
	}
	if have == nil {
		return false
	}
	for _, id := range have {
		if !slices.Contains(limit, id) {
			return false
		}
	}
	return true
}

func (h *handlers) tokens(w http.ResponseWriter, r *http.Request) {
	p, _ := PrincipalFrom(r.Context())
	if !canManageTokens(p) {
		writeError(w, http.StatusForbidden, forbiddenMessage(p, store.ScopeAdmin))
		return
	}
	ts, err := h.st.ListTokens(r.Context())
	if err != nil {
		h.fail(w, r, err)
		return
	}
	now := time.Now()
	out := []tokenJSON{}
	for _, t := range ts {
		if ownsToken(p, t) {
			out = append(out, tokenJSON{Token: t, Expired: t.Expired(now)})
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": out})
}

// createToken recibe {"name": "...", "scope": "read|write|admin",
// "projects": [ids] o null para todos, "expires_at": RFC 3339 o null}.
// Nadie crea un token que pueda más o vea más proyectos que él.
func (h *handlers) createToken(w http.ResponseWriter, r *http.Request) {
	p, _ := PrincipalFrom(r.Context())
	if !canManageTokens(p) {
		writeError(w, http.StatusForbidden, forbiddenMessage(p, store.ScopeAdmin))
		return
	}
	var body struct {
		Name      string     `json:"name"`
		Scope     string     `json:"scope"`
		Projects  []int64    `json:"projects"`
		ExpiresAt *time.Time `json:"expires_at"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid body: "+err.Error())
		return
	}
	if !store.ValidScope(body.Scope) {
		writeError(w, http.StatusBadRequest, "the scope is read, write or admin")
		return
	}
	if !store.ScopeAllows(p.Scope, body.Scope) {
		if body.Scope == store.ScopeAdmin {
			writeError(w, http.StatusForbidden, "only admins can create admin tokens")
		} else {
			writeError(w, http.StatusForbidden, "you can't create a token with more scope than yours")
		}
		return
	}
	if p.Projects != nil {
		if body.Projects == nil {
			writeError(w, http.StatusForbidden, "you only see some projects: choose them for the token")
			return
		}
		for _, id := range body.Projects {
			if !slices.Contains(p.Projects, id) {
				writeError(w, http.StatusForbidden, "you can't give the token a project you don't see")
				return
			}
		}
	}
	// Un token nuevo no caduca después que el que lo crea.
	if p.ExpiresAt != nil && (body.ExpiresAt == nil || body.ExpiresAt.After(*p.ExpiresAt)) {
		writeError(w, http.StatusForbidden, "this token expires on "+p.ExpiresAt.UTC().Format(time.RFC3339)+
			": the new one has to expire no later")
		return
	}
	// El token nuevo es de quien lo crea: con sesión, de esa persona; con un
	// token, del dueño de ese token. Un token sin dueño (de la línea de
	// órdenes o de antes de los permisos) no crea tokens: saldrían sin tope de
	// rol y no caerían al quitarle el acceso a nadie.
	owner := p.Name
	if p.Kind != "session" {
		if p.Owner == "" {
			writeError(w, http.StatusForbidden, "this token has no owner and can't create tokens: use mothlog tokens create or the UI")
			return
		}
		owner = p.Owner
	}
	t, secret, err := h.st.NewToken(r.Context(), store.TokenInput{
		Name: body.Name, Scope: body.Scope, Projects: body.Projects, ExpiresAt: body.ExpiresAt, CreatedBy: owner,
	})
	if errors.Is(err, store.ErrNameTaken) {
		writeError(w, http.StatusConflict, err.Error())
		return
	}
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"token": tokenJSON{Token: t}, "secret": secret})
}

func (h *handlers) revokeToken(w http.ResponseWriter, r *http.Request) {
	p, _ := PrincipalFrom(r.Context())
	if !canManageTokens(p) {
		writeError(w, http.StatusForbidden, forbiddenMessage(p, store.ScopeAdmin))
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	t, err := h.st.TokenByID(r.Context(), id)
	if err == nil && !ownsToken(p, t) {
		err = store.ErrNotFound
	}
	if err == nil {
		err = h.st.RevokeTokenByID(r.Context(), id)
	}
	if err != nil {
		h.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
