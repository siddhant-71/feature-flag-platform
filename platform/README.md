# Platform (Go)

The backend of the feature flag platform. Full design: [../Feature-Flag.md](../Feature-Flag.md).

| Program | Port | What it does |
|---|---|---|
| `cmd/api` | 8080 | REST API for the dashboard (`/api`) and SDKs (`/sdk`). Runs DB migrations on start. |
| `cmd/stream` | 8081 | Holds SSE connections (`/sdk/stream`) and pushes every flag change. |
| `cmd/canary` | 8082 | Canary Engine: steps rollouts up, or rolls them back on bad health. |
| `cmd/router` | 8090 | Traffic Router: splits users between an old and a new build. |

Each serves `/healthz` and `/metrics` (Prometheus).

## Run

```bash
docker compose up --build          # from the repo root: redis, api, stream, canary, prometheus, grafana
# or locally, with Redis from Docker:
docker compose up -d redis
cd platform && go run ./cmd/api    # .env is found automatically
```

If SQL says "client IP not allowed": `..\scripts\allow-my-ip.ps1`. A paused Azure SQL database
takes ~1 minute to wake; the programs retry on their own.

## Try it

```bash
TOKEN=<ADMIN_TOKEN from .env>
curl -X POST localhost:8080/api/keys  -H "Authorization: Bearer $TOKEN" -d '{"app_name":"demo"}'   # → api_key
curl -X POST localhost:8080/api/flags -H "Authorization: Bearer $TOKEN" -d '{"key":"upi-autopay-2026-11-01"}'
curl -X POST localhost:8080/api/rollouts -H "Authorization: Bearer $TOKEN" -d '{
  "flag_key": "upi-autopay-2026-11-01",
  "steps": [
    {"percentage": 1,  "min_wait_seconds": 300, "min_requests": 500},
    {"percentage": 5,  "min_wait_seconds": 600, "min_requests": 2000},
    {"percentage": 25, "min_wait_seconds": 900, "min_requests": 10000},
    {"percentage": 50, "min_wait_seconds": 900, "min_requests": 20000},
    {"percentage": 100}
  ],
  "health_checks": [
    {"metric": "error_rate",  "max_increase": 0.005, "hard_limit": 0.2},
    {"metric": "latency_p99", "max_increase": 0.25,  "hard_limit": 2000},
    {"metric": "payment",     "max_increase": 0.005}
  ]}'
curl -X POST localhost:8080/api/rollouts/1/start -H "Authorization: Bearer $TOKEN"
```

Apps report health to `POST /sdk/metrics` (Bearer = API key):

```json
{"events": [
  {"flag": "upi-autopay-2026-11-01", "group": "new", "error": false, "latency_ms": 112},
  {"flag": "upi-autopay-2026-11-01", "group": "old", "type": "business", "name": "payment", "failed": true}
]}
```

## Health checks

| `metric` | `max_increase` | `hard_limit` |
|---|---|---|
| `error_rate` | absolute: `0.005` = new may be +0.5 points worse | fraction: `0.2` = 20% |
| `latency_p95`, `latency_p99` | relative: `0.25` = +25% | milliseconds |
| any other name, e.g. `payment` | absolute, on that business event's failure rate | fraction |

A signal **fails** only if the new group is worse by more than `max_increase` **and** the test says
the gap is not luck (p < 0.001). Rare failures use an exact binomial test; common ones a
two-proportion z-test. Latency compares how many requests in each group are slower than the old
group's p95/p99. Hard limits use the last 60 seconds and fire immediately.

## Design notes

- **SQL is the main copy, Redis the fast copy.** Every change is one SQL transaction (row + version + audit),
  then Redis is updated and Pub/Sub announces it. SDK downloads, SSE, API key checks and health data
  all read Redis, so the free Azure SQL database can auto-pause when nobody is changing anything.
- **One global version counter** (SQL sequence). SDKs reconnect with "I have version N" and get exactly what they missed,
  deletions included (soft delete).
- **Canary engine leader lock** in Redis: run two, only one acts.
- **A running rollout owns its flag**: manual `%` changes return 409 until it's paused.
- `auto_rollback: false` on a flag makes the engine pause and alert instead of rolling back.

## Tests

```bash
go test ./...                                # unit tests + 100 simulated healthy and bad releases
FF_SIM_RUNS=1000 go test ./internal/canary/  # longer false-rollback check
go test -bench=. ./internal/flags/           # IsEnabledFor speed
```
