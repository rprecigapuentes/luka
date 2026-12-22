// Command luka is an agent-first personal finance tool.
package main

import (
	"fmt"
	"io"
	"os"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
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

func usage(w io.Writer) error {
	_, err := fmt.Fprint(w, `Usage: luka <command>

Commands:
  version   Print the version
  help      Show this help

Planned: mcp, serve, chat, export, import. See specs/README.md.
`)
	return err
}
