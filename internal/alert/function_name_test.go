package alert

import (
	"strings"
	"testing"
	"time"

	"github.com/intake-es/mothlog/internal/event"
	"github.com/intake-es/mothlog/internal/ingest"
	"github.com/intake-es/mothlog/internal/lang"
	"github.com/intake-es/mothlog/internal/markdown"
	"github.com/intake-es/mothlog/internal/store"
)

// cartEvent es un error del navegador en src/app/cart.ts; con mapped, un
// source map lo ha traducido y da el nombre original de la función, y sin él
// el fotograma trae solo el nombre minificado, como lo manda el SDK.
func cartEvent(mapped bool) *event.Event {
	f := event.Frame{
		Filename: "src/app/cart.ts", Function: "Kt", Line: 7, Column: 25, InApp: yes(),
		ContextLine: "  return order.lines!.reduce((total, line) => total + line.qty, 0);",
	}
	if mapped {
		f.OriginalFunction = "countUnits"
		f.Minified = &event.Position{Filename: "https://app.example.com/chunk-Z554BZQ6.js", Line: 1, Column: 383}
	} else {
		f.Filename = "https://app.example.com/chunk-Z554BZQ6.js"
		f.Line, f.Column, f.ContextLine = 1, 383, ""
	}
	return &event.Event{
		Platform: "javascript", Level: "error",
		Exceptions: []event.Exception{{
			Type: "TypeError", Value: "Cannot read properties of undefined (reading 'reduce')",
			Frames: []event.Frame{
				{Filename: "node_modules/zone.js/fesm2015/zone.js", Function: "invokeTask", Line: 400, InApp: no()},
				f,
			},
		}},
	}
}

// Lo que se enseña de un fotograma traducido lleva el nombre original de la
// función; sin source map, el que manda el SDK, como hasta ahora.
func TestShownFunctionName(t *testing.T) {
	for _, tc := range []struct {
		name          string
		mapped        bool
		culprit, fn   string
		location      string
		notFn         string
		markdownFrame string
	}{
		{"con source map", true, "src/app/cart.ts in countUnits", "countUnits",
			"src/app/cart.ts:7 in countUnits", "Kt", "`src/app/cart.ts:7:25` in `countUnits`"},
		{"sin source map", false, "https://app.example.com/chunk-Z554BZQ6.js in Kt", "Kt",
			"https://app.example.com/chunk-Z554BZQ6.js:1 in Kt", "countUnits", "`https://app.example.com/chunk-Z554BZQ6.js:1:383` in `Kt`"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ev := cartEvent(tc.mapped)
			culprit := ingest.Group(ev).Culprit
			if culprit != tc.culprit {
				t.Errorf("culprit = %q, quiero %q", culprit, tc.culprit)
			}

			at := time.Date(2026, 11, 22, 10, 0, 0, 0, time.UTC)
			d := store.IssueDetail{
				Issue: store.Issue{ID: 7, Project: "web", Title: "TypeError: Cannot read properties of undefined (reading 'reduce')",
					Culprit: culprit, Level: "error", Status: "open", Count: 1, UserCount: 1, FirstSeen: at, LastSeen: at},
				LatestEvent: &store.StoredEvent{ID: 1, EventID: "0123456789abcdef0123456789abcdef", OccurredAt: at, Event: *ev},
			}
			for name, md := range map[string]string{
				"Issue": markdown.Issue(d, lang.EN), "IssueInert": markdown.IssueInert(d, lang.EN),
			} {
				if !strings.Contains(md, "- Culprit: "+tc.culprit+"\n") || !strings.Contains(md, tc.markdownFrame) {
					t.Errorf("%s no lleva el culprit %q ni el fotograma %s:\n%s", name, tc.culprit, tc.markdownFrame, md)
				}
				if tc.mapped && strings.Contains(md, "`Kt`") {
					t.Errorf("%s enseña el nombre minificado:\n%s", name, md)
				}
			}
			ctx := markdown.Context(store.IssueContext{IssueDetail: d}, "", markdown.MaxContextBytes, lang.EN)
			if !strings.Contains(ctx, tc.markdownFrame) {
				t.Errorf("Context no lleva el fotograma %s:\n%s", tc.markdownFrame, ctx)
			}

			p := &pending{l: lang.EN, issueID: 7, kind: "new", project: "web", eventAt: at, count: 1,
				title: d.Title, culprit: culprit, ev: ev}
			s := summarize(p)
			if s.Location != tc.location {
				t.Errorf("lugar del aviso = %q, quiero %q", s.Location, tc.location)
			}
			slackText := flatten(slackMessage(p, ev, "https://errors.example.com/issues/7"))
			if !strings.Contains(slackText, "`"+tc.fn+"`") || strings.Contains(slackText, "`"+tc.notFn+"`") {
				t.Errorf("Slack debería nombrar %q y no %q:\n%s", tc.fn, tc.notFn, slackText)
			}
			tg, _ := telegramText(p)
			for name, text := range map[string]string{
				"texto":    s.text("https://errors.example.com/issues/7"),
				"Discord":  discordMessage(p).Embeds[0].Description,
				"Telegram": tg,
			} {
				if !strings.Contains(text, tc.location) || strings.Contains(text, " in "+tc.notFn) {
					t.Errorf("%s debería decir %q:\n%s", name, tc.location, text)
				}
			}
		})
	}
}
