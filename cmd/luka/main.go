// Command luka is an agent-first personal finance tool.
package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"golang.org/x/term"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/rprecigapuentes/luka/internal/auth"
	"github.com/rprecigapuentes/luka/internal/export"
	"github.com/rprecigapuentes/luka/internal/httpserver"
	"github.com/rprecigapuentes/luka/internal/mcpserver"
	"github.com/rprecigapuentes/luka/internal/reminder"
	"github.com/rprecigapuentes/luka/internal/service"
	"github.com/rprecigapuentes/luka/internal/store"
	"github.com/rprecigapuentes/luka/internal/tools"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

func main() {
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

func run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		_ = usage(stderr)
		return 2
	}
	switch args[0] {
	case "version":
		if _, err := fmt.Fprintf(stdout, "luka %s\n", version); err != nil {
			return 1
		}
		return 0
	case "mcp":
		return runMCP(args[1:], stdin, stdout, stderr)
	case "serve":
		return runServe(stderr)
	case "revoke":
		return runRevoke(args[1:], stdout, stderr)
	case "token":
		return runToken(args[1:], stdout, stderr)
	case "hash-password":
		return runHashPassword(stdin, stdout, stderr)
	case "export":
		return runExport(args[1:], stderr)
	case "import":
		return runImport(args[1:], stderr)
	case "backup":
		return runBackup(args[1:], stdout, stderr)
	case "help", "-h", "--help":
		if usage(stdout) != nil {
			return 1
		}
		return 0
	default:
		_, _ = fmt.Fprintf(stderr, "luka: unknown command %q\n\n", args[0])
		_ = usage(stderr)
		return 2
	}
}

// dbPath is the owner's database file: --db, then $LUKA_DB, then the XDG data directory.
func dbPath(flagValue string) (string, error) {
	if flagValue != "" {
		return flagValue, nil
	}
	if v := os.Getenv("LUKA_DB"); v != "" {
		return v, nil
	}
	if v := os.Getenv("XDG_DATA_HOME"); v != "" {
		return filepath.Join(v, "luka", "luka.db"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".local", "share", "luka", "luka.db"), nil
}

type nopWriteCloser struct{ io.Writer }

func (nopWriteCloser) Close() error { return nil }

// runMCP serves the tool registry over MCP on stdin/stdout. stdout carries
// only protocol frames; everything else goes to stderr.
func runMCP(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("luka mcp", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dbFlag := fs.String("db", "", "path of the SQLite database (default $LUKA_DB or ~/.local/share/luka/luka.db)")
	write := fs.Bool("write", os.Getenv("LUKA_WRITE") == "1", "enable the write tools (default read-only; or LUKA_WRITE=1)")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	path, err := dbPath(*dbFlag)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "luka: %v\n", err)
		return 1
	}
	db, err := store.Open(path)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "luka: open database %s: %v\n", path, err)
		return 1
	}
	defer func() { _ = db.Close() }()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	srv := mcpserver.New(tools.New(service.New(db), *write), version)
	transport := &mcp.IOTransport{Reader: io.NopCloser(stdin), Writer: nopWriteCloser{stdout}}
	if err := srv.Run(ctx, transport); err != nil && !errors.Is(err, context.Canceled) && !errors.Is(err, io.EOF) {
		_, _ = fmt.Fprintf(stderr, "luka: mcp: %v\n", err)
		return 1
	}
	return 0
}

func usage(w io.Writer) error {
	_, err := fmt.Fprint(w, `Usage: luka <command>

Commands:
  mcp       Serve the tools over MCP on stdin/stdout (read-only unless --write)
            flags: --db PATH, --write
  export    Write the database as JSON files into a directory
            luka export [--db PATH] DIR
  import    Rebuild an empty database from such a directory
            luka import [--db PATH] DIR
  backup    Pull and check the personal backup copies (pull, status)
  serve     Serve MCP over HTTP with OAuth login (configured by LUKA_* variables)
  revoke    Revoke every remote authorization: luka revoke [--db PATH]
  hash-password  Read a password and print its argon2id hash (for LUKA_OWNER_PASSWORD_HASH)
  version   Print the version
  help      Show this help

Planned: serve, chat. See specs/README.md.
`)
	return err
}

// dirCommand parses "[--db PATH] DIR" for export and import.
func dirCommand(name string, args []string, stderr io.Writer) (db, dir string, code int) {
	fs := flag.NewFlagSet("luka "+name, flag.ContinueOnError)
	fs.SetOutput(stderr)
	dbFlag := fs.String("db", "", "path of the SQLite database (default $LUKA_DB or ~/.local/share/luka/luka.db)")
	if err := fs.Parse(args); err != nil {
		return "", "", 2
	}
	if fs.NArg() != 1 {
		_, _ = fmt.Fprintf(stderr, "usage: luka %s [--db PATH] DIR\n", name)
		return "", "", 2
	}
	path, err := dbPath(*dbFlag)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "luka: %v\n", err)
		return "", "", 1
	}
	return path, fs.Arg(0), 0
}

func runExport(args []string, stderr io.Writer) int {
	path, dir, code := dirCommand("export", args, stderr)
	if code != 0 {
		return code
	}
	if _, err := os.Stat(path); err != nil {
		_, _ = fmt.Fprintf(stderr, "luka: database %s: %v\n", path, err)
		return 1
	}
	db, err := store.Open(path)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "luka: open database %s: %v\n", path, err)
		return 1
	}
	defer func() { _ = db.Close() }()
	if err := export.Export(context.Background(), db, dir, time.Now()); err != nil {
		_, _ = fmt.Fprintf(stderr, "luka: export: %v\n", err)
		return 1
	}
	return 0
}

// runImport fills an empty database. When the file does not exist yet it
// imports into a temporary file and renames it on success, so a failed import
// leaves nothing behind.
func runImport(args []string, stderr io.Writer) int {
	path, dir, code := dirCommand("import", args, stderr)
	if code != 0 {
		return code
	}
	target := path
	_, statErr := os.Stat(path)
	fresh := errors.Is(statErr, os.ErrNotExist)
	if fresh {
		target = path + ".importing"
		removeDB(target)
	}
	db, err := store.Open(target)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "luka: open database %s: %v\n", target, err)
		return 1
	}
	err = export.Import(context.Background(), db, dir)
	if cerr := db.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		if fresh {
			removeDB(target)
		}
		_, _ = fmt.Fprintf(stderr, "luka: import: %v\n", err)
		return 1
	}
	if fresh {
		if err := os.Rename(target, path); err != nil {
			removeDB(target)
			_, _ = fmt.Fprintf(stderr, "luka: import: %v\n", err)
			return 1
		}
	}
	return 0
}

func removeDB(path string) {
	for _, suffix := range []string{"", "-wal", "-shm"} {
		_ = os.Remove(path + suffix)
	}
}

// confirmTwice reads a password twice and requires both to match.
func confirmTwice(read func() (string, error)) (string, error) {
	first, err := read()
	if err != nil {
		return "", err
	}
	second, err := read()
	if err != nil {
		return "", err
	}
	if first != second {
		return "", errors.New("the two passwords differ")
	}
	if first == "" {
		return "", errors.New("the password is empty")
	}
	return first, nil
}

// runHashPassword prints an argon2id hash of a password the owner types. On a
// terminal it prompts twice without echo; with piped input it reads one line.
// Only the hash goes to stdout.
func runHashPassword(stdin io.Reader, stdout, stderr io.Writer) int {
	var password string
	var err error
	if f, ok := stdin.(*os.File); ok && term.IsTerminal(int(f.Fd())) {
		prompt := func(label string) func() (string, error) {
			return func() (string, error) {
				_, _ = fmt.Fprint(stderr, label)
				b, err := term.ReadPassword(int(f.Fd()))
				_, _ = fmt.Fprintln(stderr)
				return string(b), err
			}
		}
		first := prompt("Password: ")
		second := prompt("Repeat: ")
		calls := 0
		password, err = confirmTwice(func() (string, error) {
			calls++
			if calls == 1 {
				return first()
			}
			return second()
		})
	} else {
		var line string
		line, err = bufio.NewReader(stdin).ReadString('\n')
		if errors.Is(err, io.EOF) && line != "" {
			err = nil
		}
		password = strings.TrimRight(line, "\r\n")
		if err == nil && password == "" {
			err = errors.New("the password is empty")
		}
	}
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "luka: hash-password: %v\n", err)
		return 1
	}
	hash, err := auth.HashPassword(password)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "luka: hash-password: %v\n", err)
		return 1
	}
	if _, err := fmt.Fprintln(stdout, hash); err != nil {
		return 1
	}
	return 0
}

// runServe runs the HTTP server configured by the LUKA_* variables.
func runServe(stderr io.Writer) int {
	cfg, err := httpserver.ConfigFromEnv(os.Getenv)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "luka: serve: %v\n", err)
		return 1
	}
	cfg.Version = version
	path, err := dbPath(cfg.DBPath)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "luka: %v\n", err)
		return 1
	}
	db, err := store.Open(path)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "luka: open database %s: %v\n", path, err)
		return 1
	}
	defer func() { _ = db.Close() }()
	log := slog.New(slog.NewJSONHandler(stderr, nil))
	srv, err := httpserver.New(cfg, db, httpserver.WithLogger(log))
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "luka: serve: %v\n", err)
		return 1
	}
	ln, err := net.Listen("tcp", cfg.Addr)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "luka: serve: %v\n", err)
		return 1
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	waitReminder := startReminder(ctx, log, db)
	log.Info("listening", "addr", ln.Addr().String(), "public_url", cfg.PublicURL, "version", version)
	err = srv.Serve(ctx, ln)
	stop()
	waitReminder() // the job must stop before the deferred db.Close
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "luka: serve: %v\n", err)
		return 1
	}
	return 0
}

// startReminder starts the daily ntfy reminder (R33) as a goroutine tied to
// ctx when LUKA_NTFY_URL and LUKA_NTFY_TOKEN are set and valid. A problem is
// logged once and never stops serve.
func startReminder(ctx context.Context, log *slog.Logger, db *store.Store) (wait func()) {
	loc, err := time.LoadLocation(service.Location)
	if err != nil {
		log.Error("reminders are off: the service time zone could not be loaded", "error", err.Error())
		return func() {}
	}
	cfg, ok := reminder.ConfigFromEnv(os.Getenv, loc, log)
	if !ok {
		return func() {}
	}
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	job := reminder.New(cfg, service.New(db), db, client, time.Now, log)
	done := make(chan struct{})
	go func() {
		defer close(done)
		job.Run(ctx)
	}()
	return func() { <-done }
}

// runRevoke revokes every remote authorization at once.
func runRevoke(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("luka revoke", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dbFlag := fs.String("db", "", "path of the SQLite database (default $LUKA_DB or ~/.local/share/luka/luka.db)")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	path, err := dbPath(*dbFlag)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "luka: %v\n", err)
		return 1
	}
	db, err := store.Open(path)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "luka: open database %s: %v\n", path, err)
		return 1
	}
	defer func() { _ = db.Close() }()
	n, err := db.RevokeAllGrants(context.Background(), time.Now())
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "luka: revoke: %v\n", err)
		return 1
	}
	_, _ = fmt.Fprintf(stdout, "revoked %d authorizations\n", n)
	return 0
}
