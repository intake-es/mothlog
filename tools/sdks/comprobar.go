package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// Esperado es lo que tiene que quedar guardado después de ejecutar la app de un
// SDK: tools/sdks/<sdk>/esperado.json.
type Esperado struct {
	// SDK es el sdk.name de cada evento, o su prefijo: "sentry.ruby" vale
	// también para "sentry.ruby.rails", que es el que pone la integración.
	SDK string `json:"sdk"`
	// Release y Environment son los de todos los eventos.
	Release     string `json:"release"`
	Environment string `json:"environment"`
	// Sessions son las sesiones que tiene que contar la release; sin él, no se miran.
	Sessions *SesionesEsperadas `json:"sessions,omitempty"`
	// Issues son todos los issues del proyecto, cada uno con un evento.
	Issues []IssueEsperado `json:"issues"`
}

type SesionesEsperadas struct {
	Total   int64 `json:"total"`
	Errored int64 `json:"errored"`
	Crashed int64 `json:"crashed"`
}

type IssueEsperado struct {
	Title   string `json:"title"`
	Culprit string `json:"culprit"`
	Level   string `json:"level"`
	// InApp son los fotogramas in_app de la excepción lanzada, del más externo
	// al que falló, como "fichero in función"; vacío, ninguno. Los demás
	// fotogramas tienen que tener in_app falso.
	InApp []string `json:"in_app"`
	// User son los campos del usuario del evento; sin él, el issue no tiene usuarios.
	User map[string]string `json:"user,omitempty"`
	// Tags son etiquetas que tienen que estar en el evento y en el issue; puede haber más.
	Tags map[string]string `json:"tags,omitempty"`
	// Mechanism es el tipo de mecanismo de la excepción lanzada y Handled, si
	// se capturó a mano; sin Mechanism, no se miran.
	Mechanism string `json:"mechanism,omitempty"`
	Handled   *bool  `json:"handled,omitempty"`
	// Breadcrumbs son categorías que tienen que estar entre las del evento.
	Breadcrumbs []string `json:"breadcrumbs,omitempty"`
}

func leerEsperado(dir string) (Esperado, error) {
	var e Esperado
	b, err := os.ReadFile(filepath.Join(dir, "esperado.json"))
	if err != nil {
		return e, err
	}
	dec := json.NewDecoder(strings.NewReader(string(b)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&e); err != nil {
		return e, fmt.Errorf("%s/esperado.json: %w", dir, err)
	}
	switch {
	case e.SDK == "" || e.Release == "" || e.Environment == "":
		return e, fmt.Errorf("%s/esperado.json: faltan sdk, release o environment", dir)
	case len(e.Issues) == 0:
		return e, fmt.Errorf("%s/esperado.json: sin issues", dir)
	}
	for i, is := range e.Issues {
		if is.Title == "" || is.Culprit == "" || is.Level == "" || is.InApp == nil {
			return e, fmt.Errorf("%s/esperado.json: al issue %d le falta title, culprit, level o in_app", dir, i)
		}
	}
	return e, nil
}

// api lee la API de mothlog; en los tests, de ficheros.
type api interface {
	get(ctx context.Context, ruta, fichero string, v any) error
}

type cliente struct {
	url, token string
	// salida, si no está vacío, es donde se guarda cada respuesta con su nombre de fichero.
	salida string
}

func (c *cliente) get(ctx context.Context, ruta, fichero string, v any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.url+ruta, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = res.Body.Close() }()
	b, err := io.ReadAll(res.Body)
	if err != nil {
		return err
	}
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("GET %s: %d %s", ruta, res.StatusCode, strings.TrimSpace(string(b)))
	}
	if c.salida != "" && fichero != "" {
		if err := os.WriteFile(filepath.Join(c.salida, fichero), b, 0o644); err != nil {
			return err
		}
	}
	return json.Unmarshal(b, v)
}

// Lo que se lee de la API: solo los campos que se comprueban.
type issueAPI struct {
	ID        int64  `json:"id"`
	ProjectID int64  `json:"project_id"`
	Title     string `json:"title"`
	Culprit   string `json:"culprit"`
	Level     string `json:"level"`
	Count     int64  `json:"count"`
	UserCount int64  `json:"user_count"`
}

type detalleAPI struct {
	issueAPI
	LatestEvent *struct {
		Event eventoAPI `json:"event"`
	} `json:"latest_event"`
}

type eventoAPI struct {
	Release     string                `json:"release"`
	Environment string                `json:"environment"`
	SDK         struct{ Name string } `json:"sdk"`
	Exceptions  []struct {
		Mechanism *struct {
			Type    string `json:"type"`
			Handled *bool  `json:"handled"`
		} `json:"mechanism"`
		Frames []struct {
			Filename string `json:"filename"`
			Function string `json:"function"`
			InApp    *bool  `json:"in_app"`
		} `json:"frames"`
	} `json:"exceptions"`
	Tags map[string]string `json:"tags"`
	User map[string]string `json:"user"`
	// Breadcrumbs va como lo mandó el SDK: una lista o {"values": [...]}.
	Breadcrumbs json.RawMessage `json:"breadcrumbs"`
}

type tagsAPI struct {
	Tags []struct {
		Key    string `json:"key"`
		Values []struct {
			Value string `json:"value"`
		} `json:"values"`
	} `json:"tags"`
}

type releaseAPI struct {
	Version   string `json:"version"`
	NewIssues int64  `json:"new_issues"`
	Events    int64  `json:"events"`
	Health    struct {
		Sessions        int64 `json:"sessions"`
		SessionsErrored int64 `json:"sessions_errored"`
		SessionsCrashed int64 `json:"sessions_crashed"`
	} `json:"health"`
}

// informe apunta cada comprobación y se queda con las que fallan.
type informe struct{ fallos []string }

func (r *informe) igual(que string, tiene, quiere any) {
	t, q := fmt.Sprintf("%v", tiene), fmt.Sprintf("%v", quiere)
	if t == q {
		fmt.Printf("  OK  %s: %s\n", que, t)
		return
	}
	fmt.Printf("  MAL %s: %s (se esperaba %s)\n", que, t, q)
	r.fallos = append(r.fallos, fmt.Sprintf("%s: %s, se esperaba %s", que, t, q))
}

func (r *informe) cierto(que string, ok bool, detalle string) {
	if ok {
		fmt.Printf("  OK  %s: %s\n", que, detalle)
		return
	}
	fmt.Printf("  MAL %s: %s\n", que, detalle)
	r.fallos = append(r.fallos, que+": "+detalle)
}

// comprobar compara lo que guardó mothlog en el proyecto sdk con lo esperado
// y devuelve las comprobaciones que fallan.
func comprobar(ctx context.Context, c api, sdk string, esp Esperado) ([]string, error) {
	issues, err := esperarIssues(ctx, c, sdk, len(esp.Issues))
	if err != nil {
		return nil, err
	}
	r := &informe{}
	titulos := make([]string, len(issues))
	for i, is := range issues {
		titulos[i] = is.Title
	}
	slices.Sort(titulos)
	r.igual("issues", len(issues), len(esp.Issues))

	var proyecto, eventos int64
	for i, ie := range esp.Issues {
		fmt.Printf("-- %s\n", ie.Title)
		k := slices.IndexFunc(issues, func(is issueAPI) bool { return is.Title == ie.Title })
		if k < 0 {
			r.cierto("título", false, fmt.Sprintf("no hay ningún issue %q (hay %q)", ie.Title, titulos))
			continue
		}
		var d detalleAPI
		if err := c.get(ctx, fmt.Sprintf("/api/0/issues/%d/", issues[k].ID), fmt.Sprintf("issue-%d.json", i+1), &d); err != nil {
			return nil, err
		}
		proyecto, eventos = d.ProjectID, eventos+d.Count
		r.igual("título", d.Title, ie.Title)
		r.igual("culprit", d.Culprit, ie.Culprit)
		r.igual("nivel", d.Level, ie.Level)
		r.igual("eventos", d.Count, 1)
		if d.LatestEvent == nil {
			r.cierto("evento", false, "el issue no tiene evento")
			continue
		}
		ev := d.LatestEvent.Event
		if ev.SDK.Name == esp.SDK || strings.HasPrefix(ev.SDK.Name, esp.SDK+".") {
			r.cierto("sdk", true, ev.SDK.Name)
		} else {
			r.igual("sdk", ev.SDK.Name, esp.SDK+" o "+esp.SDK+".*")
		}
		r.igual("release", ev.Release, esp.Release)
		r.igual("entorno", ev.Environment, esp.Environment)
		comprobarInApp(r, ev, ie.InApp)
		comprobarMecanismo(r, ev, ie)
		if len(ie.Breadcrumbs) > 0 {
			cats := categorias(ev.Breadcrumbs)
			for _, c := range ie.Breadcrumbs {
				r.cierto("breadcrumb "+c, slices.Contains(cats, c), fmt.Sprintf("categorías del evento: %q", cats))
			}
		}

		for _, campo := range slices.Sorted(maps.Keys(ie.User)) {
			r.igual("usuario "+campo, ev.User[campo], ie.User[campo])
		}
		usuarios := 0
		if len(ie.User) > 0 {
			usuarios = 1
		}
		r.igual("usuarios del issue", d.UserCount, usuarios)

		if len(ie.Tags) > 0 {
			var t tagsAPI
			if err := c.get(ctx, fmt.Sprintf("/api/0/issues/%d/tags/", d.ID), fmt.Sprintf("issue-%d-tags.json", i+1), &t); err != nil {
				return nil, err
			}
			for _, clave := range slices.Sorted(maps.Keys(ie.Tags)) {
				r.igual("etiqueta "+clave+" del evento", ev.Tags[clave], ie.Tags[clave])
				r.cierto("etiqueta "+clave+" del issue", tieneTag(t, clave, ie.Tags[clave]), clave+"="+ie.Tags[clave])
			}
		}
		// Las etiquetas que pone otro caso no pueden colarse en este.
		for _, otro := range esp.Issues {
			for _, clave := range slices.Sorted(maps.Keys(otro.Tags)) {
				if _, propia := ie.Tags[clave]; !propia {
					r.igual("sin la etiqueta "+clave, ev.Tags[clave], "")
				}
			}
		}
	}

	fmt.Printf("-- release %s\n", esp.Release)
	if proyecto == 0 {
		return r.fallos, nil
	}
	var rel releaseAPI
	ruta := fmt.Sprintf("/api/0/projects/%d/releases/%s/", proyecto, url.PathEscape(esp.Release))
	if err := c.get(ctx, ruta, "release.json", &rel); err != nil {
		r.cierto("release", false, err.Error())
		return r.fallos, nil
	}
	r.igual("versión", rel.Version, esp.Release)
	r.igual("issues nuevos", rel.NewIssues, len(esp.Issues))
	r.igual("eventos", rel.Events, eventos)
	if s := esp.Sessions; s != nil {
		h := rel.Health
		r.igual("sesiones", h.Sessions, s.Total)
		r.igual("sesiones con errores", h.SessionsErrored, s.Errored)
		r.igual("sesiones con crash", h.SessionsCrashed, s.Crashed)
	}
	return r.fallos, nil
}

// comprobarInApp mira la excepción lanzada, la última: sus fotogramas in_app
// tienen que ser justo los esperados, y los demás, in_app falso.
func comprobarInApp(r *informe, ev eventoAPI, quiere []string) {
	if len(ev.Exceptions) == 0 {
		detalle := "sin excepción"
		if len(quiere) > 0 {
			detalle += fmt.Sprintf(", se esperaban %q", quiere)
		}
		r.cierto("fotogramas in_app", len(quiere) == 0, detalle)
		return
	}
	exc := ev.Exceptions[len(ev.Exceptions)-1]
	tiene := []string{}
	sinMarcar := 0
	for _, f := range exc.Frames {
		switch {
		case f.InApp == nil:
			sinMarcar++
		case *f.InApp:
			tiene = append(tiene, f.Filename+" in "+f.Function)
		}
	}
	r.igual("fotogramas in_app", fmt.Sprintf("%q", tiene), fmt.Sprintf("%q", quiere))
	r.cierto("fotogramas sin in_app", sinMarcar == 0,
		fmt.Sprintf("%d de %d sin in_app", sinMarcar, len(exc.Frames)))
}

func comprobarMecanismo(r *informe, ev eventoAPI, ie IssueEsperado) {
	if ie.Mechanism == "" {
		return
	}
	if len(ev.Exceptions) == 0 || ev.Exceptions[len(ev.Exceptions)-1].Mechanism == nil {
		r.cierto("mecanismo", false, "el evento no trae mecanismo")
		return
	}
	m := ev.Exceptions[len(ev.Exceptions)-1].Mechanism
	r.igual("mecanismo", m.Type, ie.Mechanism)
	if ie.Handled != nil {
		tiene := "sin handled"
		if m.Handled != nil {
			tiene = fmt.Sprint(*m.Handled)
		}
		r.igual("handled", tiene, *ie.Handled)
	}
}

// categorias da las categorías de los breadcrumbs, sin repetir y en orden.
func categorias(raw json.RawMessage) []string {
	type miga struct {
		Category string `json:"category"`
	}
	var lista []miga
	if err := json.Unmarshal(raw, &lista); err != nil {
		var obj struct {
			Values []miga `json:"values"`
		}
		_ = json.Unmarshal(raw, &obj)
		lista = obj.Values
	}
	out := []string{}
	for _, m := range lista {
		if m.Category != "" && !slices.Contains(out, m.Category) {
			out = append(out, m.Category)
		}
	}
	return out
}

func tieneTag(t tagsAPI, clave, valor string) bool {
	for _, tag := range t.Tags {
		if tag.Key != clave {
			continue
		}
		for _, v := range tag.Values {
			if v.Value == valor {
				return true
			}
		}
	}
	return false
}

// esperarIssues espera a que el proyecto tenga al menos n issues, por si algún
// envío llega después de que acabe la app, y devuelve los que haya.
func esperarIssues(ctx context.Context, c api, proyecto string, n int) ([]issueAPI, error) {
	var lista struct {
		Data []issueAPI `json:"data"`
	}
	limite := time.Now().Add(15 * time.Second)
	for {
		ruta := "/api/0/issues/?status=all&limit=100&project=" + url.QueryEscape(proyecto)
		if err := c.get(ctx, ruta, "issues.json", &lista); err != nil {
			return nil, err
		}
		if len(lista.Data) >= n || time.Now().After(limite) {
			return lista.Data, nil
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
}
