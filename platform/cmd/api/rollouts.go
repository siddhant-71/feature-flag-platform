package main

import (
	"net/http"
	"strconv"

	"github.com/go-chi/chi/v5"

	"github.com/siddhant-71/feature-flag-platform/platform/internal/httpx"
	"github.com/siddhant-71/feature-flag-platform/platform/internal/store"
)

type createRolloutReq struct {
	FlagKey      string              `json:"flag_key"`
	TargetType   string              `json:"target_type"` // "flag" (default) or "build"
	Steps        []store.Step        `json:"steps"`
	HealthChecks []store.HealthCheck `json:"health_checks"` // empty = error_rate + latency_p99 defaults
}

func (a *api) createRollout(w http.ResponseWriter, r *http.Request) {
	env, ok := a.env(w, r)
	if !ok {
		return
	}
	var req createRolloutReq
	if !httpx.Decode(w, r, &req) {
		return
	}
	p, err := a.rollouts.Create(r.Context(), store.Plan{
		FlagKey: req.FlagKey, Environment: env, TargetType: req.TargetType,
		Steps: req.Steps, Checks: req.HealthChecks,
	})
	if err != nil {
		fail(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusCreated, p)
}

func (a *api) listRollouts(w http.ResponseWriter, r *http.Request) {
	env, ok := a.env(w, r)
	if !ok {
		return
	}
	var statuses []string
	if s := r.URL.Query().Get("status"); s != "" {
		statuses = append(statuses, s)
	}
	ps, err := a.flags.Store.ListPlans(r.Context(), env, statuses...)
	if err != nil {
		fail(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusOK, ps)
}

// getRollout returns the plan, its saved decisions (health reports) and the
// latest live analysis from the engine.
func (a *api) getRollout(w http.ResponseWriter, r *http.Request) {
	id, ok := planID(w, r)
	if !ok {
		return
	}
	p, err := a.flags.Store.GetPlan(r.Context(), id)
	if err != nil {
		fail(w, r, err)
		return
	}
	ds, err := a.flags.Store.ListDecisions(r.Context(), id, 50)
	if err != nil {
		fail(w, r, err)
		return
	}
	latest, _ := a.rollouts.Latest(r.Context(), id)
	httpx.JSON(w, http.StatusOK, map[string]any{"plan": p, "decisions": ds, "latest": latest})
}

func (a *api) startRollout(w http.ResponseWriter, r *http.Request) {
	id, ok := planID(w, r)
	if !ok {
		return
	}
	p, err := a.rollouts.Start(r.Context(), id, actor(r))
	if err != nil {
		fail(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusOK, p)
}

func (a *api) pauseRollout(w http.ResponseWriter, r *http.Request) {
	id, ok := planID(w, r)
	if !ok {
		return
	}
	p, err := a.rollouts.Pause(r.Context(), id, actor(r), "paused by "+actor(r))
	if err != nil {
		fail(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusOK, p)
}

func (a *api) resumeRollout(w http.ResponseWriter, r *http.Request) {
	id, ok := planID(w, r)
	if !ok {
		return
	}
	p, err := a.rollouts.Resume(r.Context(), id, actor(r))
	if err != nil {
		fail(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusOK, p)
}

type rollbackReq struct {
	Reason string `json:"reason"`
}

func (a *api) rollbackRollout(w http.ResponseWriter, r *http.Request) {
	id, ok := planID(w, r)
	if !ok {
		return
	}
	var req rollbackReq
	if r.ContentLength > 0 && !httpx.Decode(w, r, &req) {
		return
	}
	if req.Reason == "" {
		req.Reason = "manual rollback by " + actor(r)
	}
	p, err := a.flags.Store.GetPlan(r.Context(), id)
	if err != nil {
		fail(w, r, err)
		return
	}
	p, err = a.rollouts.Rollback(r.Context(), p, actor(r), req.Reason, nil)
	if err != nil {
		fail(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusOK, p)
}

func planID(w http.ResponseWriter, r *http.Request) (int, bool) {
	id, err := strconv.Atoi(chi.URLParam(r, "id"))
	if err != nil || id <= 0 {
		httpx.Error(w, http.StatusBadRequest, "bad rollout id")
		return 0, false
	}
	return id, true
}
