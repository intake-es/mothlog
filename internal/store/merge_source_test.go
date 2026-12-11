package store

import (
	"context"
	"io"
	"log/slog"
	"path/filepath"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"

	"github.com/intake-es/mothlog/internal/db"
	"github.com/intake-es/mothlog/migrations"
	sqlitemigrations "github.com/intake-es/mothlog/migrations/sqlite"
)

// statusChangeWith dice si cabe un cambio de estado con ese origen.
func statusChangeWith(ctx context.Context, q db.Querier, issue int64, source string) error {
	_, err := q.Exec(ctx, `INSERT INTO issue_status_changes (issue_id, source, from_status, to_status) VALUES ($1, $2, 'resolved', 'open')`,
		issue, source)
	return err
}

// checkMergeSource sube la 00030 sobre un cambio de estado de antes y mira
// que el origen merge cabe, que el de antes sigue igual y que al bajarla deja
// de caber.
func checkMergeSource(t *testing.T, ctx context.Context, q db.Querier, p *goose.Provider) {
	t.Helper()
	if _, err := p.UpTo(ctx, 29); err != nil {
		t.Fatal(err)
	}
	var project, issue int64
	if err := q.QueryRow(ctx, `INSERT INTO projects (name, public_key) VALUES ('web', 'clave-web') RETURNING id`).Scan(&project); err != nil {
		t.Fatal(err)
	}
	if err := q.QueryRow(ctx, `INSERT INTO issues (project_id, fingerprint, title, first_seen, last_seen, event_count)
		VALUES ($1, 'fp', 'TypeError', now(), now(), 1) RETURNING id`, project).Scan(&issue); err != nil {
		t.Fatal(err)
	}
	if _, err := q.Exec(ctx, `INSERT INTO issue_status_changes (issue_id, author, author_kind, author_via, source, from_status, to_status, release)
		VALUES ($1, 'ana', 'user', 'Editor', 'mcp', 'open', 'resolved', 'web@1.0.0')`, issue); err != nil {
		t.Fatal(err)
	}
	if err := statusChangeWith(ctx, q, issue, SourceMerge); err == nil {
		t.Fatal("antes de la 00030 ya cabe el origen merge")
	}
	if _, err := p.UpTo(ctx, 30); err != nil {
		t.Fatal(err)
	}
	for _, src := range []string{SourceMerge, SourceImport, SourceIngest} {
		if err := statusChangeWith(ctx, q, issue, src); err != nil {
			t.Errorf("con la 00030, el origen %s: %v", src, err)
		}
	}
	if err := statusChangeWith(ctx, q, issue, "otro"); err == nil {
		t.Error("con la 00030 cabe cualquier origen")
	}
	var old string
	if err := q.QueryRow(ctx, `SELECT author || '/' || author_kind || '/' || author_via || '/' || source || '/' || from_status || '/' || to_status || '/' || release
		FROM issue_status_changes WHERE issue_id = $1 ORDER BY id LIMIT 1`, issue).Scan(&old); err != nil || old != "ana/user/Editor/mcp/open/resolved/web@1.0.0" {
		t.Errorf("el cambio de antes: %q, %v", old, err)
	}
	if _, err := p.DownTo(ctx, 29); err != nil {
		t.Fatalf("bajar la 00030: %v", err)
	}
	if err := statusChangeWith(ctx, q, issue, SourceMerge); err == nil {
		t.Error("sin la 00030 sigue cabiendo el origen merge")
	}
	if err := statusChangeWith(ctx, q, issue, SourceImport); err != nil {
		t.Errorf("sin la 00030, el origen import: %v", err)
	}
	var n int
	if err := q.QueryRow(ctx, `SELECT count(*) FROM issue_status_changes WHERE issue_id = $1`, issue).Scan(&n); err != nil || n != 4 {
		t.Errorf("cambios tras bajar: %d, %v; quiero el de antes, import, ingest y el último import", n, err)
	}
	if _, err := p.Up(ctx); err != nil {
		t.Fatalf("volver a subir: %v", err)
	}
}

func TestMigrationMergeSourcePostgres(t *testing.T) {
	ctx := context.Background()
	u := testSchemaURL(t, migrationsOnlyPostgres)
	pool, err := pgxpool.New(ctx, u)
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
	q := db.NewPostgres(pool)
	checkMergeSource(t, ctx, q, p)
	// La bajada de la 00021 sigue quitando el origen import.
	if _, err := q.Exec(ctx, `DELETE FROM issue_status_changes WHERE source IN ('merge', 'import')`); err != nil {
		t.Fatal(err)
	}
	if _, err := p.DownTo(ctx, 20); err != nil {
		t.Fatalf("bajar hasta la 00020: %v", err)
	}
	var issue int64
	if err := pool.QueryRow(ctx, `SELECT id FROM issues LIMIT 1`).Scan(&issue); err != nil {
		t.Fatal(err)
	}
	if err := statusChangeWith(ctx, q, issue, SourceImport); err == nil {
		t.Error("sin la 00021 sigue cabiendo el origen import")
	}
	if err := statusChangeWith(ctx, q, issue, SourceIngest); err != nil {
		t.Errorf("sin la 00021, el origen ingest: %v", err)
	}
}

func TestMigrationMergeSourceSQLite(t *testing.T) {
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
	checkMergeSource(t, ctx, lite, p)
}
