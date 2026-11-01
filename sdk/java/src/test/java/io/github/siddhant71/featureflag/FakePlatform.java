package io.github.siddhant71.featureflag;

import com.fasterxml.jackson.databind.JsonNode;
import com.fasterxml.jackson.databind.ObjectMapper;
import com.sun.net.httpserver.HttpExchange;
import com.sun.net.httpserver.HttpServer;
import java.io.IOException;
import java.io.OutputStream;
import java.net.InetSocketAddress;
import java.nio.charset.StandardCharsets;
import java.util.ArrayList;
import java.util.Comparator;
import java.util.List;
import java.util.Map;
import java.util.concurrent.BlockingQueue;
import java.util.concurrent.ConcurrentHashMap;
import java.util.concurrent.CopyOnWriteArrayList;
import java.util.concurrent.Executors;
import java.util.concurrent.LinkedBlockingQueue;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicLong;

/**
 * A tiny stand-in for the api + stream servers, with the same three addresses
 * and the same rules (API key, ?since=N, catch-up, "ready", tombstones).
 */
final class FakePlatform implements AutoCloseable {
    static final String KEY = "ff_dev_test";
    private static final Flag CLOSE = new Flag("__close__", "", false, 0, 0, false);

    private final ObjectMapper json = new ObjectMapper();
    private final HttpServer server;
    private final Map<String, Flag> flags = new ConcurrentHashMap<>();
    private final AtomicLong version = new AtomicLong();
    private final List<BlockingQueue<Flag>> streams = new CopyOnWriteArrayList<>();
    final List<Long> streamSince = new CopyOnWriteArrayList<>();
    final List<JsonNode> events = new CopyOnWriteArrayList<>();
    volatile boolean down;

    FakePlatform() throws IOException {
        server = HttpServer.create(new InetSocketAddress("127.0.0.1", 0), 0);
        server.setExecutor(Executors.newCachedThreadPool());
        server.createContext("/sdk/flags", this::flagsHandler);
        server.createContext("/sdk/stream", this::streamHandler);
        server.createContext("/sdk/metrics", this::metricsHandler);
        server.start();
    }

    String url() {
        return "http://127.0.0.1:" + server.getAddress().getPort();
    }

    /** Saves a flag with a new version and pushes it to every open stream. */
    Flag put(String key, boolean enabled, int percentage) {
        return save(new Flag(key, "dev", enabled, percentage, version.incrementAndGet(), false));
    }

    Flag delete(String key) {
        return save(new Flag(key, "dev", false, 0, version.incrementAndGet(), true));
    }

    private Flag save(Flag f) {
        flags.put(f.key(), f);
        streams.forEach(q -> q.add(f));
        return f;
    }

    /** Cuts every open stream, like a stream server restart. */
    void dropStreams() {
        streams.forEach(q -> q.add(CLOSE));
    }

    int openStreams() {
        return streams.size();
    }

    // GET /sdk/flags?since=N
    private void flagsHandler(HttpExchange ex) throws IOException {
        if (!allowed(ex)) {
            return;
        }
        long since = since(ex);
        List<Flag> out = new ArrayList<>();
        for (Flag f : flags.values()) {
            if ((since > 0 || !f.deleted()) && f.version() > since) {
                out.add(f);
            }
        }
        reply(ex, 200, json.writeValueAsBytes(Map.of("version", version.get(), "flags", out)));
    }

    // GET /sdk/stream?since=N
    private void streamHandler(HttpExchange ex) throws IOException {
        if (!allowed(ex)) {
            return;
        }
        long since = since(ex);
        streamSince.add(since);
        BlockingQueue<Flag> q = new LinkedBlockingQueue<>();
        streams.add(q); // join before the catch-up, like the real stream server
        ex.getResponseHeaders().set("Content-Type", "text/event-stream");
        ex.sendResponseHeaders(200, 0);
        try (OutputStream out = ex.getResponseBody()) {
            if (since > 0) {
                List<Flag> missed = new ArrayList<>();
                flags.values().stream().filter(f -> f.version() > since).forEach(missed::add);
                missed.sort(Comparator.comparingLong(Flag::version));
                for (Flag f : missed) {
                    write(out, "id: " + f.version() + "\nevent: flag\ndata: " + json.writeValueAsString(f) + "\n\n");
                }
            }
            write(out, "event: ready\ndata: {\"version\":" + version.get() + "}\n\n");
            while (true) {
                Flag f = q.poll(15, TimeUnit.SECONDS);
                if (f == CLOSE) {
                    return;
                }
                if (f == null) {
                    write(out, ": ping\n\n");
                } else {
                    write(out, "id: " + f.version() + "\nevent: flag\ndata: " + json.writeValueAsString(f) + "\n\n");
                }
            }
        } catch (InterruptedException | IOException e) {
            // client went away
        } finally {
            streams.remove(q);
        }
    }

    // POST /sdk/metrics
    private void metricsHandler(HttpExchange ex) throws IOException {
        if (!allowed(ex)) {
            return;
        }
        JsonNode body = json.readTree(ex.getRequestBody());
        body.path("events").forEach(events::add);
        reply(ex, 202, "{}".getBytes(StandardCharsets.UTF_8));
    }

    private boolean allowed(HttpExchange ex) throws IOException {
        if (down) {
            reply(ex, 503, new byte[0]);
            return false;
        }
        if (!("Bearer " + KEY).equals(ex.getRequestHeaders().getFirst("Authorization"))) {
            reply(ex, 401, new byte[0]);
            return false;
        }
        return true;
    }

    private static long since(HttpExchange ex) {
        String q = ex.getRequestURI().getQuery();
        if (q != null) {
            for (String part : q.split("&")) {
                if (part.startsWith("since=")) {
                    return Long.parseLong(part.substring(6));
                }
            }
        }
        return 0;
    }

    private static void write(OutputStream out, String s) throws IOException {
        out.write(s.getBytes(StandardCharsets.UTF_8));
        out.flush();
    }

    private static void reply(HttpExchange ex, int status, byte[] body) throws IOException {
        ex.sendResponseHeaders(status, body.length == 0 ? -1 : body.length);
        if (body.length > 0) {
            ex.getResponseBody().write(body);
        }
        ex.close();
    }

    @Override
    public void close() {
        dropStreams();
        server.stop(0);
    }
}
