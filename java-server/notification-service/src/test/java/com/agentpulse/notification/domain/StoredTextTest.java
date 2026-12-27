package com.agentpulse.notification.domain;

import com.fasterxml.jackson.core.type.TypeReference;
import com.fasterxml.jackson.databind.ObjectMapper;
import org.junit.jupiter.api.Test;

import java.time.Duration;
import java.util.ArrayList;
import java.util.Arrays;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertNull;
import static org.junit.jupiter.api.Assertions.assertSame;
import static org.junit.jupiter.api.Assertions.assertTimeoutPreemptively;

class StoredTextTest {
    private static Map<String, Object> map(Object... pairs) {
        Map<String, Object> m = new LinkedHashMap<>();
        for (int i = 0; i < pairs.length; i += 2) {
            m.put((String) pairs[i], pairs[i + 1]);
        }
        return m;
    }

    @Test
    void cleansKeysAndValuesAtAnyDepthWithoutChangingTheInput() {
        List<Object> list = new ArrayList<>(Arrays.asList("x\0y", 1.5, true, null, map("\0k", "\0")));
        Map<String, Object> in = map("ti\0tle", "da\0ta\0", "nested", map("a\0", list), "number", 7,
                "literal", "\\u0000 stays: it is six characters, not U+0000");

        assertEquals(map("title", "data", "nested", map("a", Arrays.asList("xy", 1.5, true, null, map("k", ""))),
                "number", 7, "literal", "\\u0000 stays: it is six characters, not U+0000"), StoredText.clean(in));
        assertEquals("da\0ta\0", in.get("ti\0tle"));
        assertEquals("x\0y", list.get(0));
    }

    @Test
    void returnsTheSameInstanceWhenThereIsNothingToChange() {
        Map<String, Object> in = map("a", List.of("b", map("c", 1.0)), "emoji", "\uD83D\uDE00");
        assertSame(in, StoredText.clean(in));
        Event event = new Event("e", "github", "push", "acme/api", in);
        assertSame(event, StoredText.clean(event));
        assertNull(StoredText.clean((Map<String, Object>) null));
        assertNull(StoredText.clean((String) null));
    }

    @Test
    void keyCollisionsAreDeterministic() {
        assertEquals(map("a", "clean", "b", "first"),
                StoredText.clean(map("a\0", "dirty", "a", "clean", "b\0", "second", "\0b", "first")));
        // Code point order, as Go compares strings: U+FFFF comes before U+10000, although not in UTF-16.
        assertEquals(map("\uD800\uDC00\uFFFF", "lower"),
                StoredText.clean(map("\uD800\uDC00\0\uFFFF", "higher", "\0\uD800\uDC00\uFFFF", "lower")));
        assertEquals(map("k\uFFFF", "lower"), StoredText.clean(map("k\0\uFFFF", "lower")));
    }

    /** Each value is cleaned once: cleaning a dirty key's value again at every level would take 2^1000 steps. */
    @Test
    void deeplyNestedDirtyKeysAreCleanedInLinearTime() {
        Map<String, Object> in = map("k", "v\0");
        Map<String, Object> want = map("k", "v");
        for (int i = 0; i < 1000; i++) {
            in = map("\0", in);
            want = map("", want);
        }
        Map<String, Object> deep = in;
        Map<String, Object> out = assertTimeoutPreemptively(Duration.ofSeconds(5), () -> StoredText.clean(deep));
        assertEquals(want, out);
    }

    @Test
    void unpairedSurrogatesBecomeTheReplacementCharacter() throws Exception {
        assertEquals("\uFFFD", StoredText.clean("\uD800"));
        assertEquals("a\uFFFDb", StoredText.clean("a\uDC00b"));
        assertEquals("\uFFFD\uFFFD", StoredText.clean("\uDC00\uD800"));
        assertEquals("\uFFFD\uD83D\uDE00", StoredText.clean("\uD83D\uD83D\uDE00"));
        assertEquals("\uFFFD\uFFFD", StoredText.clean("\uD800\0\uDC00"), "removing U+0000 must not join two halves");
        // Go's decoder makes both keys U+FFFD, and the last duplicate wins.
        assertEquals(map("\uFFFD", "last"), StoredText.clean(map("\uD800", "first", "\uD801", "last")));

        // Jackson keeps unpaired surrogates from JSON escapes, in values and in keys.
        Map<String, Object> parsed = new ObjectMapper().readValue(
                "{\"k\\ud800\":\"v\\udc00\"}".getBytes(), new TypeReference<Map<String, Object>>() {});
        assertEquals(map("k\uD800", "v\uDC00"), parsed);
        assertEquals(map("k\uFFFD", "v\uFFFD"), StoredText.clean(parsed));
    }

    @Test
    void cleansTheTextOfAnEventAndKeepsItsIdentifiers() {
        Event in = new Event("i\0", "c\0", "d\0", "e\0", map("g\0", "h\0"));
        in.setTraceId("t\0");
        in.setParentEventId("p\0");
        in.setAgentName("f\0");

        Event out = StoredText.clean(in);

        assertEquals(List.of("i\0", "t\0", "p\0"), List.of(out.getId(), out.getTraceId(), out.getParentEventId()));
        assertEquals(List.of("c", "d", "e", "f"),
                List.of(out.getSource(), out.getEventType(), out.getRepository(), out.getAgentName()));
        assertEquals(map("g", "h"), out.getPayload());
        assertEquals("c\0", in.getSource());
    }
}
