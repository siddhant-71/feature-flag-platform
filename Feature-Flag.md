# Feature Flag & Progressive Delivery Platform

> A **safe release system**. A new feature or a new build goes out to 1% of users, then 5%, 25%, 50% and 100%, and the platform **moves through these steps by itself**. At every step it checks the health of new users against old users (errors, speed, failed business actions) using statistics. If anything looks bad, it **rolls everyone back within seconds**, with no human needed.

**Main focus:** **Automated Canary Rollouts + Smart Auto-Rollback.** The feature flag switch is the base this is built on.

---

## Table of Contents

1. [The Problem](#1-the-problem)
2. [The Solution](#2-the-solution)
3. [Key Ideas (Simple Words)](#3-key-ideas-simple-words)
4. [How It Works: The Full Flow](#4-how-it-works-the-full-flow)
5. [Main Parts of the Platform](#5-main-parts-of-the-platform)
6. [System Architecture Diagram](#6-system-architecture-diagram)
7. [Detailed Flows](#7-detailed-flows)
8. [Database Design](#8-database-design)
9. [API Endpoints](#9-api-endpoints)
10. [The SDK](#10-the-sdk)
11. [Special Features (What Makes It Stand Out)](#11-special-features-what-makes-it-stand-out)
12. [Handling Failures](#12-handling-failures)
13. [Tech Stack](#13-tech-stack)
14. [Why Go? (Go vs C# vs Java)](#14-why-go-go-vs-c-vs-java)
15. [Performance Targets](#15-performance-targets)
16. [Project Folder Structure](#16-project-folder-structure)
17. [Build Plan](#17-build-plan)
18. [What You Will Learn](#18-what-you-will-learn)
19. [Resume Points](#19-resume-points)

---

## 1. The Problem

Imagine a big food app like Swiggy, used by millions of people.

1. The team builds a **new payment page**.
2. They release it to **everyone at once**.
3. It has a small bug, and **payments start failing**.
4. Fixing it means: find the bug → change code → test → redeploy.
5. That takes **30–60 minutes**.
6. Meanwhile the company **loses money** and customers get angry.

**The question:** can we turn the new page OFF **instantly**, without touching the code?

---

## 2. The Solution

Put every new feature behind a **switch** (a feature flag).

| Without this platform | With this platform |
|---|---|
| Release to 100% of users at once | Release to 5% first, then grow slowly |
| A bug hits everyone | A bug hits only a few users |
| Fixing takes 30–60 minutes (redeploy) | Turning off takes seconds (flip the switch) |
| A human must notice the problem | The platform notices and turns it off **by itself** |
| A human must slowly increase 5% → 25% → 100% | The platform **moves through the steps by itself** while health is good |
| "Errors look high?" is a guess | Health is judged with **statistics** on errors, speed and failed payments |
| Old code piles up forever | The platform reminds you, or cleans up for you |

---

## 3. Key Ideas (Simple Words)

| Idea | Simple meaning | Real-life example |
|---|---|---|
| **Feature flag** | An ON/OFF switch for a feature | Light switch on the wall |
| **Dashboard** | Website where developers flip switches | Switchboard |
| **Gradual rollout** | Turn on for 5% → 25% → 50% → 100% | Tasting food before serving all guests |
| **SDK** | Small library you build, installed inside other apps | A Google Maps library inside an app |
| **Hashing** | A formula that turns a user ID into a fixed number from 0–99 | A fixed seat number |
| **In-memory copy** | Each app keeps the switches in its own memory | Phone numbers saved in your phone |
| **SSE (Server-Sent Events)** | A connection that stays open so the server can push updates | A phone call that never hangs up |
| **Redis Pub/Sub** | A group chat between our own servers | A school speaker announcement |
| **Canary release** | Give the new version to a small group first and watch it closely | Miners carried a canary bird to detect danger early |
| **Rollout plan** | The list of steps (1% → 5% → 25% → 50% → 100%) and how long to wait at each | A staircase with a check at every step |
| **Health check (canary analysis)** | Compare new users vs old users on errors, speed and failed actions | A doctor comparing a patient's reports with normal values |
| **Auto-rollback** | The platform turns a switch OFF by itself when the new version is unhealthy | A smoke detector that turns on sprinklers |
| **Audit log** | A record of who changed what, and when | CCTV recording |
| **Stale flag** | A switch at 100% for a long time that should be removed | Old furniture nobody uses |

---

## 4. How It Works: The Full Flow

1. **The developer writes the new code** next to the old code, with an `if-else`:
   ```go
   if flags.IsEnabled("upi-autopay", userID) {
       payWithUpiAutopay()   // new code
   } else {
       payNormally()         // old code
   }
   ```
2. **The developer creates a switch** in the dashboard: `upi-autopay` → ON for **5%**.
3. **The dashboard calls the backend** with an HTTP request.
4. **The backend saves it** in the database (switch row updated, version +1, new audit row).
5. **The backend publishes** the change to Redis Pub/Sub.
6. **All stream servers hear it** and push it down their open SSE connections.
7. **Every SDK receives it** and updates its in-memory copy, within milliseconds.
8. **A user opens the app.** The app calls `IsEnabled("upi-autopay", "rahul123")`.
9. **The SDK calculates** `hash("upi-autopay" + "rahul123") % 100`, which gives **3**.
10. **3 < 5**, so it returns **YES** and Rahul sees the new code. This takes under 1 microsecond.
11. **Apps send health reports** to the platform: errors, response time and business results (e.g. payment failed or succeeded).
12. **The Canary Engine checks health** at every step, comparing new users with old users using statistics.
13. **If healthy,** the platform **moves to the next step by itself**: 5% → 25% → 50% → 100%.
14. **If unhealthy at any step,** the platform **rolls everyone back automatically** within seconds and alerts the team.
15. **After 100% for 14 days,** the Stale Flag Cleaner reminds the developer to remove the old code (or opens a cleanup pull request).

---

## 5. Main Parts of the Platform

| # | Part | What it does | Where it runs |
|---|---|---|---|
| 1 | **Dashboard** | Website to create, change and watch switches | Browser |
| 2 | **Backend API** | The brain: saves and reads switches, handles requests | Our cloud server |
| 3 | **Database** | Stores switches, rules, versions and the audit log (main copy) | Hosted SQL Server |
| 4 | **Redis** | Fast copy of switches + group chat (Pub/Sub) between our servers | Hosted Redis |
| 5 | **Stream Servers** | Keep open SSE connections with every SDK and push changes | Our cloud server |
| 6 | **SDK** | Library inside customer apps; keeps switches in memory; answers `IsEnabled()` | Inside the customer's app |
| 7 | **Metrics Collector** | Receives errors, response times and business results from apps | Our cloud server |
| 8 | **Canary Engine** ⭐ | Runs rollout plans step by step, checks health with statistics, moves forward or rolls back | Our cloud server |
| 9 | **Traffic Router** | Splits users between the old build and the new build (for big changes) | In front of the customer's service |
| 10 | **Stale Flag Cleaner** | Finds old switches and opens cleanup pull requests | Runs in CI / on a schedule |
| 11 | **Audit Log** | Records every change | Inside the database |
| 12 | **Demo App** | A fake shop app to show the platform working | Our cloud server |

---

## 6. System Architecture Diagram

### 6.1 Full System

```
┌──────────────────────────────────────────────────────────────────────────────┐
│                               DEVELOPER                                      │
└───────────────────────────────────┬──────────────────────────────────────────┘
                                    │ flips switches
                                    ▼
┌──────────────────────────────────────────────────────────────────────────────┐
│                       DASHBOARD  (React + TypeScript)                        │
└───────────────────────────────────┬──────────────────────────────────────────┘
                                    │ HTTP (REST)
                                    ▼
╔══════════════════════════════════════════════════════════════════════════════╗
║                          OUR PLATFORM  (Go)                                  ║
║                                                                              ║
║   ┌────────────────────┐        ┌─────────────────────────────────┐          ║
║   │    Backend API     │───────►│   SQL Server (main copy)        │          ║
║   │  (flags, audit,    │        │   • flags  • audit_log          │          ║
║   │   auth, rules)     │        │   • rollouts • metrics_rules    │          ║
║   └─────────┬──────────┘        └─────────────────────────────────┘          ║
║             │ publish change                                                 ║
║             ▼                                                                ║
║   ┌──────────────────────────────────────────┐                               ║
║   │       Redis  (fast copy + Pub/Sub)       │                               ║
║   └─────┬──────────────┬──────────────┬──────┘                               ║
║         │              │              │   every stream server hears it       ║
║         ▼              ▼              ▼                                      ║
║   ┌──────────┐   ┌──────────┐   ┌──────────┐                                 ║
║   │ Stream   │   │ Stream   │   │ Stream   │                                 ║
║   │ Server 1 │   │ Server 2 │   │ Server 3 │                                 ║
║   └────┬─────┘   └────┬─────┘   └────┬─────┘                                 ║
║        │              │              │                                       ║
║   ┌────┴──────────────┴──────────────┴─────┐   ┌──────────────────────────┐  ║
║   │        ⭐ CANARY ENGINE ⭐              │◄──│   Metrics Collector      │  ║
║   │ step up if healthy / roll back if not  │   │  (+ Prometheus storage)  │  ║
║   └────────────────────────────────────────┘   └────────────▲─────────────┘  ║
╚════════╪══════════════╪══════════════╪═══════════════════════╪═══════════════╝
         │ SSE push     │ SSE push     │ SSE push              │ error reports
         ▼              ▼              ▼                       │ (OpenTelemetry)
┌──────────────────────────────────────────────────────────────┴───────────────┐
│                       CUSTOMER APP SERVERS                                   │
│                                                                              │
│   ┌──────────────────┐   ┌──────────────────┐   ┌──────────────────┐         │
│   │  App Server 1    │   │  App Server 2    │   │  App Server 3    │         │
│   │ ┌──────────────┐ │   │ ┌──────────────┐ │   │ ┌──────────────┐ │         │
│   │ │   Our SDK    │ │   │ │   Our SDK    │ │   │ │   Our SDK    │ │         │
│   │ │ switches in  │ │   │ │ switches in  │ │   │ │ switches in  │ │         │
│   │ │   memory     │ │   │ │   memory     │ │   │ │   memory     │ │         │
│   │ └──────────────┘ │   │ └──────────────┘ │   │ └──────────────┘ │         │
│   └────────▲─────────┘   └────────▲─────────┘   └────────▲─────────┘         │
└────────────┼──────────────────────┼──────────────────────┼───────────────────┘
             │                      │                      │
             └──────────────────────┼──────────────────────┘
                                    │ IsEnabled("upi-autopay", userID)
                                    │ → YES / NO in < 1 µs
                              ┌─────┴─────┐
                              │   USERS   │
                              └───────────┘
```

### 6.2 Layers

```
┌─────────────────────────────────────────────────────────┐
│  LAYER 1: CONTROL      Dashboard → Backend API          │  ← humans change switches
├─────────────────────────────────────────────────────────┤
│  LAYER 2: STORAGE      SQL Server (main) + Redis (fast) │  ← switches are saved
├─────────────────────────────────────────────────────────┤
│  LAYER 3: DELIVERY     Redis Pub/Sub → Stream Servers   │  ← changes are pushed
├─────────────────────────────────────────────────────────┤
│  LAYER 4: EVALUATION   SDK inside customer apps         │  ← YES/NO answered locally
├─────────────────────────────────────────────────────────┤
│  LAYER 5: SAFETY ⭐    Metrics → Canary Engine          │  ← steps up or rolls back
├─────────────────────────────────────────────────────────┤
│  LAYER 6: HYGIENE      Stale Flag Cleaner + Audit Log   │  ← old code cleaned up
└─────────────────────────────────────────────────────────┘
```

---

## 7. Detailed Flows

### 7.1 Flow A: Developer changes a switch

```
Developer        Dashboard        Backend API       SQL Server       Redis        Stream Servers       SDKs
    │                │                 │                 │              │                │               │
    │ set 25%        │                 │                 │              │                │               │
    │───────────────►│                 │                 │              │                │               │
    │                │ PUT /api/flags  │                 │              │                │               │
    │                │────────────────►│                 │              │                │               │
    │                │                 │ update row,     │              │                │               │
    │                │                 │ version+1,      │              │                │               │
    │                │                 │ add audit row   │              │                │               │
    │                │                 │────────────────►│              │                │               │
    │                │                 │ publish change  │              │                │               │
    │                │                 │───────────────────────────────►│                │               │
    │                │                 │                 │              │ broadcast      │               │
    │                │                 │                 │              │───────────────►│               │
    │                │                 │                 │              │                │ SSE push      │
    │                │                 │                 │              │                │──────────────►│
    │                │       200 OK    │                 │              │                │   update      │
    │                │◄────────────────│                 │              │                │   memory      │
    │   shows 25%    │                 │                 │              │                │               │
    │◄───────────────│                 │                 │              │                │               │
```

**Steps:**
1. Developer sets `upi-autopay` to 25%.
2. Dashboard sends `PUT /api/flags/upi-autopay`.
3. Backend saves 3 things in **one transaction**: the switch row, version +1, a new audit row.
4. Backend publishes the change to Redis.
5. All stream servers hear it.
6. Each one pushes it to its connected SDKs over SSE.
7. Each SDK updates its memory copy.
8. Backend replies **OK**, and the dashboard shows 25%.

### 7.2 Flow B: App checks a switch

```
User ──► App Server ──► SDK.IsEnabled("upi-autopay", "rahul123")
                              │
                              ├─ 1. Find switch in memory        (~30 ns)
                              ├─ 2. Switch OFF?  → return NO
                              ├─ 3. hash("upi-autopay"+"rahul123") % 100 = 3   (~80 ns)
                              ├─ 4. 3 < 25?  → YES
                              ▼
                       Show NEW code       (total < 1 µs, no network call)
```

**Key points:**
- There's **no network call**: everything happens in the app's memory.
- **Nothing is stored per user.** The hash is calculated, used and thrown away.
- **Same input + same formula = same number**, so the same user always sees the same version.
- **Raising the percentage never kicks anyone out**: at 5%, users 0–4 are in; at 25%, users 0–24 are in.

### 7.3 Flow C: SDK starts up

1. The app starts and the SDK is created with an API key.
2. The SDK calls `GET /sdk/flags` and downloads **all switches**.
3. It stores them in memory.
4. It opens an SSE connection: `GET /sdk/stream`.
5. It's now ready, and `IsEnabled()` works.

### 7.4 Flow D: Automated Canary Rollout + Smart Auto-Rollback ⭐ (main focus)

#### The rollout plan (a staircase)

The developer defines a plan once:

| Step | % of users | Wait at least | Need at least |
|---|---|---|---|
| 1 | 1% | 5 min | 500 requests |
| 2 | 5% | 10 min | 2,000 requests |
| 3 | 25% | 15 min | 10,000 requests |
| 4 | 50% | 15 min | 20,000 requests |
| 5 | 100% | done | — |

#### The loop

```
                 ┌────────────────────────────────────┐
                 │  Start step (e.g. 5%)              │
                 └─────────────────┬──────────────────┘
                                   ▼
                 ┌────────────────────────────────────┐
                 │  Collect health data               │
                 │  new users  vs  old users          │
                 └─────────────────┬──────────────────┘
                                   ▼
                 ┌────────────────────────────────────┐
                 │  Enough time AND enough requests?  │──── no ──► keep collecting
                 └─────────────────┬──────────────────┘
                                   │ yes
                                   ▼
                 ┌────────────────────────────────────┐
                 │  Canary analysis (statistics)      │
                 │  • error rate                      │
                 │  • response time (p95, p99)        │
                 │  • business metric (payment fails) │
                 └───────┬─────────────────┬──────────┘
                         │                 │
                     HEALTHY           UNHEALTHY
                         │                 │
                         ▼                 ▼
               ┌──────────────────┐  ┌──────────────────────────┐
               │ Next step        │  │ ROLL BACK to 0%          │
               │ (5% → 25%)       │  │ + alert team             │
               │ + audit row      │  │ + audit row with reason  │
               └──────────────────┘  │ + save health report     │
                                     └──────────────────────────┘
```

**Note:** the engine also checks for **hard limits** every few seconds, even before the step's wait time is over. If the error rate suddenly crosses a hard limit (e.g. 20%), it rolls back **immediately** without waiting.

#### What "healthy" means: 3 health signals

| Signal | What we compare | Example of unhealthy |
|---|---|---|
| **Errors** | % of failed requests: new vs old | New 4.1%, old 1.0% |
| **Speed** | p95 / p99 response time (the time within which 95% / 99% of requests finish) | New p99 = 900 ms, old p99 = 300 ms |
| **Business result** | A custom metric the developer chooses, e.g. "payment failed" | New 3% failed, old 0.5% failed |

#### Why statistics (and not a simple "errors > 2%" rule)

1. **Small samples lie.** 1 error out of 3 users is "33% errors", but that's just bad luck.
2. So the engine only decides when it has **enough data** (minimum requests per step).
3. It uses a **statistical test** (a two-proportion z-test for error rates, and a comparison of p95/p99 for speed) to check whether the new group is **really** worse, not just unlucky.
4. Each signal gets a verdict: **Pass / Fail / Not enough data**.
5. The step passes only if **all signals pass**. Any **fail** means rollback.

#### Steps
1. The SDK tags every report with **which group** the user was in (new or old) and the switch name.
2. The Metrics Collector stores counts and timings per switch, per group.
3. The Canary Engine runs the plan: start a step, wait, collect data.
4. When enough data exists, it runs the analysis on all 3 signals.
5. **Healthy:** it moves to the next step automatically (Flow A updates the percentage).
6. **Unhealthy:** it sets the switch to 0% (Flow A), alerts the team and saves a **health report** explaining why.
7. Every step and decision is written to the audit log.

#### Works for both kinds of release

| Release type | What the canary engine changes |
|---|---|
| **In-code flag** (small change) | The switch percentage inside the SDK |
| **Build canary** (big change, Flow E) | The traffic split in the router (old build vs new build) |

### 7.5 Flow E: Traffic switching (big changes)

For big rewrites, we don't put old and new code in the same app. Instead, **two builds run side by side**:

```
                 User request
                      │
                      ▼
            ┌───────────────────┐   asks: "where does this user go?"
            │  Traffic Router   │ ───────────────────────────────► Our Platform
            │      (Go)         │ ◄─────────────────────────────── "5% → new"
            └────┬─────────┬────┘
             95% │         │ 5%
                 ▼         ▼
          payment:1.4   payment:1.5
          (old build)   (new build)
```

1. The code always has **one** `PaymentService`, with no old/new classes.
2. The new build is deployed as a separate Docker image.
3. The router hashes the user ID and sends 1% to the new build.
4. The **Canary Engine** runs the same rollout plan (Flow D): 1% → 5% → 25% → 50% → 100%.
5. If health is bad at any step, the router sends everyone back to the old build.
6. At 100%, the old build is shut down. **There's no code cleanup at all.**

---

## 8. Database Design

### 8.1 Tables

**`flags`**: one row per switch (updated in place, never duplicated)

| Column | Type | Meaning |
|---|---|---|
| `id` | int | Unique ID |
| `key` | string | Switch name, e.g. `upi-autopay` |
| `description` | string | What this switch is for |
| `enabled` | bool | Master ON/OFF |
| `percentage` | int (0–100) | How many users get the new version |
| `version` | int | Goes up by 1 on every change |
| `environment` | string | `dev` / `staging` / `prod` |
| `auto_rollback` | bool | Should the platform watch errors for this switch? |
| `created_at` | datetime | When it was created |
| `updated_at` | datetime | Last change |
| `full_rollout_at` | datetime | When it reached 100% (used to detect stale switches) |

**`audit_log`**: one new row per change (grows over time)

| Column | Type | Meaning |
|---|---|---|
| `id` | int | Unique ID |
| `flag_key` | string | Which switch |
| `old_value` | JSON | Value before |
| `new_value` | JSON | Value after |
| `changed_by` | string | Who changed it (user or `auto-rollback`) |
| `reason` | string | Why, e.g. "error rate 10% > 2%" |
| `changed_at` | datetime | When |

**`rollout_plans`**: the staircase for each switch

| Column | Type | Meaning |
|---|---|---|
| `id` | int | Unique ID |
| `flag_key` | string | Which switch |
| `target_type` | string | `flag` (in-code) or `build` (router) |
| `status` | string | `pending` / `running` / `paused` / `completed` / `rolled_back` |
| `current_step` | int | Which step we're on |
| `started_at` | datetime | When the rollout started |

**`rollout_steps`**: one row per step in a plan

| Column | Type | Meaning |
|---|---|---|
| `plan_id` | int | Which plan |
| `step_no` | int | 1, 2, 3… |
| `percentage` | int | e.g. 5 |
| `min_wait_seconds` | int | Wait at least this long |
| `min_requests` | int | Need at least this much data |

**`health_checks`**: the signals to watch, and their limits

| Column | Type | Meaning |
|---|---|---|
| `plan_id` | int | Which plan |
| `metric` | string | `error_rate` / `latency_p99` / custom name like `payment_failed` |
| `max_increase` | decimal | How much worse than the old group is allowed (e.g. +0.5%) |
| `hard_limit` | decimal | Instant rollback if crossed (e.g. 20% errors) |

**`canary_decisions`**: every verdict the engine makes (the health report)

| Column | Type | Meaning |
|---|---|---|
| `plan_id` | int | Which plan |
| `step_no` | int | Which step |
| `verdict` | string | `promote` / `rollback` / `wait` |
| `details` | JSON | Numbers for each signal: new vs old, p-value, pass/fail |
| `decided_at` | datetime | When |

**`api_keys`**: which app is allowed to connect

| Column | Type | Meaning |
|---|---|---|
| `key_hash` | string | Hashed API key (never store the raw key) |
| `app_name` | string | Which customer app |
| `environment` | string | `dev` / `prod` |

### 8.2 Example

```
flags (1 row per switch):
| key         | enabled | percentage | version |
| upi-autopay | true    | 25         | 43      |   ◄── updated in place

audit_log (grows):
| flag_key    | old | new | changed_by    | changed_at |
| upi-autopay | 0%  | 5%  | Sid           | 10:00      |
| upi-autopay | 5%  | 25% | Sid           | 10:30      |
| upi-autopay | 25% | 0%  | auto-rollback | 10:42      |   ◄── platform turned it off
```

---

## 9. API Endpoints

### 9.1 Dashboard → Backend (REST, HTTP)

| Action | Method | Endpoint |
|---|---|---|
| List all switches | `GET` | `/api/flags` |
| Get one switch | `GET` | `/api/flags/{key}` |
| Create a switch | `POST` | `/api/flags` |
| Change a switch | `PUT` | `/api/flags/{key}` |
| Delete a switch | `DELETE` | `/api/flags/{key}` |
| See change history | `GET` | `/api/flags/{key}/audit` |
| Create a rollout plan | `POST` | `/api/rollouts` |
| Start / pause / resume a rollout | `POST` | `/api/rollouts/{id}/start` · `/pause` · `/resume` |
| Manual rollback | `POST` | `/api/rollouts/{id}/rollback` |
| See rollout status + health reports | `GET` | `/api/rollouts/{id}` |
| List stale switches | `GET` | `/api/flags/stale` |

### 9.2 SDK → Platform

| Action | Method | Endpoint |
|---|---|---|
| Download all switches at startup | `GET` | `/sdk/flags` |
| Open live update connection (SSE) | `GET` | `/sdk/stream` |
| Catch up after reconnect | `GET` | `/sdk/flags?since={version}` |
| Send error/success reports | `POST` | `/sdk/metrics` |
| Evaluate for a single user (mobile/browser apps) | `POST` | `/sdk/evaluate` |

---

## 10. The SDK

### 10.1 What it is
A small Go library that **we write** and other apps **install**. It hides all the hard work (memory, hashing, live updates, error reports) behind one simple function.

### 10.2 How a developer uses it

```bash
go get github.com/<you>/featureflags-sdk
```

```go
flags := featureflags.New("API_KEY_FROM_DASHBOARD")

if flags.IsEnabled("upi-autopay", userID) {
    // new code
} else {
    // old code
}
```

### 10.3 What's inside `IsEnabled()`

```go
func (c *Client) IsEnabled(flagKey, userID string) bool {
    flag, ok := c.flags.Load(flagKey)   // 1. find in memory
    if !ok || !flag.Enabled {           // 2. missing or OFF → NO
        return false
    }
    n := hash(flagKey + userID) % 100   // 3. user's number (0–99)
    return n < flag.Percentage          // 4. inside the percentage?
}
```

### 10.4 Where the SDK lives

```
Our laptop / GitHub ──publish──► Go module registry ──install──► Customer's app
   (we write it)                 (online store)                  (it runs here, in memory)
```

1. **Build time:** it's downloaded while building the customer's Docker image and packed inside.
2. **Run time:** it runs inside the customer's app, using that server's memory.

### 10.5 Cost to the customer's app

| What | Cost |
|---|---|
| Memory | ~2–10 MB total (doesn't grow with users) |
| Time per `IsEnabled()` | < 1 microsecond |
| Startup | ~0.1 seconds once |
| Per-user storage | **None**: the hash is calculated each time, never stored |

### 10.6 Mobile / browser apps
Phones and browsers can be inspected, so we **don't** send them all the rules. They call `/sdk/evaluate`, the platform calculates the answers, and they get back only `{ "upi-autopay": true }`.

---

## 11. Special Features (What Makes It Stand Out)

Many feature flag tools exist (LaunchDarkly, Flagsmith, ConfigCat, Unleash). Ours stands out by combining these:

| # | Feature | What it does | Why it matters |
|---|---|---|---|
| 1 | ⭐ **Automated Canary Rollouts** | Moves 1% → 5% → 25% → 50% → 100% by itself while health is good | Nobody has to babysit a release (Netflix built Kayenta for this) |
| 2 | ⭐ **Smart Auto-Rollback** | Compares new vs old users on errors, speed and business metrics using statistics; rolls back in seconds | Catches real problems and ignores bad luck from small samples |
| 2b | **Stale Flag Cleaner** | Finds switches at 100% for 14+ days, reads the code with `go/ast`, removes the dead branch, opens a pull request | Solves "flag debt" (Uber built Piranha for this) |
| 3 | **Traffic Switching** | Splits users between old and new **builds** for big rewrites | No old/new classes in code, so no naming confusion |
| 4 | **In-code + traffic flags in one platform** | Small changes use `if-else`; big changes use the router | Covers every kind of release |
| 5 | **OpenFeature compatible** | The SDK follows the industry standard | Any company using OpenFeature can plug us in |
| 6 | **Proven numbers** | Benchmarks and load tests | Real numbers for the resume |

### 11.1 Code naming rules (to avoid old/new confusion)

| Size of change | What to do |
|---|---|
| **Small** (a few lines) | Put `if-else` around only those lines; no new class |
| **Medium** (a whole module) | Use an interface with two slots that take turns: `PaymentServiceBlue` / `PaymentServiceGreen` |
| **Big** (a whole service) | Use traffic switching: two builds, one class name, no old code in the repo |

Switch names and audit logs use **date-based IDs** (e.g. `payment-2026-11-01`) so history is never confusing.

---

## 12. Handling Failures

| What fails | What happens | Why nothing breaks |
|---|---|---|
| **Our whole platform is down** | SDKs keep using the **last known switches** in memory | Apps never depend on us to answer `IsEnabled()` |
| **An SSE connection drops** | The SDK reconnects and says "I have version 41"; the platform sends what's missing | Version numbers make catching up exact |
| **A Redis message is lost** | The SDK also polls every 30 seconds ("anything new?") | A backup path for updates |
| **Redis is down** | The backend still saves to the database; SDKs catch up via polling | The database is the main copy |
| **A stream server crashes** | Its SDKs reconnect to another stream server | Stream servers are all the same, so any one works |
| **The SDK starts with no connection** | It uses default values (OFF) or a local backup file | Safe defaults |
| **Too many error reports** | The SDK batches and samples reports | Protects the app and our platform |

---

## 13. Tech Stack

| Part | Tech | Why |
|---|---|---|
| **Language** | **Go** | Fast, tiny memory, great for many open connections, the language of infrastructure |
| **HTTP routing** | **Go standard library + chi** | chi is a small, popular router; little magic |
| **Database** | **SQL Server** (hosted, e.g. Azure SQL) | Reliable main copy for switches and the audit log |
| **Database driver** | **go-mssqldb** | Microsoft's official SQL Server driver for Go |
| **Fast cache + group chat** | **Redis** (Pub/Sub) | Broadcasts changes to every stream server instantly |
| **Live push to SDKs** | **SSE (Server-Sent Events)** | Simple one-way live updates, which is all we need |
| **SDK** | **Go module** (+ OpenFeature provider) | Easy `go get` install; standard-compatible |
| **Dashboard** | **React + TypeScript + Vite** | The most-used frontend stack; TypeScript catches mistakes |
| **Traffic router** | **Go `httputil.ReverseProxy`** | Built into Go; we write our own router on top |
| **Metrics from apps** | **OpenTelemetry** | Standard way for apps to send errors and metrics |
| **Metrics storage + charts** | **Prometheus + Grafana** | Stores numbers and draws live charts |
| **Stale Flag Cleaner** | **go/ast** | Go's built-in code reader: finds and removes old flags |
| **Containers** | **Docker + Docker Compose** | One command starts the whole system (while building) |
| **Orchestration** | **Kubernetes (k3s)** | Runs everything in production; restarts, scaling, rolling updates |
| **Continuous delivery** | **Argo CD** (GitOps) | Watches Git and keeps the cluster matching it; deploys on every push |
| **Unit tests** | **Go `testing`** | Built in |
| **Speed tests** | **Go benchmarks** (`go test -bench`) | Proves "< 1 µs per check" |
| **Load tests** | **k6** | Proves "100K connections" and "< 100 ms propagation" |
| **CI** | **GitHub Actions** | Runs tests, builds images, pushes them to GHCR, publishes the SDK |
| **Hosting** | **Oracle Cloud free VM** (k3s) + **Azure SQL** | Free forever compute; database stays on Azure SQL's free offer |
| **Secrets** | **Environment variables / `.env`** | DB and Redis passwords never in code |

---

## 14. Why Go? (Go vs C# vs Java)

### 14.1 Comparison

| | **Go** | **C#** | **Java** |
|---|---|---|---|
| **Backend framework** | Standard library / chi | ASP.NET Core | Spring Boot |
| **Speed** | Very fast | Very fast | Fast |
| **Memory use when running** | **~10–30 MB** | ~80–150 MB | ~200+ MB |
| **Startup time** | **~0.01–0.05 s** | ~0.5–1 s | ~2–5 s |
| **Docker image size** | **~10–20 MB** | ~100 MB | ~200 MB |
| **Memory per open connection** | **~4–8 KB** (goroutines) | ~10–20 KB | ~20+ KB |
| **Holding 100K open SSE connections** | **Excellent** (built for it) | Very good | Good |
| **Ease of learning** | **Very easy** (small language) | Easy | Medium (more boilerplate) |
| **Reading code (Stale Flag Cleaner)** | go/ast (built in) | Roslyn | JavaParser |
| **Reverse proxy (router)** | **Built in** | YARP | Spring Cloud Gateway |
| **Used by real feature flag tools** | **LaunchDarkly, Unleash, Flipt** | Some | Some |
| **Big tech appeal (Google, Uber)** | **Excellent** (Google created Go) | Good | Good |
| **Bank appeal (Barclays, JPMorgan)** | Good | Excellent | Excellent |

### 14.2 Why the Docker image sizes differ

| Language | Needs an extra runtime? | Result |
|---|---|---|
| **Go** | No: compiles into **one single file** with everything inside | Image is almost empty: ~10–20 MB |
| **C#** | Yes: needs the **.NET runtime** (~70–90 MB) | ~100 MB |
| **Java** | Yes: needs the **JVM** (~150–200 MB) | ~200 MB |

### 14.3 Final reasons for Go
1. **A feature flag platform is infrastructure**, and Go is the language of infrastructure (Docker and Kubernetes are written in Go).
2. **Goroutines** (tiny workers, ~2 KB each) let one small server hold **100,000+ open connections**.
3. **Tiny images, low memory and instant startup** give great resume numbers.
4. **Everything we need is built in**: HTTP, reverse proxy, code reader (go/ast), benchmarks.
5. **Future bonus:** Mini Docker (next on the list) is also best built in Go.

---

## 15. Performance Targets

| What we measure | Target | How we prove it |
|---|---|---|
| `IsEnabled()` time | **< 1 microsecond** | Go benchmark |
| Change reaches all SDKs | **< 100 ms** | k6 + timestamps |
| Open SSE connections per stream server | **100,000** | k6 load test |
| Memory per stream server at 100K connections | **< 1 GB** | Prometheus |
| SDK memory inside an app | **< 10 MB** | Go memory profile |
| Auto-rollback reaction time (hard limit crossed) | **< 10 seconds** | Demo with injected errors |
| Bad release caught by canary analysis | **at the 1% or 5% step** | Demo: inject +3% errors / +500 ms latency into the new version |
| False rollbacks on a healthy release | **0 in 100 test runs** | Simulation with random noise |
| Stream server Docker image | **< 20 MB** | `docker images` |

---

## 16. Project Folder Structure

```
RealTimeBid/
├── Feature-Flag.md              ← this file
├── docker-compose.yml           ← starts everything
├── .env.example                 ← sample settings (no real passwords)
│
├── platform/                    ← our backend (Go)
│   ├── cmd/
│   │   ├── api/                 ← Backend API server
│   │   ├── stream/              ← Stream (SSE) server
│   │   ├── canary/              ← ⭐ Canary Engine (rollout steps + analysis + rollback)
│   │   └── router/              ← Traffic Router
│   ├── internal/
│   │   ├── flags/               ← switch logic
│   │   ├── store/               ← SQL Server code
│   │   ├── pubsub/              ← Redis code
│   │   ├── metrics/             ← metrics collector
│   │   └── audit/               ← audit log
│   └── migrations/              ← database table scripts
│
├── sdk/
│   ├── java/                    ← ✅ Java SDK (Maven, Java 17+): FlagClient, memory copy, SSE listener,
│   │                               health reports, hash (same golden values as Go)
│   └── go/                      ← Go SDK (later; the Traffic Router will use it)
│
├── cleaner/                     ← Stale Flag Cleaner (go/ast)
│
├── dashboard/                   ← React + TypeScript
│
├── demo-app/                    ← fake shop app using the SDK
│
├── loadtest/                    ← k6 scripts
│
├── deploy/
│   ├── prometheus/              ← local Prometheus settings
│   └── k8s/                     ← Kubernetes files Argo CD deploys (Week 9)
│
└── .github/workflows/           ← CI (tests, images, tag bump)
```

---

## 17. Build Plan

| Week | Goal | Done when |
|---|---|---|
| **0** | **Setup**: Go, Git, Docker, hosted SQL Server, Redis | `docker compose up` runs an empty Go server |
| **1** | **Backend API + Database**: create/read/update/delete switches, audit log, versions | Can manage switches with Postman |
| **2** | **SDK**: in-memory switches, hashing, `IsEnabled()`, benchmarks | Benchmark shows < 1 µs |
| **3** | **Live updates**: Redis Pub/Sub, stream servers, SSE, reconnect + catch-up, polling backup | A change reaches the demo app in < 100 ms |
| **4** | ⭐ **Health data**: SDK sends errors, latency and business metrics tagged by group (new/old); Prometheus | Grafana shows new vs old side by side |
| **5** | ⭐ **Canary Engine**: rollout plans, step-by-step promotion, statistical analysis, hard limits, auto-rollback, health reports | A bad release is caught at 1–5% and rolled back; a healthy one reaches 100% alone |
| **6** | **Traffic router (build canary)**: same engine drives old/new build split | Canary works for both flags and builds |
| **7** | **Dashboard**: switches, live rollout progress, health reports, audit history | Can watch a rollout live in the browser |
| **8** | **Stale Flag Cleaner, load tests, OpenFeature, polish, demo video, README** | Resume numbers proven |
| **9** | **Go live on Kubernetes + Argo CD (GitOps)**: deploy everything to k3s on a free cloud VM with our own domain (see 17.1) | A `git push` deploys by itself; public link like `https://grafana.siddyflags.dev` on the resume |
| **Later** | **Projects (multi-tenancy)**: flags and API keys belong to a project + environment (see 17.2) | An SDK downloads and receives only its own project's flags |

### 17.1 Going Live on Kubernetes + Argo CD (Week 9)

During building (Weeks 0–8), **everything runs locally in Docker Compose**: platform, Redis, Prometheus and Grafana. In Week 9 it all moves to **Kubernetes**, deployed by **Argo CD** (GitOps: Git is the single source of truth, and the cluster copies whatever Git says).

**What runs where:**

| Part | Where |
|---|---|
| API, Stream servers, Canary Engine, Traffic Router, Dashboard, Demo App | Kubernetes **Deployments** (Stream servers: 2+ replicas; Canary Engine: 2 replicas, the Redis leader lock picks one) |
| Redis | Kubernetes **StatefulSet** (private, inside the cluster only) |
| Prometheus + Grafana | Kubernetes, via the `kube-prometheus-stack` Helm chart |
| Argo CD | Kubernetes (`argocd` namespace) |
| Database | **Stays on hosted Azure SQL** (not in the cluster) |

**The CI/CD flow:**

```
git push ──► GitHub Actions (CI) ──► run tests ──► build Docker images ──► push to GHCR
                                                                              │
                                     update image tag in deploy/k8s/ (commit) ◄┘
                                                    │
                     Argo CD (CD) sees the Git change ──► syncs the cluster ──► new version live
```

1. **CI (GitHub Actions):** on every push to `main`, run `go test`, build one image per program, push them to **GitHub Container Registry (GHCR)**, then write the new image tag into the Kubernetes files in `deploy/k8s/`.
2. **CD (Argo CD):** watches `deploy/k8s/` in GitHub. When it changes, Argo CD applies it to the cluster. If someone changes the cluster by hand, Argo CD puts it back to match Git (**self-healing**).
3. **Rollback of a bad deploy:** `git revert` the commit, and Argo CD rolls the cluster back.

**Steps:**

| Step | What we do | Notes |
|---|---|---|
| 1 | **Get a free VM** | Oracle Cloud free tier (Ampere ARM, 4 cores / 24 GB RAM, free forever) |
| 2 | **Install k3s** | A lightweight, fully compatible Kubernetes in one command; comes with Traefik (ingress) |
| 3 | **Write Kubernetes files** in `deploy/k8s/` | Deployments, Services, StatefulSet (Redis), Ingress; one folder per environment with Kustomize |
| 4 | **Install Argo CD** and point it at `deploy/k8s/` | One Argo CD `Application` per environment |
| 5 | **Secrets** | **Sealed Secrets**: encrypted secrets are safe to commit to Git; only the cluster can decrypt them |
| 6 | **GitHub Actions pipeline** | Test → build multi-arch images (ARM for Oracle) → push to GHCR → bump tag |
| 7 | **Domain + HTTPS** | e.g. `siddyflags.dev` or free DuckDNS; DNS **A records** → VM IP; **cert-manager** gets free Let's Encrypt certificates |
| 8 | **Open the links** | `https://app.<domain>` (dashboard), `https://api.<domain>`, `https://grafana.<domain>`, `https://argocd.<domain>` |

**Security rules:**
1. Make only **the dashboard, the API, the stream servers, Grafana and Argo CD** public (through the Ingress). **Prometheus and Redis stay private** (cluster-internal Services only).
2. Use **strong passwords** for Grafana and Argo CD admin.
3. Turn on Grafana's **anonymous read-only viewer**, so recruiters can look but not change anything.
4. **No plain secrets in Git, ever.** Only Sealed Secrets (encrypted) are committed.
5. Add the VM's public IP to the **Azure SQL firewall**.

**Interview angle:** Argo CD has a sister tool, **Argo Rollouts**, which does canary releases at the Kubernetes level (shifting traffic between pods). Our Canary Engine does it at the **feature flag level** (inside the code, per user) and the **build level** (Traffic Router), with statistical analysis. Being able to compare the two is a strong talking point.

### 17.2 Later Work: Projects (after the project is built)

**The problem today:** flags are grouped only by **environment**. So an SDK with a `beta` key gets **every beta flag**, even flags that belong to other services.

- **Big company:** say 1,000 services with 10 flags each. Then every SDK downloads **10,000 flags (about 2.5 MB)** at start-up, and **every flag change is pushed to every SDK** in that environment. With 3,000 SDKs, one change goes out 3,000 times, even though only one service cares about it.
- **Many companies sharing one platform:** company A could see company B's flags, which is a data leak.

**The fix: add a "project" level** (the way LaunchDarkly groups flags as Project → Environment → Flags). A project is usually one service, or a small group of services that change together, like `asset-upload` or `payments`.

1. **`projects` table** (id, key, name). Existing flags move to a `default` project in a migration.
2. **Flags belong to a project + environment.** The unique key becomes `project + environment + flag_key`.
3. **API keys belong to a project + environment**, for example `ff_asset-upload_beta_...`.
4. **`/sdk/flags`, `/sdk/evaluate` and `/sdk/metrics`** read the project from the API key and use **only that project's flags**.
5. **Redis keys include the project:** for example `ff:flags:{project}:{env}`, and the metrics keys too.
6. **The stream hub groups clients by project + environment**, so a change is pushed **only to that project's SDKs**.
7. **The dashboard** gets a project picker; the admin routes take `?project=`.
8. **Teams (optional, for people):** which team owns and can change which projects. This is for permissions, not speed.

**Done when:** an `asset-upload` SDK downloads and receives only `asset-upload` flags, and a key from one project can't read another project's flags (tested).

**Resume point:** "Scoped flags by project + environment, so SDK downloads and live pushes stay small with 10,000+ flags, and tenants are isolated."

---

## 18. What You Will Learn

| Topic | Where in this project |
|---|---|
| **REST API design** | Backend API endpoints |
| **Database design + transactions** | Flags, versions, audit log saved together |
| **Caching** | Switches in SDK memory |
| **Real-time messaging** | Redis Pub/Sub + SSE |
| **Consistent hashing** | Same user → same result |
| **Concurrency** | Goroutines holding 100K connections |
| **Fault tolerance** | Last-known values, reconnect, catch-up, polling |
| **Observability** | OpenTelemetry, Prometheus, Grafana |
| **Automation / control loops** | Canary Engine (step up or roll back) |
| **Statistics for engineering** | Canary analysis (z-test, p95/p99 comparison) |
| **Reverse proxies + traffic shaping** | Traffic router |
| **Code analysis** | Stale Flag Cleaner with go/ast |
| **Library (SDK) design** | Simple API, hidden complexity |
| **Containers + CI/CD** | Docker, Docker Compose, GitHub Actions |
| **Kubernetes + GitOps** | k3s, Argo CD, Sealed Secrets, cert-manager |
| **Performance engineering** | Benchmarks, profiling, load tests |

These are the core topics of **system design interviews** at big companies.

---

## 19. Resume Points

> **Feature Flag & Progressive Delivery Platform** (Go, Redis, SQL Server, SSE, React, Docker)
> - Built a feature flag platform with an SDK that evaluates flags **in under 1 µs** using in-memory state and consistent hashing.
> - Propagated flag changes to connected services **in under 100 ms** via Redis Pub/Sub and Server-Sent Events; one stream server held **100K live connections in under 1 GB**.
> - Built an **automated canary engine** that promotes releases 1% → 100% on its own and uses **statistical analysis** of error rate, p99 latency and business metrics to **roll back bad releases at the 1–5% stage**, with **0 false rollbacks** in 100 simulated healthy releases.
> - Built a **stale-flag cleaner** using Go's AST package that detects fully rolled-out flags and opens cleanup pull requests to remove dead code.
> - Added **traffic-level rollouts** with a Go reverse proxy to split users between old and new service builds.
> - Deployed on **Kubernetes (k3s)** with **GitOps via Argo CD**: GitHub Actions tests and builds images, and every merge to `main` rolls out automatically.

*(Numbers are targets until proven by benchmarks and load tests.)*
