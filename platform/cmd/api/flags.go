package main

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/siddhant-71/feature-flag-platform/platform/internal/flags"
	"github.com/siddhant-71/feature-flag-platform/platform/internal/httpx"
	"github.com/siddhant-71/feature-flag-platform/platform/internal/store"
)

func (a *api) listFlags(w http.ResponseWriter, r *http.Request) {
	env, ok := a.env(w, r)
	if !ok {
		return
	}
	fs, err := a.flags.Store.ListFlags(r.Context(), env)
	if err != nil {
		fail(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusOK, fs)
}

func (a *api) getFlag(w http.ResponseWriter, r *http.Request) {
	env, ok := a.env(w, r)
	if !ok {
		return
	}
	f, err := a.flags.Store.GetFlag(r.Context(), env, chi.URLParam(r, "key"))
	if err != nil {
		fail(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusOK, f)
}

type createFlagReq struct {
	Key          string `json:"key"`
	Description  string `json:"description"`
	Enabled      bool   `json:"enabled"`
	Percentage   int    `json:"percentage"`
	AutoRollback *bool  `json:"auto_rollback"` // default true
	Reason       string `json:"reason"`
}

func (a *api) createFlag(w http.ResponseWriter, r *http.Request) {
	env, ok := a.env(w, r)
	if !ok {
		return
	}
	var req createFlagReq
	if !httpx.Decode(w, r, &req) {
		return
	}
	if !flags.ValidKey(req.Key) {
		httpx.Error(w, http.StatusBadRequest, "key must be lowercase letters, digits and dashes, e.g. payment-2026-11-01")
		return
	}
	if req.Percentage < 0 || req.Percentage > 100 {
		httpx.Error(w, http.StatusBadRequest, "percentage must be 0-100")
		return
	}
	f := flags.Flag{
		Key: req.Key, Environment: env, Description: req.Description,
		Enabled: req.Enabled, Percentage: req.Percentage, AutoRollback: true,
	}
	if req.AutoRollback != nil {
		f.AutoRollback = *req.AutoRollback
	}
	f, err := a.flags.Create(r.Context(), f, actor(r), req.Reason)
	if errors.Is(err, store.ErrConflict) {
		httpx.Error(w, http.StatusConflict, "flag already exists")
		return
	}
	if err != nil {
		fail(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusCreated, f)
}

// updateFlagReq uses pointers so "not sent" differs from "set to false/0".
type updateFlagReq struct {
	Description  *string `json:"description"`
	Enabled      *bool   `json:"enabled"`
	Percentage   *int    `json:"percentage"`
	AutoRollback *bool   `json:"auto_rollback"`
	Reason       string  `json:"reason"`
}

func (a *api) updateFlag(w http.ResponseWriter, r *http.Request) {
	env, ok := a.env(w, r)
	if !ok {
		return
	}
	key := chi.URLParam(r, "key")
	var req updateFlagReq
	if !httpx.Decode(w, r, &req) {
		return
	}
	if req.Percentage != nil && (*req.Percentage < 0 || *req.Percentage > 100) {
		httpx.Error(w, http.StatusBadRequest, "percentage must be 0-100")
		return
	}
	// While the canary engine is driving this flag, a human editing the
	// percentage would fight it. Pause or roll back the rollout first.
	if req.Percentage != nil || req.Enabled != nil {
		p, err := a.flags.Store.ActivePlan(r.Context(), env, key)
		if err == nil && p.Status == store.StatusRunning {
			httpx.Error(w, http.StatusConflict, fmt.Sprintf("rollout #%d is running on this flag; pause it first", p.ID))
			return
		}
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			fail(w, r, err)
			return
		}
	}
	_, f, err := a.flags.Update(r.Context(), env, key, actor(r), req.Reason, func(f *flags.Flag) error {
		if req.Description != nil {
			f.Description = *req.Description
		}
		if req.Enabled != nil {
			f.Enabled = *req.Enabled
		}
		if req.Percentage != nil {
			f.Percentage = *req.Percentage
		}
		if req.AutoRollback != nil {
			f.AutoRollback = *req.AutoRollback
		}
		return nil
	})
	if err != nil {
		fail(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusOK, f)
}

func (a *api) deleteFlag(w http.ResponseWriter, r *http.Request) {
	env, ok := a.env(w, r)
	if !ok {
		return
	}
	key := chi.URLParam(r, "key")
	if p, err := a.flags.Store.ActivePlan(r.Context(), env, key); err == nil {
		httpx.Error(w, http.StatusConflict, fmt.Sprintf("rollout #%d is unfinished on this flag", p.ID))
		return
	} else if !errors.Is(err, store.ErrNotFound) {
		fail(w, r, err)
		return
	}
	if _, err := a.flags.Delete(r.Context(), env, key, actor(r), r.URL.Query().Get("reason")); err != nil {
		fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (a *api) flagAudit(w http.ResponseWriter, r *http.Request) {
	env, ok := a.env(w, r)
	if !ok {
		return
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	es, err := a.flags.Store.ListAudit(r.Context(), env, chi.URLParam(r, "key"), limit)
	if err != nil {
		fail(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusOK, es)
}

// staleFlags lists flags at 100% for longer than ?days= (default STALE_AFTER_DAYS).
func (a *api) staleFlags(w http.ResponseWriter, r *http.Request) {
	env, ok := a.env(w, r)
	if !ok {
		return
	}
	days := a.cfg.StaleAfterDays
	if d, err := strconv.Atoi(r.URL.Query().Get("days")); err == nil && d >= 0 {
		days = d
	}
	cutoff := time.Now().UTC().AddDate(0, 0, -days)
	fs, err := a.flags.Store.ListStale(r.Context(), env, cutoff)
	if err != nil {
		fail(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusOK, fs)
}

type createKeyReq struct {
	AppName string `json:"app_name"`
}

// createKey returns the raw key once; only its hash is stored.
func (a *api) createKey(w http.ResponseWriter, r *http.Request) {
	env, ok := a.env(w, r)
	if !ok {
		return
	}
	var req createKeyReq
	if !httpx.Decode(w, r, &req) {
		return
	}
	if req.AppName == "" || len(req.AppName) > 100 {
		httpx.Error(w, http.StatusBadRequest, "app_name is required (max 100 chars)")
		return
	}
	raw, k, err := a.flags.Store.CreateAPIKey(r.Context(), req.AppName, env)
	if err != nil {
		fail(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusCreated, map[string]any{"api_key": raw, "key": k,
		"note": "Save this key now. It can't be shown again."})
}

func (a *api) listKeys(w http.ResponseWriter, r *http.Request) {
	ks, err := a.flags.Store.ListAPIKeys(r.Context())
	if err != nil {
		fail(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusOK, ks)
}

func (a *api) revokeKey(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.Atoi(chi.URLParam(r, "id"))
	if err != nil {
		httpx.Error(w, http.StatusBadRequest, "bad id")
		return
	}
	hash, err := a.flags.Store.RevokeAPIKey(r.Context(), id)
	if err != nil {
		fail(w, r, err)
		return
	}
	a.flags.Cache.DelAPIKey(r.Context(), hash)
	w.WriteHeader(http.StatusNoContent)
}
