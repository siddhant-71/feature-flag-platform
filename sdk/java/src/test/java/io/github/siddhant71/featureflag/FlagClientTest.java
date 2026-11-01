package io.github.siddhant71.featureflag;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;

import com.fasterxml.jackson.databind.JsonNode;
import java.time.Duration;
import java.util.function.BooleanSupplier;
import org.junit.jupiter.api.AfterEach;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;

class FlagClientTest {
    private FakePlatform platform;
    private FlagClient client;

    @BeforeEach
    void start() throws Exception {
        platform = new FakePlatform();
    }

    @AfterEach
    void stop() {
        if (client != null) {
            client.close();
        }
        platform.close();
    }

    private FlagClient connect(String apiKey) {
        client = FlagClient.builder()
                .apiUrl(platform.url())
                .streamUrl(platform.url())
                .apiKey(apiKey)
                .pollInterval(Duration.ofMillis(200))
                .flushInterval(Duration.ofMillis(100))
                .build();
        return client;
    }

    @Test
    void downloadsFlagsOnStartAndAnswersFromMemory() {
        platform.put("new-payment", true, 25);
        FlagClient ff = connect(FakePlatform.KEY);

        assertTrue(ff.isReady());
        for (int i = 0; i < 1000; i++) {
            String uid = "user-" + i;
            assertEquals(Bucket.of("new-payment", uid) < 25, ff.isEnabled("new-payment", uid), uid);
        }
    }

    @Test
    void unknownFlagIsOffOrTheGivenDefault() {
        FlagClient ff = connect(FakePlatform.KEY);
        assertFalse(ff.isEnabled("never-created", "u1"));
        assertTrue(ff.isEnabled("never-created", "u1", true));
    }

    @Test
    void liveChangeArrivesOverTheStream() {
        platform.put("dark-mode", false, 0);
        FlagClient ff = connect(FakePlatform.KEY);
        await(ff::isStreaming, "stream to connect");
        assertFalse(ff.isEnabled("dark-mode", "u1"));

        long sent = System.nanoTime();
        platform.put("dark-mode", true, 100);
        await(() -> ff.isEnabled("dark-mode", "u1"), "change to arrive");
        System.out.printf("change arrived in %.1f ms%n", (System.nanoTime() - sent) / 1e6);
    }

    @Test
    void deletedFlagTurnsOff() {
        platform.put("old-banner", true, 100);
        FlagClient ff = connect(FakePlatform.KEY);
        await(ff::isStreaming, "stream to connect");
        assertTrue(ff.isEnabled("old-banner", "u1"));

        platform.delete("old-banner");
        await(() -> !ff.isEnabled("old-banner", "u1", true), "tombstone to arrive");
    }

    @Test
    void reconnectsWithItsLastVersionAndCatchesUp() {
        platform.put("search-v2", true, 10);
        FlagClient ff = connect(FakePlatform.KEY);
        await(ff::isStreaming, "stream to connect");
        long have = ff.version();

        platform.dropStreams();
        await(() -> !ff.isStreaming(), "stream to drop");
        platform.put("search-v2", true, 100); // changed while the line was down

        await(() -> ff.isEnabled("search-v2", "anyone"), "catch-up");
        await(ff::isStreaming, "stream to reconnect");
        assertTrue(platform.streamSince.contains(have), "reconnect should send since=" + have);
    }

    @Test
    void startsWhileThePlatformIsDownThenCatchesUp() {
        platform.put("cart-v2", true, 100);
        platform.down = true;
        FlagClient ff = connect(FakePlatform.KEY);

        assertFalse(ff.isReady());
        assertFalse(ff.isEnabled("cart-v2", "u1"), "nothing loaded yet, so the default");

        platform.down = false;
        await(ff::isReady, "first download");
        assertTrue(ff.isEnabled("cart-v2", "u1"));
        await(ff::isStreaming, "stream to connect");
    }

    @Test
    void wrongApiKeyLoadsNothing() {
        platform.put("cart-v2", true, 100);
        FlagClient ff = connect("ff_dev_wrong");
        assertFalse(ff.isReady());
        assertFalse(ff.isEnabled("cart-v2", "u1"));
    }

    @Test
    void executeRunsTheRightCodeAndReportsHealth() {
        platform.put("new-payment", true, 50);
        FlagClient ff = connect(FakePlatform.KEY);

        int calls = 200;
        for (int i = 0; i < calls; i++) {
            String uid = "user-" + i;
            String got = ff.execute("new-payment", uid, () -> "new", () -> "old");
            assertEquals(ff.isEnabled("new-payment", uid) ? "new" : "old", got);
        }
        assertThrows(IllegalStateException.class, () -> ff.execute("new-payment", "user-0",
                () -> { throw new IllegalStateException("boom"); },
                () -> { throw new IllegalStateException("boom"); }));
        ff.recordBusiness("new-payment", "user-1", "payment", true);
        ff.recordRequest("unknown-flag", "user-1", false, 5); // ignored: the platform doesn't know it

        await(() -> platform.events.size() >= calls + 2, "health notes to be sent");
        assertEquals(calls + 2, platform.events.size());

        long errors = platform.events.stream().filter(e -> e.path("error").asBoolean()).count();
        assertEquals(1, errors);
        JsonNode request = platform.events.get(0);
        assertEquals("new-payment", request.path("flag").asText());
        assertTrue(request.path("latency_ms").asDouble(0) >= 0);
        assertFalse(request.has("type"), "a request note has no type (the platform's default)");
        JsonNode business = platform.events.stream().filter(e -> e.has("name")).findFirst().orElseThrow();
        assertEquals("business", business.path("type").asText());
        assertEquals("payment", business.path("name").asText());
        assertTrue(business.path("failed").asBoolean());
        assertTrue(platform.events.stream().allMatch(e -> e.path("group").asText().matches("new|old")));
    }

    @Test
    void closeSendsTheLastNotes() {
        platform.put("new-payment", true, 100);
        client = FlagClient.builder()
                .apiUrl(platform.url())
                .apiKey(FakePlatform.KEY)
                .flushInterval(Duration.ofSeconds(60)) // only close() will send
                .build();
        client.recordRequest("new-payment", "u1", false, 12.5);
        client.close();
        assertEquals(1, platform.events.size());
        assertEquals(12.5, platform.events.get(0).path("latency_ms").asDouble());
        client = null;
    }

    private static void await(BooleanSupplier cond, String what) {
        long deadline = System.nanoTime() + Duration.ofSeconds(10).toNanos();
        while (!cond.getAsBoolean()) {
            if (System.nanoTime() > deadline) {
                throw new AssertionError("timed out waiting for " + what);
            }
            try {
                Thread.sleep(20);
            } catch (InterruptedException e) {
                throw new AssertionError(e);
            }
        }
    }
}
