package com.agentpulse.notification.application;

import com.fasterxml.jackson.databind.JsonNode;
import com.fasterxml.jackson.databind.ObjectMapper;
import org.junit.jupiter.api.Test;

import java.nio.file.Files;
import java.nio.file.Path;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertTrue;

/** The number, masking and text rules for text messages, held to the fixture the Go service also reads. */
class SmsTest {
    static final Path FIXTURE = Path.of("../../docs/contract/providers/sms-http.json");

    static JsonNode fixture() throws Exception {
        return new ObjectMapper().readTree(Files.readString(FIXTURE));
    }

    @Test
    void numbersAreE164() {
        for (String ok : new String[] {"+14155550100", "+447911123456"}) {
            assertTrue(Sms.validNumber(ok), ok);
        }
        for (String bad : new String[] {"", "14155550100", "+0123456789", "+1415 555 0100", "+1", "+1415555010011111",
                "+1415555010a", "+14155550100\n"}) {
            assertFalse(Sms.validNumber(bad), bad);
        }
        assertFalse(Sms.validNumber(null));
    }

    @Test
    void maskingMatchesTheSharedFixture() throws Exception {
        for (JsonNode c : fixture().get("mask")) {
            assertEquals(c.get("masked").asText(), Sms.mask(c.get("number").asText()), c.get("number").asText());
        }
        assertEquals("***", Sms.mask(null));
    }

    @Test
    void textFoldingAndTheCutMatchTheSharedFixture() throws Exception {
        for (JsonNode c : fixture().get("text")) {
            assertEquals(c.get("text").asText(), Sms.text(c.get("title").asText(), c.get("message").asText()),
                    c.get("name").asText());
        }
    }

    @Test
    void aCombiningCharacterCountsAsItsOwnCodePointLikeGoRunes() {
        // 'e' + U+0301 is two code points, so 160 of them is exactly 320 and is kept; one more is cut.
        String pair = "e\u0301";
        String kept = Sms.text("", pair.repeat(159) + "e");
        assertTrue(kept.codePointCount(0, kept.length()) <= Sms.MAX_CHARS);
        String cut = Sms.text("t", pair.repeat(200));
        assertEquals(Sms.MAX_CHARS, cut.codePointCount(0, cut.length()));
        assertTrue(cut.endsWith("…"));
    }
}
