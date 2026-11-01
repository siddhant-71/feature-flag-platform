// Package store is the SQL Server (Azure SQL) layer: the main copy of every
// flag, the audit log, rollout plans and API keys.
//
// Hot paths (SDK downloads, SSE, canary health checks) never query SQL; they use
// Redis. That keeps the free Azure SQL database able to auto-pause when idle.
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/url"
	"time"

	mssql "github.com/microsoft/go-mssqldb"

	"github.com/siddhant-71/feature-flag-platform/platform/internal/config"
)

var (
	ErrNotFound = errors.New("not found")
	ErrConflict = errors.New("conflict")
)

type Store struct {
	db *sql.DB
}

// Open connects to Azure SQL, retrying for up to ~2 minutes. A paused
// serverless database takes about a minute to wake on the first connection.
func Open(ctx context.Context, cfg config.Config) (*Store, error) {
	if cfg.SQLServer == "" || cfg.SQLUser == "" {
		return nil, errors.New("AZURE_SQL_SERVER and AZURE_SQL_USER must be set (see .env)")
	}
	q := url.Values{}
	q.Set("database", cfg.SQLDatabase)
	q.Set("encrypt", "true")
	q.Set("connection timeout", "30")
	u := url.URL{
		Scheme:   "sqlserver",
		User:     url.UserPassword(cfg.SQLUser, cfg.SQLPassword), // escapes @, # etc.
		Host:     net.JoinHostPort(cfg.SQLServer, "1433"),
		RawQuery: q.Encode(),
	}
	db, err := sql.Open("sqlserver", u.String())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(10)
	db.SetMaxIdleConns(2)
	db.SetConnMaxIdleTime(5 * time.Minute)

	delay := 2 * time.Second
	for attempt := 1; ; attempt++ {
		pingCtx, cancel := context.WithTimeout(ctx, 40*time.Second)
		err = db.PingContext(pingCtx)
		cancel()
		if err == nil {
			return &Store{db: db}, nil
		}
		if attempt == 5 || ctx.Err() != nil {
			db.Close()
			return nil, fmt.Errorf("connect to SQL (if it says 'client IP not allowed', run scripts/allow-my-ip.ps1): %w", err)
		}
		slog.Warn("SQL not reachable yet, retrying (a paused database takes ~1 min to wake)", "attempt", attempt, "err", err)
		select {
		case <-time.After(delay):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		delay *= 2
	}
}

func (s *Store) Close() error { return s.db.Close() }

func (s *Store) Ping(ctx context.Context) error { return s.db.PingContext(ctx) }

// withTx runs fn in a transaction and commits only if fn succeeds.
func (s *Store) withTx(ctx context.Context, fn func(*sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		tx.Rollback()
		return err
	}
	return tx.Commit()
}

// isUniqueViolation detects SQL Server errors 2601/2627 (duplicate key).
func isUniqueViolation(err error) bool {
	var me mssql.Error
	if errors.As(err, &me) {
		return me.Number == 2601 || me.Number == 2627
	}
	return false
}
