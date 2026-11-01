package io.github.siddhant71.featureflag;

import java.io.BufferedReader;
import java.io.IOException;
import java.io.InputStream;
import java.io.InputStreamReader;
import java.nio.charset.StandardCharsets;
import java.time.Duration;
import java.util.concurrent.ThreadLocalRandom;

/**
 * Keeps the live line to /sdk/stream open on its own thread. It reconnects
 * with "I have version N" after any drop (1s, 2s, 4s ... up to 30s), and a
 * watchdog cuts the line if nothing (not even a ping) arrives for too long.
 */
final class StreamListener implements Runnable {
    private static final System.Logger log = System.getLogger("featureflag");
    private static final Duration MAX_BACKOFF = Duration.ofSeconds(30);

    private final PlatformHttp http;
    private final FlagStore store;
    private final Runnable loadOnce;
    private final Duration idleTimeout;

    private volatile boolean running = true;
    private volatile boolean connected;
    private volatile long lastActivity;
    private volatile InputStream current;
    private volatile Thread thread;

    /** loadOnce does the first full download; the stream sends no catch-up for version 0. */
    StreamListener(PlatformHttp http, FlagStore store, Runnable loadOnce, Duration idleTimeout) {
        this.http = http;
        this.store = store;
        this.loadOnce = loadOnce;
        this.idleTimeout = idleTimeout;
    }

    boolean connected() {
        return connected;
    }

    @Override
    public void run() {
        thread = Thread.currentThread();
        Duration backoff = Duration.ofSeconds(1);
        while (running) {
            try {
                if (!store.loaded()) {
                    loadOnce.run();
                }
                if (store.loaded()) {
                    listen();
                    backoff = Duration.ofSeconds(1); // the line was up, so start the backoff over
                }
            } catch (IOException | RuntimeException e) {
                if (running) {
                    log.log(System.Logger.Level.WARNING, "flag stream dropped: " + e.getMessage());
                }
            } catch (InterruptedException e) {
                // Interrupted by close() or by the watchdog; the loop checks running.
            } finally {
                connected = false;
                closeCurrent();
            }
            Thread.interrupted(); // clear a watchdog interrupt before sleeping
            if (!running) {
                break;
            }
            try {
                long jitter = ThreadLocalRandom.current().nextLong(backoff.toMillis() / 2 + 1);
                Thread.sleep(backoff.toMillis() + jitter);
            } catch (InterruptedException e) {
                // close() during the wait
            }
            backoff = backoff.multipliedBy(2).compareTo(MAX_BACKOFF) > 0 ? MAX_BACKOFF : backoff.multipliedBy(2);
        }
    }

    // Reads SSE: "id:", "event:" and "data:" lines, a blank line ends one message,
    // and lines starting with ":" (pings) only prove the line is alive.
    private void listen() throws IOException, InterruptedException {
        current = http.openStream(store.version());
        lastActivity = System.nanoTime();
        BufferedReader in = new BufferedReader(new InputStreamReader(current, StandardCharsets.UTF_8));
        String event = "message";
        StringBuilder data = new StringBuilder();
        String line;
        while (running && (line = in.readLine()) != null) {
            lastActivity = System.nanoTime();
            if (line.isEmpty()) {
                dispatch(event, data.toString());
                event = "message";
                data.setLength(0);
            } else if (line.startsWith(":")) {
                continue;
            } else if (line.startsWith("event:")) {
                event = line.substring(6).trim();
            } else if (line.startsWith("data:")) {
                if (data.length() > 0) {
                    data.append('\n');
                }
                data.append(line.substring(5).trim());
            }
            // "id:" is the version, which is also inside the data; nothing to do.
        }
    }

    private void dispatch(String event, String data) throws IOException {
        switch (event) {
            case "flag" -> store.apply(http.json.readValue(data, Flag.class));
            case "ready" -> {
                store.seen(http.json.readTree(data).path("version").asLong());
                connected = true;
            }
            default -> { }
        }
    }

    /** Called by the watchdog every few seconds. */
    void checkIdle() {
        if (current != null && System.nanoTime() - lastActivity > idleTimeout.toNanos()) {
            log.log(System.Logger.Level.WARNING, "flag stream silent for " + idleTimeout.toSeconds() + "s; reconnecting");
            cut();
        }
    }

    void close() {
        running = false;
        cut();
    }

    // Closing the body and interrupting the thread unblocks a waiting readLine().
    private void cut() {
        closeCurrent();
        Thread t = thread;
        if (t != null) {
            t.interrupt();
        }
    }

    private void closeCurrent() {
        InputStream s = current;
        current = null;
        if (s != null) {
            try {
                s.close();
            } catch (IOException ignored) {
                // already gone
            }
        }
    }
}
