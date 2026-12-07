package store

import (
	"context"
	"strings"
	"testing"
	"time"
)

// Un issue importado no se queda la huella de la versión actual si la
// ingesta ya tiene un issue con la de una versión anterior: los eventos
// nuevos seguirían yendo a ese, que es el que encuentra la ingesta.
func TestImportIssueLooksUpPreviousFingerprints(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	p, err := s.CreateProject(ctx, "web", randomHex(t, 16))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	var v1 int64
	if err := s.Pool().QueryRow(ctx, `
		INSERT INTO issues (project_id, fingerprint, title, first_seen, last_seen, event_count)
		VALUES ($1, 'huella-v1', 'de la ingesta', $2, $2, 1) RETURNING id`, p.ID, now).Scan(&v1); err != nil {
		t.Fatal(err)
	}
	o := Origin{Source: "sentry", Server: "https://sentry.example.com", Org: "o"}
	imported := func(id, fp string, previous ...string) ImportedIssue {
		return ImportedIssue{ExternalID: id, Fingerprint: fp, GroupingVersion: 2, PreviousFingerprints: previous,
			Title: "importado " + id, Level: "error", Status: "open", Count: 1, FirstSeen: now, LastSeen: now}
	}
	fingerprint := func(id int64) (fp string, version int) {
		if err := s.Pool().QueryRow(ctx, `SELECT fingerprint, grouping_version FROM issues WHERE id = $1`, id).Scan(&fp, &version); err != nil {
			t.Fatal(err)
		}
		return
	}

	res, err := s.ImportIssue(ctx, o, p.ID, imported("1", "huella-v2", "huella-v1"), false)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("con un issue v1 de la ingesta: grouped %v, %q", res.Grouped, res.NotGrouped)
	if res.Grouped || !strings.Contains(res.NotGrouped, "already belongs") {
		t.Errorf("grouped %v, %q; quiero sin agrupar", res.Grouped, res.NotGrouped)
	}
	if fp, _ := fingerprint(res.ID); fp == "huella-v2" || fp == "huella-v1" {
		t.Errorf("el importado se ha quedado la huella %s", fp)
	}

	// Sin issue con ninguna de sus huellas, se queda la actual y su versión.
	res, err = s.ImportIssue(ctx, o, p.ID, imported("2", "otra-v2", "otra-v1"), false)
	if err != nil {
		t.Fatal(err)
	}
	if fp, v := fingerprint(res.ID); !res.Grouped || fp != "otra-v2" || v != 2 {
		t.Errorf("grouped %v, huella %s, versión %d; quiero otra-v2 y 2", res.Grouped, fp, v)
	}
	// Reimportarlo sigue agrupado con su propio issue.
	res, err = s.ImportIssue(ctx, o, p.ID, imported("2", "otra-v2", "otra-v1"), false)
	if err != nil || !res.Grouped {
		t.Errorf("al reimportar: grouped %v, %q, %v", res.Grouped, res.NotGrouped, err)
	}
}
