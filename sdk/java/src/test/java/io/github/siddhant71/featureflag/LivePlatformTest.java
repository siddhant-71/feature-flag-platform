package io.github.siddhant71.featureflag;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertTrue;
import static org.junit.jupiter.api.Assumptions.assumeTrue;

import com.fasterxml.jackson.databind.JsonNode;
import com.fasterxml.jackson.databind.ObjectMapper;
import java.net.URI;
import java.net.http.HttpClient;
import java.net.http.HttpRequest;
import java.net.http.HttpResponse;
import java.time.Duration;
import org.junit.jupiter.api.Test;

/**
 * Runs the SDK against the real api + stream servers. Skipped unless these are set:
 *
 * <pre>
 *   FF_LIVE_API_URL=http://localhost:8080
 *   FF_LIVE_STREAM_URL=http://localhost:8081
 *   FF_LIVE_ADMIN_TOKEN=&lt;ADMIN_TOKEN from .env&gt;
 * </pre>
 *
 * It makes its own API key and flag, and deletes both at the end.
 */
class LivePlatformTest {
    private static final String API = System.getenv("FF_LIVE_API_URL");
    private static final String STREAM = System.getenv("FF_LIVE_STREAM_URL");
    private static final String ADMIN = System.getenv("FF_LIVE_ADMIN_TOKEN");

    private final HttpClient http = HttpClient.newHttpClient();
    private final ObjectMapper json = new ObjectMapper();

    @Test
    void fullRoundTripAgainstTheRealPlatform() throws Exception {
        assumeTrue(API != null && STREAM != null && ADMIN != null, "FF_LIVE_* not set; skipping the live test");

        String flag = "sdk-live-" + System.currentTimeMillis();
        JsonNode key = admin("POST", "/api/keys", "{\"app_name\":\"java-sdk-live-test\"}", 201);
        String apiKey = key.path("api_key").asText();
        int keyId = key.path("key").path("id").asInt();
        admin("POST", "/api/flags", "{\"key\":\"" + flag + "\",\"reason\":\"java sdk live test\"}", 201);

        try (FlagClient ff = FlagClient.builder().apiUrl(API).streamUrl(STREAM).apiKey(apiKey).build()) {
            assertTrue(ff.isReady(), "first download");
            assertFalse(ff.isEnabled(flag, "user-1"), "a new flag starts OFF");
            await(ff::isStreaming, "the live line");

            // A change made on the platform reaches this SDK over the stream.
            long sent = System.nanoTime();
            admin("PUT", "/api/flags/" + flag, "{\"enabled\":true,\"percentage\":100}", 200);
            await(() -> ff.isEnabled(flag, "user-1"), "the change to be pushed");
            double ms = (System.nanoTime() - sent) / 1e6;
            System.out.printf("PUT to SDK memory (incl. Azure SQL write): %.0f ms%n", ms);

            // Same answer as the platform's own hash (/sdk/evaluate) at 30%.
            admin("PUT", "/api/flags/" + flag, "{\"percentage\":30}", 200);
            await(() -> ff.flag(flag).percentage() == 30, "30%");
            JsonNode answers = sdk(apiKey, "/sdk/evaluate", "{\"user_id\":\"ravi123\",\"flags\":[\"" + flag + "\"]}");
            assertEquals(answers.path("flags").path(flag).asBoolean(), ff.isEnabled(flag, "ravi123"),
                    "Java and Go must agree for the same user");

            // Health notes are accepted by the real /sdk/metrics.
            for (int i = 0; i < 100; i++) {
                ff.execute(flag, "user-" + i, () -> "new", () -> "old");
            }
            ff.recordBusiness(flag, "user-1", "payment", false);
        }

        admin("DELETE", "/api/flags/" + flag + "?reason=java+sdk+live+test", null, 204);
        admin("DELETE", "/api/keys/" + keyId, null, 204);
    }

    private JsonNode admin(String method, String path, String body, int want) throws Exception {
        HttpRequest.Builder b = HttpRequest.newBuilder(URI.create(API + path))
                .header("Authorization", "Bearer " + ADMIN)
                .header("X-Actor", "java-sdk-live-test")
                .timeout(Duration.ofSeconds(90)); // a paused Azure SQL takes up to a minute to wake
        b = body == null ? b.method(method, HttpRequest.BodyPublishers.noBody())
                : b.method(method, HttpRequest.BodyPublishers.ofString(body));
        HttpResponse<String> resp = http.send(b.build(), HttpResponse.BodyHandlers.ofString());
        assertEquals(want, resp.statusCode(), method + " " + path + ": " + resp.body());
        return resp.body().isEmpty() ? json.nullNode() : json.readTree(resp.body());
    }

    private JsonNode sdk(String apiKey, String path, String body) throws Exception {
        HttpRequest req = HttpRequest.newBuilder(URI.create(API + path))
                .header("Authorization", "Bearer " + apiKey)
                .POST(HttpRequest.BodyPublishers.ofString(body))
                .build();
        HttpResponse<String> resp = http.send(req, HttpResponse.BodyHandlers.ofString());
        assertEquals(200, resp.statusCode(), resp.body());
        return json.readTree(resp.body());
    }

    private static void await(java.util.function.BooleanSupplier cond, String what) throws InterruptedException {
        long deadline = System.nanoTime() + Duration.ofSeconds(20).toNanos();
        while (!cond.getAsBoolean()) {
            if (System.nanoTime() > deadline) {
                throw new AssertionError("timed out waiting for " + what);
            }
            Thread.sleep(10);
        }
    }
}
