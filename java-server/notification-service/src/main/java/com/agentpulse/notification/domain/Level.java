package com.agentpulse.notification.domain;

/**
 * The priority people see. Four levels are a display layer over the three attention classes. These are strings, not an
 * enum, because a stored priority override is passed through as it is, as the Go service does. Same values as Go.
 */
public final class Level {
    public static final String CRITICAL = "critical";
    public static final String HIGH = "high";
    public static final String NORMAL = "normal";
    public static final String LOW = "low";

    private Level() {}
}
