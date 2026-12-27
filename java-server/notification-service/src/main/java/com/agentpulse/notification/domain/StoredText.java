package com.agentpulse.notification.domain;

import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.TreeMap;

/**
 * Makes event text storable, at ingest only. PostgreSQL cannot store U+0000 in TEXT or JSONB, so an event carrying
 * one could never be saved and every retry would fail the same way, critical ones included: the character is removed
 * (owner decision, 2026-12-27; the Go service's {@code pkg/event/nul.go}). An unpaired surrogate, which only a JSON
 * escape can bring in, becomes U+FFFD: Go's JSON decoder does that by itself and Jackson does not.
 *
 * <p>Identifiers (event, trace and parent event ids) are never changed: removing a character could make one id equal
 * another and turn a new event into a "duplicate". The endpoints that accept identifiers refuse U+0000 in them.
 */
public final class StoredText {
    private static final int REPLACEMENT = 0xFFFD;

    private StoredText() {}

    /** {@code s} without U+0000 and with unpaired surrogates replaced; {@code s} itself when there is neither. */
    public static String clean(String s) {
        return s == null ? null : rewrite(s, true);
    }

    /**
     * {@code map} with every key and string value cleaned, at any depth; numbers, booleans and nulls are untouched.
     * A map with nothing to change is returned as it is; otherwise the parts that change are copied and {@code map}
     * itself is never modified.
     *
     * <p>When two keys of one object become equal by removing U+0000, the key that had none wins; among keys that all
     * carried it, the first in code point order wins. Keys made equal by replacing surrogates keep the last value in
     * document order, as duplicate keys do in Go's decoder.
     */
    @SuppressWarnings("unchecked")
    public static Map<String, Object> clean(Map<String, Object> map) {
        return map == null ? null : (Map<String, Object>) cleanValue(map);
    }

    /**
     * Whether {@code s} has text now and would have none without U+0000. An empty rule condition or override field
     * matches everything, so the callers refuse such a value: the removal must never widen a rule. {@code blank}
     * says what the caller treats as empty.
     */
    public static boolean emptiedByClean(String s, java.util.function.Predicate<String> blank) {
        return s != null && !blank.test(s) && blank.test(clean(s));
    }

    /** The event with its source, type, repository, agent name and payload cleaned. Identifiers are left alone. */
    public static Event clean(Event event) {
        String source = clean(event.getSource());
        String eventType = clean(event.getEventType());
        String repository = clean(event.getRepository());
        String agentName = clean(event.getAgentName());
        Map<String, Object> payload = clean(event.getPayload());
        if (source == event.getSource() && eventType == event.getEventType() && repository == event.getRepository()
                && agentName == event.getAgentName() && payload == event.getPayload()) {
            return event;
        }
        return event.withText(source, eventType, repository, agentName, payload);
    }

    /** Returns the same instance when nothing in the value changes. */
    private static Object cleanValue(Object value) {
        if (value instanceof String s) {
            return clean(s);
        }
        if (value instanceof Map<?, ?> m) {
            return cleanMap(m);
        }
        if (value instanceof List<?> l) {
            return cleanList(l);
        }
        return value;
    }

    private static Map<?, ?> cleanMap(Map<?, ?> map) {
        boolean changed = false;
        // First what Go's decoder does (surrogates in keys, the last duplicate wins), then the U+0000 rule.
        Map<String, Object> decoded = new LinkedHashMap<>();
        for (Map.Entry<?, ?> e : map.entrySet()) {
            String key = (String) e.getKey();
            String repaired = rewrite(key, false);
            Object value = cleanValue(e.getValue());
            changed |= repaired != key || value != e.getValue();
            decoded.put(repaired, value);
        }
        Map<String, Object> out = new LinkedHashMap<>();
        Map<String, Object> dirty = new TreeMap<>(StoredText::byCodePoint);
        decoded.forEach((key, value) -> {
            if (key.indexOf('\0') >= 0) {
                dirty.put(key, value);
            } else {
                out.put(key, value);
            }
        });
        if (!changed && dirty.isEmpty()) {
            return map;
        }
        dirty.forEach((key, value) -> {
            String stripped = clean(key);
            if (!out.containsKey(stripped)) {
                out.put(stripped, value);
            }
        });
        return out;
    }

    private static List<?> cleanList(List<?> list) {
        List<Object> out = null;
        for (int i = 0; i < list.size(); i++) {
            Object value = cleanValue(list.get(i));
            if (value == list.get(i)) {
                continue;
            }
            if (out == null) {
                out = new ArrayList<>(list);
            }
            out.set(i, value);
        }
        return out == null ? list : out;
    }

    /** Surrogate pairs are read from the text as it was, so removing U+0000 never joins two unpaired halves. */
    private static String rewrite(String s, boolean stripNul) {
        StringBuilder out = null;
        for (int i = 0; i < s.length(); ) {
            int c = s.codePointAt(i); // an unpaired surrogate comes back as itself
            int width = Character.charCount(c);
            boolean drop = stripNul && c == 0;
            boolean unpaired = c >= Character.MIN_SURROGATE && c <= Character.MAX_SURROGATE;
            if (out == null && (drop || unpaired)) {
                out = new StringBuilder(s.length()).append(s, 0, i);
            }
            if (out != null && !drop) {
                out.appendCodePoint(unpaired ? REPLACEMENT : c);
            }
            i += width;
        }
        return out == null ? s : out.toString();
    }

    /** Go's string order (UTF-8 bytes); Java's own compares UTF-16 units, which differs above U+FFFF. */
    private static int byCodePoint(String a, String b) {
        for (int i = 0; i < a.length() && i < b.length(); ) {
            int x = a.codePointAt(i);
            int y = b.codePointAt(i);
            if (x != y) {
                return Integer.compare(x, y);
            }
            i += Character.charCount(x);
        }
        return Integer.compare(a.length(), b.length());
    }
}
