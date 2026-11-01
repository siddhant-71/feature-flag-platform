package io.github.siddhant71.featureflag;

import java.nio.charset.StandardCharsets;

/**
 * Turns (flag, user) into a fixed number 0-99. This must match the platform's
 * Go code exactly (platform/internal/flags.Bucket): FNV-1a 32-bit over the
 * UTF-8 bytes of {@code flagKey + ":" + userId}, then unsigned mod 100.
 * BucketTest checks the same golden values as the Go test.
 */
public final class Bucket {
    private static final int OFFSET = 0x811C9DC5; // 2166136261
    private static final int PRIME = 0x01000193;  // 16777619

    private Bucket() {}

    public static int of(String flagKey, String userId) {
        int h = mix(OFFSET, flagKey);
        h = (h ^ ':') * PRIME;
        h = mix(h, userId);
        // Java has no unsigned int; this treats h as 0..2^32-1, like Go's uint32.
        return Integer.remainderUnsigned(h, 100);
    }

    // Hashes the UTF-8 bytes of s. ASCII (the usual case) is done without
    // allocating; anything else falls back to a real UTF-8 encode.
    private static int mix(int h, String s) {
        for (int i = 0; i < s.length(); i++) {
            char c = s.charAt(i);
            if (c >= 0x80) {
                return mixBytes(h, s.substring(i).getBytes(StandardCharsets.UTF_8));
            }
            h = (h ^ c) * PRIME;
        }
        return h;
    }

    private static int mixBytes(int h, byte[] b) {
        for (byte x : b) {
            h = (h ^ (x & 0xFF)) * PRIME;
        }
        return h;
    }
}
