package store

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/intake-es/mothlog/internal/db"
)

// ErrNotOwner: el comentario es de otro.
var ErrNotOwner = errors.New("you can only delete your own comments")

// MaxCommentLen es lo más largo que puede ser un comentario, en caracteres.
const MaxCommentLen = 20000

// Tipos de autor: una persona con sesión en la interfaz o un token de la API o del MCP.
const (
	ActorUser  = "user"
	ActorToken = "token"
)

// Orígenes de un cambio de estado.
const (
	SourceUI     = "ui"
	SourceAPI    = "api"
	SourceMCP    = "mcp"
	SourceIngest = "ingest"
	SourceDeploy = "deploy"
	SourceLinear = ProviderLinear
	SourceGitHub = ProviderGitHub
)

// Actor es quien comenta o cambia el estado.
type Actor struct {
	Name string `json:"name"`
	Kind string `json:"kind"`
	// Via es el cliente de OAuth por el que actuó la persona, si fue por uno.
	Via string `json:"via,omitempty"`
}

// Same dice si a y b son el mismo autor, por el cliente que sea.
func (a Actor) Same(b Actor) bool { return a.Name == b.Name && a.Kind == b.Kind }

func via(a *Actor) *string {
	if a == nil || a.Via == "" {
		return nil
	}
	return &a.Via
}

func actorOf(name, kind, via *string) *Actor {
	if name == nil || kind == nil {
		return nil
	}
	a := &Actor{Name: *name, Kind: *kind}
	if via != nil {
		a.Via = *via
	}
	return a
}

type Comment struct {
	ID        int64     `json:"id"`
	IssueID   int64     `json:"issue_id"`
	Author    Actor     `json:"author"`
	Body      string    `json:"body"`
	CreatedAt time.Time `json:"created_at"`
	// Mine dice si el autor es quien pregunta; solo puede borrar los suyos.
	Mine bool `json:"mine"`
}

// HistoryEntry es un comentario (Type "comment"), un cambio de estado
// ("status"), una asignación ("assignment"), una issue de Linear o GitHub
// creada a mano ("link"), una issue de Linear que Linear dice no encontrar
// ("link_missing"), una fusión ("merge") o una separación ("unmerge") del
// historial de un issue.
type HistoryEntry struct {
	Type string    `json:"type"`
	ID   int64     `json:"id"`
	At   time.Time `json:"at"`
	// Author va vacío en los cambios de la ingesta y de los despliegues.
	Author *Actor `json:"author"`
	// Body y Mine, en los comentarios.
	Body string `json:"body,omitempty"`
	Mine bool   `json:"mine,omitempty"`
	// Source, From, To, Release y Comment, en los cambios de estado. From y
	// To, también en una fusión que cambió el estado del issue que queda.
	Source  string   `json:"source,omitempty"`
	From    string   `json:"from,omitempty"`
	To      string   `json:"to,omitempty"`
	Release *string  `json:"release,omitempty"`
	Comment *Comment `json:"comment,omitempty"`
	// Assignee y Previous, en las asignaciones: a quién se asigna (nil,
	// desasignar) y quién lo llevaba.
	Assignee *Actor `json:"assignee,omitempty"`
	Previous *Actor `json:"previous,omitempty"`
	// Link, en las issues creadas a mano y en las que Linear no encuentra.
	Link *IssueLink `json:"link,omitempty"`
	// Fingerprint, OtherIssueID y OtherTitle, en las fusiones y separaciones:
	// la huella y el otro issue, el absorbido o el que sale o del que sale.
	Fingerprint  string `json:"fingerprint,omitempty"`
	OtherIssueID int64  `json:"other_issue_id,omitempty"`
	OtherTitle   string `json:"other_title,omitempty"`
}

// StatusChange es quién pide un cambio de estado, desde dónde y con qué comentario.
type StatusChange struct {
	Actor   *Actor
	Source  string
	Comment string
}

func validComment(body string) (string, error) {
	body = strings.TrimSpace(body)
	switch {
	case body == "":
		return "", fmt.Errorf("%w: the comment is empty", ErrInvalid)
	case utf8.RuneCountInString(body) > MaxCommentLen:
		return "", fmt.Errorf("%w: the comment is over %d characters", ErrInvalid, MaxCommentLen)
	}
	return body, nil
}

func validActor(a *Actor) error {
	if a == nil || strings.TrimSpace(a.Name) == "" || (a.Kind != ActorUser && a.Kind != ActorToken) {
		return fmt.Errorf("%w: missing author", ErrInvalid)
	}
	return nil
}

func insertComment(ctx context.Context, q Querier, issueID int64, a Actor, body string) (Comment, error) {
	c := Comment{IssueID: issueID, Author: a, Body: body, Mine: true}
	err := q.QueryRow(ctx, `
		INSERT INTO issue_comments (issue_id, author, author_kind, author_via, body) VALUES ($1, $2, $3, $4, $5)
		RETURNING id, created_at`, issueID, a.Name, a.Kind, via(&a), body).Scan(&c.ID, &c.CreatedAt)
	if db.IsForeignKeyViolation(err) {
		return Comment{}, ErrNotFound
	}
	if err != nil {
		return Comment{}, fmt.Errorf("save comment: %w", err)
	}
	return c, nil
}

// AddComment guarda un comentario en Markdown de a en el issue.
func (s *Store) AddComment(ctx context.Context, issueID int64, a Actor, body string) (Comment, error) {
	if err := validActor(&a); err != nil {
		return Comment{}, err
	}
	body, err := validComment(body)
	if err != nil {
		return Comment{}, err
	}
	if err := s.checkIssueVisible(ctx, issueID); err != nil {
		return Comment{}, err
	}
	return insertComment(ctx, s.pool, issueID, a, body)
}

// DeleteComment borra un comentario del issue si es de a.
func (s *Store) DeleteComment(ctx context.Context, issueID, commentID int64, a Actor) error {
	if err := s.checkIssueVisible(ctx, issueID); err != nil {
		return err
	}
	var author, kind string
	err := s.pool.QueryRow(ctx, `SELECT author, author_kind FROM issue_comments WHERE id = $1 AND issue_id = $2`,
		commentID, issueID).Scan(&author, &kind)
	if errors.Is(err, db.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("read comment: %w", err)
	}
	if author != a.Name || kind != a.Kind {
		return ErrNotOwner
	}
	if _, err := s.pool.Exec(ctx, `DELETE FROM issue_comments WHERE id = $1`, commentID); err != nil {
		return fmt.Errorf("delete comment: %w", err)
	}
	return nil
}

// History es el historial del issue, del más viejo al más nuevo: los
// comentarios y los cambios de estado, con el comentario que se dejó con cada
// cambio dentro de él. Mine marca lo que es de viewer (nil, nada).
func (s *Store) History(ctx context.Context, issueID int64, viewer *Actor) ([]HistoryEntry, error) {
	if _, err := s.Issue(ctx, issueID); err != nil {
		return nil, err
	}
	rows, err := s.pool.Query(ctx, `
		SELECT 'status', c.id, c.created_at, c.author, c.author_kind, c.author_via, '', c.source, c.from_status, c.to_status, c.release,
			m.id, m.author, m.author_kind, m.author_via, m.body, m.created_at
		FROM issue_status_changes c LEFT JOIN issue_comments m ON m.id = c.comment_id
		WHERE c.issue_id = $1 AND c.merged_fingerprint IS NULL
			-- El que provoca una fusión sale en la entrada de la fusión, con su de y su a.
			AND c.source <> 'merge'
		UNION ALL
		SELECT 'comment', m.id, m.created_at, m.author, m.author_kind, m.author_via, m.body, '', '', '', NULL,
			NULL, NULL, NULL, NULL, NULL, NULL
		FROM issue_comments m
		WHERE m.issue_id = $1 AND NOT EXISTS (SELECT 1 FROM issue_status_changes c
			WHERE c.comment_id = m.id AND c.issue_id = $1 AND c.merged_fingerprint IS NULL)
		ORDER BY 3, 1 DESC, 2`, issueID)
	if err != nil {
		return nil, fmt.Errorf("read history: %w", err)
	}
	mine := func(a *Actor) bool { return viewer != nil && a != nil && a.Same(*viewer) }
	out, err := db.CollectRows(rows, func(r db.CollectableRow) (HistoryEntry, error) {
		var e HistoryEntry
		var author, kind, authorVia *string
		var cID *int64
		var cAuthor, cKind, cVia, cBody *string
		var cAt *time.Time
		err := r.Scan(&e.Type, &e.ID, &e.At, &author, &kind, &authorVia, &e.Body, &e.Source, &e.From, &e.To, &e.Release,
			&cID, &cAuthor, &cKind, &cVia, &cBody, &cAt)
		if err != nil {
			return e, err
		}
		e.Author = actorOf(author, kind, authorVia)
		if e.Type == "comment" {
			e.Mine = mine(e.Author)
		}
		if cID != nil {
			a := *actorOf(cAuthor, cKind, cVia)
			e.Comment = &Comment{ID: *cID, IssueID: issueID, Author: a, Body: *cBody, CreatedAt: *cAt, Mine: mine(&a)}
		}
		return e, nil
	})
	if err != nil {
		return nil, fmt.Errorf("read history: %w", err)
	}
	assigned, err := s.assignmentHistory(ctx, issueID)
	if err != nil {
		return nil, err
	}
	out = append(out, assigned...)
	merges, err := s.mergeHistory(ctx, issueID)
	if err != nil {
		return nil, err
	}
	out = append(out, merges...)
	links, err := s.IssueLinks(ctx, issueID)
	if err != nil {
		return nil, err
	}
	for _, l := range links {
		if l.Author != nil {
			l := l
			out = append(out, HistoryEntry{Type: "link", ID: l.ID, At: l.CreatedAt, Author: l.Author, Link: &l})
		}
	}
	missing, err := s.missingLinks(ctx, issueID, links)
	if err != nil {
		return nil, err
	}
	out = append(out, missing...)
	slices.SortStableFunc(out, func(a, b HistoryEntry) int { return a.At.Compare(b.At) })
	if out == nil {
		out = []HistoryEntry{}
	}
	return out, nil
}

// missingLinks son las entradas de los enlaces de links cuya issue Linear dijo
// no encontrar, sin autor: lo apunta Mothlog.
func (s *Store) missingLinks(ctx context.Context, issueID int64, links []IssueLink) ([]HistoryEntry, error) {
	if len(links) == 0 {
		return nil, nil
	}
	rows, err := s.pool.Query(ctx, `SELECT id, missing_at FROM issue_links WHERE issue_id = $1 AND missing_at IS NOT NULL`, issueID)
	if err != nil {
		return nil, fmt.Errorf("read missing links: %w", err)
	}
	type missing struct {
		id int64
		at time.Time
	}
	found, err := db.CollectRows(rows, func(r db.CollectableRow) (missing, error) {
		var m missing
		return m, r.Scan(&m.id, &m.at)
	})
	if err != nil {
		return nil, fmt.Errorf("read missing links: %w", err)
	}
	var out []HistoryEntry
	for _, m := range found {
		for _, l := range links {
			if l.ID == m.id {
				l := l
				out = append(out, HistoryEntry{Type: "link_missing", ID: l.ID, At: m.at, Link: &l})
			}
		}
	}
	return out, nil
}

// recordStatusChange apunta un cambio de estado en el historial.
func recordStatusChange(ctx context.Context, q Querier, issueID int64, a *Actor, source, from, to string, release *string, commentID *int64) error {
	var name, kind *string
	if a != nil {
		name, kind = &a.Name, &a.Kind
	}
	_, err := q.Exec(ctx, `
		INSERT INTO issue_status_changes (issue_id, author, author_kind, author_via, source, from_status, to_status, release, comment_id)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)`, issueID, name, kind, via(a), source, from, to, release, commentID)
	if err != nil {
		return fmt.Errorf("record status change: %w", err)
	}
	return nil
}

// RecordRegression apunta en el historial que un evento de release reabrió el
// issue, que estaba en from. Lo llama la ingesta dentro de su transacción.
func RecordRegression(ctx context.Context, q Querier, issueID int64, from, release string) error {
	var rel *string
	if release != "" {
		rel = &release
	}
	if err := enqueueSync(ctx, q, issueID, "open", SourceIngest); err != nil {
		return err
	}
	return recordStatusChange(ctx, q, issueID, nil, SourceIngest, from, "open", rel, nil)
}

var changeSources = []string{SourceUI, SourceAPI, SourceMCP}

// ChangeIssueStatus cambia el estado a mano y lo apunta en el historial con
// quién, desde dónde y, si lo trae, el comentario. Con resolved_next guarda
// la release del último evento, que la ingesta compara para decidir si hay
// regresión. resolved_at guarda desde cuándo está resuelto; en otro estado
// queda vacío. Si el estado y la release no cambian, no apunta nada, y el
// comentario queda como uno suelto.
func (s *Store) ChangeIssueStatus(ctx context.Context, id int64, status string, by StatusChange) (Issue, error) {
	if !slices.Contains(Statuses, status) {
		return Issue{}, fmt.Errorf("%w: status is open, resolved, resolved_next or silenced", ErrInvalid)
	}
	if !slices.Contains(changeSources, by.Source) {
		return Issue{}, fmt.Errorf("%w: change source %q", ErrInvalid, by.Source)
	}
	if err := s.checkIssueVisible(ctx, id); err != nil {
		return Issue{}, err
	}
	comment := ""
	if strings.TrimSpace(by.Comment) != "" {
		if err := validActor(by.Actor); err != nil {
			return Issue{}, err
		}
		var err error
		if comment, err = validComment(by.Comment); err != nil {
			return Issue{}, err
		}
	}
	err := db.BeginFunc(ctx, s.pool, func(tx db.Tx) error {
		_, err := changeStatusTx(ctx, tx, id, status, by, comment, false, by.Source)
		return err
	})
	if err != nil {
		return Issue{}, err
	}
	return s.Issue(ctx, id)
}

// changeStatusTx es ChangeIssueStatus dentro de tx. Con fallbackResolved,
// resolved_next sin release en el último evento se queda en resolved. Si el
// estado cambia de categoría, lo deja para enviar a los enlaces del issue,
// salvo a los del sitio skip.
func changeStatusTx(ctx context.Context, tx db.Tx, id int64, status string, by StatusChange, comment string,
	fallbackResolved bool, skip string) (bool, error) {
	var from string
	var prevRelease *string
	err := tx.QueryRow(ctx, `SELECT status, resolved_in_release FROM issues WHERE id = $1`+tx.Dialect().ForUpdate(), id).Scan(&from, &prevRelease)
	if errors.Is(err, db.ErrNoRows) {
		return false, ErrNotFound
	}
	if err != nil {
		return false, fmt.Errorf("read issue: %w", err)
	}
	var release *string
	if status == "resolved_next" {
		// El último en llegar, no el de timestamp más alto: esa hora la pone el SDK.
		err := tx.QueryRow(ctx, `SELECT NULLIF(release, '') FROM events
			WHERE issue_id = $1 ORDER BY received_at DESC, id DESC LIMIT 1`, id).Scan(&release)
		if err != nil && !errors.Is(err, db.ErrNoRows) {
			return false, fmt.Errorf("latest event release: %w", err)
		}
		if release == nil {
			if !fallbackResolved {
				return false, ErrNoRelease
			}
			status = "resolved"
		}
	}
	if _, err := tx.Exec(ctx, `
		UPDATE issues SET status = $2, resolved_in_release = $3, fixed_in_release = NULL,
			resolved_at = CASE
				WHEN $2 NOT IN ('resolved', 'resolved_next') THEN NULL
				WHEN status IN ('resolved', 'resolved_next') THEN COALESCE(resolved_at, now())
				ELSE now() END
		WHERE id = $1`, id, status, release); err != nil {
		return false, fmt.Errorf("change status: %w", err)
	}
	changed := from != status || !equalPtr(prevRelease, release)
	var commentID *int64
	if comment != "" {
		c, err := insertComment(ctx, tx, id, *by.Actor, comment)
		if err != nil {
			return false, err
		}
		commentID = &c.ID
	}
	if !changed {
		return false, nil
	}
	if StatusCategory(from) != StatusCategory(status) {
		if err := enqueueSync(ctx, tx, id, status, skip); err != nil {
			return false, err
		}
	}
	return true, recordStatusChange(ctx, tx, id, by.Actor, by.Source, from, status, release, commentID)
}

// SetIssueStatus es ChangeIssueStatus sin autor, como desde la API.
func (s *Store) SetIssueStatus(ctx context.Context, id int64, status string) (Issue, error) {
	return s.ChangeIssueStatus(ctx, id, status, StatusChange{Source: SourceAPI})
}

func equalPtr(a, b *string) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

// mergeHistory son las fusiones y separaciones del issue.
func (s *Store) mergeHistory(ctx context.Context, issueID int64) ([]HistoryEntry, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, action, created_at, author, author_kind, author_via, source, fingerprint, other_issue_id, other_title,
			COALESCE(from_status, ''), COALESCE(to_status, '')
		FROM issue_merges WHERE issue_id = $1 ORDER BY created_at, id`, issueID)
	if err != nil {
		return nil, fmt.Errorf("read merge history: %w", err)
	}
	out, err := db.CollectRows(rows, func(r db.CollectableRow) (HistoryEntry, error) {
		var e HistoryEntry
		var author, kind, authorVia *string
		err := r.Scan(&e.ID, &e.Type, &e.At, &author, &kind, &authorVia, &e.Source, &e.Fingerprint, &e.OtherIssueID, &e.OtherTitle,
			&e.From, &e.To)
		e.Author = actorOf(author, kind, authorVia)
		return e, err
	})
	if err != nil {
		return nil, fmt.Errorf("read merge history: %w", err)
	}
	return out, nil
}
