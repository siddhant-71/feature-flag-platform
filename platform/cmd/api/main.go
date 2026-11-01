// Command api is the Backend API: the dashboard manages flags and rollouts
// through /api, and SDKs download flags and send health reports through /sdk.
package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"regexp"
	"syscall"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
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

type api struct {
	cfg       config.Config
	flags     *control.Service
	rollouts  *canary.Controller
	collector *metrics.Collector
}

func main() {
	cfg := config.Load()
	if cfg.AdminToken == "" {
		slog.Error("ADMIN_TOKEN must be set (see .env)")
		os.Exit(1)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	st, err := store.Open(ctx, cfg)
	if err != nil {
		slog.Error("database", "err", err)
		os.Exit(1)
	}
	defer st.Close()
	if err := st.Migrate(ctx); err != nil {
		slog.Error("migrations failed", "err", err)
		os.Exit(1)
	}

	rdb := pubsub.NewRedis(cfg)
	if err := rdb.Ping(ctx).Err(); err != nil {
		slog.Warn("Redis not reachable; flags will be served from SQL until it is", "err", err)
	}
	svc := control.New(st, cache.New(rdb), pubsub.NewBus(rdb))
	go svc.RunRepair(ctx)

	a := &api{
		cfg:   cfg,
		flags: svc,
		rollouts: &canary.Controller{
			Store: st, Flags: svc, Bus: svc.Bus, Cache: svc.Cache, Alert: alert.New(cfg.AlertWebhookURL),
		},
		collector: metrics.NewCollector(rdb),
	}
	srv := &http.Server{Addr: ":" + cfg.APIPort, Handler: a.routes(), ReadHeaderTimeout: 10 * time.Second}
	if err := httpx.Serve(ctx, srv); err != nil && !errors.Is(err, http.ErrServerClosed) {
		slog.Error("server stopped", "err", err)
		os.Exit(1)
	}
}

func (a *api) routes() http.Handler {
	r := chi.NewRouter()
	r.Use(middleware.RequestID, middleware.RealIP, middleware.Recoverer, httpx.CORS(a.cfg.DashboardOrigin), httpx.Observe)

	// Health check doesn't touch SQL, so probes don't keep the database awake.
	r.Get("/healthz", func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("ok")) })
	r.Handle("/metrics", promhttp.Handler())

	r.Route("/api", func(r chi.Router) {
		r.Use(httpx.RequireAdmin(a.cfg.AdminToken))

		r.Get("/flags", a.listFlags)
		r.Post("/flags", a.createFlag)
		r.Get("/flags/stale", a.staleFlags)
		r.Get("/flags/{key}", a.getFlag)
		r.Put("/flags/{key}", a.updateFlag)
		r.Delete("/flags/{key}", a.deleteFlag)
		r.Get("/flags/{key}/audit", a.flagAudit)

		r.Get("/rollouts", a.listRollouts)
		r.Post("/rollouts", a.createRollout)
		r.Get("/rollouts/{id}", a.getRollout)
		r.Post("/rollouts/{id}/start", a.startRollout)
		r.Post("/rollouts/{id}/pause", a.pauseRollout)
		r.Post("/rollouts/{id}/resume", a.resumeRollout)
		r.Post("/rollouts/{id}/rollback", a.rollbackRollout)

		r.Get("/keys", a.listKeys)
		r.Post("/keys", a.createKey)
		r.Delete("/keys/{id}", a.revokeKey)
	})

	r.Route("/sdk", func(r chi.Router) {
		r.Use(httpx.RequireAPIKey(a.flags))
		r.Get("/flags", a.sdkFlags)
		r.Post("/metrics", a.sdkMetrics)
		r.Post("/evaluate", a.sdkEvaluate)
	})
	return r
}

var envPattern = regexp.MustCompile(`^[a-z0-9-]{1,20}$`)

// env picks ?env=..., falling back to the configured default.
func (a *api) env(w http.ResponseWriter, r *http.Request) (string, bool) {
	env := r.URL.Query().Get("env")
	if env == "" {
		env = a.cfg.Environment
	}
	if !envPattern.MatchString(env) {
		httpx.Error(w, http.StatusBadRequest, "bad env")
		return "", false
	}
	return env, true
}

// actor is who to record in the audit log. The dashboard sends X-Actor.
func actor(r *http.Request) string {
	if a := r.Header.Get("X-Actor"); a != "" && len(a) <= 100 {
		return a
	}
	return "admin"
}

// fail maps domain errors to HTTP status codes.
func fail(w http.ResponseWriter, r *http.Request, err error) {
	var ve canary.ValidationError
	switch {
	case errors.As(err, &ve):
		httpx.Error(w, http.StatusBadRequest, ve.Error())
	case errors.Is(err, store.ErrNotFound):
		httpx.Error(w, http.StatusNotFound, "not found")
	case errors.Is(err, store.ErrConflict), errors.Is(err, canary.ErrWrongState):
		httpx.Error(w, http.StatusConflict, err.Error())
	default:
		httpx.ServerError(w, r, err)
	}
}
