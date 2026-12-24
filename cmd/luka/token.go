package main

import (
	"fmt"
	"io"
)

// runToken is `luka token create|list|revoke`.
//
// STUB (BK-T3, tests first). The contract is in cmd/luka/token_test.go:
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
	_, _ = fmt.Fprintln(stderr, "luka: token: not implemented")
	return 1
}
