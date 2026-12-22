// Command luka is an agent-first personal finance tool.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/rprecigapuentes/luka/internal/mcpserver"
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
  version   Print the version
  help      Show this help

Planned: serve, chat, export, import. See specs/README.md.
`)
	return err
}
