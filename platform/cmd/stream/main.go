// Command stream is a Stream Server. SDKs keep an SSE connection open here;
// every flag change heard on Redis Pub/Sub is pushed down those connections.
// Stream servers are identical and stateless, so you can run as many as needed.
package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"slices"
	"strconv"
	"syscall"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/prometheus/client_golang/prometheus/promhttp"

	"github.com/siddhant-71/feature-flag-platform/platform/internal/cache"
	"github.com/siddhant-71/feature-flag-platform/platform/internal/config"
	"github.com/siddhant-71/feature-flag-platform/platform/internal/control"
	"github.com/siddhant-71/feature-flag-platform/platform/internal/flags"
	"github.com/siddhant-71/feature-flag-platform/platform/internal/httpx"
	"github.com/siddhant-71/feature-flag-platform/platform/internal/pubsub"
	"github.com/siddhant-71/feature-flag-platform/platform/internal/store"
)

const (
	heartbeatEvery = 15 * time.Second // keeps proxies from closing idle connections
	writeTimeout   = 10 * time.Second // a client that can't take a write this fast is gone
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

	h := newHub()
	go func() {
		for c := range svc.Bus.SubscribeFlags(ctx) {
			h.broadcast(c.Flag)
		}
	}()

	r := chi.NewRouter()
	r.Use(middleware.Recoverer)
	r.Get("/healthz", func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("ok")) })
	r.Handle("/metrics", promhttp.Handler())
	r.With(httpx.RequireAPIKey(svc)).Get("/sdk/stream", streamHandler(svc, h))

	// No WriteTimeout: SSE responses stay open for hours. Per-write deadlines are set instead.
	srv := &http.Server{Addr: ":" + cfg.StreamPort, Handler: r, ReadHeaderTimeout: 10 * time.Second}
	if err := httpx.Serve(ctx, srv); err != nil && !errors.Is(err, http.ErrServerClosed) {
		slog.Error("server stopped", "err", err)
		os.Exit(1)
	}
}

// streamHandler serves GET /sdk/stream. To resume after a drop, the SDK sends
// the last version it has (Last-Event-ID header, which browsers send on their
// own, or ?since=N) and gets every change after it before live events.
func streamHandler(svc *control.Service, h *hub) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		env := httpx.APIKey(r).Environment
		since, _ := strconv.ParseInt(r.Header.Get("Last-Event-ID"), 10, 64)
		if s := r.URL.Query().Get("since"); s != "" {
			since, _ = strconv.ParseInt(s, 10, 64)
		}

		hdr := w.Header()
		hdr.Set("Content-Type", "text/event-stream")
		hdr.Set("Cache-Control", "no-cache")
		hdr.Set("Connection", "keep-alive")
		hdr.Set("X-Accel-Buffering", "no") // tell nginx-style proxies not to buffer
		rc := http.NewResponseController(w)

		// Join the hub before reading the catch-up, so nothing published in
		// between is missed. Duplicates are harmless: SDKs apply by version.
		c := h.add(env)
		defer h.remove(c)

		send := func(event string, id int64, data any) error {
			b, err := json.Marshal(data)
			if err != nil {
				return err
			}
			rc.SetWriteDeadline(time.Now().Add(writeTimeout))
			if id > 0 {
				_, err = fmt.Fprintf(w, "id: %d\nevent: %s\ndata: %s\n\n", id, event, b)
			} else {
				_, err = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, b)
			}
			if err == nil {
				err = rc.Flush()
			}
			return err
		}

		all, ver, err := svc.Snapshot(r.Context(), env)
		if err != nil {
			httpx.ServerError(w, r, err)
			return
		}
		if since > 0 {
			missed := []flags.Flag{}
			for _, f := range all {
				if f.Version > since {
					missed = append(missed, f)
				}
			}
			sortByVersion(missed)
			for _, f := range missed {
				if send("flag", f.Version, f) != nil {
					return
				}
				promSent.Inc()
			}
		}
		if send("ready", 0, map[string]int64{"version": ver}) != nil {
			return
		}

		beat := time.NewTicker(heartbeatEvery)
		defer beat.Stop()
		for {
			select {
			case <-r.Context().Done():
				return
			case <-c.kicked:
				return
			case f := <-c.events:
				if send("flag", f.Version, f) != nil {
					return
				}
				promSent.Inc()
			case <-beat.C:
				rc.SetWriteDeadline(time.Now().Add(writeTimeout))
				if _, err := fmt.Fprint(w, ": ping\n\n"); err != nil || rc.Flush() != nil {
					return
				}
			}
		}
	}
}

func sortByVersion(fs []flags.Flag) {
	slices.SortFunc(fs, func(a, b flags.Flag) int { return cmp.Compare(a.Version, b.Version) })
}
