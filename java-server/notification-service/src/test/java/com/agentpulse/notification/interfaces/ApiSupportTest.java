package com.agentpulse.notification.interfaces;

import com.fasterxml.jackson.core.exc.StreamConstraintsException;
import org.junit.jupiter.api.Test;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertNotNull;
import static org.junit.jupiter.api.Assertions.assertThrows;

class ApiSupportTest {
    /** Request bodies are bounded in depth before anything walks them, so recursion over a payload is bounded. */
    @Test
    void requestBodiesKeepJacksonsNestingLimit() throws Exception {
        assertEquals(1000, ApiSupport.JSON.getFactory().streamReadConstraints().getMaxNestingDepth());
        assertNotNull(ApiSupport.JSON.readTree(nested(1000)));
        assertThrows(StreamConstraintsException.class, () -> ApiSupport.JSON.readTree(nested(1001)));
    }

    private static String nested(int depth) {
        return "{\"\\u0000\":".repeat(depth) + "1" + "}".repeat(depth);
    }
}
