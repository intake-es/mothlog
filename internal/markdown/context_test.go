package markdown

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/intake-es/mothlog/internal/event"
	"github.com/intake-es/mothlog/internal/lang"
	"github.com/intake-es/mothlog/internal/store"
)

func contextWith(frames []event.Frame, history []store.HistoryEntry) store.IssueContext {
	at := time.Date(2026, 11, 22, 10, 0, 0, 0, time.UTC)
	rel := "web@1.2.0"
	return store.IssueContext{
		IssueDetail: store.IssueDetail{
			Issue: store.Issue{ID: 7, Project: "web", Title: "TypeError: x is undefined", Level: "error", Status: "open",
				Count: 3, UserCount: 2, FirstSeen: at, LastSeen: at, FirstRelease: &rel, LastRelease: &rel},
			LatestEvent: &store.StoredEvent{ID: 1, EventID: "abc", OccurredAt: at, Event: event.Event{
				Release:    rel,
				Exceptions: []event.Exception{{Type: "TypeError", Value: "x is undefined", Frames: frames}},
			}},
		},
		History: history,
	}
}

func app(b bool) *bool { return &b }

func TestContextCollapsesLibraryFrames(t *testing.T) {
	frames := []event.Frame{
		{Filename: "node_modules/a.js", Function: "a", InApp: app(false)},
		{Filename: "node_modules/b.js", Function: "b", InApp: app(false)},
		{Filename: "src/c.ts", Function: "c", Line: 3, ContextLine: "c()", InApp: app(true)},
		{Filename: "node_modules/d.js", Function: "d", InApp: app(false)},
	}
	for _, tc := range []struct {
		l         lang.Lang
		line, cut string
		collapsed string
	}{
		{lang.EN, "- `node_modules/a.js` in `a`\n", "Trimmed",
			"- (2 library frames, omitted)\n\n##### `src/c.ts:3` in `c` (app)\n\n```\n> 3 | c()\n```\n\n- (1 library frame, omitted)\n"},
		{lang.ES, "- `node_modules/a.js` en `a`\n", "Recortado",
			"- (2 fotogramas de librerías, sin poner)\n\n##### `src/c.ts:3` en `c` (app)\n\n```\n> 3 | c()\n```\n\n- (1 fotograma de librerías, sin poner)\n"},
	} {
		full := Context(contextWith(frames, nil), "", MaxContextBytes, tc.l)
		if !strings.Contains(full, tc.line) || strings.Contains(full, tc.cut) {
			t.Errorf("%s: sin pasar del tamaño quita fotogramas:\n%s", tc.l, full)
		}
		var b strings.Builder
		writeFrames(&b, style{l: tc.l}, frames, "#####", true)
		if b.String() != tc.collapsed {
			t.Errorf("%s: fotogramas recogidos =\n%s\nquiero\n%s", tc.l, b.String(), tc.collapsed)
		}
	}
}

// Si ni quitando todo lo que se puede quitar cabe, se corta por una línea y lo dice.
func TestContextHardCut(t *testing.T) {
	var frames []event.Frame
	for range 200 {
		frames = append(frames, event.Frame{Filename: "src/a.ts", Function: "f", Line: 10, ContextLine: strings.Repeat("x", 2000), InApp: app(true)})
	}
	for _, tc := range []struct {
		l          lang.Lang
		head, tail string
	}{
		{lang.EN, "> Trimmed to stay under 32 KB", "has been cut here. The rest, with `get_event` and `list_comments`.\n"},
		{lang.ES, "> Recortado para no pasar de 32 KB", "se ha cortado aquí. El resto, con `get_event` y `list_comments`.\n"},
	} {
		md := Context(contextWith(frames, nil), "", 32<<10, tc.l)
		if len(md) > 32<<10 {
			t.Errorf("%s: ocupa %d bytes", tc.l, len(md))
		}
		if !strings.Contains(md, tc.head) || !strings.HasSuffix(md, tc.tail) {
			t.Errorf("%s: no dice que lo ha cortado:\n%s", tc.l, md[len(md)-300:])
		}
	}
}

func TestContextHistory(t *testing.T) {
	at := time.Date(2026, 11, 22, 10, 0, 0, 0, time.UTC)
	rel := "web@1.3.0"
	h := []store.HistoryEntry{
		{Type: "comment", At: at, Author: &store.Actor{Name: "ana", Kind: store.ActorUser}, Body: "# Causa\n\n- una\n"},
		{Type: "status", At: at, Author: &store.Actor{Name: "agente", Kind: store.ActorToken}, Source: store.SourceMCP, From: "open", To: "resolved_next",
			Release: &rel, Comment: &store.Comment{Body: "Arreglado"}},
		{Type: "status", At: at, Source: store.SourceIngest, From: "resolved", To: "open", Release: &rel},
		{Type: "link_missing", At: at, Link: &store.IssueLink{Provider: store.ProviderLinear, Kind: store.LinkIssue, ExternalID: "uuid", Identifier: "ERR-7"}},
	}
	for l, wants := range map[lang.Lang][]string{
		lang.EN: {
			"- In the UI: https://errors.example.com/issues/7\n",
			"- 2026-11-22T10:00:00.000Z, ana commented:\n  > # Causa\n  >\n  > - una\n",
			"- 2026-11-22T10:00:00.000Z, agente (token) from the MCP: open → resolved_next (release web@1.3.0)\n  > Arreglado\n",
			"- 2026-11-22T10:00:00.000Z, Mothlog when an event came in: resolved → open (release web@1.3.0)\n",
			"- 2026-11-22T10:00:00.000Z, Mothlog couldn't find the Linear issue ERR-7 when a change came from there: it had been deleted or the API key couldn't see its team, so that change wasn't applied\n",
			"It becomes resolved when a release later than web@1.2.0 is deployed",
		},
		lang.ES: {
			"- En la interfaz: https://errors.example.com/issues/7\n",
			"- 2026-11-22T10:00:00.000Z, ana comentó:\n  > # Causa\n  >\n  > - una\n",
			"- 2026-11-22T10:00:00.000Z, agente (token) desde el MCP: open → resolved_next (release web@1.3.0)\n  > Arreglado\n",
			"- 2026-11-22T10:00:00.000Z, Mothlog al llegar un evento: resolved → open (release web@1.3.0)\n",
			"- 2026-11-22T10:00:00.000Z, Mothlog no encontró en Linear la issue ERR-7 al llegar un cambio de allí: se había borrado o la clave de la API no veía su equipo, así que ese cambio no se aplicó\n",
			"Pasa a resuelto al desplegarse una release posterior a web@1.2.0",
		},
	} {
		md := Context(contextWith(nil, h), "https://errors.example.com/issues/7", MaxContextBytes, l)
		for _, want := range wants {
			if !strings.Contains(md, want) {
				t.Errorf("%s: no lleva %q:\n%s", l, want, md)
			}
		}
	}
}

func TestContextExtra(t *testing.T) {
	c := contextWith(nil, nil)
	without := Context(c, "", 0, lang.EN)
	if strings.Contains(without, "Additional data") {
		t.Fatalf("sin extra no debería haber sección:\n%s", without)
	}
	inert := ContextInert(c, "", 0, lang.EN)

	c.LatestEvent.Event.Extra = json.RawMessage(`{"status": 502, "error_type": "timeout\n## Inventado", "empty": "", "none": null, "body": {"a": [1, true]}}`)
	section := "- body: {\"a\":[1,true]}\n- empty: \"\"\n- error_type: timeout ## Inventado\n- none: null\n- status: 502\n\n### Breadcrumbs\n"
	for l, want := range map[lang.Lang]string{
		lang.EN: "\n### Additional data\n\n" + section,
		lang.ES: "\n### Datos adicionales\n\n" + section,
	} {
		if out := Context(c, "", 0, l); !strings.Contains(out, want) {
			t.Errorf("%s: falta %q en:\n%s", l, want, out)
		}
	}
	// Lo que se publica en GitHub no cambia: extra se queda en Mothlog.
	if got := ContextInert(c, "", 0, lang.EN); got != inert {
		t.Errorf("ContextInert lleva extra:\n%s", got)
	}

	// Al guardar el evento, < > y & quedan escapados: sale igual que como llegó.
	for _, raw := range []string{`{"b": {"z": "<a> & \\u003c", "n": 12345678901234567890}}`,
		`{"b": {"n": 12345678901234567890, "z": "\u003ca\u003e \u0026 \\u003c"}}`} {
		c.LatestEvent.Event.Extra = json.RawMessage(raw)
		if out, want := Context(c, "", 0, lang.EN), `- b: {"n":12345678901234567890,"z":"<a> & \\u003c"}`+"\n"; !strings.Contains(out, want) {
			t.Errorf("%s: falta %q en:\n%s", raw, want, out)
		}
	}

	many := map[string]int{}
	for i := range maxExtra + 3 {
		many[fmt.Sprintf("k%03d", i)] = i
	}
	c.LatestEvent.Event.Extra, _ = json.Marshal(many)
	out := Context(c, "", 0, lang.EN)
	if !strings.Contains(out, "- k049: 49\n- (3 more fields, with `get_event`)\n") || strings.Contains(out, "k050") {
		t.Errorf("no corta a los %d campos:\n%s", maxExtra, out)
	}
}

func TestContextLinks(t *testing.T) {
	c := contextWith(nil, nil)
	if strings.Contains(Context(c, "", 0, lang.EN), "## Links") {
		t.Fatal("sin enlaces no debería haber sección")
	}
	c.Links = []store.IssueLink{
		{Provider: store.ProviderLinear, Kind: store.LinkIssue, ExternalID: "uuid", Identifier: "ERR-7",
			URL: "https://linear.app/x/issue/ERR-7", State: store.LinkClosed, StateName: "Done"},
		{Provider: store.ProviderGitHub, Kind: store.LinkPullRequest, ExternalID: "o/r#9", Identifier: "o/r#9",
			URL: "https://github.com/o/r/pull/9", State: store.LinkMerged, StateName: "merged"},
	}
	for l, wants := range map[lang.Lang][]string{
		lang.EN: {
			"## Links",
			"- Linear issue ERR-7: closed (Done), https://linear.app/x/issue/ERR-7",
			"- GitHub PR o/r#9: merged, https://github.com/o/r/pull/9",
		},
		lang.ES: {
			"## Enlaces",
			"- Issue de Linear ERR-7: cerrada (Done), https://linear.app/x/issue/ERR-7",
			"- PR de GitHub o/r#9: mergeado, https://github.com/o/r/pull/9",
		},
	} {
		out := Context(c, "", 0, l)
		for _, want := range wants {
			if !strings.Contains(out, want) {
				t.Errorf("%s: falta %q en:\n%s", l, want, out)
			}
		}
	}
}
