package main

import (
	"bytes"
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/intake-es/mothlog/internal/store"
	"github.com/intake-es/mothlog/internal/store/storetest"
)

func TestTokensCommand(t *testing.T) {
	db := storetest.NewDB(t)
	ctx := context.Background()
	run := func(args ...string) (string, error) {
		var out bytes.Buffer
		err := tokensCommand(ctx, db.Store, args, &out)
		return out.String(), err
	}

	out, err := run("create", "claude")
	if err != nil {
		t.Fatal(err)
	}
	secret, _, _ := strings.Cut(out, "\n")
	if !strings.HasPrefix(secret, "ml_") || len(secret) < 40 {
		t.Fatalf("token = %q", secret)
	}
	if _, err := db.Authenticate(ctx, secret); err != nil {
		t.Fatalf("el token creado no autentica: %v", err)
	}
	var stored []byte
	if err := db.Pool().QueryRow(ctx, `SELECT token_sha256 FROM api_tokens`).Scan(&stored); err != nil || bytes.Contains(stored, []byte(secret)) || len(stored) != 32 {
		t.Errorf("guardado = %x, %v", stored, err)
	}
	if _, err := run("create", "claude"); err == nil {
		t.Error("dos tokens activos con el mismo nombre")
	}

	out, err = run("list")
	if err != nil || !strings.Contains(out, "claude") || strings.Contains(out, secret) {
		t.Errorf("list = %q, %v", out, err)
	}

	if _, err := run("revoke", "claude"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Authenticate(ctx, secret); err == nil {
		t.Error("el token revocado autentica")
	}
	if _, err := run("revoke", "claude"); err == nil {
		t.Error("revocar dos veces no falla")
	}
	// El nombre sigue siendo del revocado, autor de lo que hizo: el nuevo
	// necesita otro.
	if _, err := run("create", "claude"); err == nil || !strings.Contains(err.Error(), "already taken") {
		t.Errorf("tras revocar, el nombre no debería quedar libre: %v", err)
	}
	if _, err := run("create", "claude-2"); err != nil {
		t.Errorf("con otro nombre: %v", err)
	}
	if _, err := run("borrar"); err == nil {
		t.Error("orden desconocida sin error")
	}
}

func TestLabelsCommand(t *testing.T) {
	db := storetest.NewDB(t)
	ctx := context.Background()
	p := db.AddProject(t, "backend")
	stored := func() []string {
		var ids []string
		if err := db.Pool().QueryRow(ctx, `SELECT linear_label_ids FROM projects WHERE id = $1`, p.ID).Scan(&ids); err != nil {
			t.Fatal(err)
		}
		return ids
	}
	run := func(args ...string) (string, error) {
		var out bytes.Buffer
		err := labelsCommand(ctx, db.Store, args, &out)
		return out.String(), err
	}

	if ids := stored(); len(ids) != 0 {
		t.Fatalf("etiquetas por defecto = %v", ids)
	}
	if out, err := run("backend"); err != nil || !strings.Contains(out, "have no labels of their own") {
		t.Fatalf("enseñar sin etiquetas: %q, %v", out, err)
	}

	if out, err := run("backend", "label-equipo, label-prioridad,label-equipo"); err != nil || !strings.Contains(out, "label-equipo, label-prioridad") {
		t.Fatalf("sustituir: %q, %v", out, err)
	}
	if ids := stored(); !slices.Equal(ids, []string{"label-equipo", "label-prioridad"}) {
		t.Fatalf("guardadas = %v", ids)
	}
	if out, err := run("backend"); err != nil || out != "label-equipo\nlabel-prioridad\n" {
		t.Fatalf("enseñar: %q, %v", out, err)
	}
	if _, err := run("backend", "label-otra"); err != nil || !slices.Equal(stored(), []string{"label-otra"}) {
		t.Fatalf("sustituir otra vez: %v, %v", err, stored())
	}

	for _, bad := range []string{"", ",", "label-a,", "label-a,,label-b", " ", "--clean", "label a"} {
		if _, err := run("backend", bad); err == nil {
			t.Errorf("%q sin error", bad)
		}
		if ids := stored(); !slices.Equal(ids, []string{"label-otra"}) {
			t.Fatalf("tras %q, guardadas = %v", bad, ids)
		}
	}

	for _, args := range [][]string{{"nadie"}, {"nadie", "label-a"}, {"nadie", "--clear"}} {
		if _, err := run(args...); err == nil || !strings.Contains(err.Error(), `there is no project named "nadie"`) {
			t.Errorf("%v: err = %v", args, err)
		}
	}

	if out, err := run("backend", "--clear"); err != nil || !strings.Contains(out, "no longer have") {
		t.Fatalf("quitar: %q, %v", out, err)
	}
	if ids := stored(); ids == nil || len(ids) != 0 {
		t.Fatalf("tras quitar = %#v", ids)
	}

	db.AddProject(t, "backend")
	if _, err := run("backend", "label-a"); err == nil || len(stored()) != 0 {
		t.Errorf("con dos proyectos del mismo nombre: %v", err)
	}
}

func TestFiltersCommand(t *testing.T) {
	db := storetest.NewDB(t)
	ctx := context.Background()
	p := db.AddProject(t, "web")
	run := func(args ...string) (string, error) {
		var out bytes.Buffer
		err := filtersCommand(ctx, db.Store, args, &out)
		return out.String(), err
	}

	out, err := run("web")
	if err != nil || !strings.Contains(out, "events_per_issue_per_hour  100 (default)") ||
		!strings.Contains(out, "rate_limit_per_minute      RATE_LIMIT_PER_MINUTE") || !strings.Contains(out, "sample_rate                1") {
		t.Fatalf("por defecto: %q, %v", out, err)
	}
	for _, args := range [][]string{
		{"web", "set", "messages", "^ResizeObserver loop", `Script error\.?`},
		{"web", "set", "exception_types", "KeyError"},
		{"web", "set", "releases", "*-beta.*"},
		{"web", "set", "environments", "development", "staging"},
		{"web", "set", "browser_extensions", "on"},
		{"web", "set", "web_crawlers", "on"},
		{"web", "set", "localhost", "on"},
		{"web", "set", "events_per_issue_per_hour", "25"},
		{"web", "set", "sample_rate", "0.1"},
		{"web", "set", "rate_limit_per_minute", "500"},
		{"web", "set", "environments"},
		{"web", "set", "localhost", "off"},
	} {
		if _, err := run(args...); err != nil {
			t.Fatalf("%v: %v", args, err)
		}
	}
	f, err := db.Filters(ctx, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(f.Messages, []string{"^ResizeObserver loop", `Script error\.?`}) || !slices.Equal(f.ExceptionTypes, []string{"KeyError"}) ||
		!slices.Equal(f.Releases, []string{"*-beta.*"}) || len(f.Environments) != 0 || !f.BrowserExtensions || !f.WebCrawlers || f.Localhost ||
		f.PerIssuePerHour() != 25 || f.SampleRate != 0.1 || *f.RateLimitPerMinute != 500 {
		t.Fatalf("guardado = %+v", f)
	}
	out, err = run("web", "set", "rate_limit_per_minute", "default")
	if err != nil || !strings.Contains(out, "RATE_LIMIT_PER_MINUTE") || !strings.Contains(out, "events_per_issue_per_hour  25\n") {
		t.Errorf("volver al límite por defecto: %q, %v", out, err)
	}

	for _, args := range [][]string{
		{"web", "set", "otra", "x"},
		{"web", "set", "localhost", "sí"},
		{"web", "set", "localhost", "on", "off"},
		{"web", "set", "sample_rate", "2"},
		{"web", "set", "sample_rate", "mitad"},
		{"web", "set", "events_per_issue_per_hour", "0"},
		{"web", "set", "messages", "(roto"},
		{"nadie"},
	} {
		if _, err := run(args...); err == nil {
			t.Errorf("%v sin error", args)
		}
	}
	if again, _ := db.Filters(ctx, p.ID); again.SampleRate != 0.1 || again.PerIssuePerHour() != 25 {
		t.Errorf("un cambio no válido ha tocado lo guardado: %+v", again)
	}
}

func TestDroppedCommand(t *testing.T) {
	db := storetest.NewDB(t)
	ctx := context.Background()
	p := db.AddProject(t, "web")
	if err := db.AddDropped(ctx, []store.Dropped{
		{ProjectID: p.ID, Reason: store.DropWebCrawler, Day: time.Now(), Count: 12},
		{ProjectID: p.ID, Reason: store.DropSampled, Day: time.Now().AddDate(0, 0, -5), Count: 3},
	}); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := droppedCommand(ctx, db.Store, []string{"web"}, &out); err != nil {
		t.Fatal(err)
	}
	if s := out.String(); !strings.Contains(s, "web_crawler        12\n") || !strings.Contains(s, "sampled            3\n") || !strings.Contains(s, "total              15\n") {
		t.Errorf("salida = %q", s)
	}
	out.Reset()
	if err := droppedCommand(ctx, db.Store, []string{"web", "1"}, &out); err != nil || !strings.Contains(out.String(), "total              12\n") {
		t.Errorf("un día: %q, %v", out.String(), err)
	}
	if err := droppedCommand(ctx, db.Store, []string{"web", "x"}, &out); err == nil {
		t.Error("días no numéricos sin error")
	}
}

func TestReleasesCommand(t *testing.T) {
	db := storetest.NewDB(t)
	ctx := context.Background()
	p := db.AddProject(t, "web")
	run := func(args ...string) (string, error) {
		var out bytes.Buffer
		err := releasesCommand(ctx, db.Store, args, &out)
		return out.String(), err
	}

	out, err := run("new", "web", "web@1.0.0")
	if err != nil || !strings.Contains(out, "created") {
		t.Fatalf("new = %q, %v", out, err)
	}
	out, err = run("new", "web", "web@1.0.0", "--env", "production")
	if err != nil || !strings.Contains(out, "already existed") || !strings.Contains(out, "deployed to production") {
		t.Fatalf("new --env = %q, %v", out, err)
	}
	if _, err := run("new", "web", "web@1.1.0", "--env=staging"); err != nil {
		t.Fatal(err)
	}
	r, err := db.Release(ctx, p.ID, "web@1.0.0", "")
	if err != nil || len(r.Deploys) != 1 || r.Deploys[0].Environment != "production" {
		t.Errorf("web@1.0.0 = %+v, %v", r, err)
	}
	r, err = db.Release(ctx, p.ID, "web@1.1.0", "")
	if err != nil || len(r.Deploys) != 1 || r.Deploys[0].Environment != "staging" {
		t.Errorf("web@1.1.0 = %+v, %v", r, err)
	}
	for _, bad := range [][]string{{"new", "web"}, {"new", "otro", "v1"}, {"list"}, {"new", "web", "v1", "--env"}, {"new", "web", " "}} {
		if _, err := run(bad...); err == nil {
			t.Errorf("%v sin error", bad)
		}
	}
}

func TestPeopleCommand(t *testing.T) {
	db := storetest.NewDB(t)
	ctx := context.Background()
	at := time.Date(2026, 11, 23, 10, 30, 0, 0, time.UTC)
	run := func(args ...string) (string, error) {
		var out bytes.Buffer
		err := peopleCommand(ctx, db.Store, args, &out, func() time.Time { return at })
		return out.String(), err
	}
	if _, err := db.SaveIdentity(ctx, store.Person{Login: "ana", Name: "Ana", Provider: store.LoginGitHub, Subject: "101"}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Pool().Exec(ctx, `INSERT INTO people (login, name, provider, subject) VALUES ('luis', 'Luis', 'github', 'login:luis')`); err != nil {
		t.Fatal(err)
	}

	out, err := run("revoke", "Ana")
	if err != nil || !strings.Contains(out, `"ana"`) {
		t.Fatalf("revoke = %q, %v", out, err)
	}
	since, err := db.SessionsValidSince(ctx, "ana")
	if err != nil || !since.Equal(at) {
		t.Errorf("válidas desde = %v, %v", since, err)
	}
	if _, err := run("revoke", "nadie"); err == nil || !strings.Contains(err.Error(), "nadie") {
		t.Errorf("revocar a quien no está = %v", err)
	}

	out, err = run("list")
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != 3 || !strings.Contains(lines[1], "101") || !strings.Contains(lines[1], "2026-11-23 10:30 UTC") ||
		!strings.Contains(lines[2], "pending") || !strings.HasSuffix(strings.TrimSpace(lines[2]), "-") {
		t.Errorf("list =\n%s", out)
	}
	if _, err := run("borrar", "ana"); err == nil {
		t.Error("una orden desconocida no falla")
	}
}

func TestTokensCreateOptions(t *testing.T) {
	db := storetest.NewDB(t)
	ctx := context.Background()
	web := db.AddProject(t, "web")
	if _, err := db.SaveIdentity(ctx, store.Person{Login: "ana", Provider: store.LoginGitHub, Subject: "101"}); err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) (string, error) {
		var out bytes.Buffer
		err := tokensCommand(ctx, db.Store, args, &out)
		return out.String(), err
	}
	out, err := run("create", "agente", "--scope", "write", "--project", "web", "--expires", "90", "--owner=ana")
	if err != nil {
		t.Fatal(err)
	}
	secret, _, _ := strings.Cut(out, "\n")
	tok, err := db.Authenticate(ctx, secret)
	if err != nil {
		t.Fatal(err)
	}
	if tok.Scope != store.ScopeWrite || !slices.Equal(tok.Projects, []int64{web.ID}) || tok.CreatedBy == nil || *tok.CreatedBy != "ana" ||
		tok.ExpiresAt == nil || time.Until(*tok.ExpiresAt) < 89*24*time.Hour {
		t.Errorf("token = %+v", tok)
	}
	// Sin opciones: solo leer, todos los proyectos, sin caducidad.
	out, err = run("create", "lector")
	if err != nil {
		t.Fatal(err)
	}
	secret, _, _ = strings.Cut(out, "\n")
	if tok, err := db.Authenticate(ctx, secret); err != nil || tok.Scope != store.ScopeRead || tok.Projects != nil || tok.ExpiresAt != nil {
		t.Errorf("token por defecto = %+v, %v", tok, err)
	}
	for _, args := range [][]string{
		{"create", "x", "--scope", "owner"},
		{"create", "x", "--project", "nadie"},
		{"create", "x", "--expires", "ayer"},
		{"create", "x", "--expires", "0"},
		{"create", "x", "--owner", "nadie"},
		{"create", "x", "--scope"},
		{"create", "x", "--color", "rojo"},
		// Como una persona o como otro token: asignar los confundiría.
		{"create", "ana"},
		{"create", "Lector"},
	} {
		if _, err := run(args...); err == nil {
			t.Errorf("%v no falla", args)
		}
	}
	out, err = run("list")
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != 3 || !strings.Contains(lines[0], "SCOPE") || !strings.Contains(lines[1], "write") || !strings.Contains(lines[1], " web ") ||
		!strings.Contains(lines[1], " ana ") || !strings.Contains(lines[2], "read") || !strings.Contains(lines[2], " all ") {
		t.Errorf("list =\n%s", out)
	}
	// Con fecha, deja de valer ese día a las 00:00 UTC, como en el panel.
	out, err = run("create", "con-fecha", "--expires", "2027-06-30")
	if err != nil {
		t.Fatal(err)
	}
	secret, _, _ = strings.Cut(out, "\n")
	want := time.Date(2027, 6, 30, 0, 0, 0, 0, time.UTC)
	if tok, err := db.Authenticate(ctx, secret); err != nil || tok.ExpiresAt == nil || !tok.ExpiresAt.Equal(want) {
		t.Errorf("token con fecha = %+v, %v", tok, err)
	}
}

func TestPeopleRoleCommand(t *testing.T) {
	db := storetest.NewDB(t)
	ctx := context.Background()
	run := func(args ...string) (string, error) {
		var out bytes.Buffer
		err := peopleCommand(ctx, db.Store, args, &out, time.Now)
		return out.String(), err
	}
	for _, p := range []store.Person{{Login: "ana", Subject: "101"}, {Login: "luis", Subject: "102"}} {
		if _, err := db.SaveIdentity(ctx, p); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := run("role", "ana", "member"); err == nil || !strings.Contains(err.Error(), "last admin") {
		t.Errorf("quitar a la última administradora = %v", err)
	}
	if out, err := run("role", "Luis", "admin"); err != nil || !strings.Contains(out, `"luis" is now admin`) {
		t.Errorf("role = %q, %v", out, err)
	}
	if _, err := run("role", "ana", "member"); err != nil {
		t.Errorf("con otro admin = %v", err)
	}
	if _, err := run("role", "luis", "jefe"); err == nil {
		t.Error("un rol desconocido no falla")
	}
	out, err := run("list")
	if err != nil || !strings.Contains(out, "ROLE") || !strings.Contains(out, "member") || !strings.Contains(out, "admin") {
		t.Errorf("list =\n%s", out)
	}

	_, secret, err := db.NewToken(ctx, store.TokenInput{Name: "de-luis", Scope: store.ScopeWrite, CreatedBy: "luis"})
	if err != nil {
		t.Fatal(err)
	}
	if out, err := run("revoke", "luis"); err != nil || !strings.Contains(out, "API tokens revoked: 1") {
		t.Errorf("revoke = %q, %v", out, err)
	}
	if _, err := db.Authenticate(ctx, secret); err == nil {
		t.Error("el token de luis sigue valiendo")
	}
}
