package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strconv"
	"text/tabwriter"

	"github.com/intake-es/mothlog/internal/ingest"
	"github.com/intake-es/mothlog/internal/store"
)

const issuesUsage = `usage:
  mothlog issues related <id>                     issues seen in the same trace and span, and the fingerprints merged into it
  mothlog issues merge <into> <id> [<id>…]        merges the issues into <into>
  mothlog issues unmerge <id> <fingerprint>       splits a merged fingerprint off into an issue of its own`

// issuesCommand enseña los issues relacionados y fusiona y separa desde la
// línea de órdenes; el historial lo apunta sin autor, como hecho desde aquí.
func issuesCommand(ctx context.Context, db *store.Store, args []string, out io.Writer) error {
	by := store.MergeChange{Source: store.SourceCLI}
	switch {
	case len(args) == 2 && args[0] == "related":
		id, err := issueID(args[1])
		if err != nil {
			return err
		}
		return printRelated(ctx, db, id, out)
	case len(args) >= 3 && args[0] == "merge":
		into, err := issueID(args[1])
		if err != nil {
			return err
		}
		var ids []int64
		for _, a := range args[2:] {
			id, err := issueID(a)
			if err != nil {
				return err
			}
			ids = append(ids, id)
		}
		is, err := db.MergeIssues(ctx, into, ids, by)
		if err != nil {
			return cliError(err)
		}
		_, err = fmt.Fprintf(out, "merged %d %s into issue %d (%s): %d events\n", len(ids), plural(len(ids), "issue", "issues"), is.ID, is.Title, is.Count)
		return err
	case len(args) == 3 && args[0] == "unmerge":
		id, err := issueID(args[1])
		if err != nil {
			return err
		}
		is, err := db.UnmergeIssue(ctx, id, args[2], by, ingest.Tags)
		if err != nil {
			return cliError(err)
		}
		_, err = fmt.Fprintf(out, "split off into issue %d (%s): %d events\n", is.ID, is.Title, is.Count)
		return err
	}
	return errors.New(issuesUsage)
}

func printRelated(ctx context.Context, db *store.Store, id int64, out io.Writer) error {
	rel, err := db.RelatedIssues(ctx, id)
	if err != nil {
		return cliError(err)
	}
	fps, err := db.MergedFingerprints(ctx, id)
	if err != nil {
		return err
	}
	tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	if len(rel.Data) == 0 {
		_, _ = fmt.Fprintln(tw, "no issues seen in the same trace and span")
	} else {
		_, _ = fmt.Fprintln(tw, "ISSUE\tTOGETHER\tLAST TOGETHER\tSTATUS\tTITLE")
		for _, r := range rel.Data {
			_, _ = fmt.Fprintf(tw, "%d\t%d\t%s\t%s\t%s\n", r.ID, r.Together, day(&r.LastTogether), r.Status, r.Title)
		}
	}
	if rel.Pending {
		_, _ = fmt.Fprintln(tw, "(older events are still being indexed by trace; there may be more)")
	}
	if len(fps) > 0 {
		_, _ = fmt.Fprintln(tw, "\nMERGED FINGERPRINT\tWAS ISSUE\tEVENTS\tTITLE")
		for _, f := range fps {
			_, _ = fmt.Fprintf(tw, "%s\t%d\t%d\t%s\n", f.Fingerprint, f.OriginIssueID, f.Count, f.Title)
		}
	}
	return tw.Flush()
}

func issueID(s string) (int64, error) {
	id, err := strconv.ParseInt(s, 10, 64)
	if err != nil || id <= 0 {
		return 0, fmt.Errorf("%q is not an issue id", s)
	}
	return id, nil
}

func cliError(err error) error {
	if errors.Is(err, store.ErrNotFound) {
		return errors.New("no such issue")
	}
	return err
}

func plural(n int, one, other string) string {
	if n == 1 {
		return one
	}
	return other
}
