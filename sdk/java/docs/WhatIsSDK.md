# The Java SDK

## 1. What is this SDK?

The SDK is a **small Java library that lives inside your app** (for example, our Spring Boot demo-app).
It is the app's link to our feature flag platform.

Think of it as a **helper sitting inside the app** that:

1. keeps a **notebook of all flags** in the app's memory,
2. **listens** for flag changes from the platform,
3. answers **"new or old?"** instantly, for every user,
4. quietly **reports** how the new code is doing (errors, speed, payments).

The app never talks to the platform directly. It only talks to the SDK.

---

## 2. Architecture

```
┌──────────────────────────── Your app (e.g. demo-app) ────────────────────────────┐
│                                                                                   │
│   Controller ──► FlagClient  (the front door)                                     │
│                     │                                                             │
│        ┌────────────┼────────────────────────────┐                                │
│        ▼            ▼                            ▼                                │
│    FlagStore     StreamListener               Reporter                            │
│  (notebook in    (the ear, own thread)       (the postman, own thread)            │
│   memory)           │                            │                                │
│      │              │                            │  Event = one health note       │
│      ▼              │                            │                                │
│    Flag ──► Bucket  │                            │                                │
│  (one flag) (the    │                            │                                │
│             dice)   │                            │                                │
│                     └──────────► PlatformHttp ◄──┘  (the phone line)              │
└──────────────────────────────────────┼────────────────────────────────────────────┘
                                       │
          ┌────────────────────────────┼──────────────────────────────┐
          │ GET /sdk/flags             │ GET /sdk/stream               │ POST /sdk/metrics
          │ (download all flags)       │ (live line, SSE)              │ (health notes)
          ▼                            ▼                               ▼
     ┌─────────┐                 ┌──────────────┐                 ┌─────────┐
     │   api   │                 │ stream server│                 │   api   │
     │  :8080  │                 │    :8081     │                 │  :8080  │
     └────┬────┘                 └──────▲───────┘                 └────┬────┘
          │                             │ Redis Pub/Sub                │ counts
          ▼                             │                              ▼
     ┌─────────┐   writes         ┌─────┴─────┐     reads counts  ┌─────────┐
     │Azure SQL│◄──────────────── │  Canary   │ ◄──────────────── │  Redis  │
     │ (main)  │                  │  engine   │ ──────────────►   │         │
     └─────────┘                  └───────────┘  writes change    └─────────┘
```

---

## 3. How it works (the flow, step by step)

1. **App starts.** `FlagClient` is created once (as a Spring bean).
   It downloads all flags with `GET /sdk/flags` and puts them in `FlagStore` (memory).
2. **Live line opens.** `StreamListener` opens `GET /sdk/stream` to the stream server and keeps it open.
3. **A user comes in.** For example, Ravi calls `/d/checkout`.
   The controller asks the SDK: "new or old for Ravi?"
4. **SDK answers from memory.** `FlagStore` finds the flag, and `Bucket` turns `flag + "ravi123"` into a number 0–99.
   Number below the percentage → **new**, else → **old**. No network call, about **50 ns**.
5. **Code runs and is noted.** With `execute()`, the SDK times the code and notes any error.
   That note (an `Event`) goes into the `Reporter`'s queue.
6. **Notes are sent.** Every 2 seconds, `Reporter` sends all waiting notes to `POST /sdk/metrics`.
   The platform counts them in Redis (and Prometheus, for dashboards).
7. **Canary judges.** The canary engine reads the counts from Redis.
   New is healthy → go up (5% → 25% ...). New is worse → roll back. It writes the change to SQL and Redis.
8. **Change is pushed.** Redis Pub/Sub tells the stream server, and the stream server pushes the change down every SDK's live line.
9. **SDK updates.** `StreamListener` gets the change and updates `FlagStore`.
   From the very next request, users get the new percentage. No app restart.

Steps 3 → 9 repeat until the rollout reaches 100% or is rolled back.

**If something breaks:**

- **Live line drops:** `StreamListener` reconnects (1 s, 2 s, 4 s ... up to 30 s) and says "I have version N", so it gets only what it missed. Meanwhile, it asks `GET /sdk/flags` every 30 s as a backup.
- **Platform is down:** the app keeps working with the flags it already has in memory. If it starts while the platform is down, every flag is OFF (old code), which is safe.

---

## 4. What each Java file does

All in `src/main/java/io/github/siddhant71/featureflag/`.

| File | Easy name | What it does |
|---|---|---|
| `FlagClient.java` | **the front door** | The only class the app uses. Starts everything. Gives `isEnabled`, `execute`, `recordBusiness`, `close`. |
| `FlagStore.java` | **the notebook** | Keeps all flags in memory in a `ConcurrentHashMap<String, Flag>`. Takes a change only if its version is newer. |
| `Flag.java` | **one flag** | Holds one flag: `key`, `environment`, `enabled`, `percentage`, `version`, `deleted`. Answers "is it on for this user?" |
| `Bucket.java` | **the dice** | Turns `flag + user` into a number 0–99. Same user → same number, always. Same math as Go. |
| `StreamListener.java` | **the ear** | Keeps the live line to the stream server open on its own thread, applies changes, reconnects when needed. |
| `PlatformHttp.java` | **the phone line** | Makes the 3 calls to the platform (`/sdk/flags`, `/sdk/stream`, `/sdk/metrics`) with the API key. |
| `Event.java` | **one health note** | "flag X, user got new, took 12 ms, no error", or "payment failed". |
| `Reporter.java` | **the postman** | Collects notes in a queue and sends them in batches every 2 s. Never slows a user; drops notes if the queue is full. |

### A bit more on each

**`FlagClient`**
- Built with `FlagClient.builder().apiUrl(...).streamUrl(...).apiKey(...).build()`.
- `isEnabled(flag, user)`: just answers true/false (used by features A, B, C in demo-app).
- `execute(flag, user, newCode, oldCode)`: picks, runs, times and reports (used by feature D).
- `recordBusiness(flag, user, "payment", failed)`: reports a business result.
- `close()`: sends the last notes and stops the threads.

**`FlagStore`**
- Lives in the app's RAM, inside the one `FlagClient` object. Nothing is saved to disk.
- Also remembers the newest version seen (`AtomicLong`), used when reconnecting.

**`Flag`**
- Example:
  ```json
  {"key":"feature-d-2026-11-01","environment":"dev","enabled":true,"percentage":25,"version":42,"deleted":false}
  ```
- `enabled = false` or `deleted = true` → everyone gets old.

**`Bucket`**
- FNV-1a hash of `"flagKey:userId"`, then `% 100`. Full explanation with a worked example: [HashingAlgorithm.md](HashingAlgorithm.md).
- The Go platform, the router and `/sdk/evaluate` use the exact same math, so everyone agrees on who gets new.

**`StreamListener`**
- Reads the live line: a `flag` message → update `FlagStore`; `ready` → "I'm caught up"; `: ping` every 15 s → "line is alive".
- No message for 45 s → treats the line as dead and reconnects.

**`PlatformHttp`**
- Uses Java's built-in `HttpClient`. Adds `Authorization: Bearer <api key>`.
- Wrong key → a clear "401" message.

**`Event`**
- Request note: flag, group (`new`/`old`), error, latency in ms.
- Business note: flag, group, type `business`, name (e.g. `payment`), failed.

**`Reporter`**
- Queue holds up to 10,000 notes. Sends every 2 s, or early once 500 are waiting.
- On shutdown, sends whatever is left.

---

## 5. How the app uses it

```java
// 1. One client for the whole app (Spring bean)
@Bean(destroyMethod = "close")
FlagClient flagClient() {
    return FlagClient.builder()
            .apiUrl("http://localhost:8080")
            .streamUrl("http://localhost:8081")
            .apiKey(System.getenv("FF_API_KEY"))
            .build();
}

// 2a. Simple if-else (features A, B, C)
if (ff.isEnabled("feature-a-2026-11-01", userId)) newVersion(); else oldVersion();

// 2b. Let the SDK pick, time and report (feature D), so the canary can judge it
Receipt r = ff.execute("feature-d-2026-11-01", userId,
        () -> service.newCheckout(amount),
        () -> service.oldCheckout(amount));
ff.recordBusiness("feature-d-2026-11-01", userId, "checkout", false);
```

---

## 6. Tests

In `src/test/java/io/github/siddhant71/featureflag/`:

| Test | What it checks |
|---|---|
| `BucketTest` | Hash gives exactly the same numbers as Go, spreads users evenly, and is fast (about 50 ns). |
| `FakePlatform` | A pretend platform used by the tests. |
| `FlagClientTest` | Download, live change, delete, reconnect + catch-up, platform down at start, wrong key, health notes. |
| `LivePlatformTest` | Runs against the real platform (only when `FF_LIVE_*` env vars are set). |

Run them with:

```bash
./mvnw test        # Windows: mvnw.cmd test
```
