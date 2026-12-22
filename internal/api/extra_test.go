package api_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/intake-es/mothlog/internal/event"
	"github.com/intake-es/mothlog/internal/lang"
)

// Un log.error grabado del SDK de Python sale con sus campos en la API y en el
// MCP; un evento sin extra, sin rastro de él.
func TestExtraInAPIAndMCP(t *testing.T) {
	e := setupFixtures(t, lang.EN)
	res, err := e.ing.Ingest(context.Background(), 1, &event.Event{Level: "error", Logger: "cron", Message: "sin datos"})
	if err != nil {
		t.Fatal(err)
	}
	sdkID := fixtureEvent(t, "api-log-error-1").ID
	var withExtra int64
	for _, id := range e.eventIDs(t, "true") {
		_, body := e.do(t, http.MethodGet, fmt.Sprintf("/api/0/events/%d/", id), "")
		if strings.Contains(string(body), sdkID) {
			withExtra = id
		}
	}
	cs := connect(t, e.srv.URL, e.token)

	type stored struct {
		ID      int64 `json:"id"`
		IssueID int64 `json:"issue_id"`
		Event   struct {
			Extra map[string]any `json:"extra"`
		} `json:"event"`
	}
	read := func(name string, body []byte) stored {
		t.Helper()
		var s stored
		if err := json.Unmarshal(body, &s); err != nil {
			t.Fatalf("%s: %v: %s", name, err, body)
		}
		return s
	}
	_, body := e.do(t, http.MethodGet, "/api/0/events/"+sdkID+"/", "")
	out, isErr := call(t, cs, "get_event", map[string]any{"event_id": sdkID})
	if isErr {
		t.Fatal(out)
	}
	for name, b := range map[string][]byte{"API": body, "get_event": []byte(out)} {
		s := read(name, b)
		if s.ID != withExtra || s.Event.Extra["pedido_id"] != "p_1042" || s.Event.Extra["status"] != 502.0 {
			t.Errorf("%s: %+v", name, s)
		}
	}
	issue := read("API", body).IssueID
	out, isErr = call(t, cs, "get_issue_context", map[string]any{"issue_id": issue, "event": sdkID})
	if want := "### Additional data\n\n- pedido_id: p_1042\n- status: 502\n- sys.argv: [\"grabar.py\",\"log-error\"]\n"; isErr || !strings.Contains(out, want) {
		t.Errorf("get_issue_context sin %q:\n%s", want, out)
	}

	var bare int64
	for _, id := range e.eventIDs(t, fmt.Sprintf("issue_id = %d", res.IssueID)) {
		bare = id
	}
	_, body = e.do(t, http.MethodGet, fmt.Sprintf("/api/0/events/%d/", bare), "")
	if strings.Contains(string(body), "extra") {
		t.Errorf("evento sin extra: %s", body)
	}
	out, isErr = call(t, cs, "get_issue_context", map[string]any{"issue_id": res.IssueID})
	if isErr || strings.Contains(out, "Additional data") {
		t.Errorf("contexto sin extra:\n%s", out)
	}
}
