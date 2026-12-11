package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"

	"github.com/intake-es/mothlog/internal/mcpserver"
	"github.com/intake-es/mothlog/internal/store"
)

// writeRoutes son las rutas que cambian algo y que puede usar un miembro o
// un token write: comentar, asignar, cambiar estados y lo que sale de ahí
// (crear la issue de Linear), y declarar releases y despliegues, que es lo
// que hace la CI, y fusionar y separar issues. Las demás que cambian algo son de administrador; las de
// leer, de cualquiera.
var writeRoutes = map[string]bool{
	"POST /api/0/issues/{id}/status":                           true,
	"POST /api/0/issues/{id}/assignee":                         true,
	"DELETE /api/0/issues/{id}/assignee":                       true,
	"POST /api/0/issues/{id}/comments/{$}":                     true,
	"DELETE /api/0/issues/{id}/comments/{comment}":             true,
	"DELETE /api/0/issues/{id}/comments/{comment}/{$}":         true,
	"POST /api/0/issues/{id}/linear":                           true,
	"POST /api/0/issues/{id}/linear/{$}":                       true,
	"POST /api/0/issues/{id}/merge":                            true,
	"POST /api/0/issues/{id}/merge/{$}":                        true,
	"POST /api/0/issues/{id}/unmerge":                          true,
	"POST /api/0/issues/{id}/unmerge/{$}":                      true,
	"POST /api/0/projects/{id}/releases/{$}":                   true,
	"POST /api/0/projects/{id}/releases/{version}/deploys/{$}": true,
}

// tokenRoutes son las de gestionar tokens: con sesión, cada uno los suyos, y
// con token, solo uno admin; lo decide canManageTokens.
var tokenRoutes = map[string]bool{
	"POST /api/0/tokens/{$}":        true,
	"DELETE /api/0/tokens/{id}/{$}": true,
}

// routeScope es el alcance que pide la ruta pattern.
func routeScope(pattern string) string {
	method, _, _ := strings.Cut(pattern, " ")
	switch {
	case method == http.MethodGet || method == http.MethodHead || tokenRoutes[pattern]:
		return store.ScopeRead
	case writeRoutes[pattern]:
		return store.ScopeWrite
	}
	return store.ScopeAdmin
}

// routeInfo es una ruta de la API con el alcance que pide.
type routeInfo struct {
	Pattern string
	Scope   string
}

// resolve completa el alcance de quien llama: el de una sesión sale del rol
// de la persona; el de un token con dueño no pasa del rol que tiene hoy su
// dueño; el de OAuth, de los permisos concedidos.
func (h *handlers) resolve(ctx context.Context, p Principal) (Principal, error) {
	switch p.Kind {
	case "session":
		role, err := h.st.PersonRole(ctx, p.Name)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return p, err
		}
		p.Scope = store.RoleScope(role)
	case "oauth":
		p.Scope = store.ScopeRead
		if slices.Contains(p.Scopes, mcpserver.ScopeWrite) {
			p.Scope = store.ScopeWrite
		}
	case "token":
		if p.Owner != "" {
			role, err := h.st.PersonRole(ctx, p.Owner)
			if errors.Is(err, store.ErrNotFound) {
				role = store.RoleMember
			} else if err != nil {
				return p, err
			}
			if ceiling := store.RoleScope(role); !store.ScopeAllows(ceiling, p.Scope) {
				p.Scope = ceiling
			}
		}
	}
	if p.Scope == "" {
		p.Scope = store.ScopeRead
	}
	return p, nil
}

// guard deja pasar la petición si quien llama tiene el alcance need, y
// limita lo que ve a sus proyectos. Una ruta de un proyecto que no ve es 404,
// como si no existiera.
func (h *handlers) guard(need string, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		p, ok := PrincipalFrom(ctx)
		if !ok {
			writeError(w, http.StatusUnauthorized, "missing Authorization: Bearer <token>")
			return
		}
		p, err := h.resolve(ctx, p)
		if err != nil {
			slog.ErrorContext(ctx, "authorize", "err", err)
			writeError(w, http.StatusInternalServerError, "internal error")
			return
		}
		if !store.ScopeAllows(p.Scope, need) {
			writeError(w, http.StatusForbidden, forbiddenMessage(p, need))
			return
		}
		projectRoute := strings.Contains(r.Pattern, "/projects/{id}/")
		// Lo de administrador que no es de un proyecto (las personas) es de
		// toda la instalación: no lo hace quien solo ve algunos proyectos.
		if need == store.ScopeAdmin && p.Projects != nil && !projectRoute {
			writeError(w, http.StatusForbidden, "this needs a token for all projects")
			return
		}
		ctx = store.WithProjects(context.WithValue(ctx, principalKey{}, p), p.Projects)
		r = r.WithContext(ctx)
		if projectRoute {
			if id, ok := idParam(w, r); !ok {
				return
			} else if !store.ProjectVisible(ctx, id) {
				writeError(w, http.StatusNotFound, "not found")
				return
			}
		}
		next(w, r)
	}
}

func forbiddenMessage(p Principal, need string) string {
	if p.Kind == "session" {
		if need == store.ScopeAdmin {
			return "only admins can do this"
		}
		return "you can't do this"
	}
	return fmt.Sprintf("this needs the %s scope and this token has %s", need, p.Scope)
}

// mcpScopes son las herramientas del MCP que puede usar quien llama: las de
// OAuth, lo concedido; un token read, solo leer; los demás, también escribir.
func mcpScopes(ctx context.Context) []string {
	p, ok := PrincipalFrom(ctx)
	if !ok {
		return []string{}
	}
	if p.Kind == "oauth" {
		if p.Scopes == nil {
			return []string{}
		}
		return p.Scopes
	}
	if store.ScopeAllows(p.Scope, store.ScopeWrite) {
		return []string{mcpserver.ScopeRead, mcpserver.ScopeWrite}
	}
	return []string{mcpserver.ScopeRead}
}

// guardMCP es guard para /mcp: basta con leer, y lo de escribir lo decide
// el servidor MCP herramienta a herramienta con mcpScopes.
func (h *handlers) guardMCP(next http.Handler) http.Handler {
	return h.guard(store.ScopeRead, next.ServeHTTP)
}
