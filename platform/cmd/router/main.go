// Command router is the Traffic Router for big changes: two builds run side by
// side and the router sends each user to the old or new one, using the same
// flag and the same hash as in-code flags. It reports every proxied request's
// outcome, so the Canary Engine can judge the new build exactly like a flag.
//
//	ROUTER_FLAG_KEY  flag that controls the split, e.g. payment-2026-11-01
//	ROUTER_OLD_URL   old build, e.g. http://payment-v14:8080
//	ROUTER_NEW_URL   new build, e.g. http://payment-v15:8080
//	ROUTER_API_URL   platform API, e.g. http://api:8080
//	ROUTER_API_KEY   SDK API key for the environment
package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"os/signal"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/siddhant-71/feature-flag-platform/platform/internal/config"
	"github.com/siddhant-71/feature-flag-platform/platform/internal/flags"
	"github.com/siddhant-71/feature-flag-platform/platform/internal/httpx"
	"github.com/siddhant-71/feature-flag-platform/platform/internal/metrics"
)

const (
	pollEvery   = 2 * time.Second
	flushEvery  = 2 * time.Second
	flushAt     = 500
	userCookie  = "ff_uid"
	userHeader  = "X-User-ID"
	buildHeader = "X-FF-Build"
)

func main() {
	cfg := config.Load()
	flagKey := os.Getenv("ROUTER_FLAG_KEY")
	oldURL, err1 := url.Parse(os.Getenv("ROUTER_OLD_URL"))
	newURL, err2 := url.Parse(os.Getenv("ROUTER_NEW_URL"))
	apiURL := os.Getenv("ROUTER_API_URL")
	apiKey := os.Getenv("ROUTER_API_KEY")
	if flagKey == "" || apiURL == "" || apiKey == "" || errors.Join(err1, err2) != nil ||
		oldURL.Host == "" || newURL.Host == "" {
		slog.Error("set ROUTER_FLAG_KEY, ROUTER_OLD_URL, ROUTER_NEW_URL, ROUTER_API_URL, ROUTER_API_KEY")
		os.Exit(1)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	pc := &platformClient{base: apiURL, key: apiKey, http: &http.Client{Timeout: 5 * time.Second}}
	var current atomic.Pointer[flags.Flag] // nil until first download = everyone goes to old
	go pc.watchFlag(ctx, flagKey, &current)

	events := make(chan metrics.Event, 10000)
	go pc.report(ctx, events)

	rt := &router{
		flagKey: flagKey,
		flag:    &current,
		old:     proxyTo(oldURL),
		new:     proxyTo(newURL),
		events:  events,
	}
	srv := &http.Server{Addr: ":" + cfg.RouterPort, Handler: rt, ReadHeaderTimeout: 10 * time.Second}
	slog.Info("router", "flag", flagKey, "old", oldURL.String(), "new", newURL.String())
	if err := httpx.Serve(ctx, srv); err != nil && !errors.Is(err, http.ErrServerClosed) {
		slog.Error("server stopped", "err", err)
		os.Exit(1)
	}
}

func proxyTo(target *url.URL) *httputil.ReverseProxy {
	return &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(target)
			pr.SetXForwarded()
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			slog.Warn("upstream failed", "target", target.Host, "err", err)
			w.WriteHeader(http.StatusBadGateway)
		},
	}
}

type router struct {
	flagKey string
	flag    *atomic.Pointer[flags.Flag]
	old     *httputil.ReverseProxy
	new     *httputil.ReverseProxy
	events  chan<- metrics.Event
}

func (rt *router) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	uid := userID(w, r)
	group, proxy := metrics.GroupOld, rt.old
	if f := rt.flag.Load(); f != nil && f.IsEnabledFor(uid) {
		group, proxy = metrics.GroupNew, rt.new
	}
	w.Header().Set(buildHeader, group)

	start := time.Now()
	sw := &statusWriter{ResponseWriter: w, status: http.StatusOK}
	proxy.ServeHTTP(sw, r)

	ev := metrics.Event{
		Flag: rt.flagKey, Group: group,
		Error:     sw.status >= 500,
		LatencyMs: float64(time.Since(start).Microseconds()) / 1000,
	}
	select {
	case rt.events <- ev:
	default: // reporting must never slow down real traffic; drop if the buffer is full
	}
}

// userID keeps a user on the same build across requests: an explicit header,
// else a cookie, else a new random ID stored in a cookie.
func userID(w http.ResponseWriter, r *http.Request) string {
	if id := r.Header.Get(userHeader); id != "" {
		return id
	}
	if c, err := r.Cookie(userCookie); err == nil && c.Value != "" {
		return c.Value
	}
	b := make([]byte, 12)
	rand.Read(b)
	id := hex.EncodeToString(b)
	http.SetCookie(w, &http.Cookie{Name: userCookie, Value: id, Path: "/", MaxAge: 365 * 24 * 3600, HttpOnly: true})
	return id
}

type statusWriter struct {
	http.ResponseWriter
	status int
}

func (s *statusWriter) WriteHeader(code int) {
	s.status = code
	s.ResponseWriter.WriteHeader(code)
}

func (s *statusWriter) Unwrap() http.ResponseWriter { return s.ResponseWriter }

type platformClient struct {
	base, key string
	http      *http.Client
}

func (pc *platformClient) do(ctx context.Context, method, path string, body any, out any) error {
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			return err
		}
	}
	req, err := http.NewRequestWithContext(ctx, method, pc.base+path, &buf)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+pc.key)
	req.Header.Set("Content-Type", "application/json")
	resp, err := pc.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return fmt.Errorf("%s %s: %s", method, path, resp.Status)
	}
	if out != nil {
		return json.NewDecoder(resp.Body).Decode(out)
	}
	return nil
}

// watchFlag polls for changes after the last version seen. (In Week 6 this
// switches to the Go SDK, which streams changes over SSE.)
func (pc *platformClient) watchFlag(ctx context.Context, key string, current *atomic.Pointer[flags.Flag]) {
	var since int64
	t := time.NewTicker(pollEvery)
	defer t.Stop()
	for {
		var resp struct {
			Version int64        `json:"version"`
			Flags   []flags.Flag `json:"flags"`
		}
		if err := pc.do(ctx, http.MethodGet, fmt.Sprintf("/sdk/flags?since=%d", since), nil, &resp); err != nil {
			slog.Warn("flag poll failed; keeping last known value", "err", err)
		} else {
			for _, f := range resp.Flags {
				if f.Key == key {
					current.Store(&f)
					slog.Info("flag updated", "enabled", f.Enabled, "percentage", f.Percentage, "version", f.Version)
				}
			}
			since = max(since, resp.Version)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// report batches events and sends them every flushEvery or every flushAt events.
func (pc *platformClient) report(ctx context.Context, events <-chan metrics.Event) {
	batch := make([]metrics.Event, 0, flushAt)
	t := time.NewTicker(flushEvery)
	defer t.Stop()
	flush := func() {
		if len(batch) == 0 {
			return
		}
		if err := pc.do(ctx, http.MethodPost, "/sdk/metrics", map[string]any{"events": batch}, nil); err != nil {
			slog.Warn("could not send metrics", "events", len(batch), "err", err)
		}
		batch = batch[:0]
	}
	for {
		select {
		case <-ctx.Done():
			return
		case e := <-events:
			batch = append(batch, e)
			if len(batch) >= flushAt {
				flush()
			}
		case <-t.C:
			flush()
		}
	}
}
