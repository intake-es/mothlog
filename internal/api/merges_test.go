package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/intake-es/mothlog/internal/event"
	"github.com/intake-es/mothlog/internal/store"
	"github.com/intake-es/mothlog/internal/store/storetest"
)

func tracedFixture(t *testing.T, trace, span string) event.Event {
	ev := storetest.Fixture(t, "api-excepcion-1")
	ev.Contexts = json.RawMessage(`{"trace":{"trace_id":"` + trace + `","span_id":"` + span + `","op":"http.server"}}`)
	return ev
}

func TestRelatedMergeAndUnmergeAPI(t *testing.T) {
	e := setupWithSession(t)
	ctx := context.Background()
	p := e.db.AddProject(t, "backend")
	now := time.Now().Add(-time.Hour)
	const trace = "4bf92f3577b34da6a3ce929d0e0e4736"
	exc := e.db.AddIssue(t, storetest.Issue{ProjectID: p.ID, Title: "ZeroDivisionError: division by zero", Count: 1})
	worker := e.db.AddIssue(t, storetest.Issue{ProjectID: p.ID, Title: "worker: job failed", Count: 1})
	other := e.db.AddIssue(t, storetest.Issue{ProjectID: p.ID, Title: "worker: unrelated", Count: 1})
	e.db.AddEvent(t, p.ID, exc, tracedFixture(t, trace, "00f067aa0ba902b7"), now)
	e.db.AddEvent(t, p.ID, worker, tracedFixture(t, trace, "00f067aa0ba902b7"), now.Add(time.Minute))
	e.db.AddEvent(t, p.ID, other, tracedFixture(t, trace, "b7ad6b7169203331"), now.Add(2*time.Minute))
	if _, err := store.SaveLink(ctx, e.db.Pool(), store.IssueLink{IssueID: worker, Provider: store.ProviderGitHub, Kind: store.LinkIssue,
		ExternalID: "example/app#7", Identifier: "example/app#7", URL: "https://github.example.com/example/app/issues/7", State: store.LinkOpen}, false); err != nil {
		t.Fatal(err)
	}
	base := "/api/0/issues/" + itoa(exc)

	var rel store.RelatedIssues
	e.get(t, base+"/related/", &rel)
	if len(rel.Data) != 1 || rel.Data[0].ID != worker || rel.Data[0].Together != 1 || rel.Data[0].LastTogether.IsZero() {
		t.Fatalf("related = %+v", rel)
	}
	if code, _ := e.do(t, http.MethodGet, "/api/0/issues/999999/related/", ""); code != http.StatusNotFound {
		t.Errorf("related de uno que no existe: %d", code)
	}
	if !strings.Contains(e.text(t, base+"/context.md"), "## Seen together with\n") {
		t.Error("el context.md no dice con qué issues sale")
	}

	// Fusiona una persona desde la interfaz.
	code, b := e.asUser(t, "ana", http.MethodPost, base+"/merge/", `{"issues": [`+itoa(worker)+`]}`)
	if code != http.StatusOK {
		t.Fatalf("merge = %d: %s", code, b)
	}
	var merged store.Issue
	if err := json.Unmarshal(b, &merged); err != nil || merged.ID != exc || merged.Count != 2 {
		t.Fatalf("merge devuelve %s", b)
	}
	// El id del absorbido lleva al que queda: sus enlaces de antes siguen valiendo.
	code, b = e.do(t, http.MethodGet, "/api/0/issues/"+itoa(worker)+"/", "")
	var followed store.IssueDetail
	if code != http.StatusOK || json.Unmarshal(b, &followed) != nil || followed.ID != exc {
		t.Errorf("el id del absorbido da %d: %s; quiero el %d", code, b, exc)
	}
	if !strings.Contains(e.text(t, "/api/0/issues/"+itoa(worker)+"/context.md"), "merged issue "+itoa(worker)+" into this one") {
		t.Error("el context.md del id absorbido no es el del que queda")
	}
	// También por el MCP: get_issue con el id del absorbido da el que queda.
	if out, isErr := call(t, connect(t, e.srv.URL, e.token), "get_issue", map[string]any{"issue_id": worker}); isErr ||
		!strings.Contains(out, `"id": `+itoa(exc)+`,`) {
		t.Errorf("get_issue del absorbido: %.200s", out)
	}
	// El enlace a GitHub del absorbido sigue visible en el que queda.
	var d store.IssueDetail
	e.get(t, base+"/", &d)
	if len(d.Links) != 1 || d.Links[0].ExternalID != "example/app#7" {
		t.Errorf("enlaces del que queda: %+v", d.Links)
	}
	var hist struct{ Data []store.HistoryEntry }
	e.get(t, base+"/history/", &hist)
	last := hist.Data[len(hist.Data)-1]
	if last.Type != "merge" || last.Author == nil || last.Author.Name != "ana" || last.Author.Kind != store.ActorUser ||
		last.Source != store.SourceUI || last.OtherIssueID != worker {
		t.Errorf("historial: %+v", last)
	}
	var fps struct{ Data []store.MergedFingerprint }
	e.get(t, base+"/fingerprints/", &fps)
	if len(fps.Data) != 1 || fps.Data[0].OriginIssueID != worker || fps.Data[0].Title != "worker: job failed" {
		t.Fatalf("huellas: %+v", fps)
	}
	doc := e.text(t, base+"/context.md")
	wantAll(t, "context.md", doc, "## Merged into this issue\n", "was issue "+itoa(worker), "merged issue "+itoa(worker)+" into this one",
		"ana from the UI", "GitHub issue example/app#7")

	// Separa un agente con su token.
	code, b = e.do(t, http.MethodPost, base+"/unmerge/", `{"fingerprint": "`+fps.Data[0].Fingerprint+`"}`)
	if code != http.StatusOK {
		t.Fatalf("unmerge = %d: %s", code, b)
	}
	var split store.Issue
	if err := json.Unmarshal(b, &split); err != nil || split.ID != worker || split.Count != 1 {
		t.Fatalf("unmerge devuelve %s", b)
	}
	e.get(t, "/api/0/issues/"+itoa(worker)+"/history/", &hist)
	last = hist.Data[len(hist.Data)-1]
	if last.Type != "unmerge" || last.Author == nil || last.Author.Name != "agente" || last.Author.Kind != store.ActorToken || last.Source != store.SourceAPI {
		t.Errorf("historial del separado: %+v", last)
	}
	e.get(t, base+"/related/", &rel)
	if len(rel.Data) != 1 || rel.Data[0].ID != worker {
		t.Errorf("related tras separar = %+v", rel)
	}

	for _, c := range []struct{ path, body string }{
		{base + "/merge/", `{"issues": []}`},
		{base + "/merge/", `{"issues": [` + itoa(exc) + `]}`},
		{base + "/merge/", `nope`},
		{base + "/unmerge/", `{"fingerprint": "abc"}`},
		{base + "/unmerge/", `{}`},
	} {
		if code, b := e.do(t, http.MethodPost, c.path, c.body); code != http.StatusBadRequest {
			t.Errorf("POST %s %s = %d: %s", c.path, c.body, code, b)
		}
	}
	if code, _ := e.do(t, http.MethodPost, base+"/merge/", `{"issues": [999999]}`); code != http.StatusNotFound {
		t.Errorf("fusionar uno que no existe: %d", code)
	}
}
