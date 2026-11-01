package store

import (
	"context"
	"database/sql"
	"io/fs"
	"log/slog"
	"sort"

	"github.com/siddhant-71/feature-flag-platform/platform/migrations"
)

// Migrate applies every migrations/*.sql file that hasn't run yet, in name
// order, each in its own transaction.
func (s *Store) Migrate(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `
IF OBJECT_ID(N'dbo.schema_migrations', N'U') IS NULL
    CREATE TABLE dbo.schema_migrations (
        name       NVARCHAR(200) PRIMARY KEY,
        applied_at DATETIME2 NOT NULL DEFAULT SYSUTCDATETIME()
    );`)
	if err != nil {
		return err
	}

	names, err := fs.Glob(migrations.FS, "*.sql")
	if err != nil {
		return err
	}
	sort.Strings(names)

	for _, name := range names {
		var n int
		if err := s.db.QueryRowContext(ctx,
			`SELECT COUNT(*) FROM dbo.schema_migrations WHERE name = @p1`, name).Scan(&n); err != nil {
			return err
		}
		if n > 0 {
			continue
		}
		body, err := migrations.FS.ReadFile(name)
		if err != nil {
			return err
		}
		err = s.withTx(ctx, func(tx *sql.Tx) error {
			if _, err := tx.ExecContext(ctx, string(body)); err != nil {
				return err
			}
			_, err := tx.ExecContext(ctx, `INSERT INTO dbo.schema_migrations (name) VALUES (@p1)`, name)
			return err
		})
		if err != nil {
			return err
		}
		slog.Info("applied migration", "name", name)
	}
	return nil
}
