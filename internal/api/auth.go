package api

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/intake-es/mothlog/internal/store"
)

// Principal es quien hace la petición.
type Principal struct {
	Kind string // "token", "session" u "oauth"
	Name string
	// Via es el cliente de OAuth y Scopes, sus permisos; solo con Kind "oauth".
	Via    string
	Scopes []string
	// Scope es lo que puede hacer: store.ScopeRead, ScopeWrite o ScopeAdmin.
	// Con sesión lo pone la API según el rol de la persona; vacío, solo leer.
	Scope string
	// Projects son los proyectos que ve; nil, todos.
	Projects []int64
	// TokenID es el token de la API, y Owner, el login de quien lo creó.
	TokenID int64
	Owner   string
	// ExpiresAt es cuándo deja de valer el token; nil, nunca.
	ExpiresAt *time.Time
}

// Authenticator reconoce una forma de autenticarse. Devuelve ok=false si la
// petición no la trae, para que pruebe la siguiente; un error es un 401.
type Authenticator func(r *http.Request) (p Principal, ok bool, err error)

// ErrBadToken es el error de un Authenticator que reconoce el token pero no
// lo acepta: es un 401.
var ErrBadToken = errors.New("invalid or revoked token")

// ErrForbidden envuelve el error de un Authenticator que reconoce la petición
// pero no la acepta: es un 403 con su mensaje.
var ErrForbidden = errors.New("forbidden")

// BearerToken autentica con `Authorization: Bearer ml_…` (o ie_…, los de antes).
func BearerToken(st *store.Store) Authenticator {
	return func(r *http.Request) (Principal, bool, error) {
		h := r.Header.Get("Authorization")
		if h == "" {
			return Principal{}, false, nil
		}
		scheme, secret, _ := strings.Cut(h, " ")
		if !strings.EqualFold(scheme, "Bearer") || strings.TrimSpace(secret) == "" {
			return Principal{}, false, ErrBadToken
		}
		t, err := st.Authenticate(r.Context(), strings.TrimSpace(secret))
		if errors.Is(err, store.ErrNotFound) {
			return Principal{}, false, ErrBadToken
		}
		if err != nil {
			return Principal{}, false, err
		}
		owner := ""
		if t.CreatedBy != nil {
			owner = *t.CreatedBy
		}
		return Principal{Kind: "token", Name: t.Name, Scope: t.Scope, Projects: t.Projects, TokenID: t.ID, Owner: owner, ExpiresAt: t.ExpiresAt}, true, nil
	}
}

type principalKey struct{}

func PrincipalFrom(ctx context.Context) (Principal, bool) {
	p, ok := ctx.Value(principalKey{}).(Principal)
	return p, ok
}

// RequireAuth deja pasar la petición si alguno de auths la reconoce. Lo que
// pasa por aquí depende de quién lo pide: nadie lo guarda en caché.
func RequireAuth(auths ...Authenticator) func(http.Handler) http.Handler {
	return RequireAuthChallenge(nil, auths...)
}

// RequireAuthChallenge es RequireAuth con su propio WWW-Authenticate en los
// 401; badToken dice si la petición traía un token que no vale.
func RequireAuthChallenge(challenge func(badToken bool) string, auths ...Authenticator) func(http.Handler) http.Handler {
	if challenge == nil {
		challenge = func(bool) string { return `Bearer realm="mothlog"` }
	}
	unauthorized := func(w http.ResponseWriter, msg string, badToken bool) {
		w.Header().Set("WWW-Authenticate", challenge(badToken))
		writeError(w, http.StatusUnauthorized, msg)
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "no-store")
			for _, auth := range auths {
				p, ok, err := auth(r)
				if errors.Is(err, ErrBadToken) {
					unauthorized(w, err.Error(), true)
					return
				}
				if errors.Is(err, ErrForbidden) {
					writeError(w, http.StatusForbidden, err.Error())
					return
				}
				if err != nil {
					slog.ErrorContext(r.Context(), "authenticate", "err", err)
					writeError(w, http.StatusInternalServerError, "internal error")
					return
				}
				if ok {
					next.ServeHTTP(&noStoreWriter{ResponseWriter: w}, r.WithContext(context.WithValue(r.Context(), principalKey{}, p)))
					return
				}
			}
			unauthorized(w, "missing Authorization: Bearer <token>", false)
		})
	}
}

// noStoreWriter deja Cache-Control: no-store aunque el handler ponga otro,
// como hace el MCP con sus respuestas en streaming.
type noStoreWriter struct {
	http.ResponseWriter
	wrote bool
}

func (w *noStoreWriter) WriteHeader(code int) {
	if !w.wrote {
		w.wrote = true
		w.Header().Set("Cache-Control", "no-store")
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *noStoreWriter) Write(b []byte) (int, error) {
	if !w.wrote {
		w.WriteHeader(http.StatusOK)
	}
	return w.ResponseWriter.Write(b)
}

func (w *noStoreWriter) Flush() {
	if !w.wrote {
		w.WriteHeader(http.StatusOK)
	}
	_ = http.NewResponseController(w.ResponseWriter).Flush()
}

func (w *noStoreWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }
