package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/rprecigapuentes/luka/internal/backup"
)

const backupUsage = "usage: luka backup pull --url URL --token-file FILE --dir DIR [--machine NAME] [--accept-regression] | status --dir DIR [--max-age 7d]"

// runBackup is `luka backup pull|status` (specs/backup R35, R36).
//
//	luka backup pull --url U --token-file F --dir D [--machine NAME] [--accept-regression]
//	luka backup status --dir D [--max-age 7d]
//
// Exit codes: 0 ok (also: today's copy exists, or another pull holds the lock),
// 1 runtime failure (including: no copy, or the copy older than --max-age),
// 2 usage error.
func runBackup(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		_, _ = fmt.Fprintln(stderr, backupUsage)
		return 2
	}
	switch args[0] {
	case "pull":
		return backupPull(args[1:], stdout, stderr)
	case "status":
		return backupStatus(args[1:], stdout, stderr)
	default:
		_, _ = fmt.Fprintf(stderr, "luka: backup: unknown subcommand %q\n%s\n", args[0], backupUsage)
		return 2
	}
}

func backupPull(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("luka backup pull", flag.ContinueOnError)
	fs.SetOutput(stderr)
	u := fs.String("url", "", "full URL of the export endpoint, for example https://host/v1/export")
	tokenFile := fs.String("token-file", "", "file holding the export token (mode 0600)")
	dir := fs.String("dir", "", "backup directory")
	machine := fs.String("machine", "", "machine name (default: the host name)")
	accept := fs.Bool("accept-regression", false, "rotate in an archive whose revision is below the newest kept copy's")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if fs.NArg() > 0 || *u == "" || *tokenFile == "" || *dir == "" {
		_, _ = fmt.Fprintln(stderr, backupUsage)
		return 2
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	res, err := backup.Pull(ctx, backup.Options{URL: *u, TokenFile: *tokenFile, Dir: *dir, Machine: *machine, AcceptRegression: *accept,
		AckURL: ackURL(*u)})
	for _, w := range res.Warnings {
		_, _ = fmt.Fprintf(stderr, "luka: backup: warning: %s\n", w)
	}
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "luka: backup pull: %v\n", err)
		return 1
	}
	_, _ = fmt.Fprintln(stdout, res.Message)
	return 0
}

func backupStatus(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("luka backup status", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dir := fs.String("dir", "", "backup directory")
	maxAge := fs.String("max-age", "", "fail when the newest copy is older than this (for example 7d or 72h)")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if fs.NArg() > 0 || *dir == "" {
		_, _ = fmt.Fprintln(stderr, backupUsage)
		return 2
	}
	var limit time.Duration
	if *maxAge != "" {
		d, err := parseAge(*maxAge)
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "luka: backup: bad --max-age %q\n%s\n", *maxAge, backupUsage)
			return 2
		}
		limit = d
	}
	info, err := backup.Status(backup.Options{Dir: *dir}, limit)
	if errors.Is(err, backup.ErrNoCopy) {
		_, _ = fmt.Fprintf(stderr, "luka: backup: no copy in %s\n", *dir)
		return 1
	}
	if err != nil && !errors.Is(err, backup.ErrTooOld) {
		_, _ = fmt.Fprintf(stderr, "luka: backup: %v\n", err)
		return 1
	}
	_, _ = fmt.Fprintf(stdout, "newest copy: %s\ndate: %s\nage: %s\n", info.File, info.Date.Format("2006-01-02"), formatAge(info.Age))
	if info.LastFailure != nil {
		_, _ = fmt.Fprintf(stdout, "last failure: %s %s\n", info.LastFailure.Time.Format(time.RFC3339), info.LastFailure.Message)
	}
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "luka: backup: the newest copy is older than %s\n", *maxAge)
		return 1
	}
	return 0
}

// parseAge reads a duration that may count days ("7d") or use Go's units ("72h").
func parseAge(s string) (time.Duration, error) {
	if n, ok := strings.CutSuffix(s, "d"); ok {
		days, err := strconv.Atoi(n)
		if err != nil || days <= 0 || days > 36500 {
			return 0, errors.New("bad days")
		}
		return time.Duration(days) * 24 * time.Hour, nil
	}
	d, err := time.ParseDuration(s)
	if err != nil || d <= 0 {
		return 0, errors.New("bad duration")
	}
	return d, nil
}

func formatAge(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	if d < time.Hour {
		return fmt.Sprintf("%dm", int(d.Minutes()))
	}
	h := int(d.Hours())
	return fmt.Sprintf("%dd%dh", h/24, h%24)
}

// ackURL derives the acknowledgement URL from the export URL by appending
// "/ack" to its path, so a query string or fragment stays where it belongs. An
// unparsable URL gives "": the pull itself then refuses the URL.
func ackURL(exportURL string) string {
	u, err := url.Parse(exportURL)
	if err != nil {
		return ""
	}
	u.Path = strings.TrimRight(u.Path, "/") + "/ack"
	u.RawPath = ""
	return u.String()
}
