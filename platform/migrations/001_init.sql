-- 001_init: core tables for flags, audit, rollouts and API keys.
-- Runs as one batch inside one transaction (see internal/store/migrate.go).

-- One global counter for every flag change. SDKs remember the highest
-- version they have seen and ask for "everything after N" on reconnect.
CREATE SEQUENCE dbo.flag_version_seq AS BIGINT START WITH 1 INCREMENT BY 1;

CREATE TABLE dbo.flags (
    id               INT IDENTITY(1,1) PRIMARY KEY,
    flag_key         NVARCHAR(100) NOT NULL,
    environment      NVARCHAR(20)  NOT NULL,
    description      NVARCHAR(500) NOT NULL DEFAULT N'',
    enabled          BIT           NOT NULL DEFAULT 0,
    percentage       INT           NOT NULL DEFAULT 0 CHECK (percentage BETWEEN 0 AND 100),
    version          BIGINT        NOT NULL,
    auto_rollback    BIT           NOT NULL DEFAULT 1,
    created_at       DATETIME2     NOT NULL DEFAULT SYSUTCDATETIME(),
    updated_at       DATETIME2     NOT NULL DEFAULT SYSUTCDATETIME(),
    full_rollout_at  DATETIME2     NULL,
    deleted_at       DATETIME2     NULL  -- soft delete, so catch-up can tell SDKs a flag is gone
);

-- A key is unique per environment among live flags. Deleted rows stay as tombstones.
CREATE UNIQUE INDEX ux_flags_key_env ON dbo.flags (flag_key, environment) WHERE deleted_at IS NULL;
CREATE INDEX ix_flags_env_version ON dbo.flags (environment, version);

CREATE TABLE dbo.audit_log (
    id           BIGINT IDENTITY(1,1) PRIMARY KEY,
    flag_key     NVARCHAR(100) NOT NULL,
    environment  NVARCHAR(20)  NOT NULL,
    old_value    NVARCHAR(MAX) NULL,
    new_value    NVARCHAR(MAX) NULL,
    changed_by   NVARCHAR(100) NOT NULL,
    reason       NVARCHAR(500) NOT NULL DEFAULT N'',
    changed_at   DATETIME2     NOT NULL DEFAULT SYSUTCDATETIME()
);
CREATE INDEX ix_audit_flag ON dbo.audit_log (environment, flag_key, changed_at DESC);

CREATE TABLE dbo.rollout_plans (
    id               INT IDENTITY(1,1) PRIMARY KEY,
    flag_key         NVARCHAR(100) NOT NULL,
    environment      NVARCHAR(20)  NOT NULL,
    target_type      NVARCHAR(10)  NOT NULL CHECK (target_type IN (N'flag', N'build')),
    status           NVARCHAR(20)  NOT NULL CHECK (status IN (N'pending', N'running', N'paused', N'completed', N'rolled_back')),
    current_step     INT           NOT NULL DEFAULT 0,
    started_at       DATETIME2     NULL,
    step_started_at  DATETIME2     NULL,
    created_at       DATETIME2     NOT NULL DEFAULT SYSUTCDATETIME(),
    updated_at       DATETIME2     NOT NULL DEFAULT SYSUTCDATETIME()
);
-- Only one unfinished plan per flag at a time.
CREATE UNIQUE INDEX ux_plans_active ON dbo.rollout_plans (flag_key, environment)
    WHERE status IN (N'pending', N'running', N'paused');

CREATE TABLE dbo.rollout_steps (
    plan_id           INT NOT NULL REFERENCES dbo.rollout_plans(id) ON DELETE CASCADE,
    step_no           INT NOT NULL,
    percentage        INT NOT NULL CHECK (percentage BETWEEN 1 AND 100),
    min_wait_seconds  INT NOT NULL DEFAULT 0,
    min_requests      INT NOT NULL DEFAULT 0,
    PRIMARY KEY (plan_id, step_no)
);

-- max_increase: for rates (error_rate, business) an absolute fraction, e.g. 0.005 = +0.5 points.
--               for latency (latency_p95, latency_p99) a relative fraction, e.g. 0.25 = +25%.
-- hard_limit:   for rates a fraction (0.2 = 20%); for latency milliseconds. NULL = none.
CREATE TABLE dbo.health_checks (
    id            INT IDENTITY(1,1) PRIMARY KEY,
    plan_id       INT            NOT NULL REFERENCES dbo.rollout_plans(id) ON DELETE CASCADE,
    metric        NVARCHAR(100)  NOT NULL,
    max_increase  DECIMAL(10,4)  NOT NULL,
    hard_limit    DECIMAL(12,4)  NULL
);

CREATE TABLE dbo.canary_decisions (
    id          BIGINT IDENTITY(1,1) PRIMARY KEY,
    plan_id     INT            NOT NULL REFERENCES dbo.rollout_plans(id) ON DELETE CASCADE,
    step_no     INT            NOT NULL,
    verdict     NVARCHAR(20)   NOT NULL CHECK (verdict IN (N'promote', N'rollback', N'wait')),
    details     NVARCHAR(MAX)  NOT NULL,
    decided_at  DATETIME2      NOT NULL DEFAULT SYSUTCDATETIME()
);
CREATE INDEX ix_decisions_plan ON dbo.canary_decisions (plan_id, decided_at DESC);

CREATE TABLE dbo.api_keys (
    id           INT IDENTITY(1,1) PRIMARY KEY,
    key_hash     CHAR(64)       NOT NULL UNIQUE,  -- sha256 hex; the raw key is never stored
    key_prefix   NVARCHAR(12)   NOT NULL,         -- first chars, so people can tell keys apart
    app_name     NVARCHAR(100)  NOT NULL,
    environment  NVARCHAR(20)   NOT NULL,
    created_at   DATETIME2      NOT NULL DEFAULT SYSUTCDATETIME(),
    revoked_at   DATETIME2      NULL
);
