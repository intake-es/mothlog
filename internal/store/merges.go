package store

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/intake-es/mothlog/internal/db"
	"github.com/intake-es/mothlog/internal/event"
)

// SourceCLI es la línea de órdenes, que fusiona y separa sin autor.
const SourceCLI = "cli"

// SourceMerge es el origen del cambio de estado que provoca fusionar: el que
// queda se reabre si los estados no coincidían.
const SourceMerge = "merge"

var mergeSources = []string{SourceUI, SourceAPI, SourceMCP, SourceCLI}

// MaxMerge es cuántos issues se pueden fusionar de una vez en otro.
const MaxMerge = 100

// MergeChange es quién fusiona o separa y desde dónde.
type MergeChange struct {
	Actor  *Actor
	Source string
}

// TagPair es una etiqueta de un evento, como las cuenta la ingesta.
type TagPair struct{ Key, Value string }

// TagsFunc da las etiquetas que la ingesta cuenta de un evento.
type TagsFunc func(*event.Event) []TagPair

// MergedFingerprint es la huella de un issue fusionado en otro.
type MergedFingerprint struct {
	Fingerprint     string `json:"fingerprint"`
	GroupingVersion int    `json:"grouping_version"`
	// OriginIssueID es el id que tenía el issue absorbido; al separarla vuelve
	// a ese id si nadie lo usa.
	OriginIssueID int64  `json:"origin_issue_id"`
	Title         string `json:"title"`
	Culprit       string `json:"culprit"`
	// Count, FirstSeen y LastSeen son los de los eventos que han llegado con
	// esta huella, también los de antes de fusionarla.
	Count     int64     `json:"count"`
	FirstSeen time.Time `json:"first_seen"`
	LastSeen  time.Time `json:"last_seen"`
	MergedAt  time.Time `json:"merged_at"`
	// Status es el estado que tenía el issue absorbido; al separar la huella
	// vuelve a él (abierto si es resuelto y han llegado eventos después).
	Status string `json:"status"`
}

// MergedCount son los eventos que han llegado en un lote con una huella fusionada.
type MergedCount struct {
	ProjectID   int64
	Fingerprint string
	Count       int64
	First, Last time.Time
}

// CountMergedFingerprint suma n eventos a la huella fusionada. Lo llama la
// ingesta dentro de su transacción.
func CountMergedFingerprint(ctx context.Context, q Querier, projectID int64, fp string, n int64, first, last time.Time) error {
	d := q.Dialect()
	_, err := q.Exec(ctx, `
		UPDATE issue_fingerprints SET event_count = event_count + $3,
			first_seen = `+d.Least("first_seen", "$4")+`, last_seen = `+d.Greatest("last_seen", "$5")+`
		WHERE project_id = $1 AND fingerprint = $2`, projectID, fp, n, first, last)
	if err != nil {
		return fmt.Errorf("count merged fingerprint: %w", err)
	}
	return nil
}

// CountMergedQuery es CountMergedFingerprint para un lote, para un db.Batch.
func CountMergedQuery(d db.Dialect, cs []MergedCount) (string, []any) {
	n := len(cs)
	projects, counts := make([]int64, n), make([]int64, n)
	fps := make([]string, n)
	first, last := make([]time.Time, n), make([]time.Time, n)
	for i, c := range cs {
		projects[i], fps[i], counts[i], first[i], last[i] = c.ProjectID, c.Fingerprint, c.Count, c.First, c.Last
	}
	return `
		UPDATE issue_fingerprints AS f SET event_count = f.event_count + c.n,
			first_seen = ` + d.Least("f.first_seen", "c.first_seen") + `,
			last_seen = ` + d.Greatest("f.last_seen", "c.last_seen") + `
		FROM ` + d.Unnest("c", 1, "project_id bigint", "fingerprint text", "n bigint", "first_seen timestamptz", "last_seen timestamptz") + `
		WHERE f.project_id = c.project_id AND f.fingerprint = c.fingerprint`,
		[]any{projects, fps, counts, first, last}
}

// MergedFingerprints son las huellas fusionadas en el issue, la última primero.
func (s *Store) MergedFingerprints(ctx context.Context, issueID int64) ([]MergedFingerprint, error) {
	if _, err := s.Issue(ctx, issueID); err != nil {
		return nil, err
	}
	rows, err := s.pool.Query(ctx, `
		SELECT fingerprint, grouping_version, origin_issue_id, title, culprit, event_count, first_seen, last_seen, merged_at, status
		FROM issue_fingerprints WHERE issue_id = $1
		ORDER BY merged_at DESC, origin_issue_id DESC`, issueID)
	if err != nil {
		return nil, fmt.Errorf("read merged fingerprints: %w", err)
	}
	out, err := db.CollectRows(rows, func(r db.CollectableRow) (MergedFingerprint, error) {
		var f MergedFingerprint
		err := r.Scan(&f.Fingerprint, &f.GroupingVersion, &f.OriginIssueID, &f.Title, &f.Culprit, &f.Count, &f.FirstSeen, &f.LastSeen, &f.MergedAt, &f.Status)
		return f, err
	})
	if err != nil {
		return nil, fmt.Errorf("read merged fingerprints: %w", err)
	}
	if out == nil {
		out = []MergedFingerprint{}
	}
	return out, nil
}

// ResolveIssueID da el issue al que lleva id: él mismo si existe y, si se
// fusionó en otro, el issue en que está ahora su huella. ErrNotFound si no
// es ninguno de los dos o si es de un proyecto que ctx no deja ver.
func (s *Store) ResolveIssueID(ctx context.Context, id int64) (int64, error) {
	var to int64
	err := s.pool.QueryRow(ctx, `
		SELECT COALESCE((SELECT id FROM issues WHERE id = $1`+projectScopeSQL(ctx, "project_id")+`),
			(SELECT issue_id FROM issue_fingerprints WHERE origin_issue_id = $1`+projectScopeSQL(ctx, "project_id")+`), 0)`, id).Scan(&to)
	if err != nil {
		return 0, fmt.Errorf("resolve issue: %w", err)
	}
	if to == 0 {
		return 0, ErrNotFound
	}
	return to, nil
}

func validMergeChange(by MergeChange) error {
	if !slices.Contains(mergeSources, by.Source) {
		return fmt.Errorf("%w: change source %q", ErrInvalid, by.Source)
	}
	if by.Actor != nil {
		return validActor(by.Actor)
	}
	return nil
}

type mergeIssue struct {
	id, projectID              int64
	fingerprint                string
	groupingVersion            int
	title, culprit, typ, level string
	count, users               int64
	firstSeen, lastSeen        time.Time
	firstRelease               *string
	status                     string
	resolvedIn, fixedIn        *string
	resolvedAt                 *time.Time
	assignee, assigneeKind     *string
	assigneeTokenID            *int64
	assignedAt                 *time.Time
	// ownFirstSeen es la primera vez por su propia huella, si se ha fusionado
	// algo en él.
	ownFirstSeen *time.Time
}

const mergeIssueColumns = `id, project_id, fingerprint, grouping_version, title, culprit, type, level, event_count, user_count,
	first_seen, last_seen, first_release, status, resolved_in_release, fixed_in_release, resolved_at,
	assignee, assignee_kind, assignee_token_id, assigned_at, own_first_seen`

func scanMergeIssue(r db.Row) (mergeIssue, error) {
	var m mergeIssue
	err := r.Scan(&m.id, &m.projectID, &m.fingerprint, &m.groupingVersion, &m.title, &m.culprit, &m.typ, &m.level, &m.count, &m.users,
		&m.firstSeen, &m.lastSeen, &m.firstRelease, &m.status, &m.resolvedIn, &m.fixedIn, &m.resolvedAt,
		&m.assignee, &m.assigneeKind, &m.assigneeTokenID, &m.assignedAt, &m.ownFirstSeen)
	return m, err
}

// ownFirst es la primera vez que se vio el issue por su propia huella.
func (m mergeIssue) ownFirst() time.Time {
	if m.ownFirstSeen != nil {
		return *m.ownFirstSeen
	}
	return m.firstSeen
}

// mergedStatus es el estado del issue que queda: el suyo si todos tienen el
// mismo, y resueltos también en la misma release, y, si no, abierto. Así
// fusionar nunca esconde un error que estaba abierto (en uno silenciado o
// resuelto) ni hace que los eventos de uno silenciado reabran como regresión
// uno resuelto; ni, con dos resueltos en releases distintas, que los eventos
// de uno reabran el otro con una regresión falsa o que se escondan los que
// habrían reabierto el absorbido.
func mergedStatus(issues []mergeIssue, target mergeIssue) string {
	for _, m := range issues {
		if m.status != target.status || !equalPtr(m.reopenRelease(), target.reopenRelease()) {
			return "open"
		}
	}
	return target.status
}

// reopenRelease es la release con la que ReopenTransition decide si un evento
// reabre el issue: fixed_in_release si está resuelto (sin ella, a mano,
// cualquier evento lo reabre) y resolved_in_release en resolved_next.
func (m mergeIssue) reopenRelease() *string {
	switch m.status {
	case "resolved":
		return m.fixedIn
	case "resolved_next":
		return m.resolvedIn
	}
	return nil
}

// statusMove es el cambio de estado que trae una fusión o una separación;
// vacío si no cambia.
type statusMove struct{ from, to string }

func (c statusMove) args() (*string, *string) {
	if c.from == c.to {
		return nil, nil
	}
	return &c.from, &c.to
}

// MergeIssues fusiona los issues sources en target: sus eventos, recuentos,
// etiquetas, usuarios, enlaces a Linear y GitHub, comentarios y avisos
// pendientes pasan a target, y sus huellas también, así que los eventos que
// lleguen con ellas irán a target. Su historial de estados y asignaciones, su
// estado y su asignado se guardan con su huella, sin salir en target, y
// vuelven al separarla. Los issues absorbidos se borran; su id lleva a target
// (ResolveIssueID). Si los estados no coinciden, o las releases en que se
// resolvieron (mergedStatus), target queda abierto. Cada
// uno queda en el historial de target con quién lo fusionó. Devuelve target.
func (s *Store) MergeIssues(ctx context.Context, target int64, sources []int64, by MergeChange) (Issue, error) {
	if err := validMergeChange(by); err != nil {
		return Issue{}, err
	}
	var srcs []int64
	for _, id := range sources {
		if id == target {
			return Issue{}, fmt.Errorf("%w: an issue can't be merged into itself", ErrInvalid)
		}
		if !slices.Contains(srcs, id) {
			srcs = append(srcs, id)
		}
	}
	switch {
	case len(srcs) == 0:
		return Issue{}, fmt.Errorf("%w: give at least one issue to merge", ErrInvalid)
	case len(srcs) > MaxMerge:
		return Issue{}, fmt.Errorf("%w: at most %d issues can be merged at once", ErrInvalid, MaxMerge)
	}
	err := db.BeginFunc(ctx, s.pool, func(tx db.Tx) error {
		d := tx.Dialect()
		// Un issue de un proyecto que ctx no deja ver no existe para quien llama.
		rows, err := tx.Query(ctx, `SELECT `+mergeIssueColumns+` FROM issues WHERE `+d.InList("id", "$1")+projectScopeSQL(ctx, "project_id")+`
			ORDER BY id`+d.ForUpdate(), append([]int64{target}, srcs...))
		if err != nil {
			return fmt.Errorf("read issues: %w", err)
		}
		found, err := db.CollectRows(rows, func(r db.CollectableRow) (mergeIssue, error) { return scanMergeIssue(r) })
		if err != nil {
			return fmt.Errorf("read issues: %w", err)
		}
		if len(found) != len(srcs)+1 {
			return ErrNotFound
		}
		var t mergeIssue
		for _, m := range found {
			if m.id == target {
				t = m
			}
		}
		for _, m := range found {
			if m.projectID != t.projectID {
				return fmt.Errorf("%w: only issues of the same project can be merged", ErrInvalid)
			}
		}
		status := mergedStatus(found, t)
		move := statusMove{t.status, status}
		own := t.ownFirst()
		for _, m := range found {
			if m.id == target {
				continue
			}
			if err := mergeOne(ctx, tx, &t, m, by, move); err != nil {
				return err
			}
			// El cambio de estado va en la primera entrada del historial.
			move = statusMove{}
		}
		_, err = tx.Exec(ctx, `
			UPDATE issues SET event_count = $2, user_count = $3, first_seen = $4, last_seen = $5, first_release = $6,
				own_first_seen = $7, status = $8,
				resolved_in_release = CASE WHEN $9 THEN NULL ELSE resolved_in_release END,
				fixed_in_release = CASE WHEN $9 THEN NULL ELSE fixed_in_release END,
				resolved_at = CASE WHEN $9 THEN NULL ELSE resolved_at END
			WHERE id = $1`, t.id, t.count, t.users, t.firstSeen, t.lastSeen, t.firstRelease, own, status, status != t.status)
		if err != nil {
			return fmt.Errorf("update merged issue: %w", err)
		}
		if status != t.status {
			// Como cualquier cambio de estado, con quien fusionó; el historial lo
			// enseña en la entrada de la fusión.
			if err := recordStatusChange(ctx, tx, t.id, by.Actor, SourceMerge, t.status, status, nil, nil); err != nil {
				return err
			}
			// Como una regresión: las issues de Linear y GitHub se reabren.
			return enqueueSync(ctx, tx, t.id, status, SourceMerge)
		}
		return nil
	})
	if err != nil {
		return Issue{}, err
	}
	return s.Issue(ctx, target)
}

// mergeOne pasa el issue src a t dentro de tx y suma a t sus recuentos.
func mergeOne(ctx context.Context, tx db.Tx, t *mergeIssue, src mergeIssue, by MergeChange, move statusMove) error {
	d := tx.Dialect()
	// Lo que no han traído sus huellas fusionadas es de su propia huella.
	var ofMerged int64
	if err := tx.QueryRow(ctx, `SELECT CAST(COALESCE(sum(event_count), 0) AS bigint) FROM issue_fingerprints WHERE issue_id = $1`,
		src.id).Scan(&ofMerged); err != nil {
		return fmt.Errorf("read merged fingerprints: %w", err)
	}
	var overlap int64
	if err := tx.QueryRow(ctx, `
		SELECT count(*) FROM issue_users a JOIN issue_users b ON b.issue_id = $2 AND b.user_hash = a.user_hash
		WHERE a.issue_id = $1`, src.id, t.id).Scan(&overlap); err != nil {
		return fmt.Errorf("count shared users: %w", err)
	}
	steps := []struct {
		what string
		sql  string
		args []any
	}{
		{"keep fingerprint", `
			INSERT INTO issue_fingerprints (project_id, fingerprint, issue_id, grouping_version, origin_issue_id, title, culprit, type,
				level, first_release, event_count, first_seen, last_seen, status, resolved_in_release, fixed_in_release, resolved_at,
				assignee, assignee_kind, assignee_token_id, assigned_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20, $21)`,
			[]any{src.projectID, src.fingerprint, t.id, src.groupingVersion, src.id, src.title, src.culprit, src.typ, src.level,
				src.firstRelease, max(src.count-ofMerged, 0), src.ownFirst(), src.lastSeen, src.status, src.resolvedIn, src.fixedIn,
				src.resolvedAt, src.assignee, src.assigneeKind, src.assigneeTokenID, src.assignedAt}},
		{"move merged fingerprints", `UPDATE issue_fingerprints SET issue_id = $2 WHERE issue_id = $1`, []any{src.id, t.id}},
		// Los usuarios que ya tenía t: al separar la huella se quedan en t
		// aunque la retención haya borrado los eventos en que salían.
		{"keep shared users", `
			INSERT INTO issue_fingerprint_users (project_id, fingerprint, user_hash)
			SELECT $3, $4, a.user_hash FROM issue_users a JOIN issue_users b ON b.issue_id = $2 AND b.user_hash = a.user_hash
			WHERE a.issue_id = $1`, []any{src.id, t.id, src.projectID, src.fingerprint}},
		{"move events", `UPDATE events SET issue_id = $2, fingerprint = COALESCE(fingerprint, $3) WHERE issue_id = $1`,
			[]any{src.id, t.id, src.fingerprint}},
		{"move stats", `
			INSERT INTO issue_stats (issue_id, project_id, release, environment, first_seen, last_seen, event_count, regressed_at)
			SELECT $2, project_id, release, environment, first_seen, last_seen, event_count, regressed_at
			FROM issue_stats WHERE issue_id = $1
			ON CONFLICT (issue_id, release, environment) DO UPDATE SET
				event_count = issue_stats.event_count + EXCLUDED.event_count,
				first_seen = ` + d.Least("issue_stats.first_seen", "EXCLUDED.first_seen") + `,
				last_seen = ` + d.Greatest("issue_stats.last_seen", "EXCLUDED.last_seen") + `,
				regressed_at = ` + d.Greatest("issue_stats.regressed_at", "EXCLUDED.regressed_at"), []any{src.id, t.id}},
		{"move tags", `
			INSERT INTO issue_tag_values (issue_id, key, value, count, last_seen)
			SELECT $2, key, value, count, last_seen FROM issue_tag_values WHERE issue_id = $1
			ON CONFLICT (issue_id, key, value) DO UPDATE SET
				count = issue_tag_values.count + EXCLUDED.count,
				last_seen = ` + d.Greatest("issue_tag_values.last_seen", "EXCLUDED.last_seen"), []any{src.id, t.id}},
		{"move users", `
			INSERT INTO issue_users (issue_id, user_hash) SELECT $2, user_hash FROM issue_users WHERE issue_id = $1
			ON CONFLICT DO NOTHING`, []any{src.id, t.id}},
		// Un enlace a la misma issue de fuera que ya tiene t se va con src.
		{"move links", `
			UPDATE issue_links SET issue_id = $2, updated_at = now()
			WHERE issue_id = $1 AND NOT EXISTS (SELECT 1 FROM issue_links o
				WHERE o.issue_id = $2 AND o.provider = issue_links.provider AND o.kind = issue_links.kind
					AND o.external_id = issue_links.external_id)`, []any{src.id, t.id}},
		{"move comments", `UPDATE issue_comments SET issue_id = $2 WHERE issue_id = $1`, []any{src.id, t.id}},
		// Lo de las huellas que ya estaban fusionadas en src sigue con la suya.
		{"keep status history", `UPDATE issue_status_changes SET issue_id = $2, merged_fingerprint = COALESCE(merged_fingerprint, $3)
			WHERE issue_id = $1`, []any{src.id, t.id, src.fingerprint}},
		{"keep assignment history", `UPDATE issue_assignment_changes SET issue_id = $2, merged_fingerprint = COALESCE(merged_fingerprint, $3)
			WHERE issue_id = $1`, []any{src.id, t.id, src.fingerprint}},
		{"move pending alerts", `UPDATE alert_outbox SET issue_id = $2 WHERE issue_id = $1`, []any{src.id, t.id}},
		{"move merge history", `UPDATE issue_merges SET issue_id = $2 WHERE issue_id = $1`, []any{src.id, t.id}},
		{"move import origin", `UPDATE import_origins SET issue_id = $2 WHERE issue_id = $1`, []any{src.id, t.id}},
		{"delete merged issue", `DELETE FROM issues WHERE id = $1`, []any{src.id}},
	}
	for _, st := range steps {
		if _, err := tx.Exec(ctx, st.sql, st.args...); err != nil {
			return fmt.Errorf("merge issue %d: %s: %w", src.id, st.what, err)
		}
	}
	if err := recordMerge(ctx, tx, t.id, "merge", src.fingerprint, src.id, src.title, by, move); err != nil {
		return err
	}
	t.count += src.count
	t.users += max(src.users-overlap, 0)
	if src.firstSeen.Before(t.firstSeen) {
		t.firstSeen = src.firstSeen
		if src.firstRelease != nil {
			t.firstRelease = src.firstRelease
		}
	}
	if src.lastSeen.After(t.lastSeen) {
		t.lastSeen = src.lastSeen
	}
	return nil
}

func recordMerge(ctx context.Context, q Querier, issueID int64, action, fp string, other int64, otherTitle string, by MergeChange,
	move statusMove) error {
	var name, kind *string
	if by.Actor != nil {
		name, kind = &by.Actor.Name, &by.Actor.Kind
	}
	from, to := move.args()
	_, err := q.Exec(ctx, `
		INSERT INTO issue_merges (issue_id, action, fingerprint, other_issue_id, other_title, author, author_kind, author_via, source,
			from_status, to_status)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)`, issueID, action, fp, other, otherTitle, name, kind, via(by.Actor), by.Source,
		from, to)
	if err != nil {
		return fmt.Errorf("record merge: %w", err)
	}
	return nil
}

type statKey struct{ release, environment string }

type statCount struct {
	n           int64
	first, last time.Time
}

// UnmergeIssue separa la huella fp del issue en el que se fusionó y la
// devuelve a un issue propio, con el id que tenía si está libre, sus eventos
// guardados, su recuento, su asignado, su historial de estados y
// asignaciones y el estado que tenía al fusionarse (abierto, y apuntado como
// regresión, si le llegó después un evento que lo habría reabierto). Los recuentos por release y
// entorno, las etiquetas y los usuarios del nuevo salen de sus eventos
// guardados (tags da las etiquetas como la ingesta) y se restan del otro; los
// de eventos que ya borró la retención se quedan en el otro, y un usuario solo
// se quita del otro si no sale en sus eventos guardados ni lo tenía ya al
// fusionarse una de sus huellas. Queda en el
// historial de los dos. Devuelve el issue nuevo.
func (s *Store) UnmergeIssue(ctx context.Context, issueID int64, fp string, by MergeChange, tags TagsFunc) (Issue, error) {
	if err := validMergeChange(by); err != nil {
		return Issue{}, err
	}
	var newID int64
	err := db.BeginFunc(ctx, s.pool, func(tx db.Tx) error {
		d := tx.Dialect()
		t, err := scanMergeIssue(tx.QueryRow(ctx, `SELECT `+mergeIssueColumns+` FROM issues WHERE id = $1`+projectScopeSQL(ctx, "project_id")+d.ForUpdate(), issueID))
		if errors.Is(err, db.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("read issue: %w", err)
		}
		if fp == t.fingerprint {
			return fmt.Errorf("%w: that is the issue's own fingerprint; only fingerprints merged into it can be split off", ErrInvalid)
		}
		var m mergeIssue
		var originID int64
		err = tx.QueryRow(ctx, `
			SELECT grouping_version, origin_issue_id, title, culprit, type, level, first_release, event_count, first_seen, last_seen,
				status, resolved_in_release, fixed_in_release, resolved_at, assignee, assignee_kind, assignee_token_id, assigned_at
			FROM issue_fingerprints WHERE project_id = $1 AND fingerprint = $2 AND issue_id = $3`+d.ForUpdate(),
			t.projectID, fp, t.id).Scan(&m.groupingVersion, &originID, &m.title, &m.culprit, &m.typ, &m.level, &m.firstRelease,
			&m.count, &m.firstSeen, &m.lastSeen, &m.status, &m.resolvedIn, &m.fixedIn, &m.resolvedAt,
			&m.assignee, &m.assigneeKind, &m.assigneeTokenID, &m.assignedAt)
		if errors.Is(err, db.ErrNoRows) {
			return fmt.Errorf("%w: fingerprint %q is not merged into issue %d", ErrInvalid, fp, t.id)
		}
		if err != nil {
			return fmt.Errorf("read merged fingerprint: %w", err)
		}
		agg, err := aggregateFingerprint(ctx, tx, t.id, fp, tags)
		if err != nil {
			return err
		}
		if agg.n > 0 {
			m.firstSeen, m.lastSeen = minT(m.firstSeen, agg.first), maxT(m.lastSeen, agg.last)
			if agg.firstRelease != nil {
				m.firstRelease = agg.firstRelease
			}
		}
		m.count = max(m.count, agg.n)
		// Si mientras estuvo fusionada le llegó un evento que, sin fusionar, la
		// habría reabierto, sale abierta, y su historial lo apunta como una
		// regresión.
		back, err := reopenedWhileMerged(ctx, tx, t.id, t.projectID, fp, m)
		if err != nil {
			return err
		}
		resolvedStatus := m.status
		if back != nil {
			m.status, m.resolvedIn, m.fixedIn, m.resolvedAt = "open", nil, nil, nil
		}

		var taken bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM issues WHERE id = $1)`, originID).Scan(&taken); err != nil {
			return fmt.Errorf("find issue id: %w", err)
		}
		cols := `project_id, fingerprint, title, culprit, type, level, status, resolved_in_release, fixed_in_release, resolved_at,
			first_seen, last_seen, event_count, user_count, first_release, grouping_version,
			assignee, assignee_kind, assignee_token_id, assigned_at`
		vals := `$1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20`
		args := []any{t.projectID, fp, m.title, m.culprit, m.typ, m.level, m.status, m.resolvedIn, m.fixedIn, m.resolvedAt,
			m.firstSeen, m.lastSeen, m.count, int64(len(agg.users)), m.firstRelease, m.groupingVersion,
			m.assignee, m.assigneeKind, m.assigneeTokenID, m.assignedAt}
		override := ""
		if !taken {
			cols, vals, args = "id, "+cols, "$21, "+vals, append(args, originID)
			override = db.ByEngine(d, " OVERRIDING SYSTEM VALUE", "")
		}
		if err := tx.QueryRow(ctx, `INSERT INTO issues (`+cols+`)`+override+` VALUES (`+vals+`) RETURNING id`, args...).Scan(&newID); err != nil {
			return fmt.Errorf("create split issue: %w", err)
		}
		shared, err := sharedUsers(ctx, tx, `SELECT user_hash FROM issue_fingerprint_users WHERE project_id = $1 AND fingerprint = $2`,
			t.projectID, fp)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM issue_fingerprint_users WHERE project_id = $1 AND fingerprint = $2`, t.projectID, fp); err != nil {
			return fmt.Errorf("forget merged fingerprint: %w", err)
		}
		if _, err := tx.Exec(ctx, `DELETE FROM issue_fingerprints WHERE project_id = $1 AND fingerprint = $2`, t.projectID, fp); err != nil {
			return fmt.Errorf("forget merged fingerprint: %w", err)
		}
		for _, st := range []struct{ what, sql string }{
			{"move events", `UPDATE events SET issue_id = $3, fingerprint = NULL WHERE issue_id = $1 AND fingerprint = $2`},
			{"give back status history", `UPDATE issue_status_changes SET issue_id = $3, merged_fingerprint = NULL
				WHERE issue_id = $1 AND merged_fingerprint = $2`},
			{"give back assignment history", `UPDATE issue_assignment_changes SET issue_id = $3, merged_fingerprint = NULL
				WHERE issue_id = $1 AND merged_fingerprint = $2`},
		} {
			if _, err := tx.Exec(ctx, st.sql, t.id, fp, newID); err != nil {
				return fmt.Errorf("%s: %w", st.what, err)
			}
		}
		if back != nil {
			// Con la hora del evento que la reabrió, no la de la separación: es
			// cuando volvió, y el resumen la pone en ese periodo.
			if err := enqueueSync(ctx, tx, newID, "open", SourceIngest); err != nil {
				return err
			}
			var rel *string
			if back.release != "" {
				rel = &back.release
			}
			if _, err := tx.Exec(ctx, `
				INSERT INTO issue_status_changes (issue_id, source, from_status, to_status, release, created_at)
				VALUES ($1, $2, $3, 'open', $4, $5)`, newID, SourceIngest, resolvedStatus, rel, back.at); err != nil {
				return fmt.Errorf("record regression: %w", err)
			}
			if _, err := tx.Exec(ctx, `UPDATE issues SET last_regressed_at = $2 WHERE id = $1`, newID, back.at); err != nil {
				return fmt.Errorf("mark regression: %w", err)
			}
		}
		if err := splitStats(ctx, tx, t.id, newID, t.projectID, agg.stats); err != nil {
			return err
		}
		if err := splitTags(ctx, tx, t.id, newID, agg.tags); err != nil {
			return err
		}
		removed, err := splitUsers(ctx, tx, t.id, newID, agg.users, shared)
		if err != nil {
			return err
		}
		// La primera y la última vez del que queda, si las ponía la huella: la
		// primera, de su propia huella y de las que siguen fusionadas, que no
		// dependen de que la retención haya borrado sus eventos; la última,
		// también de sus eventos guardados.
		fpFirst := `(SELECT min(first_seen) FROM issue_fingerprints WHERE issue_id = $1)`
		fpLast := `(SELECT max(last_seen) FROM issue_fingerprints WHERE issue_id = $1)`
		evLast := `(SELECT max(occurred_at) FROM events WHERE issue_id = $1)`
		_, err = tx.Exec(ctx, `
			UPDATE issues SET event_count = $2, user_count = $3,
				first_seen = CASE WHEN $4 THEN COALESCE(`+d.Least("own_first_seen", fpFirst)+`, first_seen) ELSE first_seen END,
				last_seen = CASE WHEN $5
					THEN COALESCE(`+d.Greatest(fpLast, evLast, "own_first_seen")+`, last_seen) ELSE last_seen END
			WHERE id = $1`, t.id, max(t.count-m.count, 0), max(t.users-removed, 0),
			!t.firstSeen.Before(m.firstSeen), !t.lastSeen.After(m.lastSeen))
		if err != nil {
			return fmt.Errorf("update issue: %w", err)
		}
		if err := recordMerge(ctx, tx, t.id, "unmerge", fp, newID, m.title, by, statusMove{}); err != nil {
			return err
		}
		return recordMerge(ctx, tx, newID, "unmerge", fp, t.id, t.title, by, statusMove{})
	})
	if err != nil {
		return Issue{}, err
	}
	return s.Issue(ctx, newID)
}

// reopening es el evento que habría reabierto una huella fusionada.
type reopening struct {
	release string
	at      time.Time
	// fresh: el evento es el que estrenó su release, como el newRelease de la
	// ingesta.
	fresh bool
}

// reopenedWhileMerged dice si a la huella fp, resuelta al fusionarse, le
// llegó después un evento que la habría reabierto de no estar fusionada, con
// la misma regla que la ingesta (ReopenTransition): mira sus eventos
// guardados recibidos desde que se resolvió, por orden de llegada. Como en la
// ingesta, el evento que estrena una release (la vio por primera vez al
// llegar, y es el primero del proyecto con ella, no solo de la huella: en un
// lote la puede estrenar el evento de otro issue) no la cuenta como posterior
// si no se lee como versión. Si la retención ya los borró, solo se sabe si se
// resolvió a mano sin release, que cualquier evento reabre: basta con que se
// viera después. nil si no.
func reopenedWhileMerged(ctx context.Context, tx db.Tx, issueID, projectID int64, fp string, m mergeIssue) (*reopening, error) {
	if (m.status != "resolved" && m.status != "resolved_next") || m.resolvedAt == nil {
		return nil, nil
	}
	rows, err := tx.Query(ctx, `
		SELECT COALESCE(e.release, ''), e.received_at,
			-- Solo lo mira para el que llegó cuando se vio la release: los otros
			-- eventos que pudieron estrenarla llegaron entre esa hora y la suya.
			CASE WHEN r.first_seen >= e.received_at THEN
				CASE WHEN NOT EXISTS (SELECT 1 FROM events o
					WHERE o.project_id = $4 AND o.release = e.release
						AND o.received_at >= r.first_seen AND o.received_at <= e.received_at
						AND (o.received_at < e.received_at OR o.id < e.id)) THEN 1 ELSE 0 END
			ELSE 0 END
		FROM events e LEFT JOIN releases r ON r.project_id = $4 AND r.version = e.release
		WHERE e.issue_id = $1 AND e.fingerprint = $2 AND e.received_at > $3
		ORDER BY e.received_at, e.id`, issueID, fp, *m.resolvedAt, projectID)
	if err != nil {
		return nil, fmt.Errorf("read events after resolving: %w", err)
	}
	// Cada release una vez como estreno y otra como ya vista, con su primer
	// evento: se leen todas antes de compararlas, que también consulta.
	var late []reopening
	seen := map[string]bool{}
	type key struct {
		release string
		fresh   bool
	}
	tried := map[key]bool{}
	var r reopening
	var fresh int
	if err := db.ForEachRow(rows, []any{&r.release, &r.at, &fresh}, func() error {
		r.fresh = fresh == 1 && !seen[r.release]
		seen[r.release] = true
		if k := (key{r.release, r.fresh}); !tried[k] {
			tried[k] = true
			late = append(late, r)
		}
		return nil
	}); err != nil {
		return nil, fmt.Errorf("read events after resolving: %w", err)
	}
	str := func(p *string) string {
		if p == nil {
			return ""
		}
		return *p
	}
	cmp := func(a, b string) (int, bool, bool, error) { return CompareReleases(ctx, tx, projectID, a, b) }
	for _, ev := range late {
		_, reopen, err := ReopenTransition(m.status, str(m.resolvedIn), str(m.fixedIn), ev.release, ev.fresh, cmp)
		if err != nil {
			return nil, err
		}
		if reopen {
			return &ev, nil
		}
	}
	if m.status == "resolved" && m.fixedIn == nil && m.lastSeen.After(*m.resolvedAt) {
		return &reopening{at: m.lastSeen}, nil
	}
	return nil, nil
}

type tagCount struct {
	n    int64
	last time.Time
}

type fingerprintEvents struct {
	n            int64
	first, last  time.Time
	firstRelease *string
	stats        map[statKey]*statCount
	tags         map[TagPair]*tagCount
	users        map[string]bool
}

// aggregateFingerprint cuenta los eventos guardados del issue que llegaron con fp.
func aggregateFingerprint(ctx context.Context, tx db.Tx, issueID int64, fp string, tags TagsFunc) (fingerprintEvents, error) {
	agg := fingerprintEvents{stats: map[statKey]*statCount{}, tags: map[TagPair]*tagCount{}, users: map[string]bool{}}
	key, err := LoadUserHashKey(ctx, tx)
	if err != nil {
		return agg, err
	}
	rows, err := tx.Query(ctx, `
		SELECT occurred_at, COALESCE(release, ''), COALESCE(environment, ''), COALESCE(user_ident, ''), data_zstd, CAST(data AS text)
		FROM events WHERE issue_id = $1 AND fingerprint = $2
		ORDER BY occurred_at, id`, issueID, fp)
	if err != nil {
		return agg, fmt.Errorf("read events: %w", err)
	}
	var (
		at                    time.Time
		release, env, ident   string
		compressed, legacyRaw []byte
	)
	err = db.ForEachRow(rows, []any{&at, &release, &env, &ident, &compressed, &legacyRaw}, func() error {
		if agg.n == 0 {
			agg.first = at
			if release != "" {
				r := release
				agg.firstRelease = &r
			}
		}
		agg.n++
		agg.last = maxT(agg.last, at)
		sk := statKey{release, env}
		if c := agg.stats[sk]; c != nil {
			c.n++
			c.last = maxT(c.last, at)
		} else {
			agg.stats[sk] = &statCount{1, at, at}
		}
		if tags == nil && ident != "" {
			agg.users[string(UserHash(key, ident))] = true
			return nil
		}
		ev, err := decodeStored(compressed, legacyRaw)
		if err != nil {
			return nil
		}
		if ident == "" {
			ident = UserIdent(ev.User)
		}
		if ident != "" {
			agg.users[string(UserHash(key, ident))] = true
		}
		if tags != nil {
			for _, tp := range tags(&ev) {
				if c := agg.tags[tp]; c != nil {
					c.n++
					c.last = maxT(c.last, at)
				} else {
					agg.tags[tp] = &tagCount{1, at}
				}
			}
		}
		return nil
	})
	if err != nil {
		return agg, fmt.Errorf("read events: %w", err)
	}
	return agg, nil
}

func splitStats(ctx context.Context, tx db.Tx, from, to, projectID int64, stats map[statKey]*statCount) error {
	for k, c := range stats {
		if _, err := tx.Exec(ctx, `
			INSERT INTO issue_stats (issue_id, project_id, release, environment, first_seen, last_seen, event_count)
			VALUES ($1, $2, $3, $4, $5, $6, $7)`, to, projectID, k.release, k.environment, c.first, c.last, c.n); err != nil {
			return fmt.Errorf("split stats: %w", err)
		}
		if _, err := tx.Exec(ctx, `
			DELETE FROM issue_stats WHERE issue_id = $1 AND release = $2 AND environment = $3 AND event_count <= $4`,
			from, k.release, k.environment, c.n); err != nil {
			return fmt.Errorf("split stats: %w", err)
		}
		if _, err := tx.Exec(ctx, `
			UPDATE issue_stats SET event_count = event_count - $4 WHERE issue_id = $1 AND release = $2 AND environment = $3`,
			from, k.release, k.environment, c.n); err != nil {
			return fmt.Errorf("split stats: %w", err)
		}
	}
	return nil
}

func splitTags(ctx context.Context, tx db.Tx, from, to int64, tags map[TagPair]*tagCount) error {
	if len(tags) == 0 {
		return nil
	}
	d := tx.Dialect()
	var keys, values []string
	var counts []int64
	var lasts []time.Time
	for k, c := range tags {
		keys, values, counts, lasts = append(keys, k.Key), append(values, k.Value), append(counts, c.n), append(lasts, c.last)
	}
	unnest := func(alias string) string {
		return d.Unnest(alias, 2, "key text", "value text", "n bigint", "last_seen timestamptz")
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO issue_tag_values (issue_id, key, value, count, last_seen)
		SELECT $1, c.key, c.value, c.n, c.last_seen FROM `+unnest("c")+` WHERE true`, to, keys, values, counts, lasts); err != nil {
		return fmt.Errorf("split tags: %w", err)
	}
	if _, err := tx.Exec(ctx, `
		DELETE FROM issue_tag_values WHERE issue_id = $1 AND EXISTS (SELECT 1 FROM `+unnest("c")+`
			WHERE c.key = issue_tag_values.key AND c.value = issue_tag_values.value AND issue_tag_values.count <= c.n)`,
		from, keys, values, counts, lasts); err != nil {
		return fmt.Errorf("split tags: %w", err)
	}
	if _, err := tx.Exec(ctx, `
		UPDATE issue_tag_values AS t SET count = t.count - c.n
		FROM `+unnest("c")+`
		WHERE t.issue_id = $1 AND t.key = c.key AND t.value = c.value`, from, keys, values, counts, lasts); err != nil {
		return fmt.Errorf("split tags: %w", err)
	}
	return nil
}

// sharedUsers lee los user_hash que da query.
func sharedUsers(ctx context.Context, tx db.Tx, query string, args ...any) (map[string]bool, error) {
	rows, err := tx.Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("read shared users: %w", err)
	}
	out := map[string]bool{}
	var h []byte
	if err := db.ForEachRow(rows, []any{&h}, func() error {
		out[string(h)] = true
		return nil
	}); err != nil {
		return nil, fmt.Errorf("read shared users: %w", err)
	}
	return out, nil
}

// splitUsers da al issue nuevo los usuarios de sus eventos y quita del otro
// los que ya no salen en ninguno de sus eventos guardados, salvo los que el
// otro ya tenía al fusionarse la huella (shared) o alguna de las que siguen
// fusionadas en él: esos pueden estar en eventos que ya borró la retención.
// Devuelve cuántos ha quitado.
func splitUsers(ctx context.Context, tx db.Tx, from, to int64, users, shared map[string]bool) (int64, error) {
	if len(users) == 0 {
		return 0, nil
	}
	d := tx.Dialect()
	key, err := LoadUserHashKey(ctx, tx)
	if err != nil {
		return 0, err
	}
	others, err := sharedUsers(ctx, tx, `
		SELECT DISTINCT u.user_hash FROM issue_fingerprint_users u
		JOIN issue_fingerprints f ON f.project_id = u.project_id AND f.fingerprint = u.fingerprint
		WHERE f.issue_id = $1`, from)
	if err != nil {
		return 0, err
	}
	rows, err := tx.Query(ctx, `SELECT DISTINCT user_ident FROM events WHERE issue_id = $1 AND user_ident IS NOT NULL`, from)
	if err != nil {
		return 0, fmt.Errorf("read users: %w", err)
	}
	remaining := map[string]bool{}
	var ident string
	if err := db.ForEachRow(rows, []any{&ident}, func() error {
		remaining[string(UserHash(key, ident))] = true
		return nil
	}); err != nil {
		return 0, fmt.Errorf("read users: %w", err)
	}
	var all, gone [][]byte
	var ids []int64
	for h := range users {
		all, ids = append(all, []byte(h)), append(ids, to)
		if !remaining[h] && !shared[h] && !others[h] {
			gone = append(gone, []byte(h))
		}
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO issue_users (issue_id, user_hash) SELECT * FROM `+d.Unnest("h", 1, "issue_id bigint", "user_hash bytea")+`
		WHERE true ON CONFLICT DO NOTHING`, ids, all); err != nil {
		return 0, fmt.Errorf("split users: %w", err)
	}
	if len(gone) == 0 {
		return 0, nil
	}
	tag, err := tx.Exec(ctx, `DELETE FROM issue_users WHERE issue_id = $1 AND `+d.InBytes("user_hash", "$2"), from, gone)
	if err != nil {
		return 0, fmt.Errorf("split users: %w", err)
	}
	return tag.RowsAffected(), nil
}

func minT(a, b time.Time) time.Time {
	if a.IsZero() || (!b.IsZero() && b.Before(a)) {
		return b
	}
	return a
}

func maxT(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}
