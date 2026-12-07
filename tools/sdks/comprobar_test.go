package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Cada SDK de tools/sdks tiene su Dockerfile y un esperado.json que se puede leer.
func TestEsperados(t *testing.T) {
	dirs, err := filepath.Glob("*/Dockerfile")
	if err != nil {
		t.Fatal(err)
	}
	if len(dirs) == 0 {
		t.Fatal("no hay ningún SDK")
	}
	for _, d := range dirs {
		if _, err := leerEsperado(filepath.Dir(d)); err != nil {
			t.Error(err)
		}
	}
}

// apiFalsa responde con el JSON de cada ruta.
type apiFalsa map[string]any

func (a apiFalsa) get(_ context.Context, ruta, _ string, v any) error {
	r, ok := a[ruta]
	if !ok {
		return fmt.Errorf("GET %s: 404", ruta)
	}
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, v)
}

func ptr(b bool) *bool { return &b }

func datosRails() apiFalsa {
	frames := []map[string]any{
		{"filename": "rack/mock_request.rb", "function": "get", "in_app": ptr(false)},
		{"filename": "app/controllers/accounts_controller.rb", "function": "upgrade", "in_app": ptr(true)},
		{"filename": "app/controllers/accounts_controller.rb", "function": "fetch", "in_app": ptr(true)},
	}
	return apiFalsa{
		"/api/0/issues/?status=all&limit=100&project=ruby-rails": map[string]any{"data": []map[string]any{
			{"id": 3, "title": `KeyError: key not found: "enterprise" (KeyError)`},
			{"id": 2, "title": "Payment provider answered 503"},
		}},
		"/api/0/issues/3/": map[string]any{
			"id": 3, "project_id": 1, "title": `KeyError: key not found: "enterprise" (KeyError)`,
			"culprit": "Hash in fetch", "level": "error", "count": 1, "user_count": 1,
			"latest_event": map[string]any{"event": map[string]any{
				"release": "shop@1.4.0", "environment": "production", "sdk": map[string]any{"name": "sentry.ruby.rails"},
				"exceptions":  []map[string]any{{"frames": frames, "mechanism": map[string]any{"type": "rails", "handled": false}}},
				"breadcrumbs": map[string]any{"values": []map[string]any{{"category": "start_processing.action_controller"}}},
				"user":        map[string]any{"id": "42", "email": "ana@example.com"},
				"tags":        map[string]any{"plan": "pro", "request_id": "x"},
			}},
		},
		"/api/0/issues/3/tags/": map[string]any{"tags": []map[string]any{
			{"key": "plan", "values": []map[string]any{{"value": "pro"}}},
		}},
		"/api/0/issues/2/": map[string]any{
			"id": 2, "project_id": 1, "title": "Payment provider answered 503",
			"culprit": "PaymentsController#retry_charge", "level": "warning", "count": 1,
			"latest_event": map[string]any{"event": map[string]any{
				"release": "shop@1.4.0", "environment": "production", "sdk": map[string]any{"name": "sentry.ruby"},
				"tags": map[string]any{"request_id": "y"},
			}},
		},
		"/api/0/projects/1/releases/shop@1.4.0/": map[string]any{
			"version": "shop@1.4.0", "new_issues": 2, "events": 2,
			"health": map[string]any{"sessions": 2, "sessions_errored": 1},
		},
	}
}

func esperadoRails() Esperado {
	return Esperado{
		SDK: "sentry.ruby", Release: "shop@1.4.0", Environment: "production",
		Sessions: &SesionesEsperadas{Total: 2, Errored: 1},
		Issues: []IssueEsperado{
			{
				Title: `KeyError: key not found: "enterprise" (KeyError)`, Culprit: "Hash in fetch", Level: "error",
				InApp:     []string{"app/controllers/accounts_controller.rb in upgrade", "app/controllers/accounts_controller.rb in fetch"},
				User:      map[string]string{"id": "42", "email": "ana@example.com"},
				Tags:      map[string]string{"plan": "pro"},
				Mechanism: "rails", Handled: ptr(false),
				Breadcrumbs: []string{"start_processing.action_controller"},
			},
			{Title: "Payment provider answered 503", Culprit: "PaymentsController#retry_charge", Level: "warning", InApp: []string{}},
		},
	}
}

func TestComprobarIgual(t *testing.T) {
	fallos, err := comprobar(context.Background(), datosRails(), "ruby-rails", esperadoRails())
	if err != nil {
		t.Fatal(err)
	}
	if len(fallos) > 0 {
		t.Errorf("con lo esperado falla:\n%s", strings.Join(fallos, "\n"))
	}
}

func TestComprobarDistinto(t *testing.T) {
	datos := datosRails()
	issue := datos["/api/0/issues/3/"].(map[string]any)
	ev := issue["latest_event"].(map[string]any)["event"].(map[string]any)
	ev["environment"] = "development"
	ev["exceptions"].([]map[string]any)[0]["mechanism"] = map[string]any{"type": "generic", "handled": true}
	ev["breadcrumbs"] = []map[string]any{{"category": "http"}}
	ev["tags"] = map[string]any{"plan": "free"}
	frames := ev["exceptions"].([]map[string]any)[0]["frames"].([]map[string]any)
	frames[0]["in_app"] = ptr(true)
	delete(frames[1], "in_app")
	issue["user_count"] = 0
	otro := datos["/api/0/issues/2/"].(map[string]any)["latest_event"].(map[string]any)["event"].(map[string]any)
	otro["tags"] = map[string]any{"plan": "pro"}
	datos["/api/0/issues/?status=all&limit=100&project=ruby-rails"] = map[string]any{"data": []map[string]any{
		{"id": 3, "title": `KeyError: key not found: "enterprise" (KeyError)`},
		{"id": 2, "title": "Payment provider answered 503"},
		{"id": 4, "title": "otro"},
	}}
	datos["/api/0/projects/1/releases/shop@1.4.0/"].(map[string]any)["health"] = map[string]any{"sessions": 2, "sessions_crashed": 1}

	fallos, err := comprobar(context.Background(), datos, "ruby-rails", esperadoRails())
	if err != nil {
		t.Fatal(err)
	}
	todo := strings.Join(fallos, "\n")
	for _, quiere := range []string{
		"issues: 3, se esperaba 2",
		"entorno: development",
		"fotogramas in_app",
		"fotogramas sin in_app: 1 de 3",
		"usuarios del issue: 0",
		"etiqueta plan del evento: free",
		"sesiones con errores: 0",
		"sesiones con crash: 1",
		"sin la etiqueta plan: pro",
		"mecanismo: generic",
		"handled: true",
		"breadcrumb start_processing.action_controller",
	} {
		if !strings.Contains(todo, quiere) {
			t.Errorf("falta el fallo %q en:\n%s", quiere, todo)
		}
	}
}

func TestLeerEsperadoIncompleto(t *testing.T) {
	dir := t.TempDir()
	for _, c := range []string{
		`{"sdk": "x", "release": "r", "environment": "e", "issues": []}`,
		`{"sdk": "x", "release": "r", "environment": "e", "issues": [{"title": "t", "culprit": "c", "level": "error"}]}`,
		`{"sdk": "x", "release": "r", "environment": "e", "otro": 1, "issues": [{"title": "t", "culprit": "c", "level": "error", "in_app": []}]}`,
	} {
		if err := os.WriteFile(filepath.Join(dir, "esperado.json"), []byte(c), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := leerEsperado(dir); err == nil {
			t.Errorf("leerEsperado(%s) no falla", c)
		}
	}
}
