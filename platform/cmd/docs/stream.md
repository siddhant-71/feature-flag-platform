# Stream Server (`cmd/stream`)

## What it is

The **loudspeaker** of the platform (port **8081**).
Every SDK keeps **one open line** here (`/sdk/stream`). When a flag changes, stream **pushes** it down every line at once, so every app gets it in about **0.1 seconds**.

Files:
- `main.go`: start-up, plus what happens on **one** SDK's line (`streamHandler`)
- `hub.go`: the **list of all connected SDKs**, and sending one change to all of them (`broadcast`)

## Why we need it

1. **Speed.** Without stream, SDKs would learn about a change only by asking again and again, which takes seconds. With stream it takes about 0.1 s. This matters most for **rollbacks**: a bad release must stop for everyone **now**.
2. **No waste.** Asking again and again means thousands of "nothing new" answers every second. Stream sends something **only when a flag changes**.
3. **Safe front door for Redis.** SDKs never touch Redis. Stream checks their API key, sends only their environment's changes, and keeps Redis private.

## What it does

1. **Listens:** keeps **one** open connection to Redis Pub/Sub (`ff:flags`), to **hear** every flag change.
2. **Holds lines:** keeps **one** open line **per SDK**, to **send** changes. 3,000 SDKs = 3,000 lines.
3. **Pushes:** the moment a change is heard, it sends it to every SDK on that environment.
4. **Catches up:** an SDK that says "I have version 57" first gets only what it missed (58, 59...), then `ready`.
5. **Keeps lines alive:** sends a tiny `: ping` every 15 s, so nginx and load balancers don't cut a quiet line.
6. **Drops slow SDKs:** each SDK has a small mailbox (16). If it's full, that SDK is too slow, so it's disconnected. It reconnects and catches up, and nobody else is slowed down.

## How it connects with the rest

1. **api / Canary Engine** change a flag → write to **SQL + Redis** → **announce** on Redis Pub/Sub.
2. **Redis** pushes the announcement to every stream server (stream never asks on a timer).
3. **Stream** → `hub.broadcast` → each SDK's mailbox → each SDK's line.
4. **SDK** updates its memory. The next `isEnabled` uses the new value.
5. **api** is still used for the **first download** (`/sdk/flags`) and as the **backup** when the line is broken.

## Architecture

```
  api / Canary Engine
        │ 1. write SQL + Redis
        │ 2. announce on Pub/Sub (ff:flags)
        ▼
      Redis ──(one listening connection)──► stream server (8081)
                                                │
                                                │ hub.broadcast
                                  ┌─────────────┼─────────────┐
                                  ▼             ▼             ▼
                             mailbox 1      mailbox 2      mailbox 3 (full → kicked, reconnects)
                                  │             │
                                  ▼             ▼
                              line → SDK 1  line → SDK 2      (one sending line per SDK)
                                  │             │
                                  ▼             ▼
                            memory updated  memory updated

  SDK first download and backup: api (8080) GET /sdk/flags?since=N
```

## One SDK's visit, step by step

1. **Connect:** `GET /sdk/stream?since=57` (or the `Last-Event-ID: 57` header, which browsers send by themselves) with the API key.
2. **Check:** the API key gives its environment (dev, beta, prod).
3. **Say "live stream":** headers `text/event-stream`, `no-cache`, `keep-alive`, `X-Accel-Buffering: no` (so nginx doesn't hold messages back).
4. **Join the list first** (`hub.add`), so no change is missed while catching up. A change sent twice is harmless: the SDK keeps the higher version.
5. **Catch up:** send flags with version > 57, oldest first, deleted ones too. (`since = 0` → nothing here; a new SDK downloads `/sdk/flags` first.)
6. **Ready:** `event: ready` with the newest version.
7. **Live loop**, until the end:
   - new change in its mailbox → send `event: flag` (with `id: <version>`)
   - 15 s quiet → send `: ping`
   - SDK hangs up, or got kicked → stop, and remove it from the list (`hub.remove`)
8. Each write has **10 seconds**. If it can't be written that fast, the line is dead, so stop.

A message on the line looks like this:
```
id: 58
event: flag
data: {"key":"new-payment","enabled":true,"percentage":25,"version":58}

```

## How to use it in our flow, step by step

**Part 1: Get it running**
1. `docker compose up`. Redis starts first, then the api (it creates the tables), then stream on **8081**.
2. Check it: `GET localhost:8081/healthz` → `ok`.
3. Create an API key for your app on the api (`POST /api/keys`). Stream checks this same key.

**Part 2: An app connects**
4. The app starts. Its SDK downloads all flags from the api: `GET localhost:8080/sdk/flags` → flags + "version 57".
5. The SDK opens a live line to stream: `GET localhost:8081/sdk/stream?since=57` with `Authorization: Bearer <API key>`.
6. Stream puts it on the list, sends anything newer than 57, then `ready`.

**Part 3: A flag changes**
7. Someone (or the Canary Engine) changes a flag, for example `new-payment` 5% → 25%.
8. It's written to SQL + Redis and announced on Pub/Sub.
9. Stream hears it and pushes it to every SDK on that environment.
10. Each SDK updates its memory (about 0.1 s in total).

**Part 4: When things go wrong**
11. **Line drops** (network blip, stream restart): the SDK keeps its current flags, asks the api `/sdk/flags?since=N` now and then, and reconnects with "I have version N".
12. **Stream started after the app:** same as above. The SDK retries (1 s, 2 s, 4 s ... up to about 30 s) and joins once stream is up. The order doesn't matter.
13. **App too slow:** stream disconnects it; it reconnects and catches up.

**Part 5: Many apps (production)**
14. Run more stream servers behind a load balancer. Each one listens to Redis on its own, so every server hears every change. Adding one is just "start another copy".

## Try it yourself

1. Terminal 1, open a live line:
   ```bash
   curl -N -H "Authorization: Bearer <API key>" localhost:8081/sdk/stream
   ```
   You'll see `event: ready`, then `: ping` every 15 s.
2. Terminal 2, change a flag:
   ```bash
   curl -X PUT "localhost:8080/api/flags/new-payment?env=dev" -H "Authorization: Bearer <ADMIN_TOKEN>" -d '{"percentage": 25}'
   ```
3. Terminal 1 instantly shows the change as `event: flag`.

## Numbers for Grafana (`/metrics`)

| Number | Meaning |
|---|---|
| `ff_stream_connections` | SDKs connected right now |
| `ff_stream_events_sent_total` | Flag messages sent |
| `ff_stream_slow_clients_dropped_total` | SDKs kicked out for being too slow |

## Safe defaults

- **No server-wide write timeout** (lines stay open for hours), but **10 s per write**, so dead lines are closed.
- **Join before catch-up**, so nothing is missed; duplicates are harmless (version wins).
- **Slow SDK** → disconnected, never slows down others.
- **Redis down** → flags for catch-up come from SQL.
- **Stream down** → apps keep working with their current flags and the pull backup.
- **Stateless:** stream servers share nothing, so you can run as many as needed.
