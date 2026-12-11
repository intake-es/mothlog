package api

import (
	"net/http"

	"github.com/intake-es/mothlog/internal/store"
)

// RouteInfo es una ruta de la API con el alcance que pide.
type RouteInfo = routeInfo

// Routes son las rutas que registra Register con opts, con su alcance.
func Routes(st *store.Store, opts Options) ([]RouteInfo, error) {
	h, err := register(http.NewServeMux(), st, opts)
	if err != nil {
		return nil, err
	}
	return h.routes, nil
}
