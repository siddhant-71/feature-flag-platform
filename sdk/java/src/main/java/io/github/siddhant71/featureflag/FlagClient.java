package io.github.siddhant71.featureflag;

import java.time.Duration;
import java.util.Objects;
import java.util.concurrent.Executors;
import java.util.concurrent.ScheduledExecutorService;
import java.util.concurrent.TimeUnit;
import java.util.function.Consumer;
import java.util.function.Supplier;

/**
 * The feature flag client. Create one per app, share it everywhere, close it on shutdown.
 *
 * <pre>{@code
 * FlagClient ff = FlagClient.builder()
 *         .apiUrl("http://localhost:8080")
 *         .streamUrl("http://localhost:8081")
 *         .apiKey(System.getenv("FF_API_KEY"))
 *         .build();
 *
 * if (ff.isEnabled("new-payment-2026-11-01", userId)) { newPayment(); } else { oldPayment(); }
 * }</pre>
 *
 * On start it downloads all flags (GET /sdk/flags), keeps them in memory, and
 * opens a live line (GET /sdk/stream) so changes arrive in about 100 ms.
 * Every check is answered from memory, with no network call. While the line is
 * down it asks GET /sdk/flags?since=N instead, so no change is missed.
 */
public final class FlagClient implements AutoCloseable {
    private static final System.Logger log = System.getLogger("featureflag");

    private final PlatformHttp http;
    private final FlagStore store = new FlagStore();
    private final StreamListener stream;
    private final Reporter reporter;
    private final ScheduledExecutorService timers;
    private final Thread streamThread;
    private final Thread reporterThread;

    private FlagClient(Builder b) {
        http = new PlatformHttp(b.apiUrl, b.streamUrl == null ? b.apiUrl : b.streamUrl, b.apiKey, b.timeout);
        stream = new StreamListener(http, store, this::refresh, b.idleTimeout);
        reporter = b.reportHealth ? new Reporter(http, b.queueCapacity, b.flushInterval, b.flushAt) : null;

        refresh(); // first download; if the platform is down, checks return their defaults until it's back

        timers = Executors.newSingleThreadScheduledExecutor(daemon("ff-timers"));
        // Pull backup: only does anything while the live line is down.
        timers.scheduleWithFixedDelay(() -> {
            if (!stream.connected()) {
                refresh();
            }
        }, b.pollInterval.toMillis(), b.pollInterval.toMillis(), TimeUnit.MILLISECONDS);
        timers.scheduleWithFixedDelay(stream::checkIdle, 5, 5, TimeUnit.SECONDS);

        streamThread = daemon("ff-stream").newThread(stream);
        streamThread.start();
        if (reporter != null) {
            reporterThread = daemon("ff-reporter").newThread(reporter);
            reporterThread.start();
        } else {
            reporterThread = null;
        }
    }

    public static Builder builder() {
        return new Builder();
    }

    // ---------------------------------------------------------------- checks

    /** True if the flag is on for this user. An unknown flag is off. */
    public boolean isEnabled(String flagKey, String userId) {
        return isEnabled(flagKey, userId, false);
    }

    /** True if the flag is on for this user; {@code defaultValue} if the flag is unknown (not loaded yet, or never created). */
    public boolean isEnabled(String flagKey, String userId, boolean defaultValue) {
        Flag f = store.get(flagKey);
        if (f == null) {
            return defaultValue;
        }
        return f.isEnabledFor(userId == null ? "" : userId);
    }

    /**
     * Runs the new or the old code for this user, times it, and reports the
     * result to the Canary Engine. An exception counts as an error and is rethrown.
     */
    public <T> T execute(String flagKey, String userId, Supplier<T> newCode, Supplier<T> oldCode) {
        boolean on = isEnabled(flagKey, userId);
        long start = System.nanoTime();
        try {
            T result = on ? newCode.get() : oldCode.get();
            report(flagKey, Event.request(flagKey, on, false, millisSince(start)));
            return result;
        } catch (RuntimeException e) {
            report(flagKey, Event.request(flagKey, on, true, millisSince(start)));
            throw e;
        }
    }

    /** Same as {@link #execute} for code that returns nothing. */
    public void run(String flagKey, String userId, Runnable newCode, Runnable oldCode) {
        execute(flagKey, userId, () -> {
            newCode.run();
            return null;
        }, () -> {
            oldCode.run();
            return null;
        });
    }

    // --------------------------------------------------------------- reports

    /** Reports one request by hand (when not using {@link #execute}). */
    public void recordRequest(String flagKey, String userId, boolean error, double latencyMs) {
        report(flagKey, Event.request(flagKey, isEnabled(flagKey, userId), error, latencyMs));
    }

    /** Reports a business result, e.g. {@code recordBusiness("new-payment", userId, "payment", failed)}. */
    public void recordBusiness(String flagKey, String userId, String name, boolean failed) {
        report(flagKey, Event.business(flagKey, isEnabled(flagKey, userId), name, failed));
    }

    // Notes only matter for flags the platform knows about.
    private void report(String flagKey, Event e) {
        Flag f = store.get(flagKey);
        if (reporter != null && f != null && !f.deleted()) {
            reporter.add(e);
        }
    }

    // ---------------------------------------------------------------- status

    /** True once flags have been downloaded at least once. */
    public boolean isReady() {
        return store.loaded();
    }

    /** True while the live line to the stream server is up. */
    public boolean isStreaming() {
        return stream.connected();
    }

    /** The newest flag version this client has. */
    public long version() {
        return store.version();
    }

    /** The flag as last received, or null. */
    public Flag flag(String flagKey) {
        return store.get(flagKey);
    }

    /** Called (on the SDK's thread) whenever a flag changes. Keep it quick. */
    public void addChangeListener(Consumer<Flag> listener) {
        store.addListener(Objects.requireNonNull(listener));
    }

    /** Health notes dropped because the queue was full (should stay 0). */
    public long droppedReports() {
        return reporter == null ? 0 : reporter.dropped();
    }

    /** Stops the threads and sends the last health notes. */
    @Override
    public void close() {
        stream.close();
        timers.shutdownNow();
        if (reporter != null) {
            reporter.close();
            join(reporterThread);
        }
        join(streamThread);
    }

    // ------------------------------------------------------------- internals

    // GET /sdk/flags?since=<what we have>. Never throws: a failure just keeps the last known flags.
    private void refresh() {
        try {
            long since = store.loaded() ? store.version() : 0;
            PlatformHttp.FlagsResponse resp = http.flags(since);
            if (resp.flags() != null) {
                resp.flags().forEach(store::apply);
            }
            store.markLoaded(resp.version());
        } catch (InterruptedException e) {
            Thread.currentThread().interrupt();
        } catch (Exception e) {
            log.log(System.Logger.Level.WARNING, "could not download flags; keeping the last known values: " + e.getMessage());
        }
    }

    private static double millisSince(long startNanos) {
        return (System.nanoTime() - startNanos) / 1_000_000.0;
    }

    private static void join(Thread t) {
        try {
            t.join(5_000);
        } catch (InterruptedException e) {
            Thread.currentThread().interrupt();
        }
    }

    private static java.util.concurrent.ThreadFactory daemon(String name) {
        return r -> {
            Thread t = new Thread(r, name);
            t.setDaemon(true);
            return t;
        };
    }

    // --------------------------------------------------------------- builder

    public static final class Builder {
        private String apiUrl;
        private String streamUrl;
        private String apiKey;
        private Duration timeout = Duration.ofSeconds(5);
        private Duration pollInterval = Duration.ofSeconds(30);
        private Duration idleTimeout = Duration.ofSeconds(45);
        private Duration flushInterval = Duration.ofSeconds(2);
        private int flushAt = 500;
        private int queueCapacity = 10_000;
        private boolean reportHealth = true;

        private Builder() {}

        /** The api, e.g. {@code http://localhost:8080}. Required. */
        public Builder apiUrl(String url) {
            this.apiUrl = url;
            return this;
        }

        /** The stream server, e.g. {@code http://localhost:8081}. Defaults to the api URL. */
        public Builder streamUrl(String url) {
            this.streamUrl = url;
            return this;
        }

        /** The SDK API key from POST /api/keys. Required. */
        public Builder apiKey(String key) {
            this.apiKey = key;
            return this;
        }

        /** Connect and response-header timeout for every call. Default 5s. */
        public Builder timeout(Duration d) {
            this.timeout = positive(d, "timeout");
            return this;
        }

        /** How often to ask for changes while the live line is down. Default 30s. */
        public Builder pollInterval(Duration d) {
            this.pollInterval = positive(d, "pollInterval");
            return this;
        }

        /** Reconnect if the live line is silent this long (the server pings every 15s). Default 45s. */
        public Builder idleTimeout(Duration d) {
            this.idleTimeout = positive(d, "idleTimeout");
            return this;
        }

        /** Send health notes at least this often. Default 2s. */
        public Builder flushInterval(Duration d) {
            this.flushInterval = positive(d, "flushInterval");
            return this;
        }

        /** Send health notes early once this many are waiting. Default 500, max 5000. */
        public Builder flushAt(int n) {
            if (n <= 0) {
                throw new IllegalArgumentException("flushAt must be > 0");
            }
            this.flushAt = n;
            return this;
        }

        /** Turn off health reports (flags still work, but the Canary Engine can't judge). Default on. */
        public Builder reportHealth(boolean on) {
            this.reportHealth = on;
            return this;
        }

        /** Starts the client: downloads flags, then opens the live line in the background. */
        public FlagClient build() {
            if (apiUrl == null || apiUrl.isBlank()) {
                throw new IllegalArgumentException("apiUrl is required");
            }
            if (apiKey == null || apiKey.isBlank()) {
                throw new IllegalArgumentException("apiKey is required");
            }
            return new FlagClient(this);
        }

        private static Duration positive(Duration d, String name) {
            if (d == null || d.isNegative() || d.isZero()) {
                throw new IllegalArgumentException(name + " must be > 0");
            }
            return d;
        }
    }
}
