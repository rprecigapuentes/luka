package main

import (
	"fmt"
	"io"
)

// runBackup is `luka backup pull|status` (specs/backup R35, R36). Stub: the
// implementation replaces it.
//
//	luka backup pull --url U --token-file F --dir D [--machine NAME] [--accept-regression]
//	luka backup status --dir D [--max-age 7d]
//
// Exit codes: 0 ok (also: today's copy exists, or another pull holds the lock),
// 1 runtime failure (including: no copy, or the copy older than --max-age),
// 2 usage error.
func runBackup(args []string, stdout, stderr io.Writer) int {
	_, _ = fmt.Fprintln(stderr, "luka: backup: not implemented")
	return 1
}
