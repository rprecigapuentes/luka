package store

import (
	"context"
	"time"
)

// Retention of the backup tables (R37.2c, R37.2f).
const (
	// ServedExportsKept is how many served_exports rows are kept.
	ServedExportsKept = 100
	// BackupAcksKept is how many backup_acks rows are kept.
	BackupAcksKept = 100
)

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
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `INSERT INTO served_exports (sha256, served_at) VALUES (?, ?)
		ON CONFLICT(sha256) DO UPDATE SET served_at = excluded.served_at`, sha256, servedAt); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM served_exports WHERE rowid NOT IN
		(SELECT rowid FROM served_exports ORDER BY served_at DESC, rowid DESC LIMIT ?)`, ServedExportsKept); err != nil {
		return err
	}
	return tx.Commit()
}

// ServedExport reports whether sha256 is in served_exports.
func (s *Store) ServedExport(ctx context.Context, sha256 string) (bool, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM served_exports WHERE sha256 = ?`, sha256).Scan(&n)
	return n > 0, err
}

// AddBackupAck stores a. When a row with the same machine and archive sha256
// already exists nothing is stored and stored is false (R37.2d). After an
// insert only the BackupAcksKept newest rows (by id) remain. The caller checks
// ServedExport first; AddBackupAck does not.
func (s *Store) AddBackupAck(ctx context.Context, a BackupAck) (stored bool, err error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()
	var n int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM backup_acks WHERE machine = ? AND archive_sha256 = ?`,
		a.Machine, a.SHA256).Scan(&n); err != nil {
		return false, err
	}
	if n > 0 {
		return false, nil
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO backup_acks (machine, archive_sha256, verified_at, created_at) VALUES (?, ?, ?, ?)`,
		a.Machine, a.SHA256, a.VerifiedAt, a.CreatedAt); err != nil {
		return false, err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM backup_acks WHERE id NOT IN
		(SELECT id FROM backup_acks ORDER BY id DESC LIMIT ?)`, BackupAcksKept); err != nil {
		return false, err
	}
	return true, tx.Commit()
}

// BackupAcks lists the stored acknowledgements, oldest first (by id).
func (s *Store) BackupAcks(ctx context.Context) ([]BackupAck, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, machine, archive_sha256, verified_at, created_at FROM backup_acks ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []BackupAck
	for rows.Next() {
		var a BackupAck
		if err := rows.Scan(&a.ID, &a.Machine, &a.SHA256, &a.VerifiedAt, &a.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// BackupStale reports whether the morning reminder should warn that no
// verified backup copy exists (R37.3): no acknowledgement received (created_at)
// in the last 7 days, and an export token (in any state: active, expired or revoked)
// created more than 7 days ago. Both limits are strict.
func (s *Store) BackupStale(ctx context.Context, now time.Time) (bool, error) {
	cut := now.Add(-7 * 24 * time.Hour).UTC().Format(time.RFC3339Nano)
	var ack, tok int
	if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM backup_acks WHERE julianday(created_at) >= julianday(?)`, cut).Scan(&ack); err != nil {
		return false, err
	}
	if ack > 0 {
		return false, nil
	}
	if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM api_tokens WHERE scope='export'
		AND julianday(created_at) < julianday(?)`, cut).Scan(&tok); err != nil {
		return false, err
	}
	return tok > 0, nil
}

// ExpiringExportTokens returns the active export tokens (not revoked) whose expiry
// falls after now and no later than now+within, by expires_at then id.
func (s *Store) ExpiringExportTokens(ctx context.Context, now time.Time, within time.Duration) ([]APIToken, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id,coalesce(label,''),hash,scope,created_at,expires_at,'' FROM api_tokens
		WHERE scope='export' AND revoked_at IS NULL AND expires_at IS NOT NULL
		AND julianday(expires_at) > julianday(?) AND julianday(expires_at) <= julianday(?)
		ORDER BY julianday(expires_at), id`, now.UTC().Format(time.RFC3339Nano), now.Add(within).UTC().Format(time.RFC3339Nano))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []APIToken
	for rows.Next() {
		var t APIToken
		if err := rows.Scan(&t.ID, &t.Label, &t.Hash, &t.Scope, &t.CreatedAt, &t.ExpiresAt, &t.RevokedAt); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}
