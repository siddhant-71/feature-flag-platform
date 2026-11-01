# cmd/api: How the API App Works

The **api** app (port 8080) is the **front desk** of the platform. Every request from people (the dashboard) or from programs (SDKs, the router, phones and browsers) comes in here.

It is the **only app that changes data**. The other apps (stream, canary, router) only listen and react.

| File | What it holds | Who calls it |
|---|---|---|
| `main.go` | Start-up, the address book (routes), small helpers | — |
| `flags.go` | Flag and API key buttons | **The dashboard** (admin token) |
| `rollouts.go` | Rollout buttons | **The dashboard** (admin token) |
| `sdk.go` | Download flags, send health reports, ask "ON or OFF?" | **Apps, the router, phones and browsers** (API key) |

---

## 1. main.go: Start-Up and the Address Book

### 1.1 The story of starting the app

**Step 1: Read the settings.**
```go
cfg := config.Load()
if cfg.AdminToken == "" { ... os.Exit(1) }
```
It reads `.env`. If `ADMIN_TOKEN` is missing, it stops right away, because the admin pages would be unprotected.

**Step 2: Get ready to close politely.**
```go
ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
defer stop()
```
Think of a shop at closing time. Without this, the power is just cut, and customers at the counter get stuck halfway.
With it, when "stop" comes (Ctrl+C, or a stop message from Docker or Kubernetes), the app:
1. stops taking new requests
2. finishes the ones already in progress (up to 10 seconds)
3. closes neatly

**Step 3: Connect to the database and create the tables.**
```go
st, err := store.Open(ctx, cfg)     // connect to Azure SQL
defer st.Close()                    // close it at the very end
st.Migrate(ctx)                     // create missing tables
```
1. It connects to Azure SQL. If the database is asleep, it **tries up to 5 times**, waiting a bit longer each time.
2. It creates the tables (`flags`, `audit_log`, `rollout_plans` and the rest) **only if they don't exist yet**. It keeps a list in `schema_migrations`, so it's safe to run on every start.
3. If either step fails, the app **quits**, and Docker restarts it (`restart: unless-stopped`).

This is why **api must start before stream and canary**: it creates the tables they need.

**Step 4: Connect to Redis.**
```go
rdb := pubsub.NewRedis(cfg)
if err := rdb.Ping(ctx).Err(); err != nil { slog.Warn(...) }
```
It sends "ping" to Redis. If Redis doesn't answer, it **only warns and keeps going**, serving flags from SQL until Redis is back.
- SQL down → quit, because **SQL is the main copy**.
- Redis down → keep going, because **Redis is only the fast copy**.

**Step 5: Build the flag manager and the repair helper.**
```go
svc := control.New(st, cache.New(rdb), pubsub.NewBus(rdb))
go svc.RunRepair(ctx)
```
The flag manager (`svc`) gets three tools:
- `st`: **SQL**, where the main copy is saved
- `cache.New(rdb)`: the **Redis fast copy** of the flags
- `pubsub.NewBus(rdb)`: the **Redis announcer** ("this flag changed!")

The **repair helper** runs in the background (`go` = run at the same time). Every 10 seconds, it fixes any Redis copy that missed an update.

**Step 6: Put all helpers in one box.**
```go
a := &api{ cfg, flags: svc, rollouts: &canary.Controller{...}, collector: metrics.NewCollector(rdb) }
```
- `flags`: creates, changes and deletes flags
- `rollouts`: starts, pauses, resumes and rolls back rollouts (and sends alerts)
- `collector`: saves health reports into Redis

**Step 7: Start the web server.**
```go
srv := &http.Server{Addr: ":8080", Handler: a.routes(), ReadHeaderTimeout: 10 * time.Second}
httpx.Serve(ctx, srv)
```
- Listens on port **8080**.
- `ReadHeaderTimeout`: drops clients that are too slow to send their request.
- Runs until "stop" comes. `ErrServerClosed` means "closed on purpose", so it's not an error.

### 1.2 The address book: `routes()`

`chi` is a small library that **matches each address to a function**.

**Checks on every request (middleware), like security at a building's entrance:**
| Check | What it does |
|---|---|
| `RequestID` | Gives each request a unique ID, so its log lines are easy to find |
| `RealIP` | Finds the user's real IP, even behind nginx or a load balancer |
| `Recoverer` | If a function crashes, it returns 500 instead of killing the app |
| `CORS` | Lets **only our dashboard's website** call the api from a browser |
| `Observe` | Measures how long each request took (for Prometheus and Grafana) |

**Three groups of addresses:**

| Group | Needs | Addresses |
|---|---|---|
| **Open** | Nothing | `/healthz` (replies "ok" without touching SQL, so the DB can stay asleep), `/metrics` (Prometheus collects numbers here) |
| **`/api/...`** | **Admin token** | Flags, rollouts, API keys (`flags.go`, `rollouts.go`) |
| **`/sdk/...`** | **API key** | `GET /sdk/flags`, `POST /sdk/metrics`, `POST /sdk/evaluate` (`sdk.go`) |

How to read one line: `r.Get("/flags", a.listFlags)` means "a **GET** on `/flags` runs `listFlags`."
- **GET** = read, **POST** = create or do an action, **PUT** = change, **DELETE** = remove
- `{key}` / `{id}` = a blank to fill in, for example `/flags/new-payment`

**The story of one request:**
1. `PUT /api/flags/new-payment` arrives.
2. It passes the 5 checks.
3. The admin token is checked.
4. chi finds the match → `updateFlag`.
5. `updateFlag` runs and replies.

### 1.3 Three small helpers

Think of the api as a **shop** with three small workers.

**`env()`: "Which shelf?"**
1. Reads `?env=prod` from the address. If it's missing, it uses the default from `.env` (`dev`).
2. Checks the name: only small letters, numbers and `-`, 1–20 characters.
3. A strange name → **400 "bad env"**.
Why: the name goes into Redis keys like `ff:flags:prod`, so junk must stay out.

**`actor()`: "Who are you?"**
1. Reads the `X-Actor` header (the dashboard sends the person's name, like `sid`).
2. If it's missing or too long, it uses `"admin"`.
Why: the name goes into the **audit log** (the history of who changed what).

**`fail()`: "Explain the problem."**
| What went wrong | Code | In simple words |
|---|---|---|
| You sent something wrong | **400** | "Your form is filled in wrong." |
| The thing doesn't exist | **404** | "We don't have that." |
| It can't be done right now | **409** | "Someone else is using it. Wait." |
| Our own mistake | **500** | "Sorry, something broke on our side." |

For a 500, the full details go into the log, and the user only sees "internal error", so **secrets never leak**.

---

## 2. flags.go: The Flag and API Key Buttons

**Who uses it:** **the dashboard**, with the **admin token**.

**The same pattern in every function:**
1. **Which shelf?** `env()`
2. **Read and check the request.** Wrong → 400.
3. **Do the work.** Ask SQL, or the flag manager.
4. **Reply.** Success → JSON. Failure → `fail()`.

**Reads go straight to SQL; changes go through the flag manager.**
- `listFlags` → `a.flags.Store.ListFlags` → the SQL query in `internal/store/flags.go`
- `createFlag` / `updateFlag` / `deleteFlag` → `a.flags.Create/Update/Delete` in `internal/control`, because after SQL they must also **update Redis and announce the change**.

### 2.1 The story: a flag's life

**Step 1: Create it → `createFlag`**
```json
POST /api/flags?env=dev
{"key": "new-payment-2026-11-01", "description": "new UPI flow", "percentage": 0}
```
| Field | Meaning |
|---|---|
| `key` | The flag's name |
| `description` | What it's for |
| `enabled` | ON or OFF |
| `percentage` | How many users out of 100 get it (0–100) |
| `auto_rollback` | Turn OFF by itself if health gets worse? Default **yes** |
| `reason` | Why (goes into the history) |

1. It reads the form. Broken JSON, an unknown field (a typo like `"percentge"`) or a body over 1 MB → **400**.
2. It checks the name: small letters, numbers and `-`. `UPI Autopay!` → **400**.
3. It checks the %: 0–100. `150` → **400**.
4. It builds the flag, with **auto-rollback ON by default**. `AutoRollback *bool` is a pointer, so it can tell "**not sent**" (use the default) apart from "**sent false**".
5. It saves it. Behind the scenes, in **one SQL transaction** (all steps or none):
   - gets a new **version number** from the global counter
   - if it starts ON at 100%, it notes "fully rolled out at: now" (for the stale-flag cleaner)
   - inserts the flag row
   - writes one **history row** (before = nothing, after = the new flag, plus who and why)
6. Then the flag manager puts it into **Redis** and **announces** it, so **stream** pushes it to every SDK.
7. Name already taken → **409**. Success → **201** and the new flag.

**Step 2: Look at it → `listFlags`, `getFlag`**
- `GET /api/flags` → all flags on the shelf.
- `GET /api/flags/new-payment-2026-11-01` → one flag. Not found → **404**.

**Step 3: Change it → `updateFlag`**
```json
PUT /api/flags/new-payment-2026-11-01
{"percentage": 30, "reason": "more users"}
```
1. **Every field is a pointer**, so you send **only what you want to change**. Without pointers, a field you didn't send would look like `false` or `0` and turn the flag OFF by mistake.
2. It checks the %: 0–100.
3. **Safety check:** if you're changing ON/OFF or the %, it asks "**Is a rollout running on this flag?**" If yes → **409: "rollout #5 is running; pause it first."** The Canary Engine is moving the %, and a person changing it at the same time would fight it.
4. It changes only the fields you sent, then saves: SQL (with the history), Redis, announce.

**Step 4: See its history → `flagAudit`**
- `GET /api/flags/{key}/audit?limit=50` → who changed what, when, before and after.
- A missing or strange `limit` → 100 (never more than 500).

**Step 5: Find old flags → `staleFlags`**
- A flag at **100% for a long time** is "stale": its `if-else` in the code isn't needed any more.
- `GET /api/flags/stale?days=14` → flags at 100% since before (today − 14 days). The default comes from `.env`.
- Later, the **Stale Flag Cleaner** uses this list to remove the old code.

**Step 6: Delete it → `deleteFlag`**
1. **Any unfinished rollout** (running or paused) on this flag → **409**.
2. **Soft delete:** the flag is only **marked as deleted**, not erased, so SDKs that reconnect still learn "this flag was deleted."
3. Replies **204** ("done, nothing to send back").

### 2.2 API keys (passwords for apps)

**`createKey`: make a key for an app**
1. Reads `app_name` (required, max 100 characters).
2. Creates a random key like `ff_dev_3f9a...`.
3. **SQL stores only its fingerprint (hash), never the real key.** If someone steals the database, they can't use the keys.
4. Shows the real key **once**: "Save this key now. It can't be shown again."

**`listKeys`:** shows the app name, the first few characters and whether it's revoked. **Never the full key.**

**`revokeKey`: cancel a key**
1. Marks it **revoked** in SQL.
2. **Also removes it from Redis.** Otherwise Redis would keep accepting it for up to 24 hours.
3. Replies **204**.

### 2.3 How flags.go connects to the rest
```
Dashboard → flags.go → SQL (flag + version + history, one transaction)
                     → Redis (fast copy) → announce on Pub/Sub
                                              │
                                              ▼
                                stream pushes it to every SDK (~100 ms)
```

---

## 3. rollouts.go: The Rollout Remote Control

**Who uses it:** **the dashboard**, with the **admin token**. Apps and SDKs never call these.

**What it is:** a **remote control** with 6 buttons: create, list, show, start, pause/resume, roll back.

**Key point:** this file **only presses buttons**. The automatic moving up (1% → 5% → ...) and rolling back are done by **a different app, the Canary Engine**.

### 3.1 The life of a rollout
```
pending ──start──► running ──(engine)──► completed (reached 100%)
                    │   ▲
              pause │   │ resume
                    ▼   │
                   paused
running / paused ──rollback──► rolled_back (flag OFF, 0%)
```
Each button only works in the right state. Pressing one in the wrong state → **409**.

### 3.2 The story: rolling out `new-payment`

**Step 1: Make the plan → `createRollout`**
```json
POST /api/rollouts
{
  "flag_key": "new-payment",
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
In simple words:
- **Steps:** "Start at 1%. Stay at least 5 minutes and 500 requests before judging. Then 5%, then 25%..."
- **Health checks:** "Roll back if the NEW group has noticeably more errors, is 25% slower, or has more failed payments. Roll back **right away** if errors go over 20%." If empty, the defaults are used (error rate + p99 latency).
- **`target_type`** (optional): `"flag"` (default, `if-else` inside an app, read by the **SDK**) or `"build"` (two builds, read by the **router**). Today it's a label; the engine treats both the same.

What the platform checks:
- the percentages **go up** and the **last one is 100%**
- the waits and request counts aren't negative
- each health check has a name and `max_increase` ≥ 0
- **the flag exists**
- **only one unfinished rollout per flag** (a second one → 409)

Something wrong → **400** with the reason. Otherwise it's saved as **pending** → **201** with the plan number, for example **#7**.
**Nothing changes for users yet.**

**Step 2: Press START → `startRollout`**
```
POST /api/rollouts/7/start
```
1. Only works when **pending**.
2. The plan becomes **running**, at **step 1**, with the start time = now.
3. **The flag is set to ON at 1%.**
4. This is announced through Redis:
   - **stream** pushes the flag change to every SDK, so 1% of users get the new page
   - **the Canary Engine** hears "plan #7 started" and **starts watching**

**Step 3: The engine works on its own (not this file)**
Every 5 seconds, the Canary Engine reads the health counts (from `/sdk/metrics`, in Redis), compares **NEW vs OLD**, and **moves up** or **rolls back**.

**Step 4: Watch it → `listRollouts`, `getRollout`**
- `GET /api/rollouts?status=running` → the list of running plans.
- `GET /api/rollouts/7` → 3 things together:
  1. **`plan`**: the steps, the current step, the status
  2. **`decisions`**: the judge's past decisions (last 50), like "step 1 healthy → moved to 5%"
  3. **`latest`**: the judge's **newest** check, live from Redis

**Step 5 (if needed): PAUSE → `pauseRollout`**
```
POST /api/rollouts/7/pause
```
- Only works when **running**.
- **Freezes the rollout where it is.** At 5%, **5% keep the new feature** and 95% keep the old one.
- The engine **stops moving it**. This is also how you get permission to change the % by hand.
- Like the **pause button on a video**: stopped, but on the same frame.

**Step 6 (if needed): PLAY → `resumeRollout`**
```
POST /api/rollouts/7/resume
```
- Only works when **paused**.
- Becomes **running** again.
- **The step timer restarts from now**, so the judge waits the full time again and uses **fresh data**.

**Step 7 (if needed): EMERGENCY STOP → `rollbackRollout`**
```
POST /api/rollouts/7/rollback
{"reason": "customers complaining"}
```
- Only works when **running or paused**.
- The reason is optional. Default: "manual rollback by sid".
- The plan becomes **rolled_back**, and it's **finished for good** (you can't resume it; make a new plan to try again).
- **The flag is set to OFF at 0%**, so **every user goes back to the old feature** within about 0.1 seconds.
- **The decision is saved**, and **an alert is sent** (for example to Slack).
- The engine uses **the very same function** for automatic rollbacks.
- Like the **stop button**: back to the start.

**The ending:**
- ✅ Healthy → the engine reaches 100% → **completed**. Later the flag becomes stale and is cleaned from the code.
- ❌ Bad → the engine (or a person) rolls back → **rolled_back**, flag OFF.

### 3.3 Pause vs roll back
| | Pause | Roll back (emergency stop) |
|---|---|---|
| Users on the new feature | **Stay as they are** (for example 5%) | **None (0%)** |
| Can you continue? | Yes, with resume | No, make a new plan |
| When to use | "Hold on, let me check" | "It's broken, undo it now" |

### 3.4 Helper: `planID`
Reads the plan number from the address (`/rollouts/7/start` → 7). Not a valid number → **400 "bad rollout id"**.

### 3.5 Summary
| Button | Address | Works when | What it does |
|---|---|---|---|
| Create | `POST /api/rollouts` | Always | Saves a plan as **pending** |
| List | `GET /api/rollouts` | Always | Shows all plans |
| Show | `GET /api/rollouts/{id}` | Always | Plan + decisions + live check |
| Start | `POST /api/rollouts/{id}/start` | pending | Flag ON at step 1's %, the engine starts watching |
| Pause | `POST /api/rollouts/{id}/pause` | running | The engine stops, the flag stays |
| Resume | `POST /api/rollouts/{id}/resume` | paused | The engine continues, the timer restarts |
| Roll back | `POST /api/rollouts/{id}/rollback` | running or paused | Flag OFF at 0%, decision saved, alert sent |

### 3.6 How rollouts.go connects to the rest
```
Dashboard (person)
     │  create / start / pause / resume / rollback
     ▼
rollouts.go (api) ──► saves the plan in SQL
     │                changes the flag (SQL → Redis → announce)
     ▼
Redis Pub/Sub ──► stream ──► SDKs update (users see new or old)
     │
     └──► Canary Engine hears it ──► watches the health counts ──► moves up or rolls back by itself
```

---

## 4. sdk.go: The Addresses for Apps

**Who uses it:** **apps** (through the SDK), **the router**, and **phones and browsers**. Not the dashboard.

**Two differences from the admin side:**
1. **An API key is needed**, not the admin token.
2. **The shelf (dev, beta, prod) comes from the API key**, not from `?env=`. A beta key can only see beta flags.

**Everything here reads Redis, not SQL**, so thousands of apps asking all the time **never wake the database**.

| Address | Used by | What it does |
|---|---|---|
| `GET /sdk/flags` | Server SDKs, the router | **Download** the flags (the rules) |
| `POST /sdk/metrics` | Server SDKs, the router | **Send health reports** (the notes) |
| `POST /sdk/evaluate` | **Phones and browsers** | **Ask "ON or OFF for this user?"** (answers only) |

The fourth SDK address, **`GET /sdk/stream`** (live updates), is **not here**. It's in a separate app, **stream** (port 8081), because its connections stay open for hours.

### 4.1 `sdkFlags`: download the flags

**The reply:**
```json
{"version": 57, "flags": [ {...}, {...} ]}
```

**Steps:**
1. Gets the shelf **from the API key**.
2. Reads `?since=N`, which means "**I already have everything up to version N**." Missing → 0 ("send everything"). Not a number → **400**.
3. Gets all flags **from Redis** (falls back to SQL if Redis is down).
4. Picks what to send:
   - **A new app (`since = 0`):** all flags, **except deleted ones** (it never had them).
   - **An app catching up (`since = 57`):** **only flags changed after version 57**, **including deleted ones**, so the app learns "remove this flag."
5. Sends back the version and the list.

The SDK keeps them **in its own memory**, so `IsEnabled(...)` takes about 40 ns with no network call.

**Note:** it returns **all flags in the environment**, not only the ones this app uses. Flags don't have an "app" field yet. (Projects are planned: see Feature-Flag.md section 17.2.)

### 4.2 `sdkMetrics`: receive the health notes

**The story:**
1. **Users use the app.** For each request, our SDK **writes a small note in the app's memory**:
   `new-payment | NEW group | it worked | 112 ms`
2. All notes for **all flags** go into **one shared pile per program** (max 500 notes, about 50 KB).
3. **Every 2 seconds, or at 500 notes**, the SDK sends the whole pile in **one** request to `/sdk/metrics`, then empties it.
4. **Our platform (this function):**
   1. checks the key and reads the batch (broken → 400)
   2. more than **5,000** notes → **413 "too large"**
   3. **checks each note on its own**: a valid flag name, group `new` or `old`, latency ≥ 0, a proper business name. **Bad notes are dropped and good ones kept**, so one buggy note doesn't lose the whole batch.
   4. **counts the good notes** per **flag + group + 10-second box** (for example: "new-payment / NEW: 2 requests, 1 failed")
   5. **saves the counts in Redis** in one trip (each sheet kept 48 hours), and updates its own **Prometheus** counters
   6. replies **202**: `{"accepted": 98, "rejected": 2, "first_error": "..."}`
5. **Every 5 seconds, the Canary Engine reads the counts from Redis**, compares NEW vs OLD, and decides: **move up, wait, or roll back**.

**The note format:**
```json
{"events": [
  {"flag": "new-payment", "group": "new", "error": false, "latency_ms": 112},
  {"flag": "new-payment", "group": "old", "type": "business", "name": "payment", "failed": true}
]}
```

**Who reads what:**
```
App (SDK writes notes)
        │  POST /sdk/metrics
        ▼
   Platform (api counts the notes)
        │
   ┌────┴─────┐
   ▼          ▼
 Redis    Prometheus (pulls from api:8080/metrics every 5s)
   │          │
   ▼          ▼
Canary     Grafana
Engine     (charts)
(decides)
```
- The api **writes** to Redis. Prometheus **comes and collects** from the api's `/metrics`.
- The Canary Engine uses **only Redis** (exact counts). If Prometheus breaks, only the charts stop.

### 4.3 `sdkEvaluate`: "ON or OFF?" for phones and browsers

**Why it exists:** a phone or browser app runs on the **user's device**, where **anyone can read the code**. If we sent it the rules, anyone could see every flag and %. So **our platform does the hash check** and sends back **only true/false**.

**Normally the SDK does the hash** (on the company's private server). **Here, our platform does it.** It's the same formula (`IsEnabledFor`), so the user gets the same answer everywhere.

**The story (Ravi opens the shop website):**
1. The page loads and its JavaScript calls:
   ```json
   POST /sdk/evaluate
   {"user_id": "ravi123"}
   ```
2. **This function:**
   1. reads the request (broken → 400); no `user_id` → **400**
   2. gets all flags from Redis
   3. if a list was sent (`"flags": ["new-payment"]`), only uses those; otherwise all
   4. skips deleted flags
   5. **does the hash for Ravi**: his number is 23, `new-buy-button` is at 25%, and 23 < 25 → **true**
3. Replies with **only the answers**:
   ```json
   {"flags": {"new-buy-button": true, "dark-mode": false}}
   ```
4. The page saves them and uses an `if-else` (a missing flag = false):
   ```js
   if (flags["new-buy-button"] === true) { showOrangeButton(); } else { showBlueButton(); }
   ```
5. When the app is reopened or refreshed, it asks again.

**Server controllers never call it.** They already have the rules in memory and use `isEnabled` directly.

| | Server app | Phone or browser |
|---|---|---|
| Gets | The **rules** (`/sdk/flags`) | Only the **answers** (`/sdk/evaluate`) |
| Who does the hash | **The SDK**, in memory | **Our platform** |
| Updates | Instant (stream) | When the app opens or refreshes |

**Weak spot to fix later:** a phone app would use the same kind of API key as a server, and anyone could pull it out and call `/sdk/flags`. Fix: a **client key** that only works for `/sdk/evaluate`.

### 4.4 How sdk.go connects to the rest
```
1. App starts      → GET /sdk/flags    → keeps the rules in memory
2. Stays updated   → GET /sdk/stream   (stream app, 8081) → changes arrive in ~100 ms
3. Each request    → isEnabled() in memory → new or old code (no network)
4. Every 2 seconds → POST /sdk/metrics → counts in Redis → Canary Engine decides
5. Phones/browsers → POST /sdk/evaluate → true/false answers
```

---

## 5. The Whole api in One Picture

```
                 ┌────────────── api (8080) ──────────────┐
Dashboard ──────►│ /api/flags     (flags.go)              │──► SQL (main copy + history)
 (admin token)   │ /api/rollouts  (rollouts.go)           │──► Redis (fast copy + announce)
                 │ /api/keys      (flags.go)              │          │
                 │                                        │          ├──► stream → SDKs (live)
Apps / router ──►│ /sdk/flags     (sdk.go)  ◄── Redis     │          └──► Canary Engine
 (API key)       │ /sdk/metrics   (sdk.go)  ──► Redis     │                (reads counts, decides)
                 │                          ──► Prometheus│
Phones/browsers ►│ /sdk/evaluate  (sdk.go)  ◄── Redis     │
                 │                                        │
Prometheus ─────►│ /metrics       (main.go)               │
Docker/K8s ─────►│ /healthz       (main.go)               │
                 └────────────────────────────────────────┘
```
