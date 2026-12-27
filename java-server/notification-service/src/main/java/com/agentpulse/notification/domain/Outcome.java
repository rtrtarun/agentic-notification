package com.agentpulse.notification.domain;

/** What the pipeline did with an event, as people see it. Same values as the Go service. */
public final class Outcome {
    public static final String DELIVERED = "delivered";
    public static final String HELD = "held";
    public static final String SUPPRESSED = "suppressed";
    public static final String MERGED = "merged";
    public static final String RECORDED = "recorded";

    private Outcome() {}
}
