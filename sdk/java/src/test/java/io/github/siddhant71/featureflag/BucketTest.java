package io.github.siddhant71.featureflag;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertTrue;

import org.junit.jupiter.api.Test;

class BucketTest {

    // Same table as TestBucketGoldenValues in platform/internal/flags/flag_test.go.
    // If these match, Java, Go, the router and /sdk/evaluate all give the same answer.
    private static final Object[][] GOLDEN = {
            {"upi-autopay", "rahul123", 35},
            {"upi-autopay", "ravi123", 11},
            {"new-payment-2026-11-01", "u1", 8},
            {"new-payment-2026-11-01", "user-42", 70},
            {"dark-mode", "", 19},
            {"a", "b", 44},
            {"search-v2", "रवि", 62},
            {"search-v2", "émile@example.com", 94},
            {"cart-2026-11-01", "9f8e7d6c5b4a", 59},
            {"x", "0", 21},
    };

    @Test
    void matchesTheGoPlatformExactly() {
        for (Object[] c : GOLDEN) {
            assertEquals(c[2], Bucket.of((String) c[0], (String) c[1]), () -> c[0] + " / " + c[1]);
        }
    }

    @Test
    void isEvenlySpread() {
        int[] counts = new int[100];
        for (int i = 0; i < 100_000; i++) {
            counts[Bucket.of("upi-autopay", "user-" + i)]++;
        }
        for (int b = 0; b < 100; b++) {
            int n = counts[b];
            assertTrue(n > 850 && n < 1150, "bucket " + b + " got " + n + " users, want ~1000");
        }
    }

    @Test
    void raisingThePercentageNeverKicksAnyoneOut() {
        for (int i = 0; i < 10_000; i++) {
            String uid = "user-" + i;
            boolean in5 = new Flag("upi-autopay", "dev", true, 5, 1, false).isEnabledFor(uid);
            boolean in25 = new Flag("upi-autopay", "dev", true, 25, 2, false).isEnabledFor(uid);
            assertFalse(in5 && !in25, uid + " was in at 5% but out at 25%");
        }
    }

    @Test
    void disabledOrDeletedIsAlwaysOff() {
        assertFalse(new Flag("x", "dev", false, 100, 1, false).isEnabledFor("u"));
        assertFalse(new Flag("x", "dev", true, 100, 1, true).isEnabledFor("u"));
    }

    // Not a real benchmark harness, but enough to see the cost of one check.
    @Test
    void checkIsFast() {
        Flag f = new Flag("upi-autopay", "dev", true, 25, 1, false);
        boolean sink = false;
        for (int i = 0; i < 2_000_000; i++) {
            sink ^= f.isEnabledFor("rahul123"); // warm up the JIT
        }
        int n = 10_000_000;
        long start = System.nanoTime();
        for (int i = 0; i < n; i++) {
            sink ^= f.isEnabledFor("rahul123");
        }
        double nsPerOp = (System.nanoTime() - start) / (double) n;
        System.out.printf("isEnabledFor: %.1f ns/op (sink=%b)%n", nsPerOp, sink);
        assertTrue(nsPerOp < 1000, "one check took " + nsPerOp + " ns, want < 1 µs");
    }
}
