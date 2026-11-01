package io.github.siddhant71.featureflag;

import com.fasterxml.jackson.annotation.JsonIgnoreProperties;

/**
 * One flag as the platform sends it. A deleted flag arrives as a tombstone
 * ({@code deleted = true}) so the SDK knows to switch it off.
 */
@JsonIgnoreProperties(ignoreUnknown = true)
public record Flag(String key, String environment, boolean enabled, int percentage, long version, boolean deleted) {

    /** True if this user falls inside the rollout. Raising the percentage never removes anyone. */
    public boolean isEnabledFor(String userId) {
        if (!enabled || deleted) {
            return false;
        }
        return Bucket.of(key, userId) < percentage;
    }
}
