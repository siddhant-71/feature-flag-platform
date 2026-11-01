package io.github.siddhant71.featureflag;

import com.fasterxml.jackson.annotation.JsonInclude;
import com.fasterxml.jackson.annotation.JsonProperty;

/** One health note, in the shape POST /sdk/metrics expects. */
@JsonInclude(JsonInclude.Include.NON_DEFAULT)
record Event(
        String flag,
        String group,                               // "new" or "old"
        String type,                                // null = "request", or "business"
        boolean error,
        @JsonProperty("latency_ms") double latencyMs,
        String name,                                // business events, e.g. "payment"
        boolean failed) {

    static final String NEW = "new";
    static final String OLD = "old";

    static Event request(String flag, boolean newGroup, boolean error, double latencyMs) {
        return new Event(flag, newGroup ? NEW : OLD, null, error, latencyMs, null, false);
    }

    static Event business(String flag, boolean newGroup, String name, boolean failed) {
        return new Event(flag, newGroup ? NEW : OLD, "business", false, 0, name, failed);
    }
}
