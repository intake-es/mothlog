package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/intake-es/mothlog/internal/api"
	"github.com/intake-es/mothlog/internal/store"
	"github.com/intake-es/mothlog/internal/store/storetest"
)

// mergedFingerprint fusiona src en into como ana y da la huella que se
// fusionó, para separarla después.
func (e *permEnv) mergedFingerprint(t *testing.T, into, src int64) string {
	t.Helper()
	if code, b := e.as(t, "ana", http.MethodPost, "/api/0/issues/"+itoa(into)+"/merge", `{"issues": [`+itoa(src)+`]}`); code != http.StatusOK {
		t.Fatalf("fusionar como administradora = %d %s", code, b)
	}
	return e.fingerprintOf(t, into)
}

func (e *permEnv) fingerprintOf(t *testing.T, issue int64) string {
	t.Helper()
	fps, err := e.db.MergedFingerprints(context.Background(), issue)
	if err != nil || len(fps) == 0 {
		t.Fatalf("huellas de %d = %+v, %v", issue, fps, err)
	}
	return fps[0].Fingerprint
}

// Fusionar y separar son escrituras: las rutas piden write, como comentar o
// cambiar el estado, y ver los relacionados y las huellas, leer.
func TestMergeRoutesScope(t *testing.T) {
	e := setupPerm(t)
	routes, err := api.Routes(e.db.Store, e.opts)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"GET /api/0/issues/{id}/related/{$}":      store.ScopeRead,
		"GET /api/0/issues/{id}/fingerprints/{$}": store.ScopeRead,
		"POST /api/0/issues/{id}/merge":           store.ScopeWrite,
		"POST /api/0/issues/{id}/merge/{$}":       store.ScopeWrite,
		"POST /api/0/issues/{id}/unmerge":         store.ScopeWrite,
		"POST /api/0/issues/{id}/unmerge/{$}":     store.ScopeWrite,
	}
	for _, r := range routes {
		if need, ok := want[r.Pattern]; ok {
			if r.Scope != need {
				t.Errorf("%s pide %s, quiero %s", r.Pattern, r.Scope, need)
			}
			delete(want, r.Pattern)
		}
	}
	for p := range want {
		t.Errorf("%s no está registrada", p)
	}
}

// Un miembro fusiona y separa, y queda en el historial con su nombre.
func TestMemberMergesAndUnmerges(t *testing.T) {
	e := setupPerm(t)
	other := e.db.AddIssue(t, storetest.Issue{ProjectID: e.web.ID, Title: "TypeError: x is undefined", Count: 1})
	issue := "/api/0/issues/" + itoa(e.webIssue)
	if code, b := e.as(t, "luis", http.MethodGet, issue+"/related/", ""); code != http.StatusOK {
		t.Errorf("relacionados = %d %s", code, b)
	}
	if code, b := e.as(t, "luis", http.MethodPost, issue+"/merge", `{"issues": [`+itoa(other)+`]}`); code != http.StatusOK {
		t.Fatalf("fusionar = %d %s", code, b)
	}
	fp := e.fingerprintOf(t, e.webIssue)
	code, b := e.as(t, "luis", http.MethodPost, issue+"/unmerge", `{"fingerprint": "`+fp+`"}`)
	if code != http.StatusOK {
		t.Fatalf("separar = %d %s", code, b)
	}
	_, b = e.as(t, "luis", http.MethodGet, issue+"/history/", "")
	var h struct {
		Data []struct {
			Type   string `json:"type"`
			Author *struct {
				Name string `json:"name"`
			} `json:"author"`
		} `json:"data"`
	}
	if err := json.Unmarshal(b, &h); err != nil {
		t.Fatalf("historial %s: %v", b, err)
	}
	var by []string
	for _, c := range h.Data {
		if (c.Type == "merge" || c.Type == "unmerge") && c.Author != nil {
			by = append(by, c.Type+":"+c.Author.Name)
		}
	}
	if !slices.Contains(by, "merge:luis") || !slices.Contains(by, "unmerge:luis") {
		t.Errorf("historial = %s", b)
	}
}

// Un token read ve los relacionados, pero no fusiona ni separa.
func TestReadTokenCantMerge(t *testing.T) {
	e := setupPerm(t)
	other := e.db.AddIssue(t, storetest.Issue{ProjectID: e.web.ID, Title: "TypeError: x is undefined", Count: 1})
	third := e.db.AddIssue(t, storetest.Issue{ProjectID: e.web.ID, Title: "TypeError: y is undefined", Count: 1})
	fp := e.mergedFingerprint(t, e.webIssue, third)
	tok := e.token(t, store.TokenInput{Scope: store.ScopeRead})
	issue := "/api/0/issues/" + itoa(e.webIssue)
	for _, p := range []string{issue + "/related/", issue + "/fingerprints/"} {
		if code, b := e.as(t, tok, http.MethodGet, p, ""); code != http.StatusOK {
			t.Errorf("GET %s = %d %s", p, code, b)
		}
	}
	for _, tc := range []struct{ path, body string }{
		{issue + "/merge", `{"issues": [` + itoa(other) + `]}`},
		{issue + "/merge/", `{"issues": [` + itoa(other) + `]}`},
		{issue + "/unmerge", `{"fingerprint": "` + fp + `"}`},
		{issue + "/unmerge/", `{"fingerprint": "` + fp + `"}`},
	} {
		code, b := e.as(t, tok, http.MethodPost, tc.path, tc.body)
		if code != http.StatusForbidden || !strings.Contains(string(b), "needs the write scope") {
			t.Errorf("POST %s = %d %s", tc.path, code, b)
		}
	}
	if _, err := e.db.Issue(context.Background(), other); err != nil {
		t.Errorf("el issue sin fusionar ha desaparecido: %v", err)
	}
	if got := e.fingerprintOf(t, e.webIssue); got != fp {
		t.Errorf("la huella fusionada ha cambiado: %s", got)
	}
}

// Un token limitado a un proyecto no fusiona, ni separa, ni ve los
// relacionados de issues de otro: para él no existen.
func TestTokenProjectsMerges(t *testing.T) {
	e := setupPerm(t)
	ctx := context.Background()
	webOther := e.db.AddIssue(t, storetest.Issue{ProjectID: e.web.ID, Title: "TypeError: x is undefined", Count: 1})
	backOther := e.db.AddIssue(t, storetest.Issue{ProjectID: e.back.ID, Title: "KeyError: 'cliente'", Count: 1})
	backMerged := e.db.AddIssue(t, storetest.Issue{ProjectID: e.back.ID, Title: "KeyError: 'linea'", Count: 1})
	backFP := e.mergedFingerprint(t, e.backIssue, backMerged)
	tok := e.token(t, store.TokenInput{Scope: store.ScopeWrite, Projects: []int64{e.web.ID}})
	back := "/api/0/issues/" + itoa(e.backIssue)
	for _, tc := range []struct{ method, path, body string }{
		{"GET", back + "/related/", ""},
		{"GET", back + "/fingerprints/", ""},
		// Por el id que tenía antes de fusionarse tampoco.
		{"GET", "/api/0/issues/" + itoa(backMerged) + "/related/", ""},
		{"POST", back + "/merge", `{"issues": [` + itoa(backOther) + `]}`},
		{"POST", back + "/unmerge", `{"fingerprint": "` + backFP + `"}`},
		// Ni meter un issue de otro proyecto en uno suyo, ni el suyo en uno de otro.
		{"POST", "/api/0/issues/" + itoa(e.webIssue) + "/merge", `{"issues": [` + itoa(backOther) + `]}`},
		{"POST", back + "/merge", `{"issues": [` + itoa(webOther) + `]}`},
	} {
		if code, b := e.as(t, tok, tc.method, tc.path, tc.body); code != http.StatusNotFound {
			t.Errorf("%s %s = %d %s", tc.method, tc.path, code, b)
		}
	}
	for _, id := range []int64{e.backIssue, backOther, webOther} {
		if _, err := e.db.Issue(ctx, id); err != nil {
			t.Errorf("el issue %d ha desaparecido: %v", id, err)
		}
	}
	if got := e.fingerprintOf(t, e.backIssue); got != backFP {
		t.Errorf("la huella fusionada en backend ha cambiado: %s", got)
	}
	// En su proyecto sí.
	web := "/api/0/issues/" + itoa(e.webIssue)
	if code, b := e.as(t, tok, http.MethodPost, web+"/merge", `{"issues": [`+itoa(webOther)+`]}`); code != http.StatusOK {
		t.Fatalf("fusionar en su proyecto = %d %s", code, b)
	}
	if code, b := e.as(t, tok, http.MethodGet, "/api/0/issues/"+itoa(webOther)+"/related/", ""); code != http.StatusOK {
		t.Errorf("relacionados por el id de antes = %d %s", code, b)
	}
	fp := e.fingerprintOf(t, e.webIssue)
	if code, b := e.as(t, tok, http.MethodPost, web+"/unmerge", `{"fingerprint": "`+fp+`"}`); code != http.StatusOK {
		t.Errorf("separar en su proyecto = %d %s", code, b)
	}
}

// Por el MCP, igual: fusionar y separar piden write, y un token limitado a un
// proyecto no llega a los issues de otro.
func TestMergeToolsMCP(t *testing.T) {
	e := setupPerm(t)
	ctx := context.Background()
	webOther := e.db.AddIssue(t, storetest.Issue{ProjectID: e.web.ID, Title: "TypeError: x is undefined", Count: 1})
	backOther := e.db.AddIssue(t, storetest.Issue{ProjectID: e.back.ID, Title: "KeyError: 'cliente'", Count: 1})
	backMerged := e.db.AddIssue(t, storetest.Issue{ProjectID: e.back.ID, Title: "KeyError: 'linea'", Count: 1})
	backFP := e.mergedFingerprint(t, e.backIssue, backMerged)

	read := connect(t, e.srv.URL, e.token(t, store.TokenInput{Scope: store.ScopeRead}))
	tools, err := read.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, tool := range tools.Tools {
		names = append(names, tool.Name)
	}
	if !slices.Contains(names, "get_related_issues") || slices.Contains(names, "merge_issues") || slices.Contains(names, "unmerge_issue") {
		t.Errorf("herramientas de un token read = %v", names)
	}
	if out, isErr := call(t, read, "merge_issues", map[string]any{"issue_id": e.webIssue, "issues": []int64{webOther}}); !isErr || !strings.Contains(out, `needs the "write" scope`) {
		t.Errorf("merge_issues con read = %v %s", isErr, out)
	}
	if out, isErr := call(t, read, "unmerge_issue", map[string]any{"issue_id": e.backIssue, "fingerprint": backFP}); !isErr || !strings.Contains(out, `needs the "write" scope`) {
		t.Errorf("unmerge_issue con read = %v %s", isErr, out)
	}

	cs := connect(t, e.srv.URL, e.token(t, store.TokenInput{Scope: store.ScopeWrite, Projects: []int64{e.web.ID}}))
	for _, tc := range []struct {
		tool string
		args map[string]any
	}{
		{"get_related_issues", map[string]any{"issue_id": e.backIssue}},
		{"get_related_issues", map[string]any{"issue_id": backMerged}},
		{"merge_issues", map[string]any{"issue_id": e.backIssue, "issues": []int64{backOther}}},
		{"merge_issues", map[string]any{"issue_id": e.webIssue, "issues": []int64{backOther}}},
		{"merge_issues", map[string]any{"issue_id": e.backIssue, "issues": []int64{webOther}}},
		{"unmerge_issue", map[string]any{"issue_id": e.backIssue, "fingerprint": backFP}},
	} {
		if out, isErr := call(t, cs, tc.tool, tc.args); !isErr || strings.Contains(out, "KeyError") {
			t.Errorf("%s %v = %v %s", tc.tool, tc.args, isErr, out)
		}
	}
	for _, id := range []int64{e.backIssue, backOther, webOther} {
		if _, err := e.db.Issue(ctx, id); err != nil {
			t.Errorf("el issue %d ha desaparecido: %v", id, err)
		}
	}
	if got := e.fingerprintOf(t, e.backIssue); got != backFP {
		t.Errorf("la huella fusionada en backend ha cambiado: %s", got)
	}
	if out, isErr := call(t, cs, "merge_issues", map[string]any{"issue_id": e.webIssue, "issues": []int64{webOther}}); isErr {
		t.Errorf("fusionar en su proyecto = %s", out)
	}
	if out, isErr := call(t, cs, "unmerge_issue", map[string]any{"issue_id": e.webIssue, "fingerprint": e.fingerprintOf(t, e.webIssue)}); isErr {
		t.Errorf("separar en su proyecto = %s", out)
	}
}
