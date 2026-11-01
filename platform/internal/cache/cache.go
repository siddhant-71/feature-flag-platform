// Package cache keeps the fast copy of flags and API keys in Redis, plus a
// leader lock for the canary engine. SQL stays the main copy.
package cache

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/siddhant-71/feature-flag-platform/platform/internal/flags"
	"github.com/siddhant-71/feature-flag-platform/platform/internal/store"
)

type Cache struct {
	rdb *redis.Client
}

func New(rdb *redis.Client) *Cache { return &Cache{rdb: rdb} }

func flagsKey(env string) string { return "ff:flags:" + env }
func verKey(env string) string   { return "ff:ver:" + env }
func readyKey(env string) string { return "ff:ready:" + env }
func apiKeyKey(hash string) string {
	return "ff:apikey:" + hash
}

// putFlag only writes if the incoming version is newer than what's stored,
// so two writers finishing out of order can't leave an old value behind.
var putFlag = redis.NewScript(`
local cur = redis.call('HGET', KEYS[1], ARGV[1])
if cur then
  local v = cjson.decode(cur).version
  if v and tonumber(v) >= tonumber(ARGV[3]) then return 0 end
end
redis.call('HSET', KEYS[1], ARGV[1], ARGV[2])
local mv = tonumber(redis.call('GET', KEYS[2]) or '0')
if tonumber(ARGV[3]) > mv then redis.call('SET', KEYS[2], ARGV[3]) end
return 1`)

func (c *Cache) PutFlag(ctx context.Context, f flags.Flag) error {
	b, err := json.Marshal(f)
	if err != nil {
		return err
	}
	return putFlag.Run(ctx, c.rdb, []string{flagsKey(f.Environment), verKey(f.Environment)},
		f.Key, b, f.Version).Err()
}

// Ready reports whether the snapshot for env has been built at least once.
func (c *Cache) Ready(ctx context.Context, env string) (bool, error) {
	n, err := c.rdb.Exists(ctx, readyKey(env)).Result()
	return n == 1, err
}

// Rebuild replaces the snapshot with rows from SQL (deleted ones included as tombstones).
func (c *Cache) Rebuild(ctx context.Context, env string, rows []flags.Flag) error {
	var maxVer int64
	pipe := c.rdb.TxPipeline()
	pipe.Del(ctx, flagsKey(env))
	for _, f := range rows {
		b, err := json.Marshal(f)
		if err != nil {
			return err
		}
		pipe.HSet(ctx, flagsKey(env), f.Key, b) // rows come oldest first, so the newest wins
		maxVer = max(maxVer, f.Version)
	}
	pipe.Set(ctx, verKey(env), maxVer, 0)
	pipe.Set(ctx, readyKey(env), 1, 0)
	_, err := pipe.Exec(ctx)
	return err
}

// Snapshot returns every flag (tombstones included) and the highest version.
func (c *Cache) Snapshot(ctx context.Context, env string) ([]flags.Flag, int64, error) {
	pipe := c.rdb.Pipeline()
	all := pipe.HGetAll(ctx, flagsKey(env))
	ver := pipe.Get(ctx, verKey(env))
	if _, err := pipe.Exec(ctx); err != nil && !errors.Is(err, redis.Nil) {
		return nil, 0, err
	}
	out := make([]flags.Flag, 0, len(all.Val()))
	for _, raw := range all.Val() {
		var f flags.Flag
		if err := json.Unmarshal([]byte(raw), &f); err == nil {
			out = append(out, f)
		}
	}
	v, _ := strconv.ParseInt(ver.Val(), 10, 64)
	return out, v, nil
}

func (c *Cache) GetFlag(ctx context.Context, env, key string) (flags.Flag, bool, error) {
	raw, err := c.rdb.HGet(ctx, flagsKey(env), key).Result()
	if errors.Is(err, redis.Nil) {
		return flags.Flag{}, false, nil
	}
	if err != nil {
		return flags.Flag{}, false, err
	}
	var f flags.Flag
	if err := json.Unmarshal([]byte(raw), &f); err != nil {
		return f, false, err
	}
	return f, !f.Deleted, nil
}

func (c *Cache) APIKey(ctx context.Context, hash string) (store.APIKey, bool, error) {
	var k store.APIKey
	ok, err := c.GetJSON(ctx, apiKeyKey(hash), &k)
	return k, ok, err
}

func (c *Cache) SetAPIKey(ctx context.Context, hash string, k store.APIKey) error {
	return c.SetJSON(ctx, apiKeyKey(hash), k, 24*time.Hour)
}

func (c *Cache) DelAPIKey(ctx context.Context, hash string) error {
	return c.rdb.Del(ctx, apiKeyKey(hash)).Err()
}

func (c *Cache) SetJSON(ctx context.Context, key string, v any, ttl time.Duration) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return c.rdb.Set(ctx, key, b, ttl).Err()
}

func (c *Cache) GetJSON(ctx context.Context, key string, v any) (bool, error) {
	b, err := c.rdb.Get(ctx, key).Bytes()
	if errors.Is(err, redis.Nil) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, json.Unmarshal(b, v)
}

// holdLock takes the lock if free, or extends it if we already hold it.
var holdLock = redis.NewScript(`
if redis.call('GET', KEYS[1]) == ARGV[1] then
  redis.call('PEXPIRE', KEYS[1], ARGV[2])
  return 1
end
if redis.call('SET', KEYS[1], ARGV[1], 'NX', 'PX', ARGV[2]) then return 1 end
return 0`)

// HoldLock is a simple leader election: only one canary engine acts at a time.
func (c *Cache) HoldLock(ctx context.Context, key, owner string, ttl time.Duration) (bool, error) {
	n, err := holdLock.Run(ctx, c.rdb, []string{key}, owner, ttl.Milliseconds()).Int()
	return n == 1, err
}
