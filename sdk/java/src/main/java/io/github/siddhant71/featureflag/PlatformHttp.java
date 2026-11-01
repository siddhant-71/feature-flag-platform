package io.github.siddhant71.featureflag;

import com.fasterxml.jackson.annotation.JsonIgnoreProperties;
import com.fasterxml.jackson.databind.ObjectMapper;
import java.io.IOException;
import java.io.InputStream;
import java.net.URI;
import java.net.http.HttpClient;
import java.net.http.HttpRequest;
import java.net.http.HttpResponse;
import java.time.Duration;
import java.util.List;
import java.util.Map;

/** The SDK's three calls to the platform, all with the API key. */
final class PlatformHttp {
    @JsonIgnoreProperties(ignoreUnknown = true)
    record FlagsResponse(long version, List<Flag> flags) {}

    final ObjectMapper json = new ObjectMapper();
    private final HttpClient http;
    private final String apiUrl;
    private final String streamUrl;
    private final String auth;
    private final Duration timeout;

    PlatformHttp(String apiUrl, String streamUrl, String apiKey, Duration timeout) {
        this.apiUrl = trim(apiUrl);
        this.streamUrl = trim(streamUrl);
        this.auth = "Bearer " + apiKey;
        this.timeout = timeout;
        this.http = HttpClient.newBuilder().connectTimeout(timeout).build();
    }

    /** GET /sdk/flags?since=N: everything (N = 0) or only changes after version N. */
    FlagsResponse flags(long since) throws IOException, InterruptedException {
        HttpRequest req = request(apiUrl + "/sdk/flags?since=" + since).GET().build();
        HttpResponse<byte[]> resp = http.send(req, HttpResponse.BodyHandlers.ofByteArray());
        check(resp.statusCode(), "GET /sdk/flags");
        return json.readValue(resp.body(), FlagsResponse.class);
    }

    /** POST /sdk/metrics with a batch of health notes. */
    void sendMetrics(List<Event> events) throws IOException, InterruptedException {
        byte[] body = json.writeValueAsBytes(Map.of("events", events));
        HttpRequest req = request(apiUrl + "/sdk/metrics")
                .header("Content-Type", "application/json")
                .POST(HttpRequest.BodyPublishers.ofByteArray(body))
                .build();
        HttpResponse<Void> resp = http.send(req, HttpResponse.BodyHandlers.discarding());
        check(resp.statusCode(), "POST /sdk/metrics");
    }

    /** GET /sdk/stream?since=N: an open SSE line. The caller reads and closes it. */
    InputStream openStream(long since) throws IOException, InterruptedException {
        HttpRequest req = request(streamUrl + "/sdk/stream?since=" + since)
                .header("Accept", "text/event-stream")
                .GET()
                .build();
        HttpResponse<InputStream> resp = http.send(req, HttpResponse.BodyHandlers.ofInputStream());
        if (resp.statusCode() != 200) {
            resp.body().close();
            check(resp.statusCode(), "GET /sdk/stream");
        }
        return resp.body();
    }

    // The timeout covers waiting for the response headers only, so it also
    // works for the stream, whose body stays open for hours.
    private HttpRequest.Builder request(String url) {
        return HttpRequest.newBuilder(URI.create(url)).timeout(timeout).header("Authorization", auth);
    }

    private static void check(int status, String what) throws IOException {
        if (status == 401) {
            throw new IOException(what + ": 401, the API key is wrong or revoked");
        }
        if (status >= 300) {
            throw new IOException(what + ": HTTP " + status);
        }
    }

    private static String trim(String url) {
        return url.endsWith("/") ? url.substring(0, url.length() - 1) : url;
    }
}
