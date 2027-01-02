package com.agentpulse.notification.application;

import com.agentpulse.notification.domain.Event;
import com.agentpulse.notification.domain.Rule;
import com.agentpulse.notification.infrastructure.MemoryStores;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;

import java.util.List;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;

/** The order of the locked rules decides the class of an event, so the service keeps it. */
class RulesOrderGuardTest {
    private MemoryStores.Rules store;
    private PolicyEngine engine;
    private RulesService service;
    private Rule crit;
    private Rule broad;

    private static Rule locked(String name, String eventType, String cls) {
        return new Rule("", name, "", new Rule.Condition("github", eventType, ""),
                new Rule.Outcome(cls, name + " reason", false), false, true);
    }

    @BeforeEach
    void setUp() {
        store = new MemoryStores.Rules();
        engine = new PolicyEngine(List.of());
        // A locked critical rule, and a broader locked standard rule below it.
        service = new RulesService(store, engine, List.of(
                locked("crit", "security_advisory", "critical"), locked("broad", "", "standard")));
        crit = service.list().get(0);
        broad = service.list().get(1);
    }

    private String classOf(String eventType) {
        return engine.evaluate(new Event("e", "github", eventType, "acme/api", null))
                .map(d -> d.attentionClass()).orElse("none");
    }

    @Test
    void reorderRefusesASwapOfLockedRules() {
        assertEquals("invalid rule: locked rules must keep their order",
                assertThrows(RulesService.InvalidException.class,
                        () -> service.reorder(List.of(broad.id(), crit.id()))).getMessage());
        assertEquals(List.of("crit", "broad"), store.list().stream().map(Rule::name).toList());
        assertEquals("critical", classOf("security_advisory"));
    }

    @Test
    void reorderKeepsTheSameLockedOrder() {
        Rule made = service.create(new Rule("", "mine", "", new Rule.Condition("github", "push", ""),
                new Rule.Outcome("background", "r", false), false, false));
        service.reorder(List.of(crit.id(), broad.id(), made.id()));
        assertEquals(List.of("crit", "broad", "mine"), service.list().stream().map(Rule::name).toList());
    }

    @Test
    void aStoredListWithLockedRulesInAnotherOrderIsRefusedOnReloadAndSave() {
        store.replace(List.of(broad, crit));
        assertThrows(RulesService.SuspectRulesException.class, service::refresh);
        assertTrue(service.refused());
        assertEquals("critical", classOf("security_advisory"));
        assertThrows(RulesService.SuspectRulesException.class, () -> service.create(
                new Rule("", "mine", "", new Rule.Condition("github", "push", ""),
                        new Rule.Outcome("background", "r", false), false, false)));
        assertEquals("critical", classOf("security_advisory"));

        store.replace(List.of(crit, broad));
        service.refresh();
        assertFalse(service.refused());
    }

    @Test
    void aCriticalEventKeepsItsClassWithABroadLockedStandardRule() {
        assertEquals("critical", classOf("security_advisory"));
        assertEquals("standard", classOf("push"));
    }

    @Test
    void aNewLockedRuleAboveTheCriticalRuleIsRefusedOnReload() {
        Rule newBroad = locked("new-broad", "", "standard").withId("nb");
        store.replace(List.of(newBroad, crit, broad));
        assertThrows(RulesService.SuspectRulesException.class, service::refresh);
        assertTrue(service.refused());
        assertEquals("critical", classOf("security_advisory"));

        store.replace(List.of(crit, broad, newBroad));
        service.refresh();
        assertFalse(service.refused());
    }

    @Test
    void aDuplicateRuleNameIsRefusedOnReloadWhereverItSits() {
        Rule dup = new Rule("d1", "CRIT", "", new Rule.Condition("ci", "", ""),
                new Rule.Outcome("background", "r", false), false, false);
        for (List<Rule> list : List.of(List.of(crit, broad, dup), List.of(crit, dup, broad))) {
            store.replace(list);
            assertThrows(RulesService.SuspectRulesException.class, service::refresh);
            assertTrue(service.refused());
            assertEquals("critical", classOf("security_advisory"));
        }
    }
}
