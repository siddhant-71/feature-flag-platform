# Backend API (`cmd/api`)

## What it is

The **front desk** of the platform (port **8080**).
Every request from people (the dashboard) and from programs (SDKs, the router, phones and browsers) comes in here.
It is the **only app that people use to change data**, and it **creates the database tables** on start, so it must run first.

Line-by-line details: [overAllInfo.md](overAllInfo.md).

## What it is for

| Who | Uses | Needs | For |
|---|---|---|---|
| **Dashboard** (people) | `/api/...` | **Admin token** | Create/change/delete flags, run rollouts, manage API keys, see history |
| **Server apps (SDK) and the router** | `/sdk/flags`, `/sdk/metrics` | **API key** | Download the flag rules, send health notes |
| **Phones and browsers** | `/sdk/evaluate` | **API key** | Get only true/false answers (our platform does the hash) |
| **Prometheus** | `/metrics` | — | Collect the api's numbers for Grafana |
| **Docker / Kubernetes** | `/healthz` | — | "Are you alive?" (doesn't touch SQL, so the DB can sleep) |

Live updates (`/sdk/stream`) are **not here**: they're in the **stream** app (port 8081).

## How it connects with the rest

1. **SQL (Azure SQL)** is the **main copy**: flags, versions, history, rollout plans, decisions, API keys (only their hash). Every change is **one transaction** (flag + version + history together).
2. **Redis** is the **fast copy**: after SQL, the flag goes into Redis, and the change is **announced** on Redis Pub/Sub. The `/sdk/...` addresses read **only Redis**, so apps never wake the database.
3. **stream** hears the announcement and **pushes** the change to all SDKs (about 0.1 s).
4. **Canary Engine** hears "rollout started / paused / resumed" and starts or stops judging. It reads the health counts the api saved in Redis.
5. **Router** asks `/sdk/flags?since=N` every 2 s and sends its notes to `/sdk/metrics`.
6. **Repair helper:** if Redis was down during a change, every 10 s it copies SQL into Redis again.

## Architecture

```
                         ┌───────────────── api (8080) ─────────────────┐
  Dashboard ────────────►│ /api/flags      create / change / delete     │──► SQL (main copy:
  (admin token)          │ /api/rollouts   create / start / pause /     │     flag + version +
                         │                 resume / rollback            │     history, one
                         │ /api/keys       create / list / revoke       │     transaction)
                         │                                              │
  Apps (SDK), router ───►│ /sdk/flags      download the rules  ◄── Redis│
  (API key)              │ /sdk/metrics    health notes        ──► Redis│──► Redis (fast copy,
                         │                                              │     counts, announce)
  Phones, browsers ─────►│ /sdk/evaluate   true/false answers  ◄── Redis│          │
  (API key)              │                                              │          │ Pub/Sub
  Prometheus ───────────►│ /metrics                                     │          ▼
  Docker / Kubernetes ──►│ /healthz                                     │   stream ──push──► all SDKs
                         └──────────────────────────────────────────────┘   Canary Engine (judge)
```

## The flow of one change, step by step

1. Someone changes a flag on the dashboard: `PUT /api/flags/new-payment` with `{"percentage": 30}`.
2. The request passes the checks: request ID, real IP, crash guard, CORS, timer, then the **admin token**.
3. `updateFlag` checks the form, and blocks it (**409**) if a rollout is running on this flag.
4. **SQL** saves the flag, a new version number and a history row, all in one transaction.
5. **Redis** gets the fast copy, and the change is **announced** on Pub/Sub.
6. **stream** pushes it to all SDKs, and each SDK updates its memory.
7. The dashboard gets the updated flag back.

## How to use it, step by step

1. **Settings** (in `.env`):
   ```
   AZURE_SQL_SERVER=...  AZURE_SQL_DATABASE=...  AZURE_SQL_USER=...  AZURE_SQL_PASSWORD=...
   REDIS_ADDR=localhost:6379      # redis:6379 inside Docker (set by docker-compose)
   API_PORT=8080
   ENVIRONMENT=dev                # default shelf when ?env= is not given
   ADMIN_TOKEN=...                # required: the app won't start without it
   DASHBOARD_ORIGIN=http://localhost:5173   # the only website allowed to call it from a browser
   STALE_AFTER_DAYS=14
   ```
2. **Start it:** `docker compose up` (or `cd platform && go run ./cmd/api`).
   If the database is asleep, it retries for about a minute. If SQL says "client IP not allowed", run `.\scripts\allow-my-ip.ps1`.
3. **Check it's alive:** `GET localhost:8080/healthz` → `ok`.
4. **Create an API key for an app:**
   ```
   POST /api/keys        Authorization: Bearer <ADMIN_TOKEN>
   {"app_name": "payment-service"}
   ```
   Save the `api_key` now. It's shown only once.
5. **Create a flag:**
   ```
   POST /api/flags?env=dev   Authorization: Bearer <ADMIN_TOKEN>
   {"key": "new-payment-2026-11-01", "description": "new UPI flow"}
   ```
6. **Give the app its API key.** Its SDK calls `GET /sdk/flags`, keeps the rules in memory, and sends notes to `POST /sdk/metrics`.
7. **Roll it out:** `POST /api/rollouts` with steps and health checks, then `POST /api/rollouts/{id}/start`. The Canary Engine takes it from there (see [canary.md](canary.md)).
8. **Watch and step in:** `GET /api/rollouts/{id}`, and pause / resume / rollback if needed.
9. **See the history:** `GET /api/flags/{key}/audit`.
10. **Clean up:** `GET /api/flags/stale` lists flags at 100% for 14+ days. Remove their `if-else` from the code, then `DELETE /api/flags/{key}`.

## All addresses

| Address | Who | What it does |
|---|---|---|
| `GET /api/flags` | Dashboard | List flags |
| `POST /api/flags` | Dashboard | Create a flag |
| `GET /api/flags/{key}` | Dashboard | Read one flag |
| `PUT /api/flags/{key}` | Dashboard | Change a flag (409 while a rollout is running) |
| `DELETE /api/flags/{key}` | Dashboard | Soft-delete a flag (409 if a rollout is unfinished) |
| `GET /api/flags/{key}/audit` | Dashboard | History: who, what, when |
| `GET /api/flags/stale` | Dashboard | Flags at 100% for 14+ days |
| `POST /api/rollouts` | Dashboard | Create a plan (pending) |
| `GET /api/rollouts` | Dashboard | List plans (`?status=running`) |
| `GET /api/rollouts/{id}` | Dashboard | Plan + decisions + latest live check |
| `POST /api/rollouts/{id}/start` | Dashboard | Start (flag ON at step 1) |
| `POST /api/rollouts/{id}/pause` | Dashboard | Freeze at the current % |
| `POST /api/rollouts/{id}/resume` | Dashboard | Continue (the step timer restarts) |
| `POST /api/rollouts/{id}/rollback` | Dashboard | Everyone back to old (flag OFF, 0%) |
| `GET /api/keys` | Dashboard | List API keys (never the full key) |
| `POST /api/keys` | Dashboard | Create an API key (shown once) |
| `DELETE /api/keys/{id}` | Dashboard | Revoke a key (also removed from Redis) |
| `GET /sdk/flags?since=N` | SDK, router | Download the rules (only changes after version N) |
| `POST /sdk/metrics` | SDK, router | Send health notes (max 5,000 per batch) |
| `POST /sdk/evaluate` | Phones, browsers | true/false answers for one user |
| `GET /healthz` | Docker / K8s | Alive check |
| `GET /metrics` | Prometheus | The api's numbers |

## Safe defaults

- **No `ADMIN_TOKEN`** → won't start, so the admin side is never left open.
- **Database asleep** → retries; **SQL down** → quits, and Docker restarts it.
- **Redis down** → keeps going, serving flags from SQL; the repair helper fixes Redis later.
- **Rollout running** → manual % changes are blocked (409), so a person and the judge never fight.
- **A bad health note** → only that note is dropped, the rest of the batch is kept.
- **API keys** → only their hash is stored; a revoked key stops working at once.
- **A 500 error** → full details go to the log, the user only sees "internal error".
- **Shutdown** → finishes open requests (up to 10 s) before closing.
