package com.agentpulse.notification.application;

import com.agentpulse.notification.application.Ports.RuleStore;
import com.agentpulse.notification.domain.Attention;
import com.agentpulse.notification.domain.Event;
import com.agentpulse.notification.domain.Predicate;
import com.agentpulse.notification.domain.Rule;
import com.agentpulse.notification.domain.StoredText;
import org.slf4j.Logger;
import org.slf4j.LoggerFactory;

import java.math.BigDecimal;
import java.security.SecureRandom;
import java.util.ArrayList;
import java.util.Arrays;
import java.util.HashMap;
import java.util.HashSet;
import java.util.HexFormat;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Locale;
import java.util.Map;
import java.util.Set;
import java.util.concurrent.atomic.AtomicBoolean;
import java.util.function.Supplier;
import java.util.stream.Collectors;

/**
 * Lets people manage the Layer 1 rules while the service runs: list, create, edit, delete, reorder and dry-run
 * them. It owns validation and persistence; evaluation stays in {@link PolicyEngine}, and AI is not involved.
 *
 * <p>Locked rules protect critical routing: they cannot be edited, disabled or removed, and they always run before
 * unlocked rules, so a broad rule added later can never capture a security event ahead of them.
 */
public final class RulesService {
    public static final int MAX_RULES = 100;
    private static final int MAX_NAME = 80;
    private static final int MAX_DESCRIPTION = 300;
    private static final int MAX_REASON = 200;
    private static final int MAX_PATTERN = 100;
    private static final SecureRandom RANDOM = new SecureRandom();
    private static final Logger LOG = LoggerFactory.getLogger(RulesService.class);

    /** No rule has this id. */
    public static final class NotFoundException extends RuntimeException {
        public NotFoundException() {
            super("rule not found");
        }
    }

    /** The rule is locked. */
    public static final class LockedException extends RuntimeException {
        public LockedException() {
            super("this rule is locked: it protects critical routing");
        }
    }

    /** The rule or the request is not valid. */
    public static final class InvalidException extends RuntimeException {
        public InvalidException(String detail) {
            super("invalid rule: " + detail);
        }
    }

    private final RuleStore store;
    private final PolicyEngine engine;
    private final Supplier<String> newId;
    private List<Rule> applied = List.of(); // the list the engine holds; guarded by this
    /** True while the last guard check refused the stored rules. */
    private final AtomicBoolean refused = new AtomicBoolean();
    private List<Rule> refusedStored; // the last refused stored list; guarded by this

    /**
     * A stored rule list drops or weakens a locked rule in force, so the service refused it: a reload keeps the rules
     * in force, and a save writes nothing.
     */
    public static final class SuspectRulesException extends RuntimeException {
        public SuspectRulesException() {
            super("the stored rules drop or weaken a locked rule that is in force; repair the stored rules");
        }
    }

    /**
     * Loads the stored rules, seeds them from {@code seed} when the store is empty, adds any locked seed rule that is
     * missing, and hands the result to the engine.
     */
    public RulesService(RuleStore store, PolicyEngine engine, List<Rule> seed) {
        this(store, engine, seed, RulesService::randomId);
    }

    RulesService(RuleStore store, PolicyEngine engine, List<Rule> seed, Supplier<String> newId) {
        this.store = store;
        this.engine = engine;
        this.newId = newId;
        synchronized (this) {
            List<Rule> stored = store.list();
            String early = firstLockedBeforeCritical(seed);
            if (early != null) {
                LOG.warn("the rules file puts a locked rule that is not critical before a locked critical rule rule={}",
                        early);
            }
            List<String> repaired = new ArrayList<>();
            List<Rule> merged = mergeSeed(stored, seed, repaired);
            for (String name : repaired) {
                LOG.warn("a stored locked rule differs from the rules file; the rules file wins rule={}", name);
            }
            if (!repaired.isEmpty() || !sameOrder(merged, stored)) {
                store.replace(merged);
            }
            apply(merged);
        }
    }

    /**
     * The name of the first locked rule in {@code seed} that is not critical and comes before a locked critical
     * rule, or null. Such a rule can match first and demote a critical event.
     */
    private static String firstLockedBeforeCritical(List<Rule> seed) {
        String name = null;
        for (Rule r : seed) {
            if (!r.locked()) {
                continue;
            }
            if ("critical".equals(r.then().attentionClass())) {
                if (name != null) {
                    return name;
                }
            } else if (name == null) {
                name = r.name();
            }
        }
        return null;
    }

    private static String randomId() {
        byte[] b = new byte[8];
        RANDOM.nextBytes(b);
        return HexFormat.of().formatHex(b);
    }

    /**
     * Returns the stored rules, or the seed when nothing is stored. The seed wins for locked rules: a missing locked
     * seed rule is added, and a stored rule of the same name that is unlocked or differs in effect is replaced by
     * the seed rule and keeps its id. The locked rules that the seed names follow the seed order. The names of the
     * replaced rules go to {@code repaired}.
     */
    private List<Rule> mergeSeed(List<Rule> stored, List<Rule> seed, List<String> repaired) {
        List<Rule> list = new ArrayList<>();
        if (stored.isEmpty()) {
            list.addAll(seed);
        } else {
            Set<String> have = new HashSet<>();
            for (Rule r : stored) {
                boolean lockedName = seed.stream().anyMatch(s -> s.locked() && s.name().equalsIgnoreCase(r.name()));
                if (!have.add(r.name().toLowerCase(Locale.ROOT)) && lockedName) {
                    // A second rule with the name of a locked seed rule could demote a critical event.
                    repaired.add(r.name());
                    continue;
                }
                list.add(r);
            }
            for (int i = 0; i < list.size(); i++) {
                Rule r = list.get(i);
                Rule want = seed.stream().filter(s -> s.locked() && s.name().equalsIgnoreCase(r.name()))
                        .findFirst().orElse(null);
                if (want != null && !(r.locked() && effect(r).equals(effect(want)))) {
                    list.set(i, want.withId(r.id()));
                    repaired.add(want.name());
                }
            }
            for (Rule r : seed) {
                if (r.locked() && have.add(r.name().toLowerCase(Locale.ROOT))) {
                    list.add(r);
                }
            }
        }
        Set<String> used = new HashSet<>();
        for (int i = 0; i < list.size(); i++) {
            if (list.get(i).id().isEmpty() || used.contains(list.get(i).id())) {
                list.set(i, list.get(i).withId(newId.get()));
            }
            used.add(list.get(i).id());
        }
        return seedOrder(lockedFirst(list), seed);
    }

    /** Sorts the locked rules by the position of their name among the locked seed rules; others keep their order after. */
    private static List<Rule> seedOrder(List<Rule> list, List<Rule> seed) {
        List<String> names = seed.stream().filter(Rule::locked).map(r -> r.name().toLowerCase(Locale.ROOT)).toList();
        java.util.function.ToIntFunction<Rule> pos = r -> {
            int i = names.indexOf(r.name().toLowerCase(Locale.ROOT));
            return i < 0 ? names.size() : i;
        };
        List<Rule> out = new ArrayList<>(list);
        int locked = 0;
        while (locked < out.size() && out.get(locked).locked()) {
            locked++;
        }
        List<Rule> head = new ArrayList<>(out.subList(0, locked));
        head.sort(java.util.Comparator.comparingInt(pos));
        for (int i = 0; i < locked; i++) {
            out.set(i, head.get(i));
        }
        return out;
    }

    private static List<Rule> lockedFirst(List<Rule> list) {
        List<Rule> out = new ArrayList<>();
        list.stream().filter(Rule::locked).forEach(out::add);
        list.stream().filter(r -> !r.locked()).forEach(out::add);
        return out;
    }

    private static boolean sameOrder(List<Rule> a, List<Rule> b) {
        if (a.size() != b.size()) {
            return false;
        }
        for (int i = 0; i < a.size(); i++) {
            if (!a.get(i).id().equals(b.get(i).id())) {
                return false;
            }
        }
        return true;
    }

    /**
     * Whether the last guard check refused the stored rules. It reads an atomic only, so a metrics scrape never waits
     * for a store read that holds the lock.
     */
    public boolean refused() {
        return refused.get();
    }

    /** The rules in evaluation order. */
    public List<Rule> list() {
        return store.list();
    }

    /** Appends an unlocked rule after the existing ones. */
    public synchronized Rule create(Rule in) {
        List<Rule> stored = store.list();
        List<Rule> list = new ArrayList<>(stored);
        if (list.size() >= MAX_RULES) {
            throw new InvalidException("at most " + MAX_RULES + " rules");
        }
        Rule rule = normalise(in, list, "").withId(newId.get());
        list.add(rule);
        save(stored, list);
        return rule;
    }

    /** Replaces an unlocked rule's content. The id and position stay. */
    public synchronized Rule update(String id, Rule in) {
        List<Rule> stored = store.list();
        List<Rule> list = new ArrayList<>(stored);
        int idx = indexOf(list, id);
        if (idx < 0) {
            throw new NotFoundException();
        }
        if (list.get(idx).locked()) {
            throw new LockedException();
        }
        Rule rule = normalise(in, list, id).withId(id);
        list.set(idx, rule);
        save(stored, list);
        return rule;
    }

    /** Removes an unlocked rule. */
    public synchronized void delete(String id) {
        List<Rule> stored = store.list();
        List<Rule> list = new ArrayList<>(stored);
        int idx = indexOf(list, id);
        if (idx < 0) {
            throw new NotFoundException();
        }
        if (list.get(idx).locked()) {
            throw new LockedException();
        }
        list.remove(idx);
        save(stored, list);
    }

    /**
     * Sets the evaluation order: every rule exactly once, every locked rule before every unlocked one, and the
     * locked rules in the order they have now. The first matching rule decides the class of an event.
     */
    public synchronized void reorder(List<String> ids) {
        List<Rule> list = store.list();
        if (ids.size() != list.size()) {
            throw new InvalidException("send every rule id exactly once");
        }
        Map<String, Rule> byId = new HashMap<>();
        list.forEach(r -> byId.put(r.id(), r));
        List<Rule> out = new ArrayList<>();
        boolean seenUnlocked = false;
        List<String> lockedNow = list.stream().filter(Rule::locked).map(Rule::id).toList();
        List<String> lockedAsked = new ArrayList<>();
        for (String id : ids) {
            Rule r = byId.remove(id);
            if (r == null) {
                throw new InvalidException("unknown or repeated rule id");
            }
            if (r.locked() && seenUnlocked) {
                throw new InvalidException("locked rules must stay above all other rules");
            }
            seenUnlocked = seenUnlocked || !r.locked();
            if (r.locked()) {
                lockedAsked.add(r.id());
            }
            out.add(r);
        }
        if (!lockedNow.equals(lockedAsked)) {
            throw new InvalidException("locked rules must keep their order");
        }
        save(list, out);
    }

    /**
     * Checks {@code next} against the locked rules in force, then stores and applies {@code lockedFirst(next)}.
     * {@code stored} is the list read at the start of the change. A refusal writes nothing. The caller holds the lock.
     */
    private void save(List<Rule> stored, List<Rule> next) {
        guard(stored, next);
        List<Rule> ordered = lockedFirst(next);
        store.replace(ordered);
        apply(ordered);
    }

    /**
     * Checks {@code next} against the locked rules in force. {@code stored} is the list as the store returned it. On
     * a refusal it sets the refused state and warns one time for each different stored list. On a pass it clears the
     * state and logs one information line if the state was set. The caller holds the lock.
     */
    private void guard(List<Rule> stored, List<Rule> next) {
        String missing = firstSuspectLocked(applied, next);
        if (missing != null) {
            refused.set(true);
            if (!stored.equals(refusedStored)) {
                refusedStored = List.copyOf(stored);
                LOG.warn("the stored rules are refused; keeping the rules in force rule={}", missing);
            }
            throw new SuspectRulesException();
        }
        if (refused.getAndSet(false)) {
            LOG.info("the stored rules are accepted again");
        }
        refusedStored = null;
    }

    private synchronized void apply(List<Rule> list) {
        applied = List.copyOf(list);
        engine.setRules(applied);
    }

    /**
     * Reads the stored rules and hands them to the engine when they changed, so a change made by another process
     * applies here. A failed read leaves the rules in force. The method holds the lock across the read: an older
     * list must never overwrite a newer local edit.
     *
     * @return whether the engine got new rules
     * @throws SuspectRulesException when the stored list drops or alters a locked rule in force
     */
    public synchronized boolean refresh() {
        List<Rule> stored = store.list();
        List<Rule> next = lockedFirst(stored);
        guard(stored, next);
        if (next.equals(applied)) {
            return false;
        }
        apply(next);
        return true;
    }

    /**
     * The name of the first locked rule in force that {@code next} drops, unlocks, changes in effect or puts in
     * another relative order, or null. The first matching rule decides the class of an event, so a swap of two
     * locked rules can demote a critical event.
     */
    private static String firstSuspectLocked(List<Rule> inForce, List<Rule> next) {
        String missing = firstMissingLocked(inForce, next);
        if (missing != null) {
            return missing;
        }
        Set<String> names = new HashSet<>();
        for (Rule r : next) {
            // A second rule with the name of a locked rule could hide it.
            if (!names.add(r.name().toLowerCase(java.util.Locale.ROOT))) {
                return r.name();
            }
        }
        Set<String> inForceNames = inForce.stream().filter(Rule::locked)
                .map(r -> r.name().toLowerCase(java.util.Locale.ROOT)).collect(Collectors.toSet());
        String newLocked = null;
        for (Rule r : next) {
            if (!r.locked()) {
                continue;
            }
            if (!inForceNames.contains(r.name().toLowerCase(java.util.Locale.ROOT))) {
                if (newLocked == null) {
                    newLocked = r.name();
                }
            } else if (newLocked != null) {
                // A new locked rule above a locked rule in force could match first and demote a critical event.
                return newLocked;
            }
        }
        List<Rule> want = inForce.stream().filter(Rule::locked).toList();
        List<String> wantNames = want.stream().map(r -> r.name().toLowerCase(java.util.Locale.ROOT)).toList();
        List<String> got = next.stream().filter(Rule::locked)
                .map(r -> r.name().toLowerCase(java.util.Locale.ROOT)).filter(wantNames::contains).toList();
        for (int i = 0; i < wantNames.size(); i++) {
            if (i >= got.size() || !wantNames.get(i).equals(got.get(i))) {
                return want.get(i).name();
            }
        }
        return null;
    }

    /**
     * The name of the first locked rule in force that {@code next} drops, unlocks or changes in effect, or null when
     * every locked rule in force is still there.
     */
    private static String firstMissingLocked(List<Rule> inForce, List<Rule> next) {
        return inForce.stream().filter(Rule::locked).filter(old -> next.stream()
                .noneMatch(r -> r.locked() && r.name().equalsIgnoreCase(old.name()) && effect(r).equals(effect(old))))
                .map(Rule::name).findFirst().orElse(null);
    }

    /** What a rule matches and decides, in a form that does not depend on how a number was read. */
    private static List<Object> effect(Rule r) {
        List<Object> out = new ArrayList<>(List.of(r.disabled(), r.when().source(), r.when().eventType(),
                r.when().repository(), r.then().attentionClass(), r.then().reason(), r.then().adaptive(),
                r.then().channels()));
        for (Predicate p : r.when().payloadMatch()) {
            Object value = p.value() instanceof Number n
                    ? new BigDecimal(n.toString()).stripTrailingZeros() : p.value();
            // The type is kept: true is not "true". The value may be null, which List.of refuses.
            out.add(Arrays.asList(p.field(), p.op(), value));
        }
        return out;
    }

    private static int indexOf(List<Rule> list, String id) {
        for (int i = 0; i < list.size(); i++) {
            if (list.get(i).id().equals(id)) {
                return i;
            }
        }
        return -1;
    }

    /** The name is safe to show; the value is never repeated. */
    private static void refuseEmptied(String name, String value) {
        if (StoredText.emptiedByClean(value, v -> AgentEvents.goTrimSpace(v).isEmpty())) {
            throw new InvalidException(name + " must contain text other than U+0000");
        }
    }

    /** The rule with every text cleaned. The id is not cleaned: the service assigns it. */
    private static Rule stored(Rule r) {
        List<Predicate> predicates = new ArrayList<>();
        for (Predicate p : r.when().payloadMatch()) {
            Object value = p.value() instanceof String s ? StoredText.clean(s) : p.value();
            predicates.add(new Predicate(StoredText.clean(p.field()), StoredText.clean(p.op()), value));
        }
        Rule.Condition when = new Rule.Condition(StoredText.clean(r.when().source()), StoredText.clean(r.when().eventType()),
                StoredText.clean(r.when().repository()), predicates);
        Rule.Outcome then = r.then() == null ? null : new Rule.Outcome(StoredText.clean(r.then().attentionClass()),
                StoredText.clean(r.then().reason()), r.then().adaptive(),
                r.then().channels().stream().map(StoredText::clean).toList());
        return new Rule(r.id(), StoredText.clean(r.name()), StoredText.clean(r.description()), when, then, r.disabled(), r.locked());
    }

    /** Validates a rule from the API. {@code ownId} is the id being edited, so a rule may keep its own name. */
    static Rule normalise(Rule received, List<Rule> existing, String ownId) {
        // An empty condition matches everything, so removing U+0000 must not be what empties one.
        refuseEmptied("when.source", received.when().source());
        refuseEmptied("when.eventType", received.when().eventType());
        refuseEmptied("when.repository", received.when().repository());
        Rule in = stored(received); // U+0000 cannot be stored
        String name = in.name() == null ? "" : in.name().trim();
        String description = in.description().trim();
        String reason = in.then() == null || in.then().reason() == null ? "" : in.then().reason().trim();
        // Go's idea of space: trim() and strip() also drop some control characters, which would widen the condition.
        String source = AgentEvents.goTrimSpace(in.when().source());
        String eventType = AgentEvents.goTrimSpace(in.when().eventType());
        String repository = AgentEvents.goTrimSpace(in.when().repository());
        String attentionClass = in.then() == null ? null : in.then().attentionClass();
        boolean adaptive = in.then() != null && in.then().adaptive();
        List<Predicate> predicates = new ArrayList<>();
        for (Predicate x : in.when().payloadMatch()) {
            predicates.add(new Predicate(x.field().trim(), x.op().trim().toLowerCase(Locale.ROOT), x.value()));
        }
        List<String> channels = new ArrayList<>();
        if (in.then() != null) {
            for (String c : in.then().channels()) {
                channels.add(c == null ? "" : c.trim().toLowerCase(Locale.ROOT));
            }
        }

        if (name.isEmpty() || cp(name) > MAX_NAME) {
            throw new InvalidException("name is required and at most " + MAX_NAME + " characters");
        }
        for (Rule other : existing) {
            if (!other.id().equals(ownId) && other.name().equalsIgnoreCase(name)) {
                throw new InvalidException("a rule named \"" + name + "\" already exists");
            }
        }
        if (cp(description) > MAX_DESCRIPTION) {
            throw new InvalidException("description is at most " + MAX_DESCRIPTION + " characters");
        }
        if (!Attention.isKnown(attentionClass)) {
            throw new InvalidException("attentionClass must be critical, standard or background");
        }
        if (adaptive && Attention.CRITICAL.equals(attentionClass)) {
            throw new InvalidException("a critical rule cannot be adaptive; critical events never reach Attention Intelligence");
        }
        if (reason.isEmpty()) {
            reason = "matched rule " + name;
        }
        if (cp(reason) > MAX_REASON) {
            throw new InvalidException("reason is at most " + MAX_REASON + " characters");
        }
        Map<String, String> patterns = new LinkedHashMap<>();
        patterns.put("source", source);
        patterns.put("eventType", eventType);
        patterns.put("repository", repository);
        for (Map.Entry<String, String> p : patterns.entrySet()) {
            if (cp(p.getValue()) > MAX_PATTERN) {
                throw new InvalidException(p.getKey() + " is at most " + MAX_PATTERN + " characters");
            }
            if (Glob.validate(p.getValue()) != null) {
                throw new InvalidException(p.getKey() + " is not a valid pattern");
            }
        }
        String badPredicate = Predicates.validate(predicates);
        if (badPredicate != null) {
            throw new InvalidException(badPredicate);
        }
        String badChannels = Predicates.validateChannels(attentionClass, channels);
        if (badChannels != null) {
            throw new InvalidException(badChannels);
        }
        // Only seeds and the rules file can lock a rule.
        return new Rule("", name, description, new Rule.Condition(source, eventType, repository, predicates),
                new Rule.Outcome(attentionClass, reason, adaptive, channels), in.disabled(), false);
    }

    private static int cp(String s) {
        return s.codePointCount(0, s.length());
    }

    // ---- dry run ------------------------------------------------------------------------------------------

    /** An event described by the three fields rules look at, plus optional sample content for payload predicates. */
    public record Sample(String source, String eventType, String repository, Map<String, Object> payload) {
        public Sample {
            source = source == null ? "" : source;
            eventType = eventType == null ? "" : eventType;
            repository = repository == null ? "" : repository;
            payload = payload == null ? Map.of() : payload;
        }

        public Sample(String source, String eventType, String repository) {
            this(source, eventType, repository, null);
        }
    }

    /** One rule's part in a dry run. */
    public record Step(String id, String name, boolean disabled, boolean matched, boolean winner) {}

    /** What a dry run decided. */
    public record Result(boolean matched, String attentionClass, String reason, String matchedRule, boolean aiBypassed,
                         List<Step> steps, List<String> channels) {}

    /** Dry-runs the sample through the current rules. Nothing is stored or delivered. */
    public Result test(Sample in) {
        // The sample is cleaned as a real event is, so the dry run shows what would happen.
        return evaluate(store.list(), new Sample(StoredText.clean(in.source()), StoredText.clean(in.eventType()),
                StoredText.clean(in.repository()), StoredText.clean(in.payload())));
    }

    /** The pure dry run. An unmatched event falls back to standard, exactly as the pipeline does. */
    static Result evaluate(List<Rule> list, Sample in) {
        Event evt = new Event("", in.source(), in.eventType(), in.repository(), new LinkedHashMap<>(in.payload()));
        boolean matched = false;
        String cls = Attention.STANDARD;
        String reason = "no matching rule, default standard";
        String matchedRule = "";
        List<String> channels = List.of();
        List<Step> steps = new ArrayList<>();
        for (Rule r : list) {
            boolean hit = !r.disabled() && PolicyEngine.matches(r.when(), evt);
            boolean winner = hit && !matched;
            if (winner) {
                matched = true;
                cls = r.then().attentionClass();
                reason = r.then().reason();
                matchedRule = r.name();
                channels = Attention.CRITICAL.equals(cls) ? List.of() : r.then().channels();
            }
            steps.add(new Step(r.id(), r.name(), r.disabled(), hit, winner));
        }
        return new Result(matched, cls, reason, matchedRule, Attention.CRITICAL.equals(cls), steps, channels);
    }
}
