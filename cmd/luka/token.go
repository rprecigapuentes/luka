package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/rprecigapuentes/luka/internal/pat"
	"github.com/rprecigapuentes/luka/internal/store"
)

const tokenUsage = "usage: luka token create [--db PATH] --scope export --days N [--label L] | list [--db PATH] | revoke [--db PATH] ID"

// runToken is `luka token create|list|revoke`, a thin layer over internal/pat.
//
//	luka token create [--db PATH] --scope export --days N [--label L]
//	    stdout: a line "id: <id>" and a line "token: <token>"; the token appears nowhere else
//	luka token list [--db PATH]
//	    stdout: a header line (ID SCOPE LABEL CREATED EXPIRES REVOKED) and one line per token,
//	    six whitespace-separated fields, "-" for an empty one, times in RFC 3339
//	luka token revoke [--db PATH] ID
//	    stdout: "revoked <id>"; an unknown id exits 1 and changes nothing
//
// Exit codes: 0 ok, 1 runtime error (open, unknown id), 2 usage error (unknown
// subcommand, missing or bad flags, a scope other than export).
func runToken(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		_, _ = fmt.Fprintln(stderr, tokenUsage)
		return 2
	}
	switch args[0] {
	case "create":
		return tokenCreate(args[1:], stdout, stderr)
	case "list":
		return tokenList(args[1:], stdout, stderr)
	case "revoke":
		return tokenRevoke(args[1:], stdout, stderr)
	default:
		_, _ = fmt.Fprintf(stderr, "luka: token: unknown subcommand %q\n%s\n", args[0], tokenUsage)
		return 2
	}
}

func tokenFlags(name string, stderr io.Writer) (*flag.FlagSet, *string) {
	fs := flag.NewFlagSet("luka token "+name, flag.ContinueOnError)
	fs.SetOutput(stderr)
	return fs, fs.String("db", "", "path of the SQLite database (default $LUKA_DB or ~/.local/share/luka/luka.db)")
}

// openTokens opens the database and the token service; the caller closes the store.
func openTokens(dbFlag string, stderr io.Writer) (*store.Store, *pat.Service, bool) {
	path, err := dbPath(dbFlag)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "luka: %v\n", err)
		return nil, nil, false
	}
	db, err := store.Open(path)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "luka: open database %s: %v\n", path, err)
		return nil, nil, false
	}
	return db, pat.New(db), true
}

func tokenCreate(args []string, stdout, stderr io.Writer) int {
	fs, dbFlag := tokenFlags("create", stderr)
	scope := fs.String("scope", "", "token scope (only export is issued)")
	days := fs.Int("days", 0, "days until the token expires (positive)")
	label := fs.String("label", "", "optional label")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() != 0 {
		_, _ = fmt.Fprintf(stderr, "luka: token create: unexpected argument %q\n%s\n", fs.Arg(0), tokenUsage)
		return 2
	}
	if *scope != pat.ScopeExport {
		_, _ = fmt.Fprintf(stderr, "luka: token create: --scope must be %q (got %q)\n%s\n", pat.ScopeExport, *scope, tokenUsage)
		return 2
	}
	if *days <= 0 {
		_, _ = fmt.Fprintf(stderr, "luka: token create: --days must be a positive number\n%s\n", tokenUsage)
		return 2
	}
	db, svc, ok := openTokens(*dbFlag, stderr)
	if !ok {
		return 1
	}
	defer func() { _ = db.Close() }()
	token, row, err := svc.Create(context.Background(), *scope, *days, *label)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "luka: token create: %v\n", err)
		return 1
	}
	if _, err := fmt.Fprintf(stdout, "id: %s\ntoken: %s\n", row.ID, token); err != nil {
		return 1
	}
	return 0
}

func tokenList(args []string, stdout, stderr io.Writer) int {
	fs, dbFlag := tokenFlags("list", stderr)
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() != 0 {
		_, _ = fmt.Fprintf(stderr, "luka: token list: unexpected argument %q\n%s\n", fs.Arg(0), tokenUsage)
		return 2
	}
	db, svc, ok := openTokens(*dbFlag, stderr)
	if !ok {
		return 1
	}
	defer func() { _ = db.Close() }()
	list, err := svc.List(context.Background())
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "luka: token list: %v\n", err)
		return 1
	}
	tw := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "ID\tSCOPE\tLABEL\tCREATED\tEXPIRES\tREVOKED")
	for _, t := range list {
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", t.ID, t.Scope, dash(t.Label), t.CreatedAt.UTC().Format(time.RFC3339), timeCell(t.ExpiresAt), timeCell(t.RevokedAt))
	}
	if err := tw.Flush(); err != nil {
		return 1
	}
	return 0
}

// dash keeps a table cell one field wide: an empty value or one with spaces
// is shown without them.
func dash(s string) string {
	s = strings.Join(strings.Fields(s), "_")
	if s == "" {
		return "-"
	}
	return s
}

func timeCell(t *time.Time) string {
	if t == nil {
		return "-"
	}
	return t.UTC().Format(time.RFC3339)
}

func tokenRevoke(args []string, stdout, stderr io.Writer) int {
	fs, dbFlag := tokenFlags("revoke", stderr)
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() != 1 {
		_, _ = fmt.Fprintf(stderr, "luka: token revoke: want exactly one token id\n%s\n", tokenUsage)
		return 2
	}
	id := fs.Arg(0)
	db, svc, ok := openTokens(*dbFlag, stderr)
	if !ok {
		return 1
	}
	defer func() { _ = db.Close() }()
	if err := svc.Revoke(context.Background(), id); err != nil {
		if errors.Is(err, pat.ErrUnknownID) {
			_, _ = fmt.Fprintf(stderr, "luka: token revoke: no token with id %q\n", id)
		} else {
			_, _ = fmt.Fprintf(stderr, "luka: token revoke: %v\n", err)
		}
		return 1
	}
	_, _ = fmt.Fprintf(stdout, "revoked %s\n", id)
	return 0
}
