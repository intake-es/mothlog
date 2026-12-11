package store

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"

	"github.com/intake-es/mothlog/internal/db"
	"github.com/intake-es/mothlog/migrations"
	sqlitemigrations "github.com/intake-es/mothlog/migrations/sqlite"
)

// En una instalación nueva, la primera persona que entra es administradora y
// las siguientes, miembros.
func TestFirstPersonIsAdmin(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	for _, p := range []Person{
		{Login: "ana", Provider: LoginGitHub, Subject: "101"},
		{Login: "luis", Provider: LoginOIDC, Subject: "sub-luis"},
	} {
		if _, err := s.SaveIdentity(ctx, p); err != nil {
			t.Fatal(err)
		}
	}
	// Quien entra sin fila en people (una sesión de antes) también es miembro.
	if err := s.ensurePerson(ctx, s.pool, "eva"); err != nil {
		t.Fatal(err)
	}
	// Volver a entrar no cambia el rol.
	if _, err := s.SaveIdentity(ctx, Person{Login: "ana", Provider: LoginGitHub, Subject: "101"}); err != nil {
		t.Fatal(err)
	}
	for login, want := range map[string]string{"ana": RoleAdmin, "luis": RoleMember, "eva": RoleMember} {
		if got, err := s.PersonRole(ctx, login); err != nil || got != want {
			t.Errorf("rol de %s = %q, %v; quiero %q", login, got, err, want)
		}
	}
	people, err := s.People(ctx)
	if err != nil || len(people) != 3 {
		t.Fatalf("people = %+v, %v", people, err)
	}
	for _, p := range people {
		if p.Role == "" {
			t.Errorf("%s sin rol", p.Login)
		}
	}
}

// Las dos primeras personas entran a la vez: la otra ya está guardada, como
// miembro, cuando se decide el rol de ana. Aun así ana queda como
// administradora, porque no hay ninguna; la siguiente ya es miembro.
func TestFirstAdminWhenTwoSignInAtOnce(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	if _, err := s.pool.Exec(ctx, `INSERT INTO people (login, name, provider, subject) VALUES ('luis', 'Luis', 'oidc', 'sub-luis')`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SaveIdentity(ctx, Person{Login: "ana", Provider: LoginGitHub, Subject: "101"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SaveIdentity(ctx, Person{Login: "eva", Provider: LoginOIDC, Subject: "sub-eva"}); err != nil {
		t.Fatal(err)
	}
	for login, want := range map[string]string{"ana": RoleAdmin, "luis": RoleMember, "eva": RoleMember} {
		if got, err := s.PersonRole(ctx, login); err != nil || got != want {
			t.Errorf("rol de %s = %q, %v; quiero %q", login, got, err, want)
		}
	}
}

// Una base sin nadie: la primera que entra por ensurePerson también es admin.
func TestFirstPersonIsAdminWithoutSignIn(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	if err := s.ensurePerson(ctx, s.pool, "dev"); err != nil {
		t.Fatal(err)
	}
	if got, err := s.PersonRole(ctx, "dev"); err != nil || got != RoleAdmin {
		t.Errorf("rol = %q, %v", got, err)
	}
}

func TestLastAdmin(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	for _, p := range []Person{{Login: "ana", Subject: "1"}, {Login: "luis", Subject: "2"}} {
		if _, err := s.SaveIdentity(ctx, p); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.SetRole(ctx, "ana", RoleMember); !errors.Is(err, ErrLastAdmin) {
		t.Fatalf("quitar al único admin: %v", err)
	}
	if got, _ := s.PersonRole(ctx, "ana"); got != RoleAdmin {
		t.Errorf("tras fallar, ana es %q", got)
	}
	if login, err := s.SetRole(ctx, "LUIS", RoleAdmin); err != nil || login != "luis" {
		t.Fatalf("hacer admin a luis = %q, %v", login, err)
	}
	if _, err := s.SetRole(ctx, "ana", RoleMember); err != nil {
		t.Fatalf("con otro admin, ana puede dejar de serlo: %v", err)
	}
	if _, err := s.SetRole(ctx, "luis", RoleMember); !errors.Is(err, ErrLastAdmin) {
		t.Errorf("luis es ahora el último admin: %v", err)
	}
	if _, err := s.SetRole(ctx, "luis", "owner"); !errors.Is(err, ErrInvalid) {
		t.Errorf("rol desconocido: %v", err)
	}
	if _, err := s.SetRole(ctx, "nadie", RoleAdmin); !errors.Is(err, ErrNotFound) {
		t.Errorf("persona que no existe: %v", err)
	}
}

// Dos administradores se quitan el rol el uno al otro a la vez: uno de los
// dos cambios tiene que fallar, nunca los dos salir bien. Se repite para que
// los dos cambios se crucen de verdad; con Postgres es donde pasaba.
func TestLastAdminConcurrent(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	for _, p := range []Person{{Login: "ana", Subject: "1"}, {Login: "luis", Subject: "2"}} {
		if _, err := s.SaveIdentity(ctx, p); err != nil {
			t.Fatal(err)
		}
	}
	for i := range 100 {
		if _, err := s.SetRole(ctx, "luis", RoleAdmin); err != nil {
			t.Fatal(err)
		}
		if _, err := s.SetRole(ctx, "ana", RoleAdmin); err != nil {
			t.Fatal(err)
		}
		start := make(chan struct{})
		errs := make(chan error, 2)
		for _, login := range []string{"ana", "luis"} {
			go func() {
				<-start
				_, err := s.SetRole(ctx, login, RoleMember)
				errs <- err
			}()
		}
		close(start)
		var ok, last int
		for range 2 {
			switch err := <-errs; {
			case err == nil:
				ok++
			case errors.Is(err, ErrLastAdmin):
				last++
			default:
				t.Fatalf("intento %d: %v", i, err)
			}
		}
		var admins int
		if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM people WHERE role = 'admin'`).Scan(&admins); err != nil {
			t.Fatal(err)
		}
		if admins != 1 || ok != 1 || last != 1 {
			t.Fatalf("intento %d: %d administradores, %d cambios bien y %d con ErrLastAdmin", i, admins, ok, last)
		}
	}
}

// El nombre de un token no puede ser el de una persona ni el de otro token,
// aunque esté revocado, sin mirar mayúsculas: asignar y borrar comentarios
// los distinguen por nombre.
func TestTokenNameTaken(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	if _, err := s.SaveIdentity(ctx, Person{Login: "ana", Subject: "1"}); err != nil {
		t.Fatal(err)
	}
	ci, _, err := s.NewToken(ctx, TokenInput{Name: "ci", Scope: ScopeWrite})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.RevokeTokenByID(ctx, ci.ID); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"ana", "ANA", "ci", "Ci"} {
		if _, _, err := s.NewToken(ctx, TokenInput{Name: name, Scope: ScopeRead}); !errors.Is(err, ErrNameTaken) {
			t.Errorf("%q: %v", name, err)
		}
	}
	if _, _, err := s.NewToken(ctx, TokenInput{Name: "ci-2", Scope: ScopeRead}); err != nil {
		t.Errorf("un nombre libre: %v", err)
	}
}

// Dos tokens creados a la vez con nombres que solo cambian en mayúsculas:
// uno tiene que quedarse sin el nombre.
func TestTokenNameTakenConcurrent(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	for i := range 50 {
		names := []string{"deploy-" + strconv.Itoa(i), "Deploy-" + strconv.Itoa(i)}
		start := make(chan struct{})
		errs := make(chan error, 2)
		for _, name := range names {
			go func() {
				<-start
				_, _, err := s.NewToken(ctx, TokenInput{Name: name, Scope: ScopeRead})
				errs <- err
			}()
		}
		close(start)
		var ok, taken int
		for range 2 {
			switch err := <-errs; {
			case err == nil:
				ok++
			case errors.Is(err, ErrNameTaken):
				taken++
			default:
				t.Fatalf("intento %d: %v", i, err)
			}
		}
		if ok != 1 || taken != 1 {
			t.Fatalf("intento %d: %d creados y %d con el nombre ocupado", i, ok, taken)
		}
	}
}

// Quien entra con el login de un token, sin mirar mayúsculas, queda como
// login~2, igual que si fuera el de otra persona: asignar a ese nombre sigue
// siendo al token, sin tener que decir el tipo.
func TestSignInWithATokenName(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	if _, _, err := s.NewToken(ctx, TokenInput{Name: "ci", Scope: ScopeWrite}); err != nil {
		t.Fatal(err)
	}
	login, err := s.SaveIdentity(ctx, Person{Login: "CI", Provider: LoginGitHub, Subject: "7"})
	if err != nil || login != "CI~2" {
		t.Fatalf("login = %q, %v", login, err)
	}
	// Volver a entrar es la misma persona, con el mismo login.
	if again, err := s.SaveIdentity(ctx, Person{Login: "CI", Provider: LoginGitHub, Subject: "7"}); err != nil || again != login {
		t.Errorf("al volver = %q, %v", again, err)
	}
	p, err := s.CreateProject(ctx, "web", randomHex(t, 16))
	if err != nil {
		t.Fatal(err)
	}
	var issue int64
	if err := s.pool.QueryRow(ctx, `INSERT INTO issues (project_id, fingerprint, title, first_seen, last_seen, event_count)
		VALUES ($1, 'fp', 'TypeError', now(), now(), 1) RETURNING id`, p.ID).Scan(&issue); err != nil {
		t.Fatal(err)
	}
	got, err := s.AssignIssue(ctx, issue, &Actor{Name: "ci"}, AssignChange{Source: SourceAPI})
	if err != nil || got.Assignee == nil || got.Assignee.Kind != ActorToken {
		t.Errorf("asignar a ci = %+v, %v", got.Assignee, err)
	}
}

func TestTokenScopeProjectsAndExpiry(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	web, err := s.CreateProject(ctx, "web", randomHex(t, 16))
	if err != nil {
		t.Fatal(err)
	}
	api, err := s.CreateProject(ctx, "api", randomHex(t, 16))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SaveIdentity(ctx, Person{Login: "ana", Subject: "1"}); err != nil {
		t.Fatal(err)
	}
	soon := time.Now().Add(time.Hour)
	tok, secret, err := s.NewToken(ctx, TokenInput{Name: "lector", Scope: ScopeRead, Projects: []int64{web.ID, web.ID}, ExpiresAt: &soon, CreatedBy: "ana"})
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.Authenticate(ctx, secret)
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != tok.ID || got.Scope != ScopeRead || len(got.Projects) != 1 || got.Projects[0] != web.ID ||
		got.ExpiresAt == nil || got.CreatedBy == nil || *got.CreatedBy != "ana" {
		t.Errorf("token = %+v", got)
	}

	// Lo de antes: admin, todos los proyectos, sin caducidad ni dueño.
	_, legacy, err := s.CreateToken(ctx, "ci")
	if err != nil {
		t.Fatal(err)
	}
	if got, err := s.Authenticate(ctx, legacy); err != nil || got.Scope != ScopeAdmin || got.Projects != nil || got.ExpiresAt != nil || got.CreatedBy != nil {
		t.Errorf("token sin opciones = %+v, %v", got, err)
	}

	for _, in := range []TokenInput{
		{Name: "x", Scope: "owner"},
		{Name: "x", Scope: ScopeRead, Projects: []int64{}},
		{Name: "x", Scope: ScopeRead, Projects: []int64{api.ID + 100}},
		{Name: "x", Scope: ScopeRead, ExpiresAt: new(time.Now().Add(-time.Minute))},
		{Name: "x", Scope: ScopeRead, CreatedBy: "nadie"},
	} {
		if _, _, err := s.NewToken(ctx, in); !errors.Is(err, ErrInvalid) {
			t.Errorf("%+v: err = %v", in, err)
		}
	}

	// Caducado: ya no autentica ni sale entre los asignables.
	if _, err := s.pool.Exec(ctx, `UPDATE api_tokens SET expires_at = $2 WHERE id = $1`, tok.ID, time.Now().Add(-time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Authenticate(ctx, secret); !errors.Is(err, ErrNotFound) {
		t.Errorf("token caducado: %v", err)
	}
	as, err := s.Assignees(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range as {
		if a.Name == "lector" {
			t.Error("el token caducado sale entre los asignables")
		}
	}
	list, err := s.ListTokens(ctx)
	if err != nil || len(list) != 2 {
		t.Fatalf("tokens = %+v, %v", list, err)
	}
	for _, l := range list {
		if l.Name == "lector" && !l.Expired(time.Now()) {
			t.Error("Expired = false en el caducado")
		}
	}
}

// Revocar a una persona revoca sus tokens, y solo los suyos.
func TestRevokePersonRevokesTokens(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	for _, p := range []Person{{Login: "ana", Subject: "1"}, {Login: "luis", Subject: "2"}} {
		if _, err := s.SaveIdentity(ctx, p); err != nil {
			t.Fatal(err)
		}
	}
	_, luis, err := s.NewToken(ctx, TokenInput{Name: "de-luis", Scope: ScopeWrite, CreatedBy: "luis"})
	if err != nil {
		t.Fatal(err)
	}
	_, ana, err := s.NewToken(ctx, TokenInput{Name: "de-ana", Scope: ScopeWrite, CreatedBy: "ana"})
	if err != nil {
		t.Fatal(err)
	}
	_, nobody, err := s.CreateToken(ctx, "ci")
	if err != nil {
		t.Fatal(err)
	}
	login, _, tokens, err := s.RevokePerson(ctx, "Luis", time.Now())
	if err != nil || login != "luis" || tokens != 1 {
		t.Fatalf("revocar = %q, %d tokens, %v", login, tokens, err)
	}
	if _, err := s.Authenticate(ctx, luis); !errors.Is(err, ErrNotFound) {
		t.Errorf("el token de luis sigue valiendo: %v", err)
	}
	for _, secret := range []string{ana, nobody} {
		if _, err := s.Authenticate(ctx, secret); err != nil {
			t.Errorf("revocar a luis tumba otro token: %v", err)
		}
	}
	// Renombrar a alguien no le quita sus tokens.
	if _, err := s.RenamePerson(ctx, "ana", "ana-garcia"); err != nil {
		t.Fatal(err)
	}
	if got, err := s.Authenticate(ctx, ana); err != nil || got.CreatedBy == nil || *got.CreatedBy != "ana-garcia" {
		t.Errorf("tras renombrar, dueño = %v, %v", got.CreatedBy, err)
	}
}

// Con WithProjects, lo de otros proyectos no existe: ni en listas, ni en
// búsquedas, ni al leerlo o cambiarlo por su id.
func TestProjectScope(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	web, err := s.CreateProject(ctx, "web", randomHex(t, 16))
	if err != nil {
		t.Fatal(err)
	}
	api, err := s.CreateProject(ctx, "api", randomHex(t, 16))
	if err != nil {
		t.Fatal(err)
	}
	issue := func(project int64, title string) int64 {
		var id int64
		if err := s.pool.QueryRow(ctx, `INSERT INTO issues (project_id, fingerprint, title, first_seen, last_seen, event_count)
			VALUES ($1, $2, $2, now(), now(), 1) RETURNING id`, project, title).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	webIssue, apiIssue := issue(web.ID, "TypeError en web"), issue(api.ID, "KeyError en api")
	only := WithProjects(ctx, []int64{web.ID})

	ps, err := s.ListProjects(only)
	if err != nil || len(ps) != 1 || ps[0].ID != web.ID {
		t.Errorf("proyectos = %+v, %v", ps, err)
	}
	for _, q := range []IssueFilter{{Status: "all"}, {Status: "all", Query: "KeyError"}, {Status: "all", Project: "api"}, {Status: "all", Query: "project:api"}} {
		page, err := s.ListIssues(only, q)
		if err != nil {
			t.Fatal(err)
		}
		for _, i := range page.Issues {
			if i.ID == apiIssue {
				t.Errorf("%+v: sale el issue de api", q)
			}
		}
	}
	if _, err := s.Issue(only, apiIssue); !errors.Is(err, ErrNotFound) {
		t.Errorf("Issue de api: %v", err)
	}
	if _, err := s.Issue(only, webIssue); err != nil {
		t.Errorf("Issue de web: %v", err)
	}
	if _, err := s.ProjectByName(only, "api"); !errors.Is(err, ErrNotFound) {
		t.Errorf("ProjectByName(api): %v", err)
	}
	if _, err := s.ProjectByRef(only, strconv.FormatInt(api.ID, 10)); !errors.Is(err, ErrNotFound) {
		t.Errorf("ProjectByRef(api): %v", err)
	}
	if _, err := s.IssueTags(only, apiIssue); !errors.Is(err, ErrNotFound) {
		t.Errorf("IssueTags: %v", err)
	}
	if _, err := s.History(only, apiIssue, nil); !errors.Is(err, ErrNotFound) {
		t.Errorf("History: %v", err)
	}
	actor := Actor{Name: "ci", Kind: ActorToken}
	if _, err := s.AddComment(only, apiIssue, actor, "hola"); !errors.Is(err, ErrNotFound) {
		t.Errorf("AddComment: %v", err)
	}
	if _, err := s.ChangeIssueStatus(only, apiIssue, "resolved", StatusChange{Actor: &actor, Source: SourceAPI}); !errors.Is(err, ErrNotFound) {
		t.Errorf("ChangeIssueStatus: %v", err)
	}
	if got, _ := s.Issue(ctx, apiIssue); got.Status != "open" {
		t.Errorf("el issue de api ha cambiado a %s", got.Status)
	}
	if _, err := s.AssignIssue(only, apiIssue, nil, AssignChange{Actor: &actor, Source: SourceAPI}); !errors.Is(err, ErrNotFound) {
		t.Errorf("AssignIssue: %v", err)
	}
	if keys, err := s.TagKeys(only, "api"); err != nil || len(keys) != 0 {
		t.Errorf("TagKeys(api) = %v, %v", keys, err)
	}
	// Sin límite, todo sigue igual.
	if _, err := s.ChangeIssueStatus(ctx, apiIssue, "resolved", StatusChange{Actor: &actor, Source: SourceAPI}); err != nil {
		t.Errorf("sin límite: %v", err)
	}
	if ps, err := s.ListProjects(WithProjects(ctx, []int64{})); err != nil || len(ps) != 0 {
		t.Errorf("con una lista vacía, proyectos = %+v, %v", ps, err)
	}
}

// Al actualizar, quien ya había entrado queda como admin y los tokens de
// antes siguen igual: admin, todos los proyectos, sin caducidad ni dueño.
func TestMigrationPermissionsPostgres(t *testing.T) {
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, testSchemaURL(t, migrationsOnlyPostgres))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	sqlDB := stdlib.OpenDBFromPool(pool)
	t.Cleanup(func() { _ = sqlDB.Close() })
	p, err := goose.NewProvider(goose.DialectPostgres, sqlDB, migrations.FS,
		goose.WithSlog(slog.New(slog.NewTextHandler(io.Discard, nil))), goose.WithAllowOutofOrder(true))
	if err != nil {
		t.Fatal(err)
	}
	checkPermissionsMigration(t, ctx, p, db.NewPostgres(pool))
}

func TestMigrationPermissionsSQLite(t *testing.T) {
	ctx := context.Background()
	lite, err := db.OpenSQLite(ctx, "sqlite://"+filepath.Join(t.TempDir(), "mothlog.db"), db.SQLiteOptions{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(lite.Close)
	p, err := goose.NewProvider(goose.DialectSQLite3, lite.WriteDB(), sqlitemigrations.FS,
		goose.WithSlog(slog.New(slog.NewTextHandler(io.Discard, nil))), goose.WithAllowOutofOrder(true))
	if err != nil {
		t.Fatal(err)
	}
	checkPermissionsMigration(t, ctx, p, lite)
}

func checkPermissionsMigration(t *testing.T, ctx context.Context, p *goose.Provider, pool db.DB) {
	t.Helper()
	if _, err := p.UpTo(ctx, 27); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO people (login, name, provider, subject) VALUES ('ana', 'Ana', 'github', '101'), ('luis', 'Luis', 'oidc', 'sub-luis')`); err != nil {
		t.Fatal(err)
	}
	secret := TokenPrefix + "token-de-antes"
	if _, err := pool.Exec(ctx, `INSERT INTO api_tokens (name, token_sha256) VALUES ('ci', $1)`, hashToken(secret)); err != nil {
		t.Fatal(err)
	}
	if _, err := p.UpTo(ctx, 29); err != nil {
		t.Fatal(err)
	}
	s := &Store{pool: pool}
	for _, login := range []string{"ana", "luis"} {
		if role, err := s.PersonRole(ctx, login); err != nil || role != RoleAdmin {
			t.Errorf("%s: rol = %q, %v", login, role, err)
		}
	}
	tok, err := s.Authenticate(ctx, secret)
	if err != nil || tok.Scope != ScopeAdmin || tok.Projects != nil || tok.ExpiresAt != nil || tok.CreatedBy != nil {
		t.Errorf("token de antes = %+v, %v", tok, err)
	}
	// Quien entra después de actualizar ya es miembro.
	if _, err := s.SaveIdentity(ctx, Person{Login: "eva", Provider: LoginOIDC, Subject: "sub-eva"}); err != nil {
		t.Fatal(err)
	}
	if role, err := s.PersonRole(ctx, "eva"); err != nil || role != RoleMember {
		t.Errorf("eva: rol = %q, %v", role, err)
	}
	if _, err := p.DownTo(ctx, 27); err != nil {
		t.Fatalf("bajar: %v", err)
	}
	if _, err := p.Up(ctx); err != nil {
		t.Fatalf("volver a subir: %v", err)
	}
}
