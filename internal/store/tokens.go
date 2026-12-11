package store

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/intake-es/mothlog/internal/db"
)

// TokenPrefix va delante de los tokens de la API.
const TokenPrefix = "ml_"

// LegacyTokenPrefix es el de los tokens creados antes del nombre Mothlog, que
// siguen valiendo.
const LegacyTokenPrefix = "ie_"

// IsAPIToken dice si secret tiene la forma de un token de la API, nuevo o de antes.
func IsAPIToken(secret string) bool {
	return strings.HasPrefix(secret, TokenPrefix) || strings.HasPrefix(secret, LegacyTokenPrefix)
}

// ErrNameTaken: el nombre ya es de un token, aunque esté revocado, o el
// login de una persona.
var ErrNameTaken = errors.New("that name is already taken")

type Token struct {
	ID         int64      `json:"id"`
	Name       string     `json:"name"`
	CreatedAt  time.Time  `json:"created_at"`
	LastUsedAt *time.Time `json:"last_used_at"`
	RevokedAt  *time.Time `json:"revoked_at"`
	// Scope es read, write o admin.
	Scope string `json:"scope"`
	// Projects son los proyectos que ve; nil, todos.
	Projects []int64 `json:"projects"`
	// ExpiresAt es cuándo deja de valer; nil, nunca.
	ExpiresAt *time.Time `json:"expires_at"`
	// CreatedBy es el login de quien lo creó; nil en los de la línea de
	// órdenes sin --owner y en los de antes de los permisos.
	CreatedBy *string `json:"created_by"`
}

// Expired dice si el token ha caducado en now.
func (t Token) Expired(now time.Time) bool { return t.ExpiresAt != nil && !now.Before(*t.ExpiresAt) }

// TokenInput es lo que se elige al crear un token.
type TokenInput struct {
	Name string
	// Scope es read, write o admin.
	Scope string
	// Projects son los proyectos que verá; nil, todos.
	Projects []int64
	// ExpiresAt, si no es nil, tiene que ser futuro.
	ExpiresAt *time.Time
	// CreatedBy es el login de quien lo crea; vacío, nadie.
	CreatedBy string
}

func hashToken(secret string) []byte {
	h := sha256.Sum256([]byte(secret))
	return h[:]
}

// CreateToken crea un token admin, para todos los proyectos, sin caducidad
// ni dueño, como eran todos antes de los permisos.
func (s *Store) CreateToken(ctx context.Context, name string) (Token, string, error) {
	return s.NewToken(ctx, TokenInput{Name: name, Scope: ScopeAdmin})
}

// NewToken guarda solo el sha256; el token en claro se devuelve una vez.
func (s *Store) NewToken(ctx context.Context, in TokenInput) (Token, string, error) {
	name := strings.TrimSpace(in.Name)
	if name == "" {
		return Token{}, "", fmt.Errorf("%w: the token needs a name", ErrInvalid)
	}
	if !ValidScope(in.Scope) {
		return Token{}, "", fmt.Errorf("%w: the scope is read, write or admin", ErrInvalid)
	}
	if in.ExpiresAt != nil && !in.ExpiresAt.After(time.Now()) {
		return Token{}, "", fmt.Errorf("%w: the expiry date has to be in the future", ErrInvalid)
	}
	projects, err := s.normalizeProjects(ctx, in.Projects)
	if err != nil {
		return Token{}, "", err
	}
	var owner *string
	if in.CreatedBy != "" {
		owner = &in.CreatedBy
	}
	var expires *time.Time
	if in.ExpiresAt != nil {
		e := in.ExpiresAt.UTC().Truncate(time.Microsecond)
		expires = &e
	}
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return Token{}, "", err
	}
	secret := TokenPrefix + base64.RawURLEncoding.EncodeToString(b)
	t := Token{Name: name, Scope: in.Scope, Projects: projects, ExpiresAt: expires, CreatedBy: owner}
	err = db.BeginFunc(ctx, s.pool, func(tx db.Tx) error {
		// Asignar, assigned: y borrar comentarios distinguen a personas y
		// tokens por su nombre: uno nuevo no puede llamarse como una persona
		// ni como otro token, ni siquiera revocado, que seguiría siendo autor
		// de lo suyo. Se comprueba y se guarda con el bloqueo puesto, para que
		// dos que se crean a la vez con nombres que solo cambian en
		// mayúsculas no pasen los dos; en SQLite la transacción ya va de una
		// en una.
		if _, err := tx.Exec(ctx, db.ByEngine(tx.Dialect(),
			`SELECT pg_advisory_xact_lock(hashtext('api_tokens.name'))`, `SELECT 1`)); err != nil {
			return err
		}
		if err := tokenNameFree(ctx, tx, name); err != nil {
			return err
		}
		return tx.QueryRow(ctx, `
			INSERT INTO api_tokens (name, token_sha256, scope, projects, expires_at, created_by)
			VALUES ($1, $2, $3, $4, $5, $6) RETURNING id, created_at`,
			name, hashToken(secret), in.Scope, joinProjects(projects), expires, owner).Scan(&t.ID, &t.CreatedAt)
	})
	if errors.Is(err, ErrNameTaken) {
		return Token{}, "", err
	}
	if db.IsUniqueViolation(err) {
		return Token{}, "", ErrNameTaken
	}
	if db.IsForeignKeyViolation(err) {
		return Token{}, "", fmt.Errorf("%w: nobody has signed in with the login %q", ErrInvalid, in.CreatedBy)
	}
	if err != nil {
		return Token{}, "", fmt.Errorf("create token: %w", err)
	}
	return t, secret, nil
}

// tokenNameFree es ErrNameTaken si name, sin mirar mayúsculas, es o fue el
// de un token, o es el login de una persona.
func tokenNameFree(ctx context.Context, q Querier, name string) error {
	var clash string
	err := q.QueryRow(ctx, `
		SELECT 'token' FROM api_tokens WHERE lower(name) = lower($1)
		UNION ALL SELECT 'person' FROM people WHERE lower(login) = lower($1)
		LIMIT 1`, name).Scan(&clash)
	switch {
	case errors.Is(err, db.ErrNoRows):
		return nil
	case err != nil:
		return err
	case clash == "token":
		return fmt.Errorf("%w: a token has or had it", ErrNameTaken)
	}
	return fmt.Errorf("%w: it is a person's login", ErrNameTaken)
}

const tokenColumns = `id, name, created_at, last_used_at, revoked_at, scope, projects, expires_at, created_by`

func scanToken(r db.Row) (Token, error) {
	var t Token
	var projects *string
	err := r.Scan(&t.ID, &t.Name, &t.CreatedAt, &t.LastUsedAt, &t.RevokedAt, &t.Scope, &projects, &t.ExpiresAt, &t.CreatedBy)
	t.Projects = splitProjects(projects)
	return t, err
}

// ListTokens son todos los tokens, los activos primero, por nombre.
func (s *Store) ListTokens(ctx context.Context) ([]Token, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT `+tokenColumns+`
		FROM api_tokens ORDER BY revoked_at IS NOT NULL, `+s.pool.Dialect().Collate("name")+`, id`)
	if err != nil {
		return nil, fmt.Errorf("list tokens: %w", err)
	}
	return db.CollectRows(rows, func(r db.CollectableRow) (Token, error) { return scanToken(r) })
}

// TokenByID es el token id, revocado o no.
func (s *Store) TokenByID(ctx context.Context, id int64) (Token, error) {
	t, err := scanToken(s.pool.QueryRow(ctx, `SELECT `+tokenColumns+` FROM api_tokens WHERE id = $1`, id))
	if errors.Is(err, db.ErrNoRows) {
		return Token{}, ErrNotFound
	}
	if err != nil {
		return Token{}, fmt.Errorf("read token: %w", err)
	}
	return t, nil
}

// RevokeToken revoca el token activo con ese nombre.
func (s *Store) RevokeToken(ctx context.Context, name string) error {
	tag, err := s.pool.Exec(ctx,
		`UPDATE api_tokens SET revoked_at = now() WHERE name = $1 AND revoked_at IS NULL`, name)
	if err != nil {
		return fmt.Errorf("revoke token: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// RevokeTokenByID revoca el token id si sigue activo.
func (s *Store) RevokeTokenByID(ctx context.Context, id int64) error {
	tag, err := s.pool.Exec(ctx,
		`UPDATE api_tokens SET revoked_at = now() WHERE id = $1 AND revoked_at IS NULL`, id)
	if err != nil {
		return fmt.Errorf("revoke token: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// RevokeTokensOf revoca los tokens activos que creó login y dice cuántos.
func (s *Store) RevokeTokensOf(ctx context.Context, login string, at time.Time) (int64, error) {
	tag, err := s.pool.Exec(ctx,
		`UPDATE api_tokens SET revoked_at = $2 WHERE created_by = $1 AND revoked_at IS NULL`, login, at)
	if err != nil {
		return 0, fmt.Errorf("revoke tokens: %w", err)
	}
	return tag.RowsAffected(), nil
}

// Authenticate devuelve el token activo y sin caducar que corresponde a
// secret, o ErrNotFound.
func (s *Store) Authenticate(ctx context.Context, secret string) (Token, error) {
	if !IsAPIToken(secret) {
		return Token{}, ErrNotFound
	}
	t, err := scanToken(s.pool.QueryRow(ctx, `
		SELECT `+tokenColumns+`
		FROM api_tokens WHERE token_sha256 = $1 AND revoked_at IS NULL AND (expires_at IS NULL OR expires_at > $2)`,
		hashToken(secret), time.Now()))
	if errors.Is(err, db.ErrNoRows) {
		return Token{}, ErrNotFound
	}
	if err != nil {
		return Token{}, fmt.Errorf("find token: %w", err)
	}
	// Como mucho una escritura por minuto y token.
	if t.LastUsedAt == nil || time.Since(*t.LastUsedAt) > time.Minute {
		if _, err := s.pool.Exec(ctx, `UPDATE api_tokens SET last_used_at = now() WHERE id = $1`, t.ID); err != nil {
			return Token{}, fmt.Errorf("mark token use: %w", err)
		}
	}
	return t, nil
}
