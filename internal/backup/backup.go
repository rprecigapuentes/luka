// Package backup is the client of the personal backup: it pulls the export
// archive from a Luka server, verifies it by a round trip into a throwaway
// database, rotates it into a directory of daily and monthly copies and
// reports on the newest good copy (specs/backup R35-R37).
//
// This file holds the API and a stub: every function returns an error until
// the implementation task replaces the bodies.
package backup

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/rprecigapuentes/luka/internal/store"
)

const (
	// DefaultTimeout bounds a whole pull (R35.1e).
	DefaultTimeout = 5 * time.Minute
	// DefaultMaxBytes caps the archive download (R35.1g).
	DefaultMaxBytes int64 = 256 << 20
	// DailyKept and MonthlyKept are the retention counts (R36.1, R36.2b).
	DailyKept   = 14
	MonthlyKept = 6
	// QuarantineKept is how many regressed archives are kept (R35.11).
	QuarantineKept = 3
)

var (
	// ErrNotImplemented is what the stub returns.
	ErrNotImplemented = errors.New("not implemented")
	// ErrClientTooOld: the archive's format or schema version is newer than
	// this client supports (R35.10). The message says the client is too old.
	ErrClientTooOld = errors.New("backup: this client is too old for the archive")
	// ErrRegression: the archive's revision is below the newest kept copy's
	// and it was quarantined instead of rotated in (R35.11).
	ErrRegression = errors.New("backup: archive revision is below the newest kept copy")
	// ErrNoCopy is returned by Status when the directory holds no copy (R36.5c).
	ErrNoCopy = errors.New("backup: no copy")
	// ErrTooOld is returned by Status when the newest copy is older than the
	// maximum age (R36.5b).
	ErrTooOld = errors.New("backup: newest copy is older than the maximum age")
)

// AckInfo is what the acknowledgement hook receives after a verified pull
// (R37.1; the network acknowledgement itself is BK-T6).
type AckInfo struct {
	Machine    string
	SHA256     string
	VerifiedAt time.Time
}

// Hooks lets tests observe and interrupt the filesystem steps. A nil field
// means the real operation; a non-nil one is called INSTEAD of it, so a test
// hook that wants the real effect performs it itself.
type Hooks struct {
	// BeforeRename runs after every check passed (hash, checksums, version
	// guard, round trip, regression guard) and before the archive is synced and
	// renamed. tmpArchive is the path of the verified archive inside D/tmp-*.
	// An error aborts the pull as if it had failed there.
	BeforeRename func(tmpArchive string) error
	// ReExport replaces export.Export in the round trip: db is the throwaway
	// database the archive was imported into, dir an empty directory under
	// D/tmp-*, now the export time.
	ReExport func(ctx context.Context, db *store.Store, dir string, now time.Time) error
	// SyncFile fsyncs a file (the verified archive before its rename).
	SyncFile func(path string) error
	// Rename replaces os.Rename for the archive's move into daily/.
	Rename func(oldpath, newpath string) error
	// Link replaces os.Link for the monthly copy; an error makes the client
	// fall back to copy, sync and rename (R36.2).
	Link func(oldpath, newpath string) error
	// SyncDir fsyncs a directory (after a rename, before any deletion; R35.5c).
	SyncDir func(dir string) error
	// Remove replaces os.Remove for deleting old copies (retention and
	// quarantine pruning). It is not used for temporaries.
	Remove func(path string) error
}

// Options configures Pull and Status. Status uses only Dir and Now.
type Options struct {
	// URL is the full URL of the export endpoint (for example
	// https://host/v1/export); the client requests exactly this URL.
	URL string
	// TokenFile holds the bearer token; it must be a non-empty file readable
	// only by its owner.
	TokenFile string
	// Dir is the backup directory D.
	Dir string
	// Machine names this machine (R37.0); empty means the host name.
	Machine string
	// AcceptRegression rotates in an archive whose revision is below the
	// newest kept copy's (R35.12).
	AcceptRegression bool
	// Now is the clock; dates are taken in Now()'s own location (R35.6b).
	// Nil means time.Now.
	Now func() time.Time
	// Client is the HTTP client; nil means a default one.
	Client *http.Client
	// Logger receives progress lines, never the token; nil discards.
	Logger *slog.Logger
	// Ack is called once after a verified copy is in place. Nil-safe. Its
	// error never fails the pull (R37.1b).
	Ack func(context.Context, AckInfo) error
	// Timeout bounds the whole pull; zero means DefaultTimeout.
	Timeout time.Duration
	// MaxBytes caps the download; zero means DefaultMaxBytes.
	MaxBytes int64
	// Hooks are test seams.
	Hooks Hooks
}

// Result tells what a pull did.
type Result struct {
	// Downloaded: a new copy was verified and rotated in.
	Downloaded bool
	// Skipped: today's copy already existed, no request was made.
	Skipped bool
	// Locked: another pull holds the directory lock; nothing was done.
	Locked bool
	// Quarantined: the archive's revision regressed and it went to quarantine/.
	Quarantined bool
	// File is the base name of the daily copy (luka-YYYY-MM-DD.tar), or of the
	// quarantined file, or of today's existing copy when Skipped.
	File string
	// Revision and SHA256 describe the downloaded archive (zero when none).
	Revision int64
	SHA256   string
	// Warnings are non-fatal notes (for example a failed retention delete).
	Warnings []string
	// Message is a one-line human summary for the CLI.
	Message string
}

// Pull downloads, verifies and rotates one copy. See the package comment.
func Pull(ctx context.Context, o Options) (Result, error) {
	return Result{}, ErrNotImplemented
}

// ResolveMachine returns the machine name (R37.0): name when given, which must
// be 1 to 64 characters of [A-Za-z0-9._-] or an error is returned; otherwise
// the host name from hostname, with every character outside that set replaced
// by '-' and cut to 64 characters; an empty result or a hostname error is an
// error.
func ResolveMachine(name string, hostname func() (string, error)) (string, error) {
	return "", ErrNotImplemented
}

// Problem is a failure or warning recorded in state.json (R36.6b).
type Problem struct {
	Time    time.Time
	Message string
}

// StatusInfo describes the newest good copy.
type StatusInfo struct {
	// HasCopy is false when D holds no copy.
	HasCopy bool
	// File is the newest daily copy's base name, Date its calendar date (local
	// midnight in Now()'s location) and Age Now() minus Date.
	File string
	Date time.Time
	Age  time.Duration
	// LastFailure is the failure or warning in state.json, if any.
	LastFailure *Problem
}

// Status reports the newest copy of D/daily by the date in its file name
// (R36.5). It returns the info together with ErrNoCopy when there is no copy
// and with ErrTooOld when maxAge is positive and Age exceeds it.
func Status(o Options, maxAge time.Duration) (StatusInfo, error) {
	return StatusInfo{}, ErrNotImplemented
}
