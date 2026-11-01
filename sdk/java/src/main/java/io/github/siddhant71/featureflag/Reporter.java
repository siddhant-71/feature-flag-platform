package io.github.siddhant71.featureflag;

import java.time.Duration;
import java.util.ArrayList;
import java.util.List;
import java.util.concurrent.ArrayBlockingQueue;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicLong;

/**
 * Collects health notes and sends them in batches: every flushInterval, or as
 * soon as flushAt notes are waiting. Adding a note never blocks a request; if
 * the queue is full the note is dropped and counted.
 */
final class Reporter implements Runnable {
    private static final System.Logger log = System.getLogger("featureflag");
    static final int MAX_BATCH = 5000; // the platform rejects bigger batches

    private final PlatformHttp http;
    private final ArrayBlockingQueue<Event> queue;
    private final Duration flushInterval;
    private final int flushAt;
    private final AtomicLong dropped = new AtomicLong();
    private final AtomicLong sent = new AtomicLong();
    private volatile boolean running = true;
    private volatile Thread thread;

    Reporter(PlatformHttp http, int capacity, Duration flushInterval, int flushAt) {
        this.http = http;
        this.queue = new ArrayBlockingQueue<>(capacity);
        this.flushInterval = flushInterval;
        this.flushAt = Math.min(flushAt, MAX_BATCH);
    }

    void add(Event e) {
        if (!queue.offer(e)) {
            dropped.incrementAndGet();
        }
    }

    long dropped() {
        return dropped.get();
    }

    long sent() {
        return sent.get();
    }

    @Override
    public void run() {
        thread = Thread.currentThread();
        List<Event> batch = new ArrayList<>(flushAt);
        long deadline = System.nanoTime() + flushInterval.toNanos();
        while (running) {
            try {
                long wait = deadline - System.nanoTime();
                Event e = wait > 0 ? queue.poll(wait, TimeUnit.NANOSECONDS) : null;
                if (e != null) {
                    batch.add(e);
                    queue.drainTo(batch, flushAt - batch.size());
                }
                if (batch.size() >= flushAt || System.nanoTime() >= deadline) {
                    send(batch);
                    deadline = System.nanoTime() + flushInterval.toNanos();
                }
            } catch (InterruptedException ex) {
                // close(): fall through to the final flush
            }
        }
        Thread.interrupted(); // the final send must not fail because of close()'s interrupt
        queue.drainTo(batch);
        while (!batch.isEmpty()) {
            List<Event> part = batch.subList(0, Math.min(batch.size(), MAX_BATCH));
            send(new ArrayList<>(part));
            part.clear();
        }
    }

    private void send(List<Event> batch) {
        if (batch.isEmpty()) {
            return;
        }
        try {
            http.sendMetrics(batch);
            sent.addAndGet(batch.size());
        } catch (Exception e) {
            // Health notes are best effort: the Canary Engine only needs totals.
            log.log(System.Logger.Level.WARNING, "could not send " + batch.size() + " health notes: " + e.getMessage());
        }
        batch.clear();
    }

    /** Stops the thread after one last send. */
    void close() {
        running = false;
        Thread t = thread;
        if (t != null) {
            t.interrupt();
        }
    }
}
