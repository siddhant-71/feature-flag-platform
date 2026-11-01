// Package control is the one path every flag change takes:
// save in SQL (main copy) → update the Redis copy → announce on Pub/Sub.
// The API and the canary engine both change flags through it.
package control

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/siddhant-71/feature-flag-platform/platform/internal/cache"
	"github.com/siddhant-71/feature-flag-platform/platform/internal/flags"
	"github.com/siddhant-71/feature-flag-platform/platform/internal/pubsub"
	"github.com/siddhant-71/feature-flag-platform/platform/internal/store"
)

type Service struct {
	Store *store.Store
	Cache *cache.Cache
	Bus   *pubsub.Bus

	mu    sync.Mutex
	dirty map[string]bool // envs whose Redis copy may be behind SQL
}

func New(st *store.Store, c *cache.Cache, b *pubsub.Bus) *Service {
	return &Service{Store: st, Cache: c, Bus: b, dirty: map[string]bool{}}
}

func (s *Service) Create(ctx context.Context, f flags.Flag, by, reason string) (flags.Flag, error) {
	f, err := s.Store.CreateFlag(ctx, f, by, reason)
	if err == nil {
		s.deliver(ctx, f, by)
	}
	return f, err
}

func (s *Service) Update(ctx context.Context, env, key, by, reason string,
	change func(*flags.Flag) error) (old, updated flags.Flag, err error) {
	old, updated, err = s.Store.UpdateFlag(ctx, env, key, by, reason, change)
	if err == nil {
		s.deliver(ctx, updated, by)
	}
	return
}

func (s *Service) Delete(ctx context.Context, env, key, by, reason string) (flags.Flag, error) {
	tomb, err := s.Store.DeleteFlag(ctx, env, key, by, reason)
	if err == nil {
		s.deliver(ctx, tomb, by)
	}
	return tomb, err
}

// deliver never fails the request: SQL already has the change. If Redis is
// down, the env is marked dirty and RunRepair rebuilds it later.
func (s *Service) deliver(ctx context.Context, f flags.Flag, by string) {
	if err := s.Cache.PutFlag(ctx, f); err != nil {
		slog.Error("cache update failed; will rebuild", "flag", f.Key, "env", f.Environment, "err", err)
		s.markDirty(f.Environment)
	}
	change := flags.Change{Flag: f, ChangedBy: by, At: time.Now().UTC()}
	if err := s.Bus.PublishFlag(ctx, change); err != nil {
		slog.Error("publish failed; SDKs will catch up by polling", "flag", f.Key, "err", err)
	}
}

func (s *Service) markDirty(env string) {
	s.mu.Lock()
	s.dirty[env] = true
	s.mu.Unlock()
}

// RunRepair rebuilds dirty Redis copies every 10s. It only touches SQL
// when something actually failed, so an idle system lets the DB auto-pause.
func (s *Service) RunRepair(ctx context.Context) {
	t := time.NewTicker(10 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		s.mu.Lock()
		envs := make([]string, 0, len(s.dirty))
		for env := range s.dirty {
			envs = append(envs, env)
		}
		s.mu.Unlock()
		for _, env := range envs {
			if err := s.rebuild(ctx, env); err == nil {
				s.mu.Lock()
				delete(s.dirty, env)
				s.mu.Unlock()
				slog.Info("rebuilt Redis copy", "env", env)
			}
		}
	}
}

func (s *Service) rebuild(ctx context.Context, env string) error {
	rows, err := s.Store.ListFlagsSince(ctx, env, 0)
	if err != nil {
		return err
	}
	return s.Cache.Rebuild(ctx, env, rows)
}

// Snapshot returns all flags for env plus the highest version, from Redis.
// The first call per env builds the Redis copy from SQL. If Redis is down,
// it falls back to SQL so SDKs can still start.
func (s *Service) Snapshot(ctx context.Context, env string) ([]flags.Flag, int64, error) {
	ready, err := s.Cache.Ready(ctx, env)
	if err == nil && !ready {
		err = s.rebuild(ctx, env)
	}
	if err == nil {
		var all []flags.Flag
		var ver int64
		if all, ver, err = s.Cache.Snapshot(ctx, env); err == nil {
			return all, ver, nil
		}
	}
	slog.Warn("Redis unavailable, serving flags from SQL", "env", env, "err", err)
	s.markDirty(env)
	all, err := s.Store.ListFlagsSince(ctx, env, 0)
	if err != nil {
		return nil, 0, err
	}
	latest := map[string]flags.Flag{}
	var ver int64
	for _, f := range all {
		latest[f.Key] = f
		ver = max(ver, f.Version)
	}
	out := make([]flags.Flag, 0, len(latest))
	for _, f := range latest {
		out = append(out, f)
	}
	return out, ver, nil
}

// GetFlag reads one flag from Redis, falling back to SQL.
func (s *Service) GetFlag(ctx context.Context, env, key string) (flags.Flag, error) {
	if ready, err := s.Cache.Ready(ctx, env); err == nil && ready {
		if f, ok, err := s.Cache.GetFlag(ctx, env, key); err == nil {
			if !ok {
				return f, store.ErrNotFound
			}
			return f, nil
		}
	}
	return s.Store.GetFlag(ctx, env, key)
}

var ErrBadKey = errors.New("invalid API key")

// Authenticate turns a raw SDK API key into its record, caching the lookup in
// Redis so SSE connects and metric uploads don't hit SQL.
func (s *Service) Authenticate(ctx context.Context, raw string) (store.APIKey, error) {
	if raw == "" {
		return store.APIKey{}, ErrBadKey
	}
	hash := store.HashAPIKey(raw)
	if k, ok, err := s.Cache.APIKey(ctx, hash); err == nil && ok {
		return k, nil
	}
	k, err := s.Store.LookupAPIKey(ctx, hash)
	if errors.Is(err, store.ErrNotFound) {
		return k, ErrBadKey
	}
	if err != nil {
		return k, err
	}
	if err := s.Cache.SetAPIKey(ctx, hash, k); err != nil {
		slog.Warn("could not cache API key", "err", err)
	}
	return k, nil
}
