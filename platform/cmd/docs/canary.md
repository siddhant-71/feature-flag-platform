# Canary Engine (`cmd/canary`)

## What it is

The **judge** of the platform (port **8082**, only for `/healthz` and `/metrics`).
Every **5 seconds** it looks at each running rollout, compares the **new** group with the **old** group using statistics, and decides by itself: **move up**, **wait**, or **roll back**.
No person has to watch charts all day.

## What changes it is for

**All rollouts**, of every size. It doesn't care who picks old or new:

| Change size | Who picks old/new | Who sends the health notes | Judged by |
|---|---|---|---|
| Small (`if-else`) | The SDK | The SDK | **Canary Engine** |
| Medium (Blue/Green) | The SDK | The SDK | **Canary Engine** |
| Big (two builds) | The router | The router | **Canary Engine** |

Same flag, same health notes, same judge, whatever the size.

## How it connects with the rest

1. **Hears about rollouts:** listens on Redis Pub/Sub. When the api says "plan #7 started / paused / resumed", it reloads that plan from SQL.
2. **Reads health:** reads the new vs old counts from **Redis** (saved there by `/sdk/metrics`). It never reads Prometheus.
3. **Acts by itself:** it doesn't call the api. With the same shared code as the api, it writes the change to **SQL** (flag + version + history) and **Redis**, and **announces** it on Pub/Sub.
4. **Change reaches the apps:** Redis Pub/Sub → **stream servers** → push to **all SDKs** (about 0.1 s). The router picks it up on its next check.
5. **Tells people:** saves its latest report in Redis (`ff:canary:last:{id}`) for the dashboard, saves decisions in SQL, and sends an **alert** (for example to Slack) on a rollback.
6. **Only one acts:** we run two for safety. A Redis lock (`ff:canary:leader`, expires after 15 s) makes sure only one is the leader. If it crashes, the other takes over.

## Architecture

```
  Dashboard ── start / pause / resume / rollback ──► api (8080) ──► SQL (plans)
                                                         │
                                                         │ announce "plan #7 changed"
                                                         ▼
  Apps (SDK) / Router ── notes ──► POST /sdk/metrics ──► Redis ◄──────────────┐
                                                         │   (counts)          │
                                                         │   Pub/Sub           │
                                                         ▼                     │
                    ┌────────── Canary Engine (leader) ──────────┐             │
                    │ every 5s, for each running plan:           │             │
                    │  1. flag matches the step? fix if not      │             │
                    │  2. hard limit (last 60s)? → roll back now │             │
                    │  3. waited long enough + enough requests?  │             │
                    │  4. compare NEW vs OLD (statistics)        │             │
                    │  5. decide: move up / wait / roll back     │             │
                    └──────────────────┬─────────────────────────┘             │
                                       │ move up / roll back                   │
                                       ▼                                       │
                     SQL (flag + version + history + decision)                 │
                     Redis (fast copy + latest report) ────────────────────────┘
                     announce on Pub/Sub
                                       │
                                       ▼
                     stream servers ──push──► all SDKs update their memory
                     (router picks it up on its next check)
                     alert ──► Slack / webhook (on rollback)
```

## How one check works, step by step

Every 5 seconds, the leader does this for each running plan:

1. **Is the flag still there?** Deleted → pause the rollout and stop.
2. **Does the flag match the step?** For example, step 2 must be 5%. If not (a past write failed halfway), set it right and check again next time.
3. **Hard limits first**, looking at the **last 60 seconds** only. For example, new errors over 20% → **roll back right away**.
4. **Read the counts since this step started**, for both new and old.
5. **Enough data?** Must have waited `min_wait_seconds` **and** have `min_requests` from the new group. Not yet → **wait**.
6. **Compare new vs old:**
   - errors and business failures (like payments): a two-proportion z-test, or an exact binomial test when failures are rare
   - speed (p95/p99): how many new requests are slower than old's p95/p99
   - a check **fails** only if new is worse by more than `max_increase` **and** it's not luck (p < 0.001)
7. **Decide:** any check fails → **roll back**; any check has too little data → **wait**; all pass → **move up**.
8. **Act:**
   - **wait** → save the report in Redis for the dashboard
   - **move up** → next step (5% → 25% ...). At 100% → **completed** ✅
   - **roll back** → flag **OFF at 0%**, plan **rolled_back**, decision saved, alert sent ❌
   - roll back, but the flag has `auto_rollback: false` → **pause** and alert instead, so a person decides

"Decreasing" always means a **rollback straight to 0%**, never a smaller step.

## How to use it, step by step

Example: a new payment page behind the flag `new-payment-2026-11-01`.

1. **Make sure the Canary Engine is running.** `docker compose up` starts it (after Redis and the api).
   For safety in production, run **two** copies; the lock picks one leader.
2. **Settings** (in `.env`, all optional):
   ```
   CANARY_INTERVAL=5s          # how often to judge
   ALERT_WEBHOOK_URL=https://...  # where to send rollback alerts (Slack, Discord, Teams)
   CANARY_METRICS_PORT=8082    # /healthz and /metrics
   ```
3. **Create the flag** on the dashboard: `new-payment-2026-11-01`, OFF, 0%.
4. **Wrap the code** in `if-else` with the SDK (or, for a big rewrite, set up the router; see [router.md](router.md)).
   The SDK (or router) sends the health notes by itself. For business checks, the app also reports events like `payment` worked/failed.
5. **Create a rollout plan:**
   ```json
   POST /api/rollouts
   {
     "flag_key": "new-payment-2026-11-01",
     "steps": [
       {"percentage": 1,  "min_wait_seconds": 300, "min_requests": 500},
       {"percentage": 5,  "min_wait_seconds": 600, "min_requests": 2000},
       {"percentage": 25, "min_wait_seconds": 900, "min_requests": 10000},
       {"percentage": 50, "min_wait_seconds": 900, "min_requests": 20000},
       {"percentage": 100}
     ],
     "health_checks": [
       {"metric": "error_rate",  "max_increase": 0.005, "hard_limit": 0.2},
       {"metric": "latency_p99", "max_increase": 0.25},
       {"metric": "payment",     "max_increase": 0.005}
     ]
   }
   ```
   - **Steps:** the percentages must go up and end at 100. Each step waits at least `min_wait_seconds` and `min_requests` before judging.
   - **Health checks:** `error_rate` and business names (like `payment`) use absolute points (`0.005` = +0.5 points); `latency_p95` / `latency_p99` use relative change (`0.25` = +25%). `hard_limit` = roll back right away (a fraction for rates, milliseconds for latency). Empty = defaults (error rate + p99).
6. **Start it:** `POST /api/rollouts/{id}/start`. The flag goes ON at 1%, and the engine starts judging.
7. **Watch it:** `GET /api/rollouts/{id}` shows the plan, past decisions, and the latest live check.
   Grafana shows `ff_canary_*` (leader, running plans, decisions) and new vs old charts.
8. **Step in only if needed:**
   - `POST /api/rollouts/{id}/pause` → freeze at the current %
   - `POST /api/rollouts/{id}/resume` → continue (the step timer restarts)
   - `POST /api/rollouts/{id}/rollback` → everyone back to old now
9. **The end:**
   - ✅ **completed** (100%): later, remove the `if-else` and the flag (the stale-flag list shows it after 14 days).
   - ❌ **rolled back**: fix the code, deploy, and create a **new** plan.

## Safe defaults

- **Not enough data** → **wait**, never guess.
- **Can't read health data** → skip this check, try again in 5 s.
- **Flag deleted** during a rollout → **pause**.
- **Leader crashes** → the other engine takes over within about 15 s.
- **`auto_rollback: false`** → **pause and alert**, a person decides.
- **Strict statistics** (p < 0.001, an exact test for rare failures) → **0 false rollbacks** in 1,000 simulated healthy releases.
