package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/intake-es/mothlog/internal/store"
)

const usage = `usage:
  mothlog                                runs the service
  mothlog projects create <name>         creates a project and prints its DSN
  mothlog projects list                  lists the projects and their DSNs
  mothlog projects labels <name>         shows the project's own Linear labels
  mothlog projects labels <name> <id>[,<id>…]  replaces them
  mothlog projects labels <name> --clear  removes them
  mothlog projects filters <name>        shows its filters, the per-issue limit and the sampling
  mothlog projects filters <name> set <key> [<value>…]  changes one
  mothlog projects dropped <name> [<days>]  counts what was dropped, by reason (30 days by default)
  mothlog releases new <project> <version> [--env <environment>]  creates the release and, with --env, records a deploy
  mothlog projects rules <name> [<command> …]  lists, creates, edits, deletes and tests its alert rules
  mothlog tokens create <name> [--scope read|write|admin] [--project <name>…] [--expires <days>|<YYYY-MM-DD>] [--owner <login>]
                                         creates an API token and prints it only once (read, all projects and no expiry by default)
  mothlog tokens list                    lists the tokens with their scope, projects, expiry and owner
  mothlog tokens revoke <name>           revokes the active token with that name
  mothlog issues related <id>            issues seen in the same trace and span, and the fingerprints merged into it
  mothlog issues merge <into> <id> [<id>…]  merges the issues into <into>: events, counts, tags, users and links
  mothlog issues unmerge <id> <fingerprint>  splits a merged fingerprint, with its events, off into an issue of its own
  mothlog people list                    lists who has signed in to the UI, with their role
  mothlog people role <login> admin|member  changes their role; there is always at least one admin
  mothlog people revoke <login>          ends all of that person's sessions and revokes their apps connected to the MCP and the tokens they created (to offboard them)
  mothlog import sentry --url <server> --org <slug> [--project <slug>…] [--since <date>] [--events <N>] [--dry-run]
                                         imports from Sentry, with the token in SENTRY_IMPORT_TOKEN
  mothlog version                        prints the binary's version, commit and date
  mothlog help                           prints this help`

func runCommand(args []string, out io.Writer) error {
	if args[0] != "tokens" && args[0] != "releases" && args[0] != "people" && args[0] != "issues" {
		return fmt.Errorf("unknown command %q\n%s", args[0], usage)
	}
	cfg, err := loadConfig()
	if err != nil {
		return err
	}
	ctx := context.Background()
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: max(cfg.LogLevel, slog.LevelWarn)}))
	db, err := store.OpenForCommand(ctx, cfg.DatabaseURL, log)
	if err != nil {
		return err
	}
	defer db.Close()
	switch args[0] {
	case "releases":
		return releasesCommand(ctx, db, args[1:], out)
	case "people":
		return peopleCommand(ctx, db, args[1:], out, time.Now)
	case "issues":
		return issuesCommand(ctx, db, args[1:], out)
	}
	return tokensCommand(ctx, db, args[1:], out)
}

const tokensCreateUsage = "usage: mothlog tokens create <name> [--scope read|write|admin] [--project <name>…] [--expires <days>|<YYYY-MM-DD>] [--owner <login>]"

func tokensCommand(ctx context.Context, db *store.Store, args []string, out io.Writer) error {
	switch {
	case len(args) >= 2 && args[0] == "create":
		in, err := parseTokenFlags(ctx, db, args[1], args[2:], time.Now())
		if err != nil {
			return err
		}
		_, secret, err := db.NewToken(ctx, in)
		if err != nil {
			return err
		}
		_, err = fmt.Fprintf(out, "%s\n\nSave it now: it won't be shown again.\n", secret)
		return err
	case len(args) == 1 && args[0] == "list":
		tokens, err := db.ListTokens(ctx)
		if err != nil {
			return err
		}
		names := map[int64]string{}
		projects, err := db.ListProjects(ctx)
		if err != nil {
			return err
		}
		for _, p := range projects {
			names[p.ID] = p.Name
		}
		tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
		_, _ = fmt.Fprintln(tw, "NAME\tSCOPE\tPROJECTS\tOWNER\tCREATED\tEXPIRES\tLAST USED\tREVOKED")
		for _, t := range tokens {
			owner := "-"
			if t.CreatedBy != nil {
				owner = *t.CreatedBy
			}
			_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n", t.Name, t.Scope, projectNames(t.Projects, names), owner,
				day(&t.CreatedAt), day(t.ExpiresAt), day(t.LastUsedAt), day(t.RevokedAt))
		}
		return tw.Flush()
	case len(args) == 2 && args[0] == "revoke":
		err := db.RevokeToken(ctx, args[1])
		if errors.Is(err, store.ErrNotFound) {
			return fmt.Errorf("there is no active token named %q", args[1])
		}
		if err != nil {
			return err
		}
		_, err = fmt.Fprintf(out, "token %q revoked\n", args[1])
		return err
	}
	return errors.New(usage)
}

// parseTokenFlags lee las opciones de tokens create. Sin --scope, read; sin
// --project, todos; sin --expires, no caduca.
func parseTokenFlags(ctx context.Context, db *store.Store, name string, args []string, now time.Time) (store.TokenInput, error) {
	in := store.TokenInput{Name: name, Scope: store.ScopeRead}
	for i := 0; i < len(args); i++ {
		flag, value, inline := strings.Cut(args[i], "=")
		if !inline {
			if i+1 >= len(args) {
				return in, errors.New(tokensCreateUsage)
			}
			i++
			value = args[i]
		}
		switch flag {
		case "--scope":
			if !store.ValidScope(value) {
				return in, fmt.Errorf("the scope is read, write or admin, not %q", value)
			}
			in.Scope = value
		case "--project":
			p, err := projectByName(ctx, db, value)
			if err != nil {
				return in, err
			}
			if in.Projects == nil {
				in.Projects = []int64{}
			}
			in.Projects = append(in.Projects, p.ID)
		case "--expires":
			at, err := parseExpiry(value, now)
			if err != nil {
				return in, err
			}
			in.ExpiresAt = &at
		case "--owner":
			in.CreatedBy = value
		default:
			return in, errors.New(tokensCreateUsage)
		}
	}
	return in, nil
}

// parseExpiry entiende un número de días desde now o una fecha: ese día, en
// UTC, el token ya no vale.
func parseExpiry(s string, now time.Time) (time.Time, error) {
	if days, err := strconv.Atoi(strings.TrimSuffix(s, "d")); err == nil {
		if days <= 0 {
			return time.Time{}, errors.New("--expires needs a positive number of days")
		}
		return now.AddDate(0, 0, days), nil
	}
	d, err := time.Parse("2006-01-02", s)
	if err != nil {
		return time.Time{}, fmt.Errorf("--expires is a number of days or a date like 2027-03-01, not %q", s)
	}
	return d, nil
}

func projectNames(ids []int64, names map[int64]string) string {
	if ids == nil {
		return "all"
	}
	out := make([]string, len(ids))
	for i, id := range ids {
		if n, ok := names[id]; ok {
			out[i] = n
		} else {
			out[i] = strconv.FormatInt(id, 10)
		}
	}
	return strings.Join(out, ",")
}

func day(t *time.Time) string {
	if t == nil {
		return "-"
	}
	return t.UTC().Format("2006-01-02 15:04 UTC")
}
