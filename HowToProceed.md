# How to Start the Infrastructure

Simple steps to run the whole system on your laptop, use it with the demo app, and stop it.

---

## What runs where

| Program | Address | Where it runs |
|---|---|---|
| api (flags, rollouts, keys) | http://localhost:8080 | Docker |
| stream server (live line to SDKs) | http://localhost:8081 | Docker |
| canary engine (the brain) | http://localhost:8082 | Docker |
| demo-app (Spring Boot + our Java SDK) | http://localhost:8085 | Docker |
| Redis | localhost:6379 | Docker |
| Prometheus | http://localhost:9090 | Docker |
| Grafana | http://localhost:3000 | Docker |
| router (only for build switching) | http://localhost:8090 | Docker (only with `--profile router`) |
| Azure SQL (the main copy of all data) | in the cloud | Azure |

---

## Step 1: One-time setup

1. Install **Docker Desktop** and start it.
2. Make sure the **`.env`** file is at the repo root (next to this file). It needs these names:
   `AZURE_SQL_SERVER`, `AZURE_SQL_DATABASE`, `AZURE_SQL_USER`, `AZURE_SQL_PASSWORD`, `REDIS_ADDR`, `ADMIN_TOKEN`, `FF_API_KEY`, `GRAFANA_ADMIN_PASSWORD`.
   Never commit `.env`.
3. Let your laptop reach Azure SQL (needed again whenever your internet IP changes):
   ```powershell
   .\scripts\allow-my-ip.ps1
   ```

---

## Step 2: Start the platform

```bash
docker compose up -d --build
```

This starts Redis, api, stream, canary, Prometheus and Grafana.

- If Azure SQL was sleeping, the api waits about **1 minute** for it to wake. That's normal.
- Check it's ready:
  ```bash
  docker compose logs api --tail 5     # look for: listening addr=:8080
  ```

---

## Step 3: Get an API key for your app (only the first time)

The app's SDK needs a key to talk to the platform.

```bash
ADMIN=$(grep '^ADMIN_TOKEN=' .env | cut -d= -f2- | tr -d "'\"")
curl -X POST http://localhost:8080/api/keys \
  -H "Authorization: Bearer $ADMIN" -H "Content-Type: application/json" \
  -d '{"app_name":"demo-app"}'
```

Copy `api_key` from the answer and put it in `.env`:

```
FF_API_KEY=ff_dev_...
```

(The key is shown only once. If you lose it, make a new one.)

---

## Step 4: Start the demo app

```bash
docker compose --profile demo up -d --build
```

- The first build takes a few minutes (it builds our SDK, then the app).
- Check it:
  http://localhost:8085/actuator/health → `{"status":"UP"}`

---

## Step 5: Create the flags (only the first time)

A new flag starts **OFF**, so everyone gets the old code.

```bash
for f in a b c d; do
  curl -X POST http://localhost:8080/api/flags \
    -H "Authorization: Bearer $ADMIN" -H "Content-Type: application/json" \
    -d "{\"key\":\"feature-$f-2026-11-01\",\"reason\":\"demo-app feature $f\"}"
done
```

---

## Step 6: Try it

1. Open http://localhost:8085/a?user=ravi123 → `A-Old`
2. Turn feature A on for everyone:
   ```bash
   curl -X PUT http://localhost:8080/api/flags/feature-a-2026-11-01 \
     -H "Authorization: Bearer $ADMIN" -H "Content-Type: application/json" \
     -d '{"enabled":true,"percentage":100}'
   ```
3. Refresh the page → `A-New` (within a second, no restart).
4. Turn it off again with `{"enabled":false}`.

The demo app's pages:

| Page | What it does |
|---|---|
| `/a?user=ravi123`, `/b?...`, `/c?...` | if-else with `isEnabled`, returns `A-Old` or `A-New` |
| `/d/checkout?user=ravi123&amount=1500` | `execute` + health notes, returns a receipt with a discount |

---

## Step 7: Automatic rollout (the main feature)

Use **feature D**: it sends health notes, so the canary can judge it.

1. Create a plan:
   ```bash
   curl -X POST http://localhost:8080/api/rollouts \
     -H "Authorization: Bearer $ADMIN" -H "Content-Type: application/json" \
     -d '{"flag_key":"feature-d-2026-11-01","steps":[
           {"percentage":1,  "min_wait_seconds":60,"min_requests":50},
           {"percentage":5,  "min_wait_seconds":60,"min_requests":50},
           {"percentage":25, "min_wait_seconds":60,"min_requests":50},
           {"percentage":50, "min_wait_seconds":60,"min_requests":50},
           {"percentage":100,"min_wait_seconds":60,"min_requests":50}]}'
   ```
2. Start it (use the `id` from the answer):
   ```bash
   curl -X POST http://localhost:8080/api/rollouts/<id>/start -H "Authorization: Bearer $ADMIN"
   ```
3. Send traffic to `/d/checkout` (many different users), so there is data to judge.
4. Watch it:
   ```bash
   curl http://localhost:8080/api/rollouts/<id> -H "Authorization: Bearer $ADMIN"
   ```
5. Other controls: `POST /api/rollouts/<id>/pause`, `/resume`, `/rollback`.

**To see an auto-rollback:** in `demo-app/src/main/resources/application.yaml` set
`demo.feature-d.error-rate: 0.3` (or `slow-ms: 300`), rebuild the demo app (Step 4), and start a new rollout.

---

## Step 8: Look at the numbers

- Prometheus: http://localhost:9090 → search `ff_app_requests_total`, `ff_app_errors_total`, `ff_app_business_total`
- Grafana: http://localhost:3000 (user `admin`, password = `GRAFANA_ADMIN_PASSWORD` from `.env`)

---

## Step 9: Stop everything

```bash
docker compose --profile demo down
```

Your flags stay safe in Azure SQL. Next time, just do Step 2 and Step 4 again.

---

## Useful commands

| Want to | Command |
|---|---|
| See what is running | `docker compose ps` |
| See logs of one program | `docker compose logs -f api` (or `stream`, `canary`, `demo-app`) |
| Restart one program | `docker compose restart api` |
| Rebuild after a code change | `docker compose --profile demo up -d --build` |
| Start the router too | `docker compose --profile router up -d` |

---

## If something goes wrong

| Problem | Fix |
|---|---|
| api logs say "client IP not allowed" | Run `.\scripts\allow-my-ip.ps1` |
| api logs say "not currently available (40613)" | Azure SQL is waking up. Wait about 1 minute. |
| "port is already allocated" | Something else uses that port. Stop it, or see `docker compose ps`. |
| demo-app stops with "apiKey is required" | `FF_API_KEY` is missing in `.env` (Step 3). |
| demo-app always returns old code | The flag is OFF or doesn't exist (Step 5), or the key is from another environment. |
| Rollout never moves | Not enough traffic (`min_requests`), or the flag doesn't send health notes (use `execute`, like feature D). |
