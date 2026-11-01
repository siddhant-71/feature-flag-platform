// Command canary runs the Canary Engine: it walks running rollout plans up
// their steps while health is good and rolls them back when it isn't.
// Run two for safety; a Redis lock keeps only one in charge.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/prometheus/client_golang/prometheus/promhttp"

	"github.com/siddhant-71/feature-flag-platform/platform/internal/alert"
	"github.com/siddhant-71/feature-flag-platform/platform/internal/cache"
	"github.com/siddhant-71/feature-flag-platform/platform/internal/canary"
	"github.com/siddhant-71/feature-flag-platform/platform/internal/config"
	"github.com/siddhant-71/feature-flag-platform/platform/internal/control"
	"github.com/siddhant-71/feature-flag-platform/platform/internal/httpx"
	"github.com/siddhant-71/feature-flag-platform/platform/internal/metrics"
	"github.com/siddhant-71/feature-flag-platform/platform/internal/pubsub"
	"github.com/siddhant-71/feature-flag-platform/platform/internal/store"
)

func main() {
	cfg := config.Load()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	st, err := store.Open(ctx, cfg)
	if err != nil {
		slog.Error("database", "err", err)
		os.Exit(1)
	}
	defer st.Close()
	rdb := pubsub.NewRedis(cfg)
	svc := control.New(st, cache.New(rdb), pubsub.NewBus(rdb))
	go svc.RunRepair(ctx)

	host, _ := os.Hostname()
	eng := &canary.Engine{
		Ctl: &canary.Controller{
			Store: st, Flags: svc, Bus: svc.Bus, Cache: svc.Cache, Alert: alert.New(cfg.AlertWebhookURL),
		},
		Collector: metrics.NewCollector(rdb),
		Interval:  cfg.CanaryInterval,
		Opt:       canary.DefaultOptions,
		ID:        fmt.Sprintf("%s-%d", host, os.Getpid()),
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("ok")) })
	mux.Handle("/metrics", promhttp.Handler())
	srv := &http.Server{Addr: ":" + cfg.MetricsPort, Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	go func() {
		if err := httpx.Serve(ctx, srv); err != nil && !errors.Is(err, http.ErrServerClosed) {
			slog.Error("metrics server stopped", "err", err)
		}
	}()

	slog.Info("canary engine starting", "id", eng.ID, "interval", eng.Interval)
	eng.Run(ctx)
}
