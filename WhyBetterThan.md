# Why Better Than

1. [Our Traffic Router vs a plain nginx / Argo Rollouts split](#1-our-traffic-router-vs-a-plain-nginx--argo-rollouts-split)
2. [Server SDK vs `/sdk/evaluate`: who does the hash, and why](#2-server-sdk-vs-sdkevaluate-who-does-the-hash-and-why)
3. [How the Canary Engine works, and why we push changes (stream) instead of pulling](#3-how-the-canary-engine-works-and-why-we-push-changes-stream-instead-of-pulling)
4. [The stream server's two kinds of open connections, and why SDKs don't connect to Redis directly](#4-the-stream-servers-two-kinds-of-open-connections-and-why-sdks-dont-connect-to-redis-directly)

---

## 1. Our Traffic Router vs a Plain nginx / Argo Rollouts Split

nginx and Argo Rollouts can already send 5% of traffic to a new build.
Our router does that too, and adds the things below.

> Note: **Argo CD** only deploys. The 5% split comes from **Argo Rollouts** (a separate tool) or from nginx canary weights.

### 1.1 The same user always gets the same build

- **nginx:** picks old or new at random on every request. One user can see new, then old, then new.
- **Our router:** uses `hash(flagKey + ":" + userID) % 100`, so a user stays on one build.
  Raising 5% → 25% only adds users and never moves anyone back.

### 1.2 The same rules as our flags

- **nginx:** has its own split, unrelated to the flags.
- **Our router:** uses the same bucketing formula as the SDK, so flags and builds always agree on who is in the new group.

### 1.3 It reports health for both groups

- **nginx:** only writes access logs. Someone has to turn them into metrics.
- **Our router:** marks each request as `new` or `old` and sends errors and latency to `/sdk/metrics`.

### 1.4 It compares new against old with statistics

- **Argo Rollouts (default):** fixed limits, like "error rate below 5%".
- **Our Canary Engine:** checks whether new is *worse than old*, using a z-test or an exact binomial test (p < 0.001).
  This stops false rollbacks when traffic is low and still catches bad releases at step 1–2.

### 1.5 Rollback is instant

- **nginx / Argo:** a config change or a redeploy.
- **Our router:** a flag change. The router picks it up within about 2 seconds (instantly once it uses the SDK's SSE in Week 6), with no redeploy.

### 1.6 It works without Kubernetes

- **Argo Rollouts:** needs Kubernetes.
- **Our router:** a single small Go program. It runs on a laptop with Docker (`docker compose --profile router up`).

### 1.7 Honest trade-off

In a real company you would most likely use **Argo Rollouts** (or a service mesh) for the split, and plug your own health checks into it.
We build the router ourselves to understand how it works.

**Interview line:** "I built the router myself to understand traffic splitting, sticky bucketing and statistical analysis.
Here is how it compares to Argo Rollouts, and when I would choose each."

---

## 2. Server SDK vs `/sdk/evaluate`: Who Does the Hash, and Why

To decide old or new for a user, someone has to run the **hash check**:
`hash(flagKey + ":" + userID) % 100`, then compare it with the flag's %.
To do that, you need the **rules** (the flags and their %).

- **Usually, the SDK does the hash**, inside the company's server.
- **For phones and browsers, our platform does the hash** (in `/sdk/evaluate`) and sends back only `true`/`false`.

### 2.1 Why they're different

| | Server app (Spring Boot, Go) | Phone or browser app |
|---|---|---|
| **Where the code runs** | The company's **private server** | The user's **own device** |
| **Can people read the code?** | No | **Yes** (Inspect in the browser, or unpack the phone app) |
| **Safe to hold the rules?** | Yes | **No**: anyone could see every flag, every %, and secret upcoming features |
| **Who does the hash** | **The SDK**, in memory | **Our platform**, in `/sdk/evaluate` |
| **What it gets from us** | All the rules (`GET /sdk/flags`) | Only the answers (`POST /sdk/evaluate`) |
| **Speed of each check** | About 40 ns, no network call | Instant after one call when the app loads |
| **Updates** | Instant (stream, SSE) | When the app opens, returns to the screen, or every few minutes |

**Same formula everywhere:** the SDK, `/sdk/evaluate` and the Traffic Router all use the same `IsEnabledFor`.
So Ravi gets the **same answer** on the server, in the browser and at the router.

### 2.2 Flow 1: Server app (the SDK does the hash)

1. The app starts. The SDK downloads all flags (`GET /sdk/flags`) and keeps them in memory.
2. The SDK keeps a live connection (`/sdk/stream`), so any change reaches it in about 100 ms.
3. A request from Ravi reaches a controller.
4. The code asks `ff.isEnabled("new-payment", "ravi123")`.
5. **The SDK does the hash in memory:** Ravi's number is 23, the flag is at 25%, and 23 < 25, so the answer is **true**.
6. The code calls the **new** function. With `false`, it would call the old one.

```java
if (ff.isEnabled("new-payment", userId)) { newPayment(); } else { oldPayment(); }
```

### 2.3 Flow 2: Phone or browser app (our platform does the hash)

1. Ravi opens the website. The page loads, and its JavaScript starts.
2. The page calls our platform once:
   ```
   POST /sdk/evaluate
   {"user_id": "ravi123"}
   ```
3. **Our platform does the hash** (`sdkEvaluate` → `IsEnabledFor`): Ravi's number is 23, the flag is at 25%, so the answer is **true**.
4. It replies with **only the answers**:
   ```json
   {"flags": {"new-buy-button": true, "dark-mode": false}}
   ```
5. The page saves the answers in memory.
6. The page reads them with an `if-else` to choose what to show. A missing flag counts as `false` (old):
   ```js
   const isOn = (name) => flags[name] === true;

   if (isOn("new-buy-button")) { showOrangeButton(); }   // NEW
   else                        { showBlueButton(); }     // OLD
   ```
7. While the answer is on its way (about 50 ms), the page shows a short loading state, so the old button doesn't flash first.
8. When the app is reopened or refreshed, it calls `/sdk/evaluate` again and gets fresh answers.

### 2.4 What `/sdk/evaluate` returns

| Case | Reply |
|---|---|
| Success | **200** `{"flags": {"<flag>": true or false, ...}}`: all flags, or only the ones asked for in `"flags": [...]` |
| Deleted or unknown flag | Left out of the reply. The app treats it as `false` |
| Broken JSON or no `user_id` | **400** |
| Missing or wrong API key | **401** |
| Platform problem | **500** |

It never returns the rules (the %, description or version), only `true`/`false`.

### 2.5 Both use the same `if-else` idea

| | Server | Browser or phone |
|---|---|---|
| **The check** | `ff.isEnabled(...)` | `isOn(...)` |
| **Where the hash happens** | In the SDK, at the moment of the check | On our platform, earlier, in `/sdk/evaluate` |
| **What the `if` reads** | A fresh hash result | A saved `true`/`false` |

### 2.6 Weak spot to fix later

Today a phone or browser app would use the **same kind of API key** as a server.
Anyone can pull a key out of a phone app or a web page, and with it they could call `/sdk/flags` and read **all the rules**.
**Fix:** add a **client key** that only works for `/sdk/evaluate`, the way LaunchDarkly has a "mobile key" and a "client-side ID".

---

## 3. How the Canary Engine Works, and Why We Push Changes (Stream) Instead of Pulling

### 3.1 What the Canary Engine is

The Canary Engine is the **judge**. Every 5 seconds it looks at how the new feature is doing and decides by itself: **move up**, **wait**, or **roll back**.
No person has to watch charts all day.

### 3.2 The flow, step by step

1. Someone starts a rollout on the dashboard, so the flag goes ON for 1% of users.
2. Users use the app. For each request, the SDK writes a small note in the app's memory: new or old, worked or failed, how long it took.
3. Every 2 seconds, the SDK sends these notes to our platform (`/sdk/metrics`), and the platform saves the counts in Redis.
4. Every 5 seconds, the Canary Engine reads these counts from Redis and compares the new group with the old group.
5. Then it decides:
   - not enough data yet → **wait**
   - new is as good as old → **move up** (1% → 5% → 25% → 50% → 100%)
   - new is clearly worse → **roll back** (flag OFF, 0%, and an alert is sent)
6. When it moves up or rolls back, the Canary Engine **writes the change to the DB and to Redis itself**, and **announces it on Redis Pub/Sub**.
7. Redis Pub/Sub sends this change to the **stream servers**.
8. The stream servers **push** it to **all the SDKs**.
9. Each SDK updates its memory, so the next check uses the new %.
10. Then it goes back to step 2, until the rollout reaches 100% or is rolled back.

**In one line:** the Canary Engine judges the rollout and decides to increase the % or roll it back. It writes this change to the DB and Redis. Redis Pub/Sub sends the change to the stream server. The stream server sends it to all the SDKs. That's how every app gets updated.

Notes:
- "Decreasing" always means a **rollback straight to 0%**, never a smaller step.
- We run **two** Canary Engines for safety, but a lock in Redis makes sure **only one** acts at a time.

### 3.3 Why push (stream) and not pull

**Pull** = every SDK keeps asking "anything new?" every few seconds.
**Push** = every SDK opens one connection once, and the stream server sends a message **only when something changes**.

1. **Pull is slow.** If SDKs ask every 30 seconds, a change can take up to 30 seconds to arrive. With push it takes about 0.1 seconds.
2. **Pull is wasteful.** Most answers are "nothing new". 3,000 SDKs asking every 5 seconds = 600 requests every second, for nothing.
3. **Asking faster makes it worse.** Asking every second = 3,000 requests every second.
4. **This matters most for rollbacks.** When a release is bad, we want everyone back on the old feature now, not 30 seconds later.

### 3.4 Pull is still kept as a backup

If the stream connection breaks, the SDK asks `/sdk/flags?since=N` every so often until stream is back.
So it never misses a change: **push for speed, pull for safety**.

---

## 4. The Stream Server's Two Kinds of Open Connections, and Why SDKs Don't Connect to Redis Directly

### 4.1 Two kinds of open connections

The stream server keeps two kinds of open connections at a time:

1. **One for listening:** a single open connection to **Redis Pub/Sub** (channel `ff:flags`). This is how it **hears** about changes.
2. **Others for sending:** one open connection **per SDK** (`/sdk/stream`). This is how it **sends** changes. With 3,000 SDKs, that's 3,000 of these.

```
                                                           ┌──► SDK 1
api / Canary ──publish──► Redis ──(1 listening)──► stream ─┼──► SDK 2
                                                           ├──► SDK 3
                                                           └──► ...   (one sending connection per SDK)
```

**How it works, step by step:**
1. When stream starts, it subscribes **once** to Redis (`ff:flags`).
2. The api or the Canary Engine changes a flag. It writes to SQL and Redis, then **announces** the change on `ff:flags`.
3. Redis **pushes** the message to every stream server that's listening. Stream never asks on a timer.
4. Stream **pushes** it down each SDK's open connection.
5. Each SDK updates its memory (about 0.1 s in total).

Note: Pub/Sub does **not** watch the Redis data. The api and the Canary Engine **announce on purpose**, right after writing.

### 4.2 Why SDKs don't connect to Redis directly

1. **Security.** Every app would need the **Redis password**, and Redis would be **open to the internet**. Anyone with it could read or change every flag, or wipe everything. Stream only lets an SDK **listen**, and only to its own environment (checked with its API key).
2. **Too many connections.** Redis is made for a few hundred fast clients, not thousands of always-open ones (default limit 10,000). Stream holds the thousands, and keeps **only one** listening connection to Redis.
3. **Normal web language.** Stream uses SSE, which is plain HTTP, so it works through nginx, load balancers, firewalls, and even browsers. Redis has its own protocol, which is often blocked and needs a Redis library in every app.
4. **Extra logic Redis can't do:** check the API key, send only that environment's changes, catch up with "I have version 57", send pings, drop slow clients.
5. **Freedom to change.** SDKs only know `/sdk/stream`. We could swap Redis for Kafka later, and no app would need to change.

**In one line:** Redis stays **private and small**, and stream is the **safe front door** that can grow to many SDKs.
