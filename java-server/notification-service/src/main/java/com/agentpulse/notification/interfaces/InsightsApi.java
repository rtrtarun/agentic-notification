package com.agentpulse.notification.interfaces;

import com.agentpulse.notification.application.Insights;
import com.sun.net.httpserver.HttpExchange;
import org.slf4j.Logger;
import org.slf4j.LoggerFactory;

import java.io.IOException;
import java.time.Instant;
import java.time.format.DateTimeFormatter;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.regex.Pattern;

/**
 * {@code GET /api/analytics?range=} and {@code GET /api/activity?limit=}. It decodes, calls the insights service and
 * encodes the answer. Same statuses and bodies as the Go service.
 */
final class InsightsApi {
    static final String ANALYTICS_PATH = "/api/analytics";
    static final String ACTIVITY_PATH = "/api/activity";
    private static final Logger LOG = LoggerFactory.getLogger(InsightsApi.class);
    /** What Go's strconv.Atoi reads: ASCII digits with an optional sign. */
    private static final Pattern WHOLE_NUMBER = Pattern.compile("[+-]?[0-9]+");

    private final ApiSupport api;
    private final Insights.Service insights;

    /** With a null service both paths answer 503. */
    InsightsApi(ApiSupport api, Insights.Service insights) {
        this.api = api;
        this.insights = insights;
    }

    void analytics(HttpExchange x) throws IOException {
        if (!allowed(x)) {
            return;
        }
        Insights.Range range;
        try {
            range = Insights.parseRange(Query.parse(x.getRequestURI().getRawQuery()).getOrDefault("range", ""));
        } catch (Insights.InvalidQueryException e) {
            api.error(x, 400, e.getMessage());
            return;
        }
        Insights.Analytics result;
        try {
            result = insights.analytics(range);
        } catch (RuntimeException e) {
            fail(x, "analytics", e);
            return;
        }
        api.reply(x, 200, toMap(result));
    }

    void activity(HttpExchange x) throws IOException {
        if (!allowed(x)) {
            return;
        }
        String raw = Query.parse(x.getRequestURI().getRawQuery()).getOrDefault("limit", "");
        long requested = 0;
        if (!raw.isEmpty()) {
            Long parsed = wholeNumber(raw);
            if (parsed == null) {
                api.error(x, 400, "limit must be a whole number from 1 to 200");
                return;
            }
            requested = parsed;
        }
        int limit;
        try {
            limit = Insights.parseLimit(requested);
        } catch (Insights.InvalidQueryException e) {
            api.error(x, 400, e.getMessage());
            return;
        }
        List<Insights.Entry> entries;
        try {
            entries = insights.activity(limit);
        } catch (RuntimeException e) {
            fail(x, "activity", e);
            return;
        }
        api.reply(x, 200, Map.of("entries", entries.stream().map(InsightsApi::toMap).toList()));
    }

    /** The checks both paths share, in Go's order: caller, availability, method. Answers itself when not allowed. */
    private boolean allowed(HttpExchange x) throws IOException {
        if (!api.authorised(x)) {
            return false;
        }
        if (insights == null) {
            api.error(x, 503, "insights are not available");
            return false;
        }
        if (!"GET".equals(x.getRequestMethod())) {
            api.methodNotAllowed(x, "GET");
            return false;
        }
        return true;
    }

    private static Long wholeNumber(String raw) {
        if (!WHOLE_NUMBER.matcher(raw).matches()) {
            return null;
        }
        try {
            return Long.parseLong(raw);
        } catch (NumberFormatException e) {
            return null; // too large, which Go reports the same way
        }
    }

    private void fail(HttpExchange x, String what, RuntimeException e) throws IOException {
        LOG.error("{} failed error={}", what, e.getMessage());
        api.error(x, 500, "internal error");
    }

    private static Map<String, Object> toMap(Insights.Analytics a) {
        Map<String, Object> out = new LinkedHashMap<>();
        out.put("range", a.range().label());
        out.put("from", time(a.from()));
        out.put("to", time(a.to()));
        out.put("bucketSeconds", a.bucketSeconds());
        out.put("totals", a.totals());
        out.put("attention", toMap(a.attention()));
        out.put("series", a.series().stream().map(InsightsApi::toMap).toList());
        out.put("topSources", a.topSources());
        out.put("topRepositories", a.topRepositories());
        out.put("topEvents", a.topEvents());
        return out;
    }

    private static Map<String, Object> toMap(Insights.Attention a) {
        Map<String, Object> out = new LinkedHashMap<>();
        out.put("interruptions", a.interruptions());
        out.put("heldBack", a.heldBack());
        // Go writes a whole number without ".0".
        double percent = a.heldBackPercent();
        out.put("heldBackPercent", percent == Math.rint(percent) ? (Object) (long) percent : (Object) percent);
        out.put("readCount", a.readCount());
        out.put("medianReadSeconds", a.medianReadSeconds());
        out.put("acknowledged", a.acknowledged());
        out.put("resolved", a.resolved());
        out.put("openCritical", a.openCritical());
        return out;
    }

    private static Map<String, Object> toMap(Insights.Bucket b) {
        Map<String, Object> out = new LinkedHashMap<>();
        out.put("start", time(b.start()));
        out.put("critical", b.critical());
        out.put("high", b.high());
        out.put("normal", b.normal());
        out.put("low", b.low());
        return out;
    }

    private static Map<String, Object> toMap(Insights.Entry e) {
        Map<String, Object> out = new LinkedHashMap<>();
        out.put("at", time(e.at()));
        out.put("kind", e.kind());
        putIfNotEmpty(out, "step", e.step());
        putIfNotEmpty(out, "detail", e.detail());
        out.put("eventId", e.eventId());
        out.put("source", e.source());
        out.put("eventType", e.eventType());
        putIfNotEmpty(out, "repository", e.repository());
        out.put("priority", e.priority());
        putIfNotEmpty(out, "outcome", e.outcome());
        putIfNotEmpty(out, "reason", e.reason());
        return out;
    }

    private static void putIfNotEmpty(Map<String, Object> m, String key, String value) {
        if (!value.isEmpty()) {
            m.put(key, value);
        }
    }

    private static String time(Instant t) {
        return DateTimeFormatter.ISO_INSTANT.format(t);
    }
}
