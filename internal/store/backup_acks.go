package store

import (
	"context"
	"errors"
)

// Retention of the backup tables (R37.2c, R37.2f).
const (
	// ServedExportsKept is how many served_exports rows are kept.
	ServedExportsKept = 100
	// BackupAcksKept is how many backup_acks rows are kept.
	BackupAcksKept = 100
)

// ErrBackupAcksNotImplemented marks the BK-T6 stubs.
var ErrBackupAcksNotImplemented = errors.New("store: backup acknowledgements not implemented")

// BackupAck is a stored backup_acks row. Timestamps are RFC 3339 strings in
// UTC (RFC3339Nano). CreatedAt is the server's receipt time; VerifiedAt is the
// client's own claim, kept for information only. ID is set by the database.
type BackupAck struct {
	ID                                     int64
	Machine, SHA256, VerifiedAt, CreatedAt string
}

// RecordServedExport remembers that this server served the archive with the
// given sha256 (lowercase hex) at servedAt. Recording a hash already present
// is not an error and refreshes its served_at. After the insert only the
// ServedExportsKept newest rows (by served_at, then insertion order) remain.
func (s *Store) RecordServedExport(ctx context.Context, sha256 string, servedAt string) error {
	return ErrBackupAcksNotImplemented
}

// ServedExport reports whether sha256 is in served_exports.
func (s *Store) ServedExport(ctx context.Context, sha256 string) (bool, error) {
	return false, ErrBackupAcksNotImplemented
}

// AddBackupAck stores a. When a row with the same machine and archive sha256
// already exists nothing is stored and stored is false (R37.2d). After an
// insert only the BackupAcksKept newest rows (by id) remain. The caller checks
// ServedExport first; AddBackupAck does not.
func (s *Store) AddBackupAck(ctx context.Context, a BackupAck) (stored bool, err error) {
	return false, ErrBackupAcksNotImplemented
}

// BackupAcks lists the stored acknowledgements, oldest first (by id).
func (s *Store) BackupAcks(ctx context.Context) ([]BackupAck, error) {
	return nil, ErrBackupAcksNotImplemented
}
