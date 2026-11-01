package store

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/siddhant-71/feature-flag-platform/platform/internal/audit"
	"github.com/siddhant-71/feature-flag-platform/platform/internal/flags"
)

const flagCols = `id, flag_key, environment, description, enabled, percentage, version,
	auto_rollback, created_at, updated_at, full_rollout_at, deleted_at`

type scanner interface{ Scan(dest ...any) error }

func scanFlag(r scanner) (id int, f flags.Flag, err error) {
	var fullAt, deletedAt sql.NullTime
	err = r.Scan(&id, &f.Key, &f.Environment, &f.Description, &f.Enabled, &f.Percentage, &f.Version,
		&f.AutoRollback, &f.CreatedAt, &f.UpdatedAt, &fullAt, &deletedAt)
	if fullAt.Valid {
		t := fullAt.Time
		f.FullRolloutAt = &t
	}
	f.Deleted = deletedAt.Valid
	return
}

func (s *Store) queryFlags(ctx context.Context, query string, args ...any) ([]flags.Flag, error) {
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []flags.Flag{}
	for rows.Next() {
		_, f, err := scanFlag(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

// ListFlags returns live flags in one environment.
func (s *Store) ListFlags(ctx context.Context, env string) ([]flags.Flag, error) {
	return s.queryFlags(ctx, `SELECT `+flagCols+` FROM dbo.flags
		WHERE environment = @p1 AND deleted_at IS NULL ORDER BY flag_key`, env)
}

// ListFlagsSince returns every row (deleted ones too) changed after version,
// oldest first, so applying them in order gives the latest state.
func (s *Store) ListFlagsSince(ctx context.Context, env string, since int64) ([]flags.Flag, error) {
	return s.queryFlags(ctx, `SELECT `+flagCols+` FROM dbo.flags
		WHERE environment = @p1 AND version > @p2 ORDER BY version`, env, since)
}

// ListStale returns flags that have been fully on since before cutoff.
func (s *Store) ListStale(ctx context.Context, env string, cutoff time.Time) ([]flags.Flag, error) {
	return s.queryFlags(ctx, `SELECT `+flagCols+` FROM dbo.flags
		WHERE environment = @p1 AND deleted_at IS NULL AND enabled = 1 AND percentage = 100
		  AND full_rollout_at IS NOT NULL AND full_rollout_at < @p2
		ORDER BY full_rollout_at`, env, cutoff)
}

func (s *Store) GetFlag(ctx context.Context, env, key string) (flags.Flag, error) {
	_, f, err := scanFlag(s.db.QueryRowContext(ctx, `SELECT `+flagCols+` FROM dbo.flags
		WHERE flag_key = @p1 AND environment = @p2 AND deleted_at IS NULL`, key, env))
	if errors.Is(err, sql.ErrNoRows) {
		return f, ErrNotFound
	}
	return f, err
}

func nextVersion(ctx context.Context, tx *sql.Tx) (int64, error) {
	var v int64
	err := tx.QueryRowContext(ctx, `SELECT NEXT VALUE FOR dbo.flag_version_seq`).Scan(&v)
	return v, err
}

// CreateFlag inserts the flag and its first audit row in one transaction.
func (s *Store) CreateFlag(ctx context.Context, f flags.Flag, by, reason string) (flags.Flag, error) {
	err := s.withTx(ctx, func(tx *sql.Tx) error {
		v, err := nextVersion(ctx, tx)
		if err != nil {
			return err
		}
		f.Version = v
		var fullAt *time.Time
		if f.Enabled && f.Percentage == 100 {
			now := time.Now().UTC()
			fullAt = &now
		}
		err = tx.QueryRowContext(ctx, `INSERT INTO dbo.flags
			(flag_key, environment, description, enabled, percentage, version, auto_rollback, full_rollout_at)
			OUTPUT INSERTED.created_at, INSERTED.updated_at
			VALUES (@p1, @p2, @p3, @p4, @p5, @p6, @p7, @p8)`,
			f.Key, f.Environment, f.Description, f.Enabled, f.Percentage, f.Version, f.AutoRollback, nullTime(fullAt),
		).Scan(&f.CreatedAt, &f.UpdatedAt)
		if isUniqueViolation(err) {
			return ErrConflict
		}
		if err != nil {
			return err
		}
		f.FullRolloutAt = fullAt
		return insertAudit(ctx, tx, f.Environment, f.Key, nil, &f, by, reason)
	})
	return f, err
}

// UpdateFlag locks the row, lets change() edit it, bumps the version and writes
// an audit row, all in one transaction. It returns the old and new values.
func (s *Store) UpdateFlag(ctx context.Context, env, key, by, reason string,
	change func(*flags.Flag) error) (old, updated flags.Flag, err error) {

	err = s.withTx(ctx, func(tx *sql.Tx) error {
		id, cur, err := scanFlag(tx.QueryRowContext(ctx, `SELECT `+flagCols+` FROM dbo.flags WITH (UPDLOCK, ROWLOCK)
			WHERE flag_key = @p1 AND environment = @p2 AND deleted_at IS NULL`, key, env))
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		old, updated = cur, cur
		if err := change(&updated); err != nil {
			return err
		}
		if updated.Version, err = nextVersion(ctx, tx); err != nil {
			return err
		}

		// full_rollout_at marks when the flag reached 100% (stale detection).
		full := updated.Enabled && updated.Percentage == 100
		switch {
		case full && old.FullRolloutAt == nil:
			now := time.Now().UTC()
			updated.FullRolloutAt = &now
		case !full:
			updated.FullRolloutAt = nil
		}

		err = tx.QueryRowContext(ctx, `UPDATE dbo.flags SET
				description = @p1, enabled = @p2, percentage = @p3, auto_rollback = @p4,
				version = @p5, full_rollout_at = @p6, updated_at = SYSUTCDATETIME()
			OUTPUT INSERTED.updated_at
			WHERE id = @p7`,
			updated.Description, updated.Enabled, updated.Percentage, updated.AutoRollback,
			updated.Version, nullTime(updated.FullRolloutAt), id,
		).Scan(&updated.UpdatedAt)
		if err != nil {
			return err
		}
		return insertAudit(ctx, tx, env, key, &old, &updated, by, reason)
	})
	return old, updated, err
}

// DeleteFlag soft-deletes, so SDKs catching up learn the flag is gone.
func (s *Store) DeleteFlag(ctx context.Context, env, key, by, reason string) (flags.Flag, error) {
	var tomb flags.Flag
	err := s.withTx(ctx, func(tx *sql.Tx) error {
		id, cur, err := scanFlag(tx.QueryRowContext(ctx, `SELECT `+flagCols+` FROM dbo.flags WITH (UPDLOCK, ROWLOCK)
			WHERE flag_key = @p1 AND environment = @p2 AND deleted_at IS NULL`, key, env))
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		tomb = cur
		if tomb.Version, err = nextVersion(ctx, tx); err != nil {
			return err
		}
		tomb.Deleted = true
		err = tx.QueryRowContext(ctx, `UPDATE dbo.flags SET version = @p1,
				deleted_at = SYSUTCDATETIME(), updated_at = SYSUTCDATETIME()
			OUTPUT INSERTED.updated_at WHERE id = @p2`, tomb.Version, id).Scan(&tomb.UpdatedAt)
		if err != nil {
			return err
		}
		return insertAudit(ctx, tx, env, key, &cur, &tomb, by, reason)
	})
	return tomb, err
}

func insertAudit(ctx context.Context, tx *sql.Tx, env, key string, old, new *flags.Flag, by, reason string) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO dbo.audit_log
		(flag_key, environment, old_value, new_value, changed_by, reason)
		VALUES (@p1, @p2, @p3, @p4, @p5, @p6)`,
		key, env, nullJSON(audit.Snapshot(old)), nullJSON(audit.Snapshot(new)), by, reason)
	return err
}

func nullJSON(b []byte) sql.NullString {
	return sql.NullString{String: string(b), Valid: b != nil}
}

func nullTime(t *time.Time) sql.NullTime {
	if t == nil {
		return sql.NullTime{}
	}
	return sql.NullTime{Time: *t, Valid: true}
}

// ListAudit returns the newest changes first.
func (s *Store) ListAudit(ctx context.Context, env, key string, limit int) ([]audit.Entry, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT TOP (@p3) id, flag_key, environment, old_value, new_value,
			changed_by, reason, changed_at
		FROM dbo.audit_log WHERE environment = @p1 AND flag_key = @p2
		ORDER BY changed_at DESC, id DESC`, env, key, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []audit.Entry{}
	for rows.Next() {
		var e audit.Entry
		var oldV, newV sql.NullString
		if err := rows.Scan(&e.ID, &e.FlagKey, &e.Environment, &oldV, &newV,
			&e.ChangedBy, &e.Reason, &e.ChangedAt); err != nil {
			return nil, err
		}
		if oldV.Valid {
			e.OldValue = []byte(oldV.String)
		}
		if newV.Valid {
			e.NewValue = []byte(newV.String)
		}
		out = append(out, e)
	}
	return out, rows.Err()
}
