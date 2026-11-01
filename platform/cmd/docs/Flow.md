# The Whole Flow, Step by Step

One story, from start to end: a team releases a **new payment page** behind the flag `new-payment-2026-11-01`.

Who's who:

| Part | Port | Role |
|---|---|---|
| **api** | 8080 | Front desk: flags, rollouts, keys, SDK downloads, health notes |
| **stream** | 8081 | Loudspeaker: pushes flag changes to every SDK |
| **Canary Engine** | 8082 | Judge: moves the rollout up or rolls it back |
| **router** | 8090 | Traffic police for big rewrites (two builds) |
| **SDK** | inside each app | Checks flags in memory, writes health notes |
| **SQL (Azure)** | — | Main copy: flags, versions, history, plans, decisions, keys |
| **Redis** | 6379 | Fast copy of flags, health counts, announcements (Pub/Sub), locks |
| **Prometheus + Grafana** | 9090 / 3000 | Charts for people |

> Not built yet: the SDK (Week 2), the dashboard (Week 7), the stale-flag cleaner (Week 8). The flow below is how they will plug in.

---

## Part 1: The platform starts

1. `docker compose up` runs. **Redis** starts first, and Docker waits until `redis-cli ping` answers.
2. Then the **api** starts. It reads `.env`, connects to **Azure SQL** (waits if the database is asleep), and **creates the tables** if they're missing.
3. Then the api connects to **Redis** and starts its **repair helper** (every 10 s it fixes Redis if a change was missed).
4. Then **stream** starts. It connects to Redis and **subscribes once** to the Pub/Sub channel `ff:flags`, so it will hear every flag change.
5. Then the **Canary Engine** starts (we run two). Each one subscribes to `ff:rollouts` and, every 5 s, tries to grab the **leader lock** in Redis. Only the one holding the lock acts.
6. Then **Prometheus** starts and, every 5 s, collects numbers from each app's `/metrics`. **Grafana** draws them.

---

## Part 2: The team sets things up

7. The team creates an **API key** for the payment service: dashboard → `POST /api/keys`. The api saves only the key's **hash** in SQL and shows the real key **once**.
8. Then they create the **flag**: dashboard → `POST /api/flags` (OFF, 0%).
9. The api saves the flag in **SQL** (flag + a new **version** + a **history** row, all in one transaction).
10. Then it puts the flag in **Redis** (fast copy) and **announces** it on `ff:flags`.
11. Then Redis pushes the announcement to **stream**, and stream pushes it to any SDK already connected.

---

## Part 3: The developer writes the code

12. The developer writes the new payment page and wraps it in an `if-else`:
    ```java
    if (ff.isEnabled("new-payment-2026-11-01", userId)) { newPayment(); } else { oldPayment(); }
    ```
13. They deploy the app with its **API key**. The flag is still OFF, so everyone gets the old page.

---

## Part 4: The app starts and connects

14. The app starts, and its **SDK** calls the api: `GET /sdk/flags`.
15. The api checks the API key in **Redis** (or SQL the first time), sees the environment (for example `beta`), reads all beta flags from **Redis**, and sends them back with the newest version (say 57).
16. The SDK keeps all flags **in the app's memory**.
17. Then the SDK opens a **live line** to stream: `GET /sdk/stream?since=57`.
18. Stream checks the key, adds the SDK to the **beta list** in its hub, sends anything newer than 57, then says **`ready`**.
19. From now on, the line stays open. Stream sends `: ping` every 15 s so it isn't cut.

---

## Part 5: The rollout starts

20. The team creates a **rollout plan** on the dashboard: `POST /api/rollouts` with steps 1% → 5% → 25% → 50% → 100% and health rules (errors, p99 speed, failed payments).
21. The api checks the plan and saves it in **SQL** as **pending**.
22. The team presses **start**: `POST /api/rollouts/{id}/start`.
23. The api marks the plan **running** at step 1, and sets the flag to **ON at 1%**: SQL (flag + version + history) → Redis → announce on `ff:flags`.
24. Then the api also announces "plan started" on `ff:rollouts`.
25. **Stream** hears the flag change and pushes it to every beta SDK. Each SDK updates its memory: the flag is now ON at 1%.
26. The **Canary Engine (leader)** hears "plan started", loads the plan from SQL, and starts judging it.

---

## Part 6: Users use the app

27. A user, Ravi, opens the payment page. The request reaches the payment service's controller.
28. The code calls `ff.isEnabled("new-payment-...", "ravi123")`.
29. The SDK does the **hash in memory** (no network): Ravi's number is 23. The flag is at 1%. 23 is not below 1, so the answer is **false** → Ravi gets the **old** page.
30. Another user's number is 0, so the answer is **true** → that user gets the **new** page.
31. The same user always gets the same number, so they always see the same page.

---

## Part 7: The SDK reports health

32. After each request, the SDK writes a small **note** in the app's memory: flag, group (new or old), failed or not, how long it took.
33. For important actions, the app also reports a business note, like `payment` worked or failed.
34. Every **2 seconds** (or at 500 notes), the SDK sends the pile to the api: `POST /sdk/metrics`.
35. The api checks each note (bad ones are dropped, good ones kept), and **counts** them per **flag + group + 10-second box**.
36. Then it writes the counts to **Redis** in one trip (kept 48 hours).
37. It also updates its own **Prometheus** counters. Prometheus collects them from `api:8080/metrics`, and **Grafana** shows new vs old charts.

---

## Part 8: The Canary Engine judges

38. Every **5 seconds**, the leader Canary Engine renews its lock and checks each running plan.
39. First, it makes sure the flag matches the step (step 1 = 1%). If not, it fixes it.
40. Then it checks the **hard limits** over the last 60 s. For example, new errors over 20% → **roll back right away**.
41. Then it waits until the step has run long enough (`min_wait_seconds`) **and** has enough new-group requests (`min_requests`). Not yet → **wait**, and save the latest report in Redis for the dashboard.
42. Then it reads the counts since the step started from **Redis**, for both **new** and **old**.
43. Then it compares them with statistics:
    - errors and failed payments: z-test, or an exact test when failures are rare
    - speed: how many new requests are slower than old's p99
    - a check fails only if new is worse by more than allowed **and** it's not luck (p < 0.001)
44. Then it decides: **move up**, **wait**, or **roll back**.

---

## Part 9a: Healthy → the Canary Engine moves up

45. The Canary Engine moves the plan to the next step and sets the flag to **5%**. It does this **itself**, with the same shared code as the api: SQL (flag + version + history + its decision) → Redis → announce on `ff:flags`.
46. Then Redis pushes the announcement to **every stream server**.
47. Then each stream server's hub drops the change into **each beta SDK's mailbox**, and each line sends it out.
48. Then each SDK updates its memory. Now **5%** of users get the new page. All of this takes about **0.1 s**.
49. This repeats: 5% → 25% → 50% → **100%**. At the last step, the plan becomes **completed** ✅.

## Part 9b: Unhealthy → the Canary Engine rolls back

50. The Canary Engine marks the plan **rolled_back** and sets the flag **OFF at 0%**: SQL (flag + version + history + decision) → Redis → announce on `ff:flags`.
51. Then stream pushes it to every SDK, and every SDK updates its memory. **Everyone gets the old page** in about 0.1 s.
52. Then the Canary Engine sends an **alert** (for example to Slack) with the reason.
53. If the flag has `auto_rollback: false`, the Canary Engine **pauses** and alerts instead, so a person decides.

---

## Part 10: People watch and step in

54. The dashboard asks the api every few seconds: `GET /api/rollouts/{id}`.
55. The api reads the plan and its decisions from **SQL**, and the latest live check from **Redis**, and sends them back. The dashboard shows the progress.
56. Grafana shows new vs old charts from Prometheus.
57. If needed, a person presses a button:
    - **pause** → the rollout freezes at its current %, and the Canary Engine stops moving it
    - **resume** → it continues, and the step timer restarts
    - **rollback** → flag OFF, everyone gets the old page (the same path as Part 9b)
58. While a rollout is **running**, a manual % change returns **409**, so a person and the Canary Engine never fight.

---

## Part 11: Phones and browsers

59. Ravi opens the shop **website**. The page's JavaScript calls the api: `POST /sdk/evaluate` with `{"user_id": "ravi123"}`.
60. The api reads the flags from **Redis** and does the **hash for Ravi** (the same formula as the SDK).
61. It sends back **only true/false**, never the rules: `{"new-buy-button": true}`.
62. The page saves the answers and uses an `if-else` to show the new or old button.
63. When the page is reopened or refreshed, it asks again.

---

## Part 12: Big rewrites (two builds + the router)

64. The team deploys **two builds** side by side: old `payment-v14` and new `payment-v15`. They have **no SDK and no `if-else`**.
65. They start the **router** and point **nginx** at it. Every payment request now goes: user → nginx → **router**.
66. Every 2 s, the router asks the api `GET /sdk/flags?since=N` and keeps the flag in memory. (Week 6: it switches to the Go SDK and the stream line.)
67. For each request, the router finds the user (`X-User-ID` header or `ff_uid` cookie), does the **same hash**, and sends the request to **v14 or v15**.
68. It writes a note (new or old, failed, how long), and every 2 s sends the notes to `POST /sdk/metrics`.
69. From here it's the **same as Parts 7 to 10**: counts in Redis → the Canary Engine judges → move up or roll back → the router picks up the new % on its next check.
70. At 100%: point nginx straight at v15, remove the router, and turn off v14.

---

## Part 13: When things go wrong

71. **Redis down:** the api serves flags from SQL. When Redis is back, the repair helper copies SQL into Redis again.
72. **SQL asleep:** the apps retry until it wakes. Day-to-day reads use Redis, so SQL can stay asleep.
73. **Stream down or the line drops:** the SDK keeps its current flags, asks the api `/sdk/flags?since=N` now and then, and reconnects with "I have version N". Stream sends only what was missed.
74. **An SDK too slow:** stream disconnects it, so others aren't slowed down. It reconnects and catches up.
75. **The leader Canary Engine crashes:** it stops renewing the lock. After about 15 s, the other engine takes over.
76. **The api restarts:** the SDKs don't notice. They already have the flags in memory, and stream keeps pushing.
77. **A note can't be sent:** it's dropped. Real users are never slowed down by reporting.

---

## Part 14: Cleaning up

78. The flag stays at **100%** for a while. After **14 days**, `GET /api/flags/stale` lists it.
79. The **stale-flag cleaner** (Week 8) finds the `if-else` in the code and opens a pull request that keeps only the new code.
80. The team merges it, deploys, and deletes the flag: `DELETE /api/flags/{key}`.
81. The api soft-deletes it in SQL → Redis → announce. Stream pushes the deletion, and every SDK removes the flag from memory.
82. **The release is done.** The code is clean again.

---

## The whole loop in one picture

```
 Dashboard ──► api ──► SQL (main copy) + Redis (fast copy) ──► announce (Pub/Sub)
                                                                   │
                         ┌─────────────────────────────────────────┤
                         ▼                                         ▼
                 Canary Engine (judge)                     stream servers
                 hears "plan started"                      push to every SDK
                         │                                         │
                         │ every 5s reads counts                   ▼
                         │ from Redis                      SDK memory updated
                         │                                         │
                         │                                         ▼
                         │                           users → isEnabled() → new or old
                         │                                         │
                         │                                         ▼
                         │                           SDK notes ── every 2s ──► POST /sdk/metrics
                         │                                                           │
                         │                                                           ▼
                         └────────────────────────── counts in Redis ◄──── api counts the notes
                         │                                                           │
                         ▼                                                           ▼
               move up / wait / roll back                                    Prometheus → Grafana
                         │
                         ▼
          SQL + Redis + announce ──► stream ──► every SDK (about 0.1 s) ──► back to "users"
```

**In one line:** the dashboard starts a rollout → the api saves it and announces it → the SDKs check the flag in memory and send health notes → the api counts the notes in Redis → the Canary Engine reads them and decides → it writes the change to SQL and Redis and announces it → stream pushes it to every SDK → users get the new %, and the loop repeats until 100% or a rollback.
