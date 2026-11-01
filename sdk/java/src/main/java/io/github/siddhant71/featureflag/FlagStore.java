package io.github.siddhant71.featureflag;

import java.util.List;
import java.util.concurrent.ConcurrentHashMap;
import java.util.concurrent.CopyOnWriteArrayList;
import java.util.concurrent.atomic.AtomicLong;
import java.util.function.Consumer;

/**
 * The flags in memory. Safe for many request threads reading while the
 * stream thread writes. A change is applied only if its version is newer,
 * so duplicates and out-of-order messages are harmless.
 */
final class FlagStore {
    private final ConcurrentHashMap<String, Flag> flags = new ConcurrentHashMap<>();
    private final AtomicLong version = new AtomicLong();
    private final List<Consumer<Flag>> listeners = new CopyOnWriteArrayList<>();
    private volatile boolean loaded;

    Flag get(String key) {
        return flags.get(key);
    }

    long version() {
        return version.get();
    }

    boolean loaded() {
        return loaded;
    }

    void markLoaded(long ver) {
        seen(ver);
        loaded = true;
    }

    void seen(long ver) {
        version.accumulateAndGet(ver, Math::max);
    }

    void apply(Flag f) {
        if (f == null || f.key() == null) {
            return;
        }
        Flag[] changed = {null};
        flags.compute(f.key(), (k, old) -> {
            if (old != null && old.version() >= f.version()) {
                return old;
            }
            changed[0] = f;
            return f;
        });
        seen(f.version());
        if (changed[0] != null) {
            for (Consumer<Flag> l : listeners) {
                try {
                    l.accept(changed[0]);
                } catch (RuntimeException e) {
                    // A broken listener must not stop updates.
                }
            }
        }
    }

    void addListener(Consumer<Flag> l) {
        listeners.add(l);
    }
}
