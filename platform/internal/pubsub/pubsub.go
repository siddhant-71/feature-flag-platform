// Package pubsub is the "group chat" between our own servers, on Redis Pub/Sub.
// Messages can be lost (e.g. while a subscriber reconnects); SDK polling and
// version-based catch-up cover that gap.
package pubsub

import (
	"context"
	"encoding/json"
	"log/slog"
	"strconv"

	"github.com/redis/go-redis/v9"

	"github.com/siddhant-71/feature-flag-platform/platform/internal/config"
	"github.com/siddhant-71/feature-flag-platform/platform/internal/flags"
)

const (
	ChanFlags    = "ff:flags"    // a flag was saved
	ChanRollouts = "ff:rollouts" // a rollout plan changed state
)

func NewRedis(cfg config.Config) *redis.Client {
	return redis.NewClient(&redis.Options{Addr: cfg.RedisAddr, Password: cfg.RedisPassword})
}

type Bus struct {
	rdb *redis.Client
}

func NewBus(rdb *redis.Client) *Bus { return &Bus{rdb: rdb} }

func (b *Bus) PublishFlag(ctx context.Context, c flags.Change) error {
	msg, err := json.Marshal(c)
	if err != nil {
		return err
	}
	return b.rdb.Publish(ctx, ChanFlags, msg).Err()
}

// SubscribeFlags delivers changes until ctx ends. go-redis reconnects on its own.
func (b *Bus) SubscribeFlags(ctx context.Context) <-chan flags.Change {
	out := make(chan flags.Change, 256)
	ps := b.rdb.Subscribe(ctx, ChanFlags)
	go func() {
		defer close(out)
		defer ps.Close()
		for {
			select {
			case <-ctx.Done():
				return
			case m, ok := <-ps.Channel():
				if !ok {
					return
				}
				var c flags.Change
				if err := json.Unmarshal([]byte(m.Payload), &c); err != nil {
					slog.Warn("bad flag message", "err", err)
					continue
				}
				out <- c
			}
		}
	}()
	return out
}

func (b *Bus) PublishRollout(ctx context.Context, planID int) error {
	return b.rdb.Publish(ctx, ChanRollouts, strconv.Itoa(planID)).Err()
}

// SubscribeRollouts delivers plan IDs whose state changed.
func (b *Bus) SubscribeRollouts(ctx context.Context) <-chan int {
	out := make(chan int, 64)
	ps := b.rdb.Subscribe(ctx, ChanRollouts)
	go func() {
		defer close(out)
		defer ps.Close()
		for {
			select {
			case <-ctx.Done():
				return
			case m, ok := <-ps.Channel():
				if !ok {
					return
				}
				if id, err := strconv.Atoi(m.Payload); err == nil {
					out <- id
				}
			}
		}
	}()
	return out
}
