package store

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"time"
)

type APIKey struct {
	ID          int       `json:"id"`
	Prefix      string    `json:"prefix"`
	AppName     string    `json:"app_name"`
	Environment string    `json:"environment"`
	CreatedAt   time.Time `json:"created_at"`
}

// HashAPIKey is how keys are stored and looked up: sha256 hex of the raw key.
func HashAPIKey(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

// CreateAPIKey makes a new key and returns the raw value. It is shown once and never stored.
func (s *Store) CreateAPIKey(ctx context.Context, app, env string) (string, APIKey, error) {
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		return "", APIKey{}, err
	}
	raw := "ff_" + env + "_" + hex.EncodeToString(b)
	k := APIKey{Prefix: raw[:12], AppName: app, Environment: env}
	err := s.db.QueryRowContext(ctx, `INSERT INTO dbo.api_keys (key_hash, key_prefix, app_name, environment)
		OUTPUT INSERTED.id, INSERTED.created_at VALUES (@p1, @p2, @p3, @p4)`,
		HashAPIKey(raw), k.Prefix, app, env).Scan(&k.ID, &k.CreatedAt)
	return raw, k, err
}

func (s *Store) LookupAPIKey(ctx context.Context, hash string) (APIKey, error) {
	var k APIKey
	err := s.db.QueryRowContext(ctx, `SELECT id, key_prefix, app_name, environment, created_at
		FROM dbo.api_keys WHERE key_hash = @p1 AND revoked_at IS NULL`, hash).
		Scan(&k.ID, &k.Prefix, &k.AppName, &k.Environment, &k.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return k, ErrNotFound
	}
	return k, err
}

func (s *Store) ListAPIKeys(ctx context.Context) ([]APIKey, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, key_prefix, app_name, environment, created_at
		FROM dbo.api_keys WHERE revoked_at IS NULL ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []APIKey{}
	for rows.Next() {
		var k APIKey
		if err := rows.Scan(&k.ID, &k.Prefix, &k.AppName, &k.Environment, &k.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

// RevokeAPIKey returns the revoked key's hash so callers can evict it from the cache.
func (s *Store) RevokeAPIKey(ctx context.Context, id int) (string, error) {
	var hash string
	err := s.db.QueryRowContext(ctx, `UPDATE dbo.api_keys SET revoked_at = SYSUTCDATETIME()
		OUTPUT INSERTED.key_hash WHERE id = @p1 AND revoked_at IS NULL`, id).Scan(&hash)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	return hash, err
}
