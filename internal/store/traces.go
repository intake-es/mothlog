package store

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/intake-es/mothlog/internal/db"
)

// Dos issues salen juntos cuando tienen eventos con la misma traza y el mismo
// span: la traza sola no basta, porque en un proceso sin transacciones dura lo
// que el proceso y junta fallos sin relación. Por lo mismo, solo cuenta un
// span activo (TraceOf), no el del contexto de propagación.
const (
	// relatedWindow es cuántos de los últimos eventos del issue se miran.
	relatedWindow = 5000
	// MaxRelated es cuántos issues relacionados se dan como mucho.
	MaxRelated = 20
)

// RelatedIssue es un issue que sale junto con otro.
type RelatedIssue struct {
	Issue
	// Together es en cuántos spans distintos han coincidido.
	Together int64 `json:"together"`
	// LastTogether es el último evento de este issue en uno de esos spans.
	LastTogether time.Time `json:"last_together"`
}

// RelatedIssues son los issues que salen junto con uno.
type RelatedIssues struct {
	IssueID int64          `json:"issue_id"`
	Data    []RelatedIssue `json:"data"`
	// Pending dice que alguno de sus últimos eventos es de antes de guardar la
	// traza y aún no se ha rellenado: puede haber más relacionados.
	Pending bool `json:"pending"`
}

// RelatedIssues da los issues del mismo proyecto con eventos en la misma traza
// y el mismo span que alguno de los últimos eventos de issueID, los que más
// han coincidido primero.
func (s *Store) RelatedIssues(ctx context.Context, issueID int64) (RelatedIssues, error) {
	out := RelatedIssues{IssueID: issueID, Data: []RelatedIssue{}}
	is, err := s.Issue(ctx, issueID)
	if err != nil {
		return out, err
	}
	// Los últimos eventos del issue, con un tope para que un issue enorme no
	// recorra todos.
	recent := `(SELECT trace_id, span_id FROM events WHERE issue_id = $1 ORDER BY occurred_at DESC LIMIT ` +
		fmt.Sprint(relatedWindow) + `) r`
	if err := s.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM `+recent+` WHERE r.trace_id IS NULL)`, issueID).Scan(&out.Pending); err != nil {
		return out, fmt.Errorf("read related issues: %w", err)
	}
	rows, err := s.pool.Query(ctx, `
		WITH mine AS (SELECT DISTINCT trace_id, span_id FROM `+recent+` WHERE r.trace_id <> '' AND r.span_id <> '')
		SELECT e.issue_id, count(DISTINCT e.trace_id || ':' || e.span_id), max(e.occurred_at)
		FROM mine JOIN events e ON e.project_id = $2 AND e.trace_id = mine.trace_id AND e.span_id = mine.span_id AND e.span_id <> ''
		WHERE e.issue_id <> $1
		GROUP BY e.issue_id
		ORDER BY 2 DESC, 3 DESC, 1
		LIMIT $3`, issueID, is.ProjectID, MaxRelated)
	if err != nil {
		return out, fmt.Errorf("read related issues: %w", err)
	}
	type hit struct {
		id   int64
		n    int64
		last time.Time
	}
	var hits []hit
	var h hit
	if err := db.ForEachRow(rows, []any{&h.id, &h.n, &h.last}, func() error {
		hits = append(hits, h)
		return nil
	}); err != nil {
		return out, fmt.Errorf("read related issues: %w", err)
	}
	if len(hits) == 0 {
		return out, nil
	}
	ids := make([]int64, len(hits))
	for i, h := range hits {
		ids[i] = h.id
	}
	cols, from := issueWithAssigneeSQL(s.pool.Dialect(), "")
	rows, err = s.pool.Query(ctx, `SELECT `+cols+` FROM `+from+` WHERE `+s.pool.Dialect().InList("i.id", "$1"), ids)
	if err != nil {
		return out, fmt.Errorf("read related issues: %w", err)
	}
	byID := map[int64]Issue{}
	issues, err := db.CollectRows(rows, func(r db.CollectableRow) (Issue, error) { return scanIssueWithAssignee(r) })
	if err != nil {
		return out, fmt.Errorf("read related issues: %w", err)
	}
	for _, i := range issues {
		byID[i.ID] = i
	}
	for _, h := range hits {
		if i, ok := byID[h.id]; ok {
			out.Data = append(out.Data, RelatedIssue{Issue: i, Together: h.n, LastTogether: h.last})
		}
	}
	return out, nil
}

// FillTraceOptions dice cómo rellenar la traza de los eventos de antes.
type FillTraceOptions struct {
	Batch int
	Pause time.Duration
	Log   *slog.Logger
}

func DefaultFillTraceOptions(log *slog.Logger) FillTraceOptions {
	return FillTraceOptions{Batch: 500, Pause: 20 * time.Millisecond, Log: log}
}

// FillEventTraces guarda trace_id y span_id de los eventos que no los tienen
// (los de antes de la migración 00028), por lotes de una transacción cada
// uno, hasta que no queda ninguno o se cancela ctx. Como ConvertLegacyEvents,
// varios procesos a la vez se reparten las filas con SKIP LOCKED. Un evento
// que no se lee queda sin traza. Devuelve cuántos ha rellenado.
func (s *Store) FillEventTraces(ctx context.Context, o FillTraceOptions) (int64, error) {
	var total int64
	for {
		var pass int64
		after := int64(0)
		for {
			n, last, err := s.fillTraceBatch(ctx, after, o)
			if err != nil {
				return total + pass, err
			}
			if last == 0 {
				break
			}
			pass += int64(n)
			after = last
			if o.Pause > 0 {
				select {
				case <-ctx.Done():
					return total + pass, ctx.Err()
				case <-time.After(o.Pause):
				}
			}
		}
		total += pass
		if pass == 0 {
			return total, nil
		}
	}
}

func (s *Store) fillTraceBatch(ctx context.Context, after int64, o FillTraceOptions) (n int, last int64, err error) {
	err = db.BeginFunc(ctx, s.pool, func(tx db.Tx) error {
		d := tx.Dialect()
		rows, err := tx.Query(ctx, `
			SELECT id, data_zstd, CAST(data AS text) FROM events
			WHERE id > $1 AND trace_id IS NULL
			ORDER BY id LIMIT $2`+d.ForUpdateSkipLocked(), after, o.Batch)
		if err != nil {
			return err
		}
		var ids []int64
		var traces, spans []string
		var id int64
		var compressed, legacyRaw []byte
		err = db.ForEachRow(rows, []any{&id, &compressed, &legacyRaw}, func() error {
			trace, span := "", ""
			ev, err := decodeStored(compressed, legacyRaw)
			if err != nil {
				if o.Log != nil {
					o.Log.WarnContext(ctx, "fill event trace: unreadable event", "id", id, "err", err)
				}
			} else {
				trace, span = TraceOf(ev.Contexts)
			}
			ids, traces, spans = append(ids, id), append(traces, trace), append(spans, span)
			last = id
			return nil
		})
		if err != nil || len(ids) == 0 {
			return err
		}
		_, err = tx.Exec(ctx, `
			UPDATE events AS e SET trace_id = v.trace, span_id = v.span
			FROM `+d.Unnest("v", 1, "id bigint", "trace text", "span text")+`
			WHERE e.id = v.id`, ids, traces, spans)
		n = len(ids)
		return err
	})
	if err != nil {
		return 0, 0, fmt.Errorf("fill event traces: %w", err)
	}
	return n, last, nil
}

// RunTraceFill rellena en segundo plano la traza de los eventos de antes, como
// RunEventConversion: repite cada every mientras quede alguno (una réplica de
// la versión anterior puede seguir guardándolos sin ella) y, si falla,
// reintenta cada retry. Acaba cuando no queda ninguno o al cancelarse ctx.
func (s *Store) RunTraceFill(ctx context.Context, log *slog.Logger, retry, every time.Duration) {
	for {
		start := time.Now()
		n, err := s.FillEventTraces(ctx, DefaultFillTraceOptions(log))
		if n > 0 {
			log.InfoContext(ctx, "event traces filled", "events", n, "duration", time.Since(start).Round(time.Millisecond))
		}
		if ctx.Err() != nil {
			return
		}
		if err == nil && n == 0 {
			var left bool
			lerr := s.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM events WHERE trace_id IS NULL)`).Scan(&left)
			if lerr == nil && !left {
				return
			}
			err = lerr
		}
		wait := every
		if err != nil {
			log.ErrorContext(ctx, "fill event traces", "err", err)
			wait = retry
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}
