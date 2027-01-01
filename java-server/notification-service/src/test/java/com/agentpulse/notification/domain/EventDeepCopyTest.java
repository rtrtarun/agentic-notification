package com.agentpulse.notification.domain;

import org.junit.jupiter.api.Test;

import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertNotSame;

class EventDeepCopyTest {
    @Test
    @SuppressWarnings("unchecked")
    void aDeepCopySharesNoPayloadStructure() {
        Map<String, Object> inner = new LinkedHashMap<>(Map.of("k", "v"));
        List<Object> list = new ArrayList<>(List.of("a", new LinkedHashMap<>(Map.of("x", 1))));
        Map<String, Object> payload = new LinkedHashMap<>();
        payload.put("inner", inner);
        payload.put("list", list);
        Event original = new Event("e1", "github", "push", "acme/api", payload);
        DecisionState state = new DecisionState("r", "");
        state.setStatus("sending");
        original.setDecisionState(state);

        Event copy = original.deepCopy();
        inner.put("k", "changed");
        ((Map<String, Object>) list.get(1)).put("x", 2);
        original.getDecisionState().setStatus("sent");

        assertNotSame(original.getPayload(), copy.getPayload());
        assertEquals("v", ((Map<String, Object>) copy.getPayload().get("inner")).get("k"));
        assertEquals(1, ((Map<String, Object>) ((List<Object>) copy.getPayload().get("list")).get(1)).get("x"));
        assertEquals("sending", copy.getDecisionState().getStatus());
    }
}
