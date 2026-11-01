# Traffic Router (`cmd/router`)

## What it is

A small Go program (port **8090**) that sits **in front of two builds** of the same service, old and new.
For each request it picks **old or new** for that user, passes the request on, and notes how it went.
It uses the **same flag and the same hash** as the SDK, so the Canary Engine judges a new build exactly like a flag.

## What changes it is for

**Big rewrites only.** For example: a payment service rewritten from v14 to v15, a new framework, a new database.
Too big for an `if-else` inside one app, so we run **two builds side by side** and let the router split users.

| Change size | How | Who picks old/new |
|---|---|---|
| Small | `if-else` around the changed lines | The SDK (`isEnabled`) |
| Medium | Blue/Green slots behind an interface | The SDK (`isEnabled`) |
| **Big** | **Two builds + the router** | **The router** |

The two builds **don't need the SDK** and have **no `if-else`**. Each one has only its own code.

## How it connects with the rest

1. **nginx / Ingress** sends the service's traffic to the router instead of straight to the service.
2. **Flag:** every 2 s the router asks the api `GET /sdk/flags?since=N` and keeps the flag in memory. (Week 6: switches to the Go SDK with stream push.)
3. **Pick:** `IsEnabledFor(user)` → new build, otherwise old build. Same user → same build every time (`X-User-ID` header, else the `ff_uid` cookie).
4. **Notes:** for each request it writes new/old, failed (status ≥ 500), how long. Every 2 s (or at 500 notes) it sends them to `POST /sdk/metrics`.
5. **api** saves the counts in **Redis**. The **Canary Engine** reads them, compares new vs old, and moves the % up or rolls back.
6. The flag change goes to SQL + Redis, and the router picks up the new % on its next check.

## Architecture

```
                       User
                        │
                        ▼
                 nginx / Ingress
                        │
                        ▼
        ┌──────── Router (8090) ─────────┐
        │ 1. who is the user?            │
        │    X-User-ID / ff_uid cookie   │
        │ 2. IsEnabledFor(user)?         │
        │ 3. note: group, failed?, time  │
        └───────┬───────────────┬────────┘
          no    │               │   yes
                ▼               ▼
         OLD build (v14)   NEW build (v15)
                │               │
                └──── reply ────┘ → back to the user (header X-FF-Build: old/new)

  Router ── every 2s ── GET /sdk/flags?since=N ───────► api (8080) ◄── Redis (fast copy of flags)
  Router ── every 2s ── POST /sdk/metrics (notes) ────► api (8080) ──► Redis (counts)
                                                                          │
                                                                          ▼
                                                              Canary Engine (judge, every 5s)
                                                              compares NEW vs OLD
                                                                          │
                                                       move up / roll back│
                                                                          ▼
                                                       flag change → SQL + Redis
                                                       (router picks it up on its next check)
```

## How to use it, step by step

Example: the payment service is rewritten. Old build **v14**, new build **v15**.

1. **Deploy both builds side by side**, for example `payment-v14:8080` and `payment-v15:8080`.
2. **Create a flag** on the dashboard: `payment-2026-11-01`, OFF, 0%.
3. **Create an API key** for the router: `POST /api/keys` with `{"app_name": "payment-router"}`. Save the key.
4. **Give the router its 5 settings** (in `.env`):
   ```
   ROUTER_FLAG_KEY=payment-2026-11-01
   ROUTER_OLD_URL=http://payment-v14:8080
   ROUTER_NEW_URL=http://payment-v15:8080
   ROUTER_API_URL=http://api:8080
   ROUTER_API_KEY=ff_dev_...
   ```
   If any one is missing, the router stops with a message.
5. **Start the router:** `docker compose --profile router up`. It listens on **8090**.
6. **Point nginx / the Ingress at the router** instead of at the payment service.
   Now: user → nginx → **router** → v14 or v15.
7. **Create a rollout plan** with `"target_type": "build"` and the steps (1% → 5% → 25% → 50% → 100%), then press **start**.
8. **Watch it.** The router sends notes, the Canary Engine judges, and the % goes up by itself, or rolls back to v14 if v15 is worse.
   The `X-FF-Build` reply header shows which build answered.
9. **When it reaches 100% (completed):**
   - point nginx **straight at v15** again
   - **remove the router** and **turn off v14**
   - delete the flag
10. **If it's rolled back:** everyone is on v14 again. Fix v15, deploy it again, and start a **new** plan.

## Safe defaults

- **No flag yet** (router just started) → everyone goes to **old**.
- **Platform can't be reached** → keep the **last known flag**.
- **A build is down** → reply **502** for that request.
- **Notes line is full** (10,000) → **drop the note**, never slow down real users.
