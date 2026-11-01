package main

import (
	"net/http"
	"strconv"
	"time"

	"github.com/siddhant-71/feature-flag-platform/platform/internal/flags"
	"github.com/siddhant-71/feature-flag-platform/platform/internal/httpx"
	"github.com/siddhant-71/feature-flag-platform/platform/internal/metrics"
)

type sdkFlagsResp struct {
	Version int64        `json:"version"`
	Flags   []flags.Flag `json:"flags"`
}

// sdkFlags serves GET /sdk/flags (full download) and
// GET /sdk/flags?since=N (only changes after version N, deletions included).
// Served from Redis, so SDK polling never wakes the database.
func (a *api) sdkFlags(w http.ResponseWriter, r *http.Request) {
	env := httpx.APIKey(r).Environment
	var since int64
	if s := r.URL.Query().Get("since"); s != "" {
		v, err := strconv.ParseInt(s, 10, 64)
		if err != nil || v < 0 {
			httpx.Error(w, http.StatusBadRequest, "since must be a version number")
			return
		}
		since = v
	}
	all, ver, err := a.flags.Snapshot(r.Context(), env)
	if err != nil {
		httpx.ServerError(w, r, err)
		return
	}
	out := make([]flags.Flag, 0, len(all))
	for _, f := range all {
		if since == 0 && f.Deleted {
			continue // a fresh SDK doesn't need tombstones
		}
		if f.Version > since {
			out = append(out, f)
		}
	}
	httpx.JSON(w, http.StatusOK, sdkFlagsResp{Version: ver, Flags: out})
}

type metricsReq struct {
	Events []metrics.Event `json:"events"`
}

// sdkMetrics accepts a batch of request/business events. Bad events are
// dropped and counted, so one buggy event doesn't lose the whole batch.
func (a *api) sdkMetrics(w http.ResponseWriter, r *http.Request) {
	var req metricsReq
	if !httpx.Decode(w, r, &req) {
		return
	}
	if len(req.Events) > metrics.MaxBatch {
		httpx.Error(w, http.StatusRequestEntityTooLarge, "max "+strconv.Itoa(metrics.MaxBatch)+" events per batch")
		return
	}
	good := req.Events[:0]
	var firstErr string
	for _, e := range req.Events {
		if err := e.Validate(); err != nil {
			if firstErr == "" {
				firstErr = err.Error()
			}
			continue
		}
		good = append(good, e)
	}
	if err := a.collector.Record(r.Context(), httpx.APIKey(r).Environment, good, time.Now()); err != nil {
		httpx.ServerError(w, r, err)
		return
	}
	resp := map[string]any{"accepted": len(good), "rejected": len(req.Events) - len(good)}
	if firstErr != "" {
		resp["first_error"] = firstErr
	}
	httpx.JSON(w, http.StatusAccepted, resp)
}

type evaluateReq struct {
	UserID string   `json:"user_id"`
	Flags  []string `json:"flags"` // optional: only these
}

// sdkEvaluate is for phones and browsers: they get answers, not the rules.
func (a *api) sdkEvaluate(w http.ResponseWriter, r *http.Request) {
	var req evaluateReq
	if !httpx.Decode(w, r, &req) {
		return
	}
	if req.UserID == "" {
		httpx.Error(w, http.StatusBadRequest, "user_id is required")
		return
	}
	all, _, err := a.flags.Snapshot(r.Context(), httpx.APIKey(r).Environment)
	if err != nil {
		httpx.ServerError(w, r, err)
		return
	}
	want := map[string]bool{}
	for _, k := range req.Flags {
		want[k] = true
	}
	out := map[string]bool{}
	for _, f := range all {
		if f.Deleted || (len(want) > 0 && !want[f.Key]) {
			continue
		}
		out[f.Key] = f.IsEnabledFor(req.UserID)
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"flags": out})
}
