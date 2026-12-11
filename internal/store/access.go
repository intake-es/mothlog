package store

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/intake-es/mothlog/internal/db"
)

// Roles de las personas: un miembro ve, comenta, asigna y cambia estados; un
// administrador gestiona además proyectos, filtros, reglas de aviso,
// resúmenes, monitores, integraciones, personas y tokens.
const (
	RoleAdmin  = "admin"
	RoleMember = "member"
)

// Alcances de los tokens, de menos a más: leer; además comentar, asignar y
// cambiar estados; y además lo del rol de administrador.
const (
	ScopeRead  = "read"
	ScopeWrite = "write"
	ScopeAdmin = "admin"
)

// ErrLastAdmin: quitarle el rol dejaría la instalación sin administradores.
var ErrLastAdmin = errors.New("there has to be at least one admin")

// ValidScope dice si s es read, write o admin.
func ValidScope(s string) bool { return scopeRank(s) > 0 }

func scopeRank(s string) int {
	switch s {
	case ScopeRead:
		return 1
	case ScopeWrite:
		return 2
	case ScopeAdmin:
		return 3
	}
	return 0
}

// ScopeAllows dice si quien tiene el alcance have puede hacer lo que pide need.
func ScopeAllows(have, need string) bool {
	return scopeRank(have) > 0 && scopeRank(have) >= scopeRank(need)
}

// RoleScope es el alcance de una persona según su rol.
func RoleScope(role string) string {
	if role == RoleAdmin {
		return ScopeAdmin
	}
	return ScopeWrite
}

type projectScopeKey struct{}

// WithProjects limita lo que se lee y se cambia con ctx a los proyectos ids:
// los demás no existen para quien llama, ni en las listas ni en las
// búsquedas. nil es sin límite; un slice vacío, ninguno.
func WithProjects(ctx context.Context, ids []int64) context.Context {
	if ids == nil {
		return ctx
	}
	return context.WithValue(ctx, projectScopeKey{}, slices.Clone(ids))
}

// ProjectsFrom son los proyectos a los que WithProjects limita ctx; ok es
// false si no hay límite.
func ProjectsFrom(ctx context.Context) (ids []int64, ok bool) {
	ids, ok = ctx.Value(projectScopeKey{}).([]int64)
	return ids, ok
}

// ProjectVisible dice si ctx deja ver el proyecto id.
func ProjectVisible(ctx context.Context, id int64) bool {
	ids, ok := ProjectsFrom(ctx)
	return !ok || slices.Contains(ids, id)
}

// projectScopeSQL es la condición que deja solo los proyectos de ctx en la
// columna col, con AND delante, o nada si no hay límite. Los ids son números:
// van tal cual en el SQL.
func projectScopeSQL(ctx context.Context, col string) string {
	ids, ok := ProjectsFrom(ctx)
	if !ok {
		return ""
	}
	if len(ids) == 0 {
		return " AND 1 = 0"
	}
	parts := make([]string, len(ids))
	for i, id := range ids {
		parts[i] = strconv.FormatInt(id, 10)
	}
	return " AND " + col + " IN (" + strings.Join(parts, ", ") + ")"
}

// checkIssueVisible es ErrNotFound si el issue es de un proyecto que ctx no
// deja ver. Sin límite no consulta nada.
func (s *Store) checkIssueVisible(ctx context.Context, issueID int64) error {
	if _, ok := ProjectsFrom(ctx); !ok {
		return nil
	}
	var projectID int64
	err := s.pool.QueryRow(ctx, `SELECT project_id FROM issues WHERE id = $1`, issueID).Scan(&projectID)
	if errors.Is(err, db.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("read issue: %w", err)
	}
	if !ProjectVisible(ctx, projectID) {
		return ErrNotFound
	}
	return nil
}

// joinProjects guarda una lista de proyectos como api_tokens.projects: nil,
// todos (NULL).
func joinProjects(ids []int64) *string {
	if ids == nil {
		return nil
	}
	parts := make([]string, len(ids))
	for i, id := range ids {
		parts[i] = strconv.FormatInt(id, 10)
	}
	s := strings.Join(parts, " ")
	return &s
}

// splitProjects lee api_tokens.projects: NULL, todos (nil).
func splitProjects(s *string) []int64 {
	if s == nil {
		return nil
	}
	out := []int64{}
	for f := range strings.FieldsSeq(*s) {
		if id, err := strconv.ParseInt(f, 10, 64); err == nil {
			out = append(out, id)
		}
	}
	return out
}

// normalizeProjects ordena y quita repetidos; comprueba que existan.
func (s *Store) normalizeProjects(ctx context.Context, ids []int64) ([]int64, error) {
	if ids == nil {
		return nil, nil
	}
	out := slices.Clone(ids)
	slices.Sort(out)
	out = slices.Compact(out)
	if len(out) == 0 {
		return nil, fmt.Errorf("%w: choose at least one project, or all of them", ErrInvalid)
	}
	for _, id := range out {
		if _, err := s.ProjectByID(ctx, id); errors.Is(err, ErrNotFound) {
			return nil, fmt.Errorf("%w: there is no project %d", ErrInvalid, id)
		} else if err != nil {
			return nil, err
		}
	}
	return out, nil
}

// PersonRole es el rol de login; ErrNotFound si no hay nadie con ese login.
func (s *Store) PersonRole(ctx context.Context, login string) (string, error) {
	var role string
	err := s.pool.QueryRow(ctx, `SELECT role FROM people WHERE login = $1`, login).Scan(&role)
	if errors.Is(err, db.ErrNoRows) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", fmt.Errorf("read role: %w", err)
	}
	return role, nil
}

// SetRole cambia el rol de la persona login (sin mirar mayúsculas) y devuelve
// su login guardado. No deja quitar el rol al último administrador.
func (s *Store) SetRole(ctx context.Context, login, role string) (string, error) {
	if role != RoleAdmin && role != RoleMember {
		return "", fmt.Errorf("%w: the role is admin or member", ErrInvalid)
	}
	var got string
	err := db.BeginFunc(ctx, s.pool, func(tx db.Tx) error {
		// Se bloquean antes las filas de los administradores: si dos se quitan
		// el rol a la vez, el segundo espera al primero y cuenta ya sin él. En
		// SQLite la transacción entera ya va de una en una.
		rows, err := tx.Query(ctx, `SELECT login FROM people WHERE role = 'admin' ORDER BY login`+tx.Dialect().ForUpdate())
		if err != nil {
			return err
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		var current string
		err = tx.QueryRow(ctx, `SELECT login, role FROM people WHERE lower(login) = lower($1)`, login).Scan(&got, &current)
		if errors.Is(err, db.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if current == role {
			return nil
		}
		if _, err := tx.Exec(ctx, `UPDATE people SET role = $2 WHERE login = $1`, got, role); err != nil {
			return err
		}
		// Se cuenta después de cambiarlo, dentro de la transacción y con las
		// filas bloqueadas: dos que se quitan el rol a la vez no dejan la
		// instalación sin nadie.
		var admins int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM people WHERE role = 'admin'`).Scan(&admins); err != nil {
			return err
		}
		if admins == 0 {
			return ErrLastAdmin
		}
		return nil
	})
	if errors.Is(err, ErrNotFound) || errors.Is(err, ErrLastAdmin) {
		return "", err
	}
	if err != nil {
		return "", fmt.Errorf("set role: %w", err)
	}
	return got, nil
}

// promoteIfFirst hace administradora a login si no hay ninguna: en una
// instalación nueva, la primera que entra. Se mira si hay administradores y
// no si hay más personas: si las dos primeras entran a la vez, cada una ve a
// la otra, y así al menos una (o las dos) queda como administradora.
func promoteIfFirst(ctx context.Context, q Querier, login string) error {
	_, err := q.Exec(ctx, `
		UPDATE people SET role = 'admin'
		WHERE login = $1 AND NOT EXISTS (SELECT 1 FROM people WHERE role = 'admin')`, login)
	if err != nil {
		return fmt.Errorf("first admin: %w", err)
	}
	return nil
}

// RevokePerson quita el acceso a login: sus sesiones dejan de valer desde at,
// y se revocan sus concesiones del MCP y los tokens que creó. Devuelve el
// login guardado y cuántas concesiones y tokens ha revocado.
func (s *Store) RevokePerson(ctx context.Context, login string, at time.Time) (got string, grants, tokens int64, err error) {
	got, err = s.RevokeSessions(ctx, login, at)
	if err != nil {
		return "", 0, 0, err
	}
	if grants, err = s.RevokeOAuthGrantsOf(ctx, got, at); err != nil {
		return "", 0, 0, err
	}
	if tokens, err = s.RevokeTokensOf(ctx, got, at); err != nil {
		return "", 0, 0, err
	}
	return got, grants, tokens, nil
}
