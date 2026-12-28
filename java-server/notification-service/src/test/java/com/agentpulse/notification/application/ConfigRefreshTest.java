package com.agentpulse.notification.application;

import com.agentpulse.notification.application.Fakes.RecordingProvider;
import com.agentpulse.notification.application.Fakes.RecordingRepository;
import com.agentpulse.notification.application.Ports.RuleStore;
import com.agentpulse.notification.domain.Event;
import com.agentpulse.notification.domain.Predicate;
import com.agentpulse.notification.domain.Rule;
import com.agentpulse.notification.domain.Status;
import com.agentpulse.notification.infrastructure.FeedbackStores;
import com.agentpulse.notification.infrastructure.MemoryStores;
import org.junit.jupiter.api.Test;

import java.time.Clock;
import java.time.Duration;
import java.time.Instant;
import java.time.ZoneOffset;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.TimeUnit;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;

/** Milestone 48c: two replicas over one store, and what a reload must never do. */
class ConfigRefreshTest {
    private static final Rule ADVISORY = new Rule("", "advisory", "", new Rule.Condition("github", "security_advisory", ""),
            new Rule.Outcome("critical", "security vulnerability detected", false), false, true);
    private static final Rule DEPLOYS = new Rule("", "deploys", "", new Rule.Condition("github", "deploy_failed", ""),
            new Rule.Outcome("critical", "", false), false, false);
    private final Clock clock = Clock.fixed(Instant.parse("2026-01-01T00:00:00Z"), ZoneOffset.UTC);

    /** One rule store two services use, with a switch to make reads fail or lie. */
    private static final class SharedRules implements RuleStore {
        final MemoryStores.Rules inner = new MemoryStores.Rules();
        RuntimeException failure;
        List<Rule> lie;

        @Override
        public List<Rule> list() {
            if (failure != null) {
                throw failure;
            }
            return lie != null ? lie : inner.list();
        }

        @Override
        public void replace(List<Rule> rules) {
            inner.replace(rules);
        }
    }

    private static final class SharedOverrides implements Overrides.Store {
        final FeedbackStores.MemoryOverrides inner = new FeedbackStores.MemoryOverrides();
        boolean down;

        @Override
        public List<Overrides.Override> load() {
            if (down) {
                throw new IllegalStateException("down");
            }
            return inner.load();
        }

        @Override
        public Overrides.Override save(Overrides.Override o) {
            return inner.save(o);
        }

        @Override
        public void delete(String id) {
            inner.delete(id);
        }
    }

    private static String classOf(PolicyEngine engine, String eventType) {
        return engine.evaluate(new Event("e", "github", eventType, "acme/api", null)).map(d -> d.attentionClass())
                .orElse("none");
    }

    private static void await(java.util.function.BooleanSupplier condition) throws InterruptedException {
        CountDownLatch never = new CountDownLatch(1);
        for (int i = 0; i < 2000 && !condition.getAsBoolean(); i++) {
            never.await(5, TimeUnit.MILLISECONDS);
        }
        assertTrue(condition.getAsBoolean(), "the change did not arrive");
    }

    @Test
    void aChangeOnOneReplicaIsAppliedOnAnotherWithinTheInterval() throws Exception {
        SharedRules rules = new SharedRules();
        SharedOverrides choices = new SharedOverrides();
        PolicyEngine engineA = new PolicyEngine(List.of());
        PolicyEngine engineB = new PolicyEngine(List.of());
        RulesService a = new RulesService(rules, engineA, List.of(ADVISORY));
        RulesService b = new RulesService(rules, engineB, List.of(ADVISORY));
        Overrides.Service overridesA = new Overrides.Service(choices, clock);
        Overrides.Service overridesB = new Overrides.Service(choices, clock);
        ConfigRefresh refresh = new ConfigRefresh(Duration.ofMillis(5),
                Map.of("rules", b::refresh, "overrides", overridesB::refresh));
        refresh.start();
        try {
            a.create(DEPLOYS);
            overridesA.upsert(new Overrides.Override("", "github", "", "", Overrides.NEVER, "ann", "", null));
            assertEquals("critical", classOf(engineA, "deploy_failed"), "the replica that made the change applies it at once");
            await(() -> classOf(engineB, "deploy_failed").equals("critical"));
            await(() -> overridesB.list().size() == 1);
        } finally {
            refresh.stop();
        }
    }

    @Test
    void aZeroIntervalStartsNothing() throws Exception {
        CountDownLatch ran = new CountDownLatch(1);
        ConfigRefresh off = new ConfigRefresh(Duration.ZERO, Map.of("x", () -> {
            ran.countDown();
            return false;
        }));
        off.start();
        assertFalse(ran.await(50, TimeUnit.MILLISECONDS));
        off.stop();
    }

    @Test
    void aFailingReloadDoesNotStopTheSchedule() throws Exception {
        CountDownLatch runs = new CountDownLatch(3);
        ConfigRefresh refresh = new ConfigRefresh(Duration.ofMillis(5), Map.of("x", () -> {
            runs.countDown();
            throw new IllegalStateException("down");
        }));
        refresh.start();
        try {
            assertTrue(runs.await(5, TimeUnit.SECONDS));
        } finally {
            refresh.stop();
        }
    }

    @Test
    void refreshReportsAChangeOnlyWhenTheContentChanged() {
        SharedRules rules = new SharedRules();
        RulesService a = new RulesService(rules, new PolicyEngine(List.of()), List.of(ADVISORY));
        PolicyEngine engineB = new PolicyEngine(List.of());
        RulesService b = new RulesService(rules, engineB, List.of(ADVISORY));
        assertFalse(b.refresh());
        String id = a.create(DEPLOYS).id();
        assertTrue(b.refresh());
        a.delete(id);
        assertTrue(b.refresh());
        assertEquals("none", classOf(engineB, "deploy_failed"));
    }

    @Test
    void aStoreFailureKeepsTheLastGoodSets() {
        SharedRules rules = new SharedRules();
        SharedOverrides choices = new SharedOverrides();
        PolicyEngine engine = new PolicyEngine(List.of());
        RulesService service = new RulesService(rules, engine, List.of(ADVISORY));
        Overrides.Service overrides = new Overrides.Service(choices, clock);
        overrides.upsert(new Overrides.Override("", "github", "", "", Overrides.NEVER, "ann", "", null));
        assertFalse(overrides.refresh());
        rules.failure = new IllegalStateException("down");
        choices.down = true;
        assertThrows(IllegalStateException.class, service::refresh);
        assertThrows(IllegalStateException.class, overrides::refresh);
        assertEquals("critical", classOf(engine, "security_advisory"));
        assertEquals(1, overrides.list().size());
    }

    @Test
    void aReloadWithoutTheLockedRulesIsIgnoredAndCriticalEventsAreStillDeliveredInline() {
        Rule unlocked = new Rule("", "advisory", "", ADVISORY.when(), ADVISORY.then(), false, false);
        Rule disabled = new Rule("", "advisory", "", ADVISORY.when(), ADVISORY.then(), true, true);
        Rule weakened = new Rule("", "advisory", "", ADVISORY.when(),
                new Rule.Outcome("background", "security vulnerability detected", false), false, true);
        Rule narrowed = new Rule("", "advisory", "", new Rule.Condition("github", "security_advisory", "none/at-all"),
                ADVISORY.then(), false, true);
        for (List<Rule> bad : List.of(List.<Rule>of(), List.of(DEPLOYS), List.of(unlocked), List.of(disabled),
                List.of(weakened), List.of(narrowed))) {
            SharedRules rules = new SharedRules();
            PolicyEngine engine = new PolicyEngine(List.of());
            RulesService service = new RulesService(rules, engine, List.of(ADVISORY));
            rules.lie = bad;
            assertThrows(RulesService.SuspectRulesException.class, service::refresh);

            List<String> order = new ArrayList<>();
            RecordingProvider provider = new RecordingProvider(order);
            Event decided = new Pipeline(engine, provider, new RecordingRepository(order))
                    .handle(Fakes.event("c1", "security_advisory"));
            assertEquals("critical", decided.getAttentionClass());
            assertEquals(Status.SENT, decided.getDecisionState().getStatus());
            assertEquals(List.of("deliver", "save"), order);
        }
    }

    @Test
    void aNumberReadBackAsAnotherTypeIsStillTheSameLockedRule() {
        SharedRules rules = new SharedRules();
        Rule seeded = locked(5.0);
        RulesService service = new RulesService(rules, new PolicyEngine(List.of()), List.of(seeded));
        rules.lie = List.of(locked(5));
        service.refresh(); // no SuspectRulesException
    }

    private static Rule lockedOn(String op, Object value) {
        return new Rule("7", "payload", "", new Rule.Condition("github", "", "", List.of(new Predicate("x", op, value))),
                new Rule.Outcome("critical", "payload alert", false), false, true);
    }

    @Test
    void aLockedPredicateThatChangesTypeIsSuspect() {
        record Change(String op, Object seeded, Object stored, Map<String, Object> payload) {}
        for (Change change : List.of(new Change("eq", true, "true", Map.of("x", true)),
                new Change("exists", false, "false", Map.of()))) {
            SharedRules rules = new SharedRules();
            PolicyEngine engine = new PolicyEngine(List.of());
            RulesService service = new RulesService(rules, engine, List.of(lockedOn(change.op(), change.seeded())));
            rules.lie = List.of(lockedOn(change.op(), change.stored()));
            assertThrows(RulesService.SuspectRulesException.class, service::refresh, change.op());
            Event event = Fakes.event("c1", "push", new java.util.LinkedHashMap<>(change.payload()));
            assertEquals("critical", engine.evaluate(event).map(d -> d.attentionClass()).orElse("none"), change.op());
        }
    }

    /** A predicate such as exists may have no value at all; the guard must accept that unchanged. */
    @Test
    void aLockedPredicateWithoutAValueIsNotSuspect() {
        SharedRules rules = new SharedRules();
        RulesService service = new RulesService(rules, new PolicyEngine(List.of()), List.of(lockedOn("exists", null)));
        rules.lie = List.of(lockedOn("exists", null));
        assertFalse(service.refresh());
    }

    @Test
    void aCriticalEventIgnoresAReloadedOverride() {
        SharedOverrides choices = new SharedOverrides();
        Overrides.Service a = new Overrides.Service(choices, clock);
        Overrides.Service b = new Overrides.Service(choices, clock);
        a.upsert(new Overrides.Override("", "github", "", "", Overrides.NEVER, "ann", "", null));
        assertTrue(b.refresh());

        List<String> order = new ArrayList<>();
        Event decided = new Pipeline(Fakes.engine(), new RecordingProvider(order), new RecordingRepository(order))
                .withOverrides(b)
                .handle(Fakes.event("c1", "security_advisory"));
        assertEquals("critical", decided.getAttentionClass());
        assertEquals(Status.SENT, decided.getDecisionState().getStatus());
        assertEquals(List.of("deliver", "save"), order);
    }

    private static Rule locked(Object value) {
        return new Rule("9", "big", "", new Rule.Condition("github", "", "", List.of(new Predicate("amount", "gt", value))),
                new Rule.Outcome("critical", "big", false), false, true);
    }
}
