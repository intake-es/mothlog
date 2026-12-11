package main

import (
	"bytes"
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/intake-es/mothlog/internal/store"
	"github.com/intake-es/mothlog/internal/store/storetest"
)

func TestIssuesCommand(t *testing.T) {
	db := storetest.NewDB(t)
	ctx := context.Background()
	run := func(args ...string) (string, error) {
		var out bytes.Buffer
		err := issuesCommand(ctx, db.Store, args, &out)
		return out.String(), err
	}
	p := db.AddProject(t, "backend")
	a := db.AddIssue(t, storetest.Issue{ProjectID: p.ID, Title: "KeyError: 'id'", Count: 1})
	b := db.AddIssue(t, storetest.Issue{ProjectID: p.ID, Title: "worker: job failed", Count: 1})
	for _, id := range []int64{a, b} {
		ev := storetest.Fixture(t, "api-excepcion-1")
		ev.Contexts = json.RawMessage(`{"trace":{"trace_id":"4bf92f3577b34da6a3ce929d0e0e4736","span_id":"00f067aa0ba902b7","op":"http.server"}}`)
		db.AddEvent(t, p.ID, id, ev, time.Now().Add(-time.Hour))
	}
	sa, sb := strconv.FormatInt(a, 10), strconv.FormatInt(b, 10)

	out, err := run("related", sa)
	if err != nil || !strings.Contains(out, "worker: job failed") || !strings.Contains(out, "TOGETHER") {
		t.Fatalf("related = %q, %v", out, err)
	}
	out, err = run("merge", sa, sb)
	if err != nil || !strings.Contains(out, "merged 1 issue into issue "+sa) || !strings.Contains(out, "2 events") {
		t.Fatalf("merge = %q, %v", out, err)
	}
	out, err = run("related", sa)
	if err != nil || !strings.Contains(out, "no issues seen") || !strings.Contains(out, "MERGED FINGERPRINT") {
		t.Fatalf("related tras fusionar = %q, %v", out, err)
	}
	fps, err := db.MergedFingerprints(ctx, a)
	if err != nil || len(fps) != 1 {
		t.Fatal(fps, err)
	}
	h, err := db.History(ctx, a, nil)
	if err != nil || len(h) == 0 || h[len(h)-1].Source != store.SourceCLI || h[len(h)-1].Type != "merge" {
		t.Errorf("historial = %+v, %v", h, err)
	}
	out, err = run("unmerge", sa, fps[0].Fingerprint)
	if err != nil || !strings.Contains(out, "split off into issue "+sb) {
		t.Fatalf("unmerge = %q, %v", out, err)
	}
	for _, args := range [][]string{{"merge", sa}, {"merge", sa, "x"}, {"related"}, {"unmerge", sa}, {"borrar"}} {
		if _, err := run(args...); err == nil {
			t.Errorf("%v sin error", args)
		}
	}
	if _, err := run("related", "999999"); err == nil || err.Error() != "no such issue" {
		t.Errorf("related de uno que no existe: %v", err)
	}
}
