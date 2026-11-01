# Feature Flag SDK for Java

A small library for Java apps (Java 17+, for example Spring Boot 3). It:

1. downloads all flags once (`GET /sdk/flags`) and keeps them **in memory**
2. keeps a **live line** to the stream server (`GET /sdk/stream`), so changes arrive in about 100 ms
3. answers `isEnabled(flag, user)` **from memory**, with no network call (about 50 ns)
4. sends **health notes** (new vs old, errors, speed, business results) to `POST /sdk/metrics` every 2 s, so the Canary Engine can judge a rollout

Only one dependency: Jackson (Spring Boot apps already have it).

## Use it

```java
FlagClient ff = FlagClient.builder()
        .apiUrl("http://localhost:8080")      // api
        .streamUrl("http://localhost:8081")   // stream server
        .apiKey(System.getenv("FF_API_KEY"))  // from POST /api/keys
        .build();

// 1. Just check:
if (ff.isEnabled("new-payment-2026-11-01", userId)) {
    newPayment();
} else {
    oldPayment();
}

// 2. Or let the SDK pick, time it and report it (an exception counts as an error):
Receipt r = ff.execute("new-payment-2026-11-01", userId,
        () -> newPayment(order),
        () -> oldPayment(order));

// 3. Report a business result, so a rollout can be judged on it:
ff.recordBusiness("new-payment-2026-11-01", userId, "payment", failed);

// On shutdown (sends the last notes):
ff.close();
```

In Spring Boot, make it one shared bean:

```java
@Bean(destroyMethod = "close")
FlagClient flagClient(@Value("${ff.api-key}") String key) {
    return FlagClient.builder().apiUrl("http://localhost:8080").streamUrl("http://localhost:8081").apiKey(key).build();
}
```

## How it works, step by step

1. `build()` downloads all flags. If the platform is down, it doesn't fail: checks return their default (off) until it's back.
2. A background thread opens the live line with "I have version N". The stream server sends what was missed, then `ready`, then each change.
3. Each change is applied only if its version is newer, so duplicates and late messages are harmless. A deleted flag arrives as a tombstone and turns off.
4. If the line drops, it reconnects after 1 s, 2 s, 4 s ... up to 30 s. While it's down, it asks `GET /sdk/flags?since=N` every 30 s, so no change is missed.
5. If the line is silent for 45 s (the server pings every 15 s), it's treated as dead and reconnected.
6. Health notes go into a queue (max 10,000; adding never blocks a request). A background thread sends them every 2 s or at 500. If the queue is full, notes are dropped and counted (`droppedReports()`).
7. Only notes for flags the platform knows are sent.

## Same answer as the platform

The hash is FNV-1a 32-bit over the UTF-8 bytes of `flagKey + ":" + userId`, unsigned mod 100, exactly like `platform/internal/flags.Bucket`.
`BucketTest` and the Go `TestBucketGoldenValues` check the **same table** of users, so Java, Go, the router and `/sdk/evaluate` always agree.

## Settings

| Builder method | Default | Meaning |
|---|---|---|
| `apiUrl` | required | The api, e.g. `http://localhost:8080` |
| `streamUrl` | `apiUrl` | The stream server, e.g. `http://localhost:8081` |
| `apiKey` | required | SDK API key from `POST /api/keys` |
| `timeout` | 5 s | Connect + response-header timeout |
| `pollInterval` | 30 s | Pull backup, only while the live line is down |
| `idleTimeout` | 45 s | Reconnect if the line is silent this long |
| `flushInterval` | 2 s | Send health notes at least this often |
| `flushAt` | 500 | Send early once this many notes wait (max 5,000) |
| `reportHealth` | true | Turn health notes off |

## Build and test

```bash
./mvnw test        # Windows: mvnw.cmd test
```

- `BucketTest`: the hash matches Go, is evenly spread, and one check is under 1 µs.
- `FlagClientTest`: against a fake platform: download, live change, delete, reconnect + catch-up, platform down at start, wrong key, health notes, last notes on close.
- `LivePlatformTest`: against the real api + stream; skipped unless `FF_LIVE_API_URL`, `FF_LIVE_STREAM_URL` and `FF_LIVE_ADMIN_TOKEN` are set. It creates and deletes its own key and flag.
