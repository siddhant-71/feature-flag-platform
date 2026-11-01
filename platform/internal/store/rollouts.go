package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Plan statuses.
const (
	StatusPending    = "pending"
	StatusRunning    = "running"
	StatusPaused     = "paused"
	StatusCompleted  = "completed"
	StatusRolledBack = "rolled_back"
)

type Plan struct {
	ID            int           `json:"id"`
	FlagKey       string        `json:"flag_key"`
	Environment   string        `json:"environment"`
	TargetType    string        `json:"target_type"` // "flag" or "build"
	Status        string        `json:"status"`
	CurrentStep   int           `json:"current_step"` // 1-based; 0 = not started
	StartedAt     *time.Time    `json:"started_at,omitempty"`
	StepStartedAt *time.Time    `json:"step_started_at,omitempty"`
	CreatedAt     time.Time     `json:"created_at"`
	UpdatedAt     time.Time     `json:"updated_at"`
	Steps         []Step        `json:"steps"`
	Checks        []HealthCheck `json:"health_checks"`
}

type Step struct {
	StepNo         int `json:"step_no"`
	Percentage     int `json:"percentage"`
	MinWaitSeconds int `json:"min_wait_seconds"`
	MinRequests    int `json:"min_requests"`
}

type HealthCheck struct {
	Metric      string   `json:"metric"`
	MaxIncrease float64  `json:"max_increase"`
	HardLimit   *float64 `json:"hard_limit,omitempty"`
}

type Decision struct {
	ID        int64           `json:"id"`
	PlanID    int             `json:"plan_id"`
	StepNo    int             `json:"step_no"`
	Verdict   string          `json:"verdict"`
	Details   json.RawMessage `json:"details"`
	DecidedAt time.Time       `json:"decided_at"`
}

// Current returns the step the plan is on.
func (p Plan) Current() (Step, bool) {
	if p.CurrentStep < 1 || p.CurrentStep > len(p.Steps) {
		return Step{}, false
	}
	return p.Steps[p.CurrentStep-1], true
}

func (s *Store) CreatePlan(ctx context.Context, p Plan) (Plan, error) {
	err := s.withTx(ctx, func(tx *sql.Tx) error {
		err := tx.QueryRowContext(ctx, `INSERT INTO dbo.rollout_plans (flag_key, environment, target_type, status)
			OUTPUT INSERTED.id, INSERTED.created_at, INSERTED.updated_at
			VALUES (@p1, @p2, @p3, @p4)`, p.FlagKey, p.Environment, p.TargetType, StatusPending,
		).Scan(&p.ID, &p.CreatedAt, &p.UpdatedAt)
		if isUniqueViolation(err) {
			return ErrConflict
		}
		if err != nil {
			return err
		}
		p.Status = StatusPending
		for i := range p.Steps {
			p.Steps[i].StepNo = i + 1
			st := p.Steps[i]
			if _, err := tx.ExecContext(ctx, `INSERT INTO dbo.rollout_steps
				(plan_id, step_no, percentage, min_wait_seconds, min_requests) VALUES (@p1, @p2, @p3, @p4, @p5)`,
				p.ID, st.StepNo, st.Percentage, st.MinWaitSeconds, st.MinRequests); err != nil {
				return err
			}
		}
		for _, c := range p.Checks {
			var hard sql.NullFloat64
			if c.HardLimit != nil {
				hard = sql.NullFloat64{Float64: *c.HardLimit, Valid: true}
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO dbo.health_checks
				(plan_id, metric, max_increase, hard_limit) VALUES (@p1, @p2, @p3, @p4)`,
				p.ID, c.Metric, c.MaxIncrease, hard); err != nil {
				return err
			}
		}
		return nil
	})
	return p, err
}

const planCols = `id, flag_key, environment, target_type, status, current_step,
	started_at, step_started_at, created_at, updated_at`

func scanPlan(r scanner) (Plan, error) {
	var p Plan
	var started, stepStarted sql.NullTime
	err := r.Scan(&p.ID, &p.FlagKey, &p.Environment, &p.TargetType, &p.Status, &p.CurrentStep,
		&started, &stepStarted, &p.CreatedAt, &p.UpdatedAt)
	if started.Valid {
		t := started.Time
		p.StartedAt = &t
	}
	if stepStarted.Valid {
		t := stepStarted.Time
		p.StepStartedAt = &t
	}
	return p, err
}

func (s *Store) GetPlan(ctx context.Context, id int) (Plan, error) {
	p, err := scanPlan(s.db.QueryRowContext(ctx, `SELECT `+planCols+` FROM dbo.rollout_plans WHERE id = @p1`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return p, ErrNotFound
	}
	if err != nil {
		return p, err
	}
	return p, s.loadPlanChildren(ctx, &p)
}

func (s *Store) loadPlanChildren(ctx context.Context, p *Plan) error {
	rows, err := s.db.QueryContext(ctx, `SELECT step_no, percentage, min_wait_seconds, min_requests
		FROM dbo.rollout_steps WHERE plan_id = @p1 ORDER BY step_no`, p.ID)
	if err != nil {
		return err
	}
	p.Steps = []Step{}
	for rows.Next() {
		var st Step
		if err := rows.Scan(&st.StepNo, &st.Percentage, &st.MinWaitSeconds, &st.MinRequests); err != nil {
			rows.Close()
			return err
		}
		p.Steps = append(p.Steps, st)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}

	rows, err = s.db.QueryContext(ctx, `SELECT metric, max_increase, hard_limit
		FROM dbo.health_checks WHERE plan_id = @p1 ORDER BY id`, p.ID)
	if err != nil {
		return err
	}
	defer rows.Close()
	p.Checks = []HealthCheck{}
	for rows.Next() {
		var c HealthCheck
		var hard sql.NullFloat64
		if err := rows.Scan(&c.Metric, &c.MaxIncrease, &hard); err != nil {
			return err
		}
		if hard.Valid {
			h := hard.Float64
			c.HardLimit = &h
		}
		p.Checks = append(p.Checks, c)
	}
	return rows.Err()
}

// ListPlans returns plans with the given statuses (all statuses if none), newest first.
// env "" means every environment.
func (s *Store) ListPlans(ctx context.Context, env string, statuses ...string) ([]Plan, error) {
	where := []string{"1 = 1"}
	args := []any{}
	if env != "" {
		args = append(args, env)
		where = append(where, fmt.Sprintf("environment = @p%d", len(args)))
	}
	if len(statuses) > 0 {
		ph := make([]string, len(statuses))
		for i, st := range statuses {
			args = append(args, st)
			ph[i] = fmt.Sprintf("@p%d", len(args))
		}
		where = append(where, "status IN ("+strings.Join(ph, ", ")+")")
	}
	rows, err := s.db.QueryContext(ctx, `SELECT `+planCols+` FROM dbo.rollout_plans
		WHERE `+strings.Join(where, " AND ")+` ORDER BY id DESC`, args...)
	if err != nil {
		return nil, err
	}
	plans := []Plan{}
	for rows.Next() {
		p, err := scanPlan(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		plans = append(plans, p)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range plans {
		if err := s.loadPlanChildren(ctx, &plans[i]); err != nil {
			return nil, err
		}
	}
	return plans, nil
}

// ActivePlan returns the unfinished plan for a flag, if any.
func (s *Store) ActivePlan(ctx context.Context, env, key string) (Plan, error) {
	p, err := scanPlan(s.db.QueryRowContext(ctx, `SELECT `+planCols+` FROM dbo.rollout_plans
		WHERE flag_key = @p1 AND environment = @p2 AND status IN (N'pending', N'running', N'paused')`, key, env))
	if errors.Is(err, sql.ErrNoRows) {
		return p, ErrNotFound
	}
	return p, err
}

// UpdatePlanState saves status/step/timestamps, but only if the plan is still in
// one of the from statuses. That stops two writers (API + engine) racing.
func (s *Store) UpdatePlanState(ctx context.Context, p Plan, from ...string) error {
	args := []any{p.Status, p.CurrentStep, nullTime(p.StartedAt), nullTime(p.StepStartedAt), p.ID}
	ph := make([]string, len(from))
	for i, st := range from {
		args = append(args, st)
		ph[i] = fmt.Sprintf("@p%d", len(args))
	}
	res, err := s.db.ExecContext(ctx, `UPDATE dbo.rollout_plans SET status = @p1, current_step = @p2,
			started_at = @p3, step_started_at = @p4, updated_at = SYSUTCDATETIME()
		WHERE id = @p5 AND status IN (`+strings.Join(ph, ", ")+`)`, args...)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrConflict
	}
	return nil
}

func (s *Store) InsertDecision(ctx context.Context, d Decision) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO dbo.canary_decisions (plan_id, step_no, verdict, details)
		VALUES (@p1, @p2, @p3, @p4)`, d.PlanID, d.StepNo, d.Verdict, string(d.Details))
	return err
}

func (s *Store) ListDecisions(ctx context.Context, planID, limit int) ([]Decision, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT TOP (@p2) id, plan_id, step_no, verdict, details, decided_at
		FROM dbo.canary_decisions WHERE plan_id = @p1 ORDER BY decided_at DESC, id DESC`, planID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Decision{}
	for rows.Next() {
		var d Decision
		var details string
		if err := rows.Scan(&d.ID, &d.PlanID, &d.StepNo, &d.Verdict, &details, &d.DecidedAt); err != nil {
			return nil, err
		}
		d.Details = json.RawMessage(details)
		out = append(out, d)
	}
	return out, rows.Err()
}
