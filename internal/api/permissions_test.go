package api_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/intake-es/mothlog/internal/api"
	"github.com/intake-es/mothlog/internal/store"
	"github.com/intake-es/mothlog/internal/store/storetest"
)

// permEnv sirve la API con sesiones de prueba (la cabecera X-Login hace de
// cookie) y con los tokens de la API. ana entra la primera y es
// administradora; luis es miembro.
type permEnv struct {
	db   *storetest.DB
	srv  *httptest.Server
	opts api.Options
	web  store.Project
	back store.Project
	// webIssue y backIssue son un issue de cada proyecto.
	webIssue, backIssue int64
}

func sessionFromHeader(r *http.Request) (api.Principal, bool, error) {
	login := r.Header.Get("X-Login")
	if login == "" {
		return api.Principal{}, false, nil
	}
	return api.Principal{Kind: "session", Name: login}, true, nil
}

func setupPerm(t *testing.T) *permEnv {
	t.Helper()
	db := storetest.NewDB(t)
	ctx := context.Background()
	opts := api.Options{PublicURL: "https://errors.example.com", Auth: api.RequireAuth(sessionFromHeader, api.BearerToken(db.Store))}
	mux := http.NewServeMux()
	if err := api.Register(mux, db.Store, opts); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	for _, p := range []store.Person{
		{Login: "ana", Name: "Ana", Provider: store.LoginGitHub, Subject: "101"},
		{Login: "luis", Name: "Luis", Provider: store.LoginOIDC, Subject: "sub-luis"},
	} {
		if _, err := db.SaveIdentity(ctx, p); err != nil {
			t.Fatal(err)
		}
	}
	e := &permEnv{db: db, srv: srv, opts: opts, web: db.AddProject(t, "web"), back: db.AddProject(t, "backend")}
	e.webIssue = db.AddIssue(t, storetest.Issue{ProjectID: e.web.ID, Title: "TypeError: undefined is not a function", Count: 1})
	e.backIssue = db.AddIssue(t, storetest.Issue{ProjectID: e.back.ID, Title: "KeyError: 'pedido'", Count: 1})
	return e
}

// as hace una petición como una persona (login) o con un token (ml_…).
func (e *permEnv) as(t *testing.T, who, method, path, body string) (int, []byte) {
	t.Helper()
	req, err := http.NewRequest(method, e.srv.URL+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if store.IsAPIToken(who) {
		req.Header.Set("Authorization", "Bearer "+who)
	} else {
		req.Header.Set("X-Login", who)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	b, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	return res.StatusCode, b
}

func (e *permEnv) token(t *testing.T, in store.TokenInput) string {
	t.Helper()
	if in.Name == "" {
		in.Name = "t-" + storetest.RandomHex(t, 4)
	}
	_, secret, err := e.db.NewToken(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	return secret
}

// fill pone valores en los huecos de una ruta.
func (e *permEnv) fill(pattern string) (method, path string) {
	method, path, _ = strings.Cut(pattern, " ")
	r := strings.NewReplacer("{$}", "", "{id}", itoa(e.web.ID), "{rule}", "1", "{slug}", "nightly",
		"{version}", "web@1.0.0", "{login}", "luis", "{comment}", "1")
	if strings.HasPrefix(path, "/api/0/issues/") {
		r = strings.NewReplacer("{$}", "", "{id}", itoa(e.webIssue), "{comment}", "1")
	}
	return method, r.Replace(path)
}

// Cada ruta de administrador: un miembro recibe 403 y un administrador pasa.
// La lista sale de las rutas que registra la API, así que una ruta nueva que
// cambie algo entra sola en el test.
func TestAdminRoutes(t *testing.T) {
	e := setupPerm(t)
	routes, err := api.Routes(e.db.Store, e.opts)
	if err != nil {
		t.Fatal(err)
	}
	var admin []string
	for _, r := range routes {
		if r.Scope == store.ScopeAdmin {
			admin = append(admin, r.Pattern)
		}
	}
	for _, want := range []string{
		"PATCH /api/0/projects/{id}/filters", "POST /api/0/projects/{id}/rules/{$}", "PUT /api/0/projects/{id}/digest/{$}",
		"POST /api/0/projects/{id}/digest/send", "PATCH /api/0/projects/{id}/default-alerts/{$}", "POST /api/0/projects/{id}/monitors/{$}",
		"DELETE /api/0/projects/{id}/uptime-monitors/{slug}/{$}", "PATCH /api/0/people/{login}/{$}", "POST /api/0/people/{login}/revoke/{$}",
	} {
		if !slices.Contains(admin, want) {
			t.Errorf("%s no es de administrador; las de administrador son %v", want, admin)
		}
	}
	for _, pattern := range admin {
		method, path := e.fill(pattern)
		code, b := e.as(t, "luis", method, path, "{}")
		if code != http.StatusForbidden || !strings.Contains(string(b), "only admins") {
			t.Errorf("miembro: %s %s = %d %s", method, path, code, b)
		}
		// La administradora pasa: lo que responda depende ya de la ruta (un
		// cuerpo vacío no vale, sin avisos activos no se manda el resumen…).
		code, b = e.as(t, "ana", method, path, "{}")
		if code == http.StatusForbidden || code == http.StatusUnauthorized || code == http.StatusInternalServerError {
			t.Errorf("administradora: %s %s = %d %s", method, path, code, b)
		}
		t.Logf("%-60s miembro 403, administradora %d", pattern, code)
	}
	// Lo de un miembro: ver, comentar, asignar y cambiar estados.
	for _, tc := range []struct{ method, path, body string }{
		{"GET", "/api/0/projects/" + itoa(e.web.ID) + "/filters", ""},
		{"GET", "/api/0/projects/" + itoa(e.web.ID) + "/rules/", ""},
		{"POST", "/api/0/issues/" + itoa(e.webIssue) + "/comments/", `{"body": "lo miro"}`},
		{"POST", "/api/0/issues/" + itoa(e.webIssue) + "/assignee", `{"assignee": "luis"}`},
		{"POST", "/api/0/issues/" + itoa(e.webIssue) + "/status", `{"status": "resolved"}`},
	} {
		if code, b := e.as(t, "luis", tc.method, tc.path, tc.body); code >= 300 {
			t.Errorf("miembro: %s %s = %d %s", tc.method, tc.path, code, b)
		}
	}
}

// Un cambio de verdad con cada rol: cambiar los filtros.
func TestAdminChangesFilters(t *testing.T) {
	e := setupPerm(t)
	path := "/api/0/projects/" + itoa(e.web.ID) + "/filters"
	if code, b := e.as(t, "luis", http.MethodPatch, path, `{"browser_extensions": true}`); code != http.StatusForbidden {
		t.Errorf("miembro = %d %s", code, b)
	}
	if code, b := e.as(t, "ana", http.MethodPatch, path, `{"browser_extensions": true}`); code != http.StatusOK {
		t.Errorf("administradora = %d %s", code, b)
	}
}

func TestMe(t *testing.T) {
	e := setupPerm(t)
	for _, tc := range []struct{ who, scope, role string }{
		{"ana", store.ScopeAdmin, store.RoleAdmin},
		{"luis", store.ScopeWrite, store.RoleMember},
		{e.token(t, store.TokenInput{Scope: store.ScopeRead, Projects: []int64{e.web.ID}}), store.ScopeRead, ""},
	} {
		code, b := e.as(t, tc.who, http.MethodGet, "/api/0/me/", "")
		var me struct {
			Scope    string  `json:"scope"`
			Role     string  `json:"role"`
			Projects []int64 `json:"projects"`
		}
		if err := json.Unmarshal(b, &me); err != nil || code != http.StatusOK || me.Scope != tc.scope || me.Role != tc.role {
			t.Errorf("%.8s: /me = %d %s", tc.who, code, b)
		}
	}
}

// Cada alcance de token por la API: read solo lee, write además comenta,
// asigna y cambia estados, admin además administra.
func TestTokenScopesAPI(t *testing.T) {
	e := setupPerm(t)
	issue := "/api/0/issues/" + itoa(e.webIssue)
	filters := "/api/0/projects/" + itoa(e.web.ID) + "/filters"
	reqs := []struct {
		name, method, path, body string
		need                     string
	}{
		{"leer issues", "GET", "/api/0/issues/", "", store.ScopeRead},
		{"leer filtros", "GET", filters, "", store.ScopeRead},
		{"comentar", "POST", issue + "/comments/", `{"body": "hecho"}`, store.ScopeWrite},
		{"asignar", "POST", issue + "/assignee", `{"assignee": "me"}`, store.ScopeWrite},
		{"cambiar estado", "POST", issue + "/status", `{"status": "open"}`, store.ScopeWrite},
		{"cambiar filtros", "PATCH", filters, `{"browser_extensions": true}`, store.ScopeAdmin},
		{"crear regla", "POST", "/api/0/projects/" + itoa(e.web.ID) + "/rules/", `{}`, store.ScopeAdmin},
	}
	for _, scope := range []string{store.ScopeRead, store.ScopeWrite, store.ScopeAdmin} {
		tok := e.token(t, store.TokenInput{Name: "tok-" + scope, Scope: scope})
		for _, r := range reqs {
			code, b := e.as(t, tok, r.method, r.path, r.body)
			allowed := store.ScopeAllows(scope, r.need)
			if allowed && (code == http.StatusForbidden || code >= 500) || !allowed && code != http.StatusForbidden {
				t.Errorf("%s: %s = %d %s", scope, r.name, code, b)
			}
			if !allowed && !strings.Contains(string(b), "needs the "+r.need+" scope") {
				t.Errorf("%s: %s: mensaje %s", scope, r.name, b)
			}
		}
	}
	// Los tokens de antes son admin.
	_, legacy, err := e.db.CreateToken(context.Background(), "de-antes")
	if err != nil {
		t.Fatal(err)
	}
	if code, b := e.as(t, legacy, http.MethodPatch, filters, `{"browser_extensions": false}`); code != http.StatusOK {
		t.Errorf("token de antes = %d %s", code, b)
	}
}

// Un token admin cuyo dueño ya no es administrador no pasa de write.
func TestTokenCappedByOwnerRole(t *testing.T) {
	e := setupPerm(t)
	tok := e.token(t, store.TokenInput{Scope: store.ScopeAdmin, CreatedBy: "luis"})
	filters := "/api/0/projects/" + itoa(e.web.ID) + "/filters"
	if code, b := e.as(t, tok, http.MethodPatch, filters, `{"browser_extensions": true}`); code != http.StatusForbidden {
		t.Errorf("token admin de un miembro = %d %s", code, b)
	}
	if code, b := e.as(t, tok, http.MethodPost, "/api/0/issues/"+itoa(e.webIssue)+"/status", `{"status": "resolved"}`); code != http.StatusOK {
		t.Errorf("como write = %d %s", code, b)
	}
	if _, err := e.db.SetRole(context.Background(), "luis", store.RoleAdmin); err != nil {
		t.Fatal(err)
	}
	if code, b := e.as(t, tok, http.MethodPatch, filters, `{"browser_extensions": true}`); code != http.StatusOK {
		t.Errorf("con luis admin = %d %s", code, b)
	}
}

// Un token limitado a un proyecto no ve los demás: ni en las listas, ni en
// las búsquedas, ni por su id.
func TestTokenProjectsAPI(t *testing.T) {
	e := setupPerm(t)
	tok := e.token(t, store.TokenInput{Scope: store.ScopeAdmin, Projects: []int64{e.web.ID}})
	for _, q := range []string{"/api/0/issues/", "/api/0/issues/?query=KeyError", "/api/0/issues/?query=project:backend",
		"/api/0/issues/?project=backend", "/api/0/issues/?status=all"} {
		code, b := e.as(t, tok, http.MethodGet, q, "")
		if code != http.StatusOK || strings.Contains(string(b), "KeyError") {
			t.Errorf("%s = %d %s", q, code, b)
		}
	}
	if code, b := e.as(t, tok, http.MethodGet, "/api/0/issues/", ""); !strings.Contains(string(b), "TypeError") {
		t.Errorf("no ve los de su proyecto: %d %s", code, b)
	}
	var ps struct {
		Data []store.Project `json:"data"`
	}
	_, b := e.as(t, tok, http.MethodGet, "/api/0/projects/", "")
	if err := json.Unmarshal(b, &ps); err != nil || len(ps.Data) != 1 || ps.Data[0].ID != e.web.ID {
		t.Errorf("proyectos = %s", b)
	}
	back := itoa(e.back.ID)
	for _, tc := range []struct{ method, path, body string }{
		{"GET", "/api/0/issues/" + itoa(e.backIssue) + "/", ""},
		{"GET", "/api/0/issues/" + itoa(e.backIssue) + "/history/", ""},
		{"GET", "/api/0/issues/" + itoa(e.backIssue) + "/tags/", ""},
		{"POST", "/api/0/issues/" + itoa(e.backIssue) + "/status", `{"status": "resolved"}`},
		{"POST", "/api/0/issues/" + itoa(e.backIssue) + "/comments/", `{"body": "x"}`},
		{"GET", "/api/0/projects/" + back + "/filters", ""},
		{"PATCH", "/api/0/projects/" + back + "/filters", `{"browser_extensions": true}`},
		{"GET", "/api/0/projects/" + back + "/rules/", ""},
		{"GET", "/api/0/projects/" + back + "/releases/", ""},
	} {
		if code, b := e.as(t, tok, tc.method, tc.path, tc.body); code != http.StatusNotFound {
			t.Errorf("%s %s = %d %s", tc.method, tc.path, code, b)
		}
	}
	if got, _ := e.db.Issue(context.Background(), e.backIssue); got.Status != "open" {
		t.Errorf("el issue de backend ha cambiado: %s", got.Status)
	}
}

func TestTokenExpiry(t *testing.T) {
	e := setupPerm(t)
	soon := time.Now().Add(time.Hour)
	tok := e.token(t, store.TokenInput{Name: "pronto", Scope: store.ScopeRead, ExpiresAt: &soon})
	if code, b := e.as(t, tok, http.MethodGet, "/api/0/issues/", ""); code != http.StatusOK {
		t.Fatalf("antes de caducar = %d %s", code, b)
	}
	if _, err := e.db.Pool().Exec(context.Background(), `UPDATE api_tokens SET expires_at = $1 WHERE name = 'pronto'`, time.Now().Add(-time.Second)); err != nil {
		t.Fatal(err)
	}
	if code, b := e.as(t, tok, http.MethodGet, "/api/0/issues/", ""); code != http.StatusUnauthorized {
		t.Errorf("caducado = %d %s", code, b)
	}
}

// Los tokens se crean, listan y revocan por la API: cada uno los suyos, y un
// administrador, todos. Solo un administrador crea tokens admin.
func TestManageTokens(t *testing.T) {
	e := setupPerm(t)
	create := func(who, body string) (int, map[string]json.RawMessage) {
		t.Helper()
		code, b := e.as(t, who, http.MethodPost, "/api/0/tokens/", body)
		var out map[string]json.RawMessage
		_ = json.Unmarshal(b, &out)
		return code, out
	}
	expires := time.Now().Add(90 * 24 * time.Hour).UTC().Format(time.RFC3339)
	code, out := create("luis", `{"name": "agente-luis", "scope": "write", "projects": [`+itoa(e.web.ID)+`], "expires_at": "`+expires+`"}`)
	if code != http.StatusCreated {
		t.Fatalf("miembro crea un token write = %d %v", code, out)
	}
	var secret string
	_ = json.Unmarshal(out["secret"], &secret)
	var created store.Token
	_ = json.Unmarshal(out["token"], &created)
	if created.CreatedBy == nil || *created.CreatedBy != "luis" || created.Scope != store.ScopeWrite || created.ExpiresAt == nil || len(created.Projects) != 1 {
		t.Errorf("token = %s", out["token"])
	}
	if code, b := e.as(t, secret, http.MethodPost, "/api/0/issues/"+itoa(e.webIssue)+"/comments/", `{"body": "desde el agente"}`); code != http.StatusCreated {
		t.Errorf("el token nuevo no comenta: %d %s", code, b)
	}
	if code, out := create("luis", `{"name": "otro", "scope": "admin"}`); code != http.StatusForbidden || !strings.Contains(string(out["error"]), "only admins") {
		t.Errorf("miembro crea un token admin = %d %v", code, out)
	}
	if code, _ := create("ana", `{"name": "agente-ana", "scope": "admin"}`); code != http.StatusCreated {
		t.Errorf("administradora crea un token admin = %d", code)
	}
	if code, out := create("ana", `{"name": "agente-ana", "scope": "read"}`); code != http.StatusConflict {
		t.Errorf("nombre repetido = %d %v", code, out)
	}
	if code, out := create("ana", `{"name": "malo", "scope": "read", "expires_at": "2020-01-01T00:00:00Z"}`); code != http.StatusBadRequest {
		t.Errorf("caducidad pasada = %d %v", code, out)
	}
	// Un token no crea tokens salvo que sea admin, y nunca con más proyectos que él.
	if code, out := create(e.token(t, store.TokenInput{Scope: store.ScopeWrite}), `{"name": "x", "scope": "read"}`); code != http.StatusForbidden {
		t.Errorf("token write crea tokens = %d %v", code, out)
	}
	limited := e.token(t, store.TokenInput{Scope: store.ScopeAdmin, Projects: []int64{e.web.ID}, CreatedBy: "ana"})
	if code, out := create(limited, `{"name": "x", "scope": "read"}`); code != http.StatusForbidden || !strings.Contains(string(out["error"]), "choose them") {
		t.Errorf("token limitado crea uno para todos = %d %v", code, out)
	}
	if code, out := create(limited, `{"name": "x", "scope": "read", "projects": [`+itoa(e.back.ID)+`]}`); code != http.StatusForbidden || !strings.Contains(string(out["error"]), "you don't see") {
		t.Errorf("token limitado crea uno para otro proyecto = %d %v", code, out)
	}

	list := func(who string) []string {
		t.Helper()
		code, b := e.as(t, who, http.MethodGet, "/api/0/tokens/", "")
		var page struct {
			Data []store.Token `json:"data"`
		}
		if err := json.Unmarshal(b, &page); err != nil || code != http.StatusOK {
			t.Fatalf("lista = %d %s", code, b)
		}
		var names []string
		for _, t := range page.Data {
			names = append(names, t.Name)
		}
		return names
	}
	if got := list("luis"); !slices.Equal(got, []string{"agente-luis"}) {
		t.Errorf("luis ve %v", got)
	}
	if got := list("ana"); len(got) < 3 || !slices.Contains(got, "agente-luis") || !slices.Contains(got, "agente-ana") {
		t.Errorf("ana ve %v", got)
	}

	var anas int64
	if err := e.db.Pool().QueryRow(context.Background(), `SELECT id FROM api_tokens WHERE name = 'agente-ana'`).Scan(&anas); err != nil {
		t.Fatal(err)
	}
	if code, b := e.as(t, "luis", http.MethodDelete, "/api/0/tokens/"+itoa(anas)+"/", ""); code != http.StatusNotFound {
		t.Errorf("miembro revoca el de otra = %d %s", code, b)
	}
	if code, b := e.as(t, "luis", http.MethodDelete, "/api/0/tokens/"+itoa(created.ID)+"/", ""); code != http.StatusNoContent {
		t.Errorf("miembro revoca el suyo = %d %s", code, b)
	}
	if code, _ := e.as(t, secret, http.MethodGet, "/api/0/issues/", ""); code != http.StatusUnauthorized {
		t.Errorf("token revocado = %d", code)
	}
	if code, b := e.as(t, "ana", http.MethodDelete, "/api/0/tokens/"+itoa(anas)+"/", ""); code != http.StatusNoContent {
		t.Errorf("administradora revoca = %d %s", code, b)
	}
}

// Lo de administrador que no es de un proyecto, como cambiar el rol de
// alguien o quitarle el acceso, no lo hace un token limitado a unos
// proyectos, aunque sea admin; uno admin para todos, sí.
func TestGlobalAdminNeedsAllProjects(t *testing.T) {
	e := setupPerm(t)
	ctx := context.Background()
	limited := e.token(t, store.TokenInput{Scope: store.ScopeAdmin, Projects: []int64{e.web.ID}})
	if code, b := e.as(t, limited, http.MethodPatch, "/api/0/people/luis/", `{"role": "admin"}`); code != http.StatusForbidden || !strings.Contains(string(b), "all projects") {
		t.Errorf("token limitado cambia el rol = %d %s", code, b)
	}
	if role, err := e.db.PersonRole(ctx, "luis"); err != nil || role != store.RoleMember {
		t.Errorf("luis = %q, %v", role, err)
	}
	anas := e.token(t, store.TokenInput{Scope: store.ScopeRead, Projects: []int64{e.back.ID}, CreatedBy: "ana"})
	if code, b := e.as(t, limited, http.MethodPost, "/api/0/people/ana/revoke/", ""); code != http.StatusForbidden {
		t.Errorf("token limitado quita el acceso = %d %s", code, b)
	}
	if code, b := e.as(t, anas, http.MethodGet, "/api/0/issues/", ""); code != http.StatusOK {
		t.Errorf("el token de ana deja de valer = %d %s", code, b)
	}

	routes, err := api.Routes(e.db.Store, e.opts)
	if err != nil {
		t.Fatal(err)
	}
	all := e.token(t, store.TokenInput{Scope: store.ScopeAdmin})
	var global []string
	for _, r := range routes {
		if r.Scope != store.ScopeAdmin || strings.Contains(r.Pattern, "/projects/{id}/") {
			continue
		}
		global = append(global, r.Pattern)
		method, path := e.fill(r.Pattern)
		limitedCode, b := e.as(t, limited, method, path, `{"role": "member"}`)
		if limitedCode != http.StatusForbidden || !strings.Contains(string(b), "all projects") {
			t.Errorf("token limitado: %s = %d %s", r.Pattern, limitedCode, b)
		}
		allCode, b := e.as(t, all, method, path, `{"role": "member"}`)
		if allCode == http.StatusForbidden || allCode == http.StatusUnauthorized {
			t.Errorf("token para todos: %s = %d %s", r.Pattern, allCode, b)
		}
		t.Logf("%-45s token limitado %d, token para todos %d", r.Pattern, limitedCode, allCode)
	}
	if len(global) < 2 {
		t.Errorf("rutas de administrador de toda la instalación = %v", global)
	}
}

// Un token que caduca no crea otro que caduque después, ni uno que no caduque.
func TestTokenCantOutliveItsCreator(t *testing.T) {
	e := setupPerm(t)
	in := time.Now().Add(time.Hour)
	creator := e.token(t, store.TokenInput{Scope: store.ScopeAdmin, ExpiresAt: &in, CreatedBy: "ana"})
	for _, body := range []string{
		`{"name": "eterno", "scope": "admin"}`,
		`{"name": "eterno", "scope": "admin", "expires_at": "` + in.Add(time.Hour).UTC().Format(time.RFC3339) + `"}`,
	} {
		code, b := e.as(t, creator, http.MethodPost, "/api/0/tokens/", body)
		if code != http.StatusForbidden || !strings.Contains(string(b), "no later") {
			t.Errorf("%s = %d %s", body, code, b)
		}
	}
	ok := in.Add(-30 * time.Minute).UTC().Format(time.RFC3339)
	code, b := e.as(t, creator, http.MethodPost, "/api/0/tokens/", `{"name": "breve", "scope": "read", "expires_at": "`+ok+`"}`)
	if code != http.StatusCreated {
		t.Errorf("uno que caduca antes = %d %s", code, b)
	}
}

// Un token sin dueño (de la línea de órdenes o de antes de los permisos) no
// crea tokens: saldrían sin tope de rol y sin caer con nadie.
func TestOwnerlessTokenCantCreateTokens(t *testing.T) {
	e := setupPerm(t)
	legacy := e.token(t, store.TokenInput{Scope: store.ScopeAdmin})
	code, b := e.as(t, legacy, http.MethodPost, "/api/0/tokens/", `{"name": "hijo", "scope": "read"}`)
	if code != http.StatusForbidden || !strings.Contains(string(b), "no owner") {
		t.Errorf("token sin dueño crea = %d %s", code, b)
	}
	// Sí los ve y los revoca, como antes.
	if code, b := e.as(t, legacy, http.MethodGet, "/api/0/tokens/", ""); code != http.StatusOK {
		t.Errorf("token sin dueño lista = %d %s", code, b)
	}
	owned := e.token(t, store.TokenInput{Scope: store.ScopeAdmin, CreatedBy: "ana"})
	code, b = e.as(t, owned, http.MethodPost, "/api/0/tokens/", `{"name": "hijo", "scope": "read"}`)
	var out struct {
		Token store.Token `json:"token"`
	}
	if err := json.Unmarshal(b, &out); err != nil || code != http.StatusCreated || out.Token.CreatedBy == nil || *out.Token.CreatedBy != "ana" {
		t.Errorf("token de ana crea = %d %s", code, b)
	}
}

// El nombre de un token no puede ser el login de una persona ni el de otro
// token, aunque esté revocado: asignar y borrar comentarios van por nombre.
func TestTokenNameClashes(t *testing.T) {
	e := setupPerm(t)
	ctx := context.Background()
	old, _, err := e.db.NewToken(ctx, store.TokenInput{Name: "ci", Scope: store.ScopeWrite, CreatedBy: "ana"})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.db.RevokeTokenByID(ctx, old.ID); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"ana", "Ana", "ci", "CI"} {
		code, b := e.as(t, "luis", http.MethodPost, "/api/0/tokens/", `{"name": "`+name+`", "scope": "write"}`)
		if code != http.StatusConflict {
			t.Errorf("luis crea %q = %d %s", name, code, b)
		}
	}
	// Asignar a ana sin kind sigue siendo a la persona.
	if code, b := e.as(t, "luis", http.MethodPost, "/api/0/issues/"+itoa(e.webIssue)+"/assignee", `{"assignee": "ana"}`); code != http.StatusOK {
		t.Errorf("asignar a ana = %d %s", code, b)
	}
}

// Un token admin limitado a un proyecto solo ve y revoca los tokens de sus
// proyectos: ni los de otros, ni los que ven todos.
func TestManageTokensLimitedToProjects(t *testing.T) {
	e := setupPerm(t)
	ctx := context.Background()
	mk := func(name string, projects []int64) int64 {
		t.Helper()
		tok, _, err := e.db.NewToken(ctx, store.TokenInput{Name: name, Scope: store.ScopeRead, Projects: projects})
		if err != nil {
			t.Fatal(err)
		}
		return tok.ID
	}
	mk("solo-web", []int64{e.web.ID})
	back := mk("solo-backend", []int64{e.back.ID})
	both := mk("web-y-backend", []int64{e.web.ID, e.back.ID})
	all := mk("todos", nil)
	limited := e.token(t, store.TokenInput{Name: "admin-web", Scope: store.ScopeAdmin, Projects: []int64{e.web.ID}})

	code, b := e.as(t, limited, http.MethodGet, "/api/0/tokens/", "")
	var page struct {
		Data []store.Token `json:"data"`
	}
	if err := json.Unmarshal(b, &page); err != nil || code != http.StatusOK {
		t.Fatalf("lista = %d %s", code, b)
	}
	var names []string
	for _, tok := range page.Data {
		names = append(names, tok.Name)
		for _, id := range tok.Projects {
			if id != e.web.ID {
				t.Errorf("%s deja ver el proyecto %d", tok.Name, id)
			}
		}
	}
	slices.Sort(names)
	if !slices.Equal(names, []string{"admin-web", "solo-web"}) {
		t.Errorf("el token limitado ve %v", names)
	}
	for _, id := range []int64{back, both, all} {
		if code, b := e.as(t, limited, http.MethodDelete, "/api/0/tokens/"+itoa(id)+"/", ""); code != http.StatusNotFound {
			t.Errorf("revoca el token %d = %d %s", id, code, b)
		}
	}
	// Con sesión, una administradora sigue viéndolos y revocándolos todos.
	if code, b := e.as(t, "ana", http.MethodDelete, "/api/0/tokens/"+itoa(all)+"/", ""); code != http.StatusNoContent {
		t.Errorf("administradora revoca = %d %s", code, b)
	}
}

// Roles por la API: no se puede quitar al último administrador, y revocar a
// una persona revoca sus tokens.
func TestPeopleAPI(t *testing.T) {
	e := setupPerm(t)
	code, b := e.as(t, "luis", http.MethodGet, "/api/0/people/", "")
	if code != http.StatusOK || !strings.Contains(string(b), `"role":"admin"`) || !strings.Contains(string(b), `"role":"member"`) {
		t.Errorf("personas = %d %s", code, b)
	}
	if code, b := e.as(t, "ana", http.MethodPatch, "/api/0/people/ana/", `{"role": "member"}`); code != http.StatusConflict || !strings.Contains(string(b), "at least one admin") {
		t.Errorf("quitar a la última administradora = %d %s", code, b)
	}
	if code, b := e.as(t, "ana", http.MethodPatch, "/api/0/people/luis/", `{"role": "admin"}`); code != http.StatusOK {
		t.Errorf("hacer admin a luis = %d %s", code, b)
	}
	if code, b := e.as(t, "luis", http.MethodPatch, "/api/0/people/ana/", `{"role": "member"}`); code != http.StatusOK {
		t.Errorf("luis, ya admin, quita a ana = %d %s", code, b)
	}
	if code, _ := e.as(t, "ana", http.MethodPatch, "/api/0/people/luis/", `{"role": "member"}`); code != http.StatusForbidden {
		t.Errorf("ana, ya miembro, cambia roles = %d", code)
	}

	tok := e.token(t, store.TokenInput{Scope: store.ScopeWrite, CreatedBy: "ana"})
	other := e.token(t, store.TokenInput{Scope: store.ScopeWrite})
	code, b = e.as(t, "luis", http.MethodPost, "/api/0/people/ana/revoke/", "")
	if code != http.StatusOK || !strings.Contains(string(b), `"tokens":1`) {
		t.Errorf("revocar a ana = %d %s", code, b)
	}
	if code, _ := e.as(t, tok, http.MethodGet, "/api/0/issues/", ""); code != http.StatusUnauthorized {
		t.Errorf("el token de ana sigue valiendo: %d", code)
	}
	if code, _ := e.as(t, other, http.MethodGet, "/api/0/issues/", ""); code != http.StatusOK {
		t.Errorf("revocar a ana tumba un token sin dueño: %d", code)
	}
}

// Cada alcance de token por el MCP: read solo ve y usa las herramientas de
// leer; write y admin, también las de escribir.
func TestTokenScopesMCP(t *testing.T) {
	e := setupPerm(t)
	writes := []string{"add_comment", "assign_issue", "set_issue_status"}
	for _, scope := range []string{store.ScopeRead, store.ScopeWrite, store.ScopeAdmin} {
		cs := connect(t, e.srv.URL, e.token(t, store.TokenInput{Name: "mcp-" + scope, Scope: scope}))
		tools, err := cs.ListTools(context.Background(), nil)
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, tool := range tools.Tools {
			names = append(names, tool.Name)
		}
		canWrite := scope != store.ScopeRead
		for _, w := range writes {
			if slices.Contains(names, w) != canWrite {
				t.Errorf("%s: herramientas = %v", scope, names)
			}
		}
		if out, isErr := call(t, cs, "list_issues", map[string]any{}); isErr || !strings.Contains(out, "TypeError") {
			t.Errorf("%s: list_issues = %v %s", scope, isErr, out)
		}
		out, isErr := call(t, cs, "add_comment", map[string]any{"issue_id": e.webIssue, "body": "desde " + scope})
		if isErr == canWrite {
			t.Errorf("%s: add_comment = %v %s", scope, isErr, out)
		}
		if !canWrite && !strings.Contains(out, `needs the "write" scope`) {
			t.Errorf("%s: mensaje = %s", scope, out)
		}
		out, isErr = call(t, cs, "set_issue_status", map[string]any{"issue_id": e.webIssue, "status": "open"})
		if isErr == canWrite {
			t.Errorf("%s: set_issue_status = %v %s", scope, isErr, out)
		}
	}
}

// Un token limitado a un proyecto no ve los demás por el MCP.
func TestTokenProjectsMCP(t *testing.T) {
	e := setupPerm(t)
	cs := connect(t, e.srv.URL, e.token(t, store.TokenInput{Scope: store.ScopeWrite, Projects: []int64{e.web.ID}}))
	for _, args := range []map[string]any{{}, {"query": "KeyError"}, {"project": "backend"}, {"status": "all", "query": "project:backend"}} {
		out, isErr := call(t, cs, "list_issues", args)
		if isErr || strings.Contains(out, "KeyError") {
			t.Errorf("list_issues %v = %v %s", args, isErr, out)
		}
	}
	for _, tool := range []string{"get_issue", "get_issue_tags", "get_stacktrace", "get_issue_context", "list_events", "list_comments"} {
		if out, isErr := call(t, cs, tool, map[string]any{"issue_id": e.backIssue}); !isErr || !strings.Contains(out, "no such issue") {
			t.Errorf("%s del otro proyecto = %v %s", tool, isErr, out)
		}
	}
	for _, tc := range []struct {
		tool string
		args map[string]any
	}{
		{"add_comment", map[string]any{"issue_id": e.backIssue, "body": "x"}},
		{"assign_issue", map[string]any{"issue_id": e.backIssue, "assignee": "me"}},
		{"set_issue_status", map[string]any{"issue_id": e.backIssue, "status": "resolved"}},
		{"get_digest", map[string]any{"project": "backend"}},
		{"get_release", map[string]any{"project": "backend", "version": "1.0"}},
	} {
		if out, isErr := call(t, cs, tc.tool, tc.args); !isErr {
			t.Errorf("%s del otro proyecto = %s", tc.tool, out)
		}
	}
	if out, isErr := call(t, cs, "add_comment", map[string]any{"issue_id": e.webIssue, "body": "en su proyecto"}); isErr {
		t.Errorf("comentar en su proyecto = %s", out)
	}
	if got, _ := e.db.Issue(context.Background(), e.backIssue); got.Status != "open" || got.Assignee != nil {
		t.Errorf("el issue de backend ha cambiado: %+v", got)
	}
}
