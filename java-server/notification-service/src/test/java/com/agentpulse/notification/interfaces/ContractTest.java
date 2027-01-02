package com.agentpulse.notification.interfaces;

import com.agentpulse.notification.application.Accounts;
import com.agentpulse.notification.application.MailSender;
import com.agentpulse.notification.application.MemoryDeduper;
import com.agentpulse.notification.application.Notify;
import com.agentpulse.notification.application.Oidc;
import com.agentpulse.notification.application.PolicyEngine;
import com.agentpulse.notification.application.QueueOutbox;
import com.agentpulse.notification.application.RulesService;
import com.agentpulse.notification.Main;
import com.agentpulse.notification.application.Channels;
import com.agentpulse.notification.application.Targets;
import com.agentpulse.notification.application.Digests;
import com.agentpulse.notification.application.FakeIdp;
import com.agentpulse.notification.application.Feedback;
import com.agentpulse.notification.application.Heuristic;
import com.agentpulse.notification.application.Insights;
import com.agentpulse.notification.application.Learning;
import com.agentpulse.notification.application.Overrides;
import com.agentpulse.notification.application.Tuning;
import com.agentpulse.notification.infrastructure.TuningStores;
import com.agentpulse.notification.infrastructure.DigestStores;
import com.agentpulse.notification.infrastructure.FeedbackStores;
import com.agentpulse.notification.infrastructure.InboxStateStores;
import com.agentpulse.notification.infrastructure.LearningStores;
import com.agentpulse.notification.infrastructure.MemoryAccountStore;
import com.agentpulse.notification.infrastructure.MemoryStores;
import com.agentpulse.notification.infrastructure.Metrics;
import com.agentpulse.notification.infrastructure.OidcHttp;
import com.agentpulse.notification.application.Pipeline;
import com.agentpulse.notification.application.Ports.Notification;
import com.agentpulse.notification.application.Ports.NotificationProvider;
import com.agentpulse.notification.application.RulesLoader;
import com.agentpulse.notification.infrastructure.Config;
import com.agentpulse.notification.infrastructure.InMemoryEventRepository;
import com.fasterxml.jackson.databind.JsonNode;
import com.fasterxml.jackson.databind.ObjectMapper;
import com.sun.net.httpserver.HttpServer;
import org.junit.jupiter.api.Assumptions;
import org.junit.jupiter.api.DynamicTest;
import org.junit.jupiter.api.TestFactory;

import java.net.InetSocketAddress;
import java.net.URI;
import java.net.http.HttpClient;
import java.net.http.HttpRequest;
import java.net.http.HttpResponse;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.time.Clock;
import java.time.Duration;
import java.time.Instant;
import java.time.ZoneOffset;
import java.util.ArrayList;
import java.util.HashMap;
import java.util.Iterator;
import java.util.List;
import java.util.Map;
import java.util.stream.Stream;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertTrue;
import static org.junit.jupiter.api.Assertions.fail;

/**
 * Replays the shared HTTP contract in {@code docs/contract} against this service. The Go service replays the same
 * files, so the two are held to one behaviour. Set CONTRACT_BASE_URL to replay against a running service instead
 * of the in-process one.
 */
class ContractTest {
    private static final ObjectMapper JSON = new ObjectMapper();
    private static final Path CONTRACT_DIR = Path.of("../../docs/contract");
    private static final Path RULES = Path.of("../../go-server/notification-service/config/rules.yaml");
    private static final String KEY = "contract-key";
    private static final String SECRET = "contract-secret";
    private static final String GO_ONLY_REASON = "Go only until a Java parity milestone";
    /** In a file's settings and expectations: the address of the fake identity provider the runner starts. */
    private static final String FAKE_ISSUER = "{{fakeIssuer}}";

    @TestFactory
    Stream<DynamicTest> contractFiles() throws Exception {
        List<Path> files;
        try (Stream<Path> all = Files.list(CONTRACT_DIR)) {
            files = all.filter(p -> p.getFileName().toString().endsWith(".json"))
                    .sorted().toList();
        }
        assertFalse(files.isEmpty(), "no contract files in " + CONTRACT_DIR.toAbsolutePath());
        List<DynamicTest> tests = new ArrayList<>();
        for (Path file : files) {
            String fileName = file.getFileName().toString();
            tests.add(DynamicTest.dynamicTest(fileName, () -> run(file)));
            tests.addAll(skippedSteps(fileName, JSON.readTree(Files.readString(file))));
        }
        return tests.stream();
    }

    /** One skipped test for each step marked "goOnly": true in a file this service replays, so none goes unnoticed. */
    private static List<DynamicTest> skippedSteps(String fileName, JsonNode contract) {
        List<DynamicTest> skipped = new ArrayList<>();
        if (contract.path("goOnly").asBoolean(false)) {
            return skipped; // the whole file is reported as skipped
        }
        for (JsonNode step : contract.path("steps")) {
            if (step.path("goOnly").asBoolean(false)) {
                skipped.add(DynamicTest.dynamicTest(fileName + ": " + step.path("name").asText(),
                        () -> Assumptions.abort(GO_ONLY_REASON)));
            }
        }
        return skipped;
    }

    private void run(Path file) throws Exception {
        JsonNode contract = JSON.readTree(Files.readString(file));
        // A file marked "goOnly": true pins behaviour only the Go service has. It is reported as skipped, with this reason.
        if (contract.path("goOnly").asBoolean(false)) {
            Assumptions.abort(GO_ONLY_REASON);
        }
        String external = System.getenv("CONTRACT_BASE_URL");
        JsonNode env = contract.path("env");
        // A file's own settings can only be applied to the in-process service.
        Assumptions.assumeFalse(external != null && !external.isEmpty() && env.size() > 0,
                "needs its own settings, which a running service cannot be given");
        HttpServer server = null;
        HttpServer provider = null;
        String issuer = "";
        if (env.toString().contains(FAKE_ISSUER)) {
            provider = startFakeIssuer();
            issuer = "http://127.0.0.1:" + provider.getAddress().getPort();
            // The same text replacement as the Go runner makes, in the settings and in the expectations.
            contract = JSON.readTree(contract.toString().replace(FAKE_ISSUER, issuer));
            env = contract.path("env");
        }
        String base;
        if (external == null || external.isEmpty()) {
            server = startService(env);
            base = "http://localhost:" + server.getAddress().getPort();
        } else {
            base = external;
        }
        try {
            replay(base, contract);
        } finally {
            if (server != null) {
                server.stop(0);
            }
            if (provider != null) {
                provider.stop(0);
            }
            opened.forEach(Main.Channels::close);
            opened.clear();
            mailSenders.forEach(MailSender::close);
            mailSenders.clear();
        }
    }

    /**
     * The same provider as the Go runner's: discovery, keys and tokens. An authorization code
     * {@code "<subject>~<email>~<claim>"} gives a signed ID token. {@code <claim>} sets email_verified: "true" and
     * "false" are booleans, "string" is the text "true", "none" leaves it out. Each other code is refused.
     */
    private static HttpServer startFakeIssuer() throws Exception {
        HttpServer provider = HttpServer.create(new InetSocketAddress("127.0.0.1", 0), 0);
        String issuer = "http://127.0.0.1:" + provider.getAddress().getPort();
        provider.createContext("/.well-known/openid-configuration", x -> {
            byte[] body = JSON.writeValueAsBytes(Map.of("issuer", issuer, "authorization_endpoint", issuer + "/authorize",
                    "token_endpoint", issuer + "/token", "jwks_uri", issuer + "/keys"));
            x.sendResponseHeaders(200, body.length);
            x.getResponseBody().write(body);
            x.close();
        });
        provider.createContext("/keys", x -> {
            byte[] body = FakeIdp.json(Map.of("keys", new FakeIdp().keys().get("keys")));
            x.sendResponseHeaders(200, body.length);
            x.getResponseBody().write(body);
            x.close();
        });
        provider.createContext("/token", x -> {
            String form = new String(x.getRequestBody().readAllBytes(), StandardCharsets.UTF_8);
            String[] parts = Query.parse(form).getOrDefault("code", "").split("~");
            if (parts.length != 3) {
                x.sendResponseHeaders(400, -1);
                x.close();
                return;
            }
            Map<String, Object> claims = new HashMap<>(Map.of("iss", issuer, "aud", "contract-client", "sub", parts[0],
                    "email", parts[1], "nonce", "contract-nonce", "exp", Instant.now().getEpochSecond() + 3600));
            Object verified = Map.<String, Object>of("true", true, "false", false, "string", "true").get(parts[2]);
            if (verified != null) {
                claims.put("email_verified", verified);
            }
            String token = FakeIdp.sign(Map.of("alg", "RS256", "kid", "k1"), claims, FakeIdp.KEY);
            byte[] body = FakeIdp.json(Map.of("id_token", token));
            x.sendResponseHeaders(200, body.length);
            x.getResponseBody().write(body);
            x.close();
        });
        provider.start();
        return provider;
    }

    /** The single sign-on flow of the settings; an http loopback issuer is accepted, for the fake provider only. */
    private static Oidc singleSignOn(Config config) {
        if (!config.sso().enabled()) {
            return null;
        }
        return Oidc.createForLoopbackTests(
                Main.oidcSettings(config.sso(), config.sso().publicUrl() + "/api/auth/oidc/callback"),
                new OidcHttp(true), Clock.systemUTC());
    }

    /** The delivery sides built for the current file, closed after it. */
    private final List<Main.Channels> opened = new ArrayList<>();
    /** The account mail senders built for the current file, closed after it. */
    private final List<MailSender> mailSenders = new ArrayList<>();

    private HttpServer startService(JsonNode env) throws Exception {
        // Each stored event gets a later time, so "newest first" does not depend on the machine's clock resolution.
        Clock ticking = new Clock() {
            private Instant now = Instant.parse("2026-01-01T00:00:00Z");

            @Override public ZoneOffset getZone() { return ZoneOffset.UTC; }
            @Override public Clock withZone(java.time.ZoneId zone) { return this; }
            @Override public synchronized Instant instant() { now = now.plusMillis(1); return now; }
        };
        InMemoryEventRepository repository = new InMemoryEventRepository(ticking);
        NotificationProvider logOnly = new NotificationProvider() {
            @Override public void send(Notification n) { }
            @Override public String name() { return "test"; }
        };
        // The shared settings, then the file's own on top, as in the Go runner.
        Map<String, String> settings = new HashMap<>(Map.of("API_KEY", KEY, "GITHUB_WEBHOOK_SECRET", SECRET));
        env.fields().forEachRemaining(e -> settings.put(e.getKey(), e.getValue().asText()));
        Config config = Config.load(settings);
        // With no settings of its own a file has no channel: critical deliveries go to a logging provider and
        // nothing is queued. With them, the delivery side is built exactly as the service builds it.
        Main.Channels channels = env.size() > 0 ? Main.channels(config) : null;
        if (channels != null) {
            opened.add(channels);
        }
        NotificationProvider provider = channels == null ? logOnly : channels.provider();
        Targets targets = channels == null ? Targets.none() : channels.targets();
        Map<String, List<String>> routes = channels == null ? Map.of()
                : Map.of("standard", config.standardChannels(), "background", config.backgroundChannels());
        PolicyEngine engine = new PolicyEngine(List.of());
        RulesService rules = new RulesService(new MemoryStores.Rules(), engine, RulesLoader.loadFile(RULES));
        MemoryStores.Deliveries deliveries = new MemoryStores.Deliveries();
        // No channel is configured, so nothing is routed to the queue; critical deliveries are still logged there.
        QueueOutbox outbox = new QueueOutbox(deliveries, targets, routes, Clock.systemUTC());
        Overrides.Service overrides = new Overrides.Service(new FeedbackStores.MemoryOverrides(), Clock.systemUTC());
        Feedback.Store feedbackStore = new FeedbackStores.MemoryFeedback();
        Feedback.Service feedback = new Feedback.Service(feedbackStore,
                id -> repository.listRecent(1000).stream().filter(e -> e.getId().equals(id)).findFirst(), overrides, Clock.systemUTC());
        Metrics metrics = new Metrics().withQueueDepth(deliveries::depth);
        Pipeline pipeline = new Pipeline(engine, provider, repository)
                .withRecorder(metrics)
                .withCriticalTargets(targets)
                .withOverrides(overrides)
                .withDeduper(new MemoryDeduper(Duration.ofMinutes(10), Clock.systemUTC()))
                .withOutbox(outbox);
        Notify.Service notify = new Notify.Service(config.notifyLimits(), provider);
        // The same accounts the Go contract server has: one admin, and sign-up open with admin approval.
        Accounts.Service accounts = new Accounts.Service(new MemoryAccountStore(), Duration.ofHours(1), Clock.systemUTC()).withSignup(true);
        accounts.bootstrap("admin@contract.test", "a long contract admin password");
        // Password reset and email verification, when the file's settings ask for them, as the service wires them.
        MailSender mailSender = Main.withAccountMail(accounts, config);
        if (mailSender != null) {
            mailSenders.add(mailSender);
        }
        // Attention Intelligence is on for digests and explanations; the pipeline itself has no classifier and no
        // budget, as in the Go contract server (ATTENTION_CLASSIFY=false, ATTENTION_BUDGET_PER_HOUR=0).
        // Learned score adjustments, as in the Go contract server: LEARNING_MIN_PEOPLE=1 because the contract has one
        // caller, the API key. The digests use the same ticking clock as the events, so "held since the last digest"
        // does not depend on the clock's resolution.
        Tuning.Snapshot snapshot = new Tuning.Snapshot(Tuning.DEFAULT_MAX_AGE, Clock.systemUTC());
        Heuristic heuristic = new Heuristic().withTuning(snapshot);
        Digests.Store digestStore = new DigestStores.Memory();
        Digests.Generator digests = new Digests.Generator(() -> repository.listRecent(1000), digestStore, heuristic, heuristic, ticking).withRecorder(metrics);
        Tuning.Tuner tuner = new Tuning.Tuner(new TuningStores.MemoryAdjustments(), new TuningStores.MemoryRuns(), feedbackStore::list,
                () -> repository.listRecent(1000), rules::list, snapshot, new Tuning.Config(5, 1, 20, null, null), Clock.systemUTC());
        tuner.refreshSnapshot();
        Channels.Settings channelSettings = Main.channelSettings(config);
        return new HttpApi(config, pipeline, repository, notify, rules, deliveries, Clock.systemUTC(), accounts, overrides, feedback)
                .withMetrics(metrics)
                // The ticking clock, so the range that ends now holds the events stored on it.
                .withInsights(new Insights.Service(repository, new InboxStateStores.Memory(), ticking))
                .withLearning(new Learning.Service(new LearningStores.Memory(), feedbackStore::list,
                        () -> repository.listRecent(1000), Learning.ruleEditor(rules), overrides::upsert,
                        new Learning.Config(5, 0, null), Clock.systemUTC()), accounts)
                .withTuning(tuner, accounts, Duration.ZERO)
                .withChannels(channelSettings, new Channels.Tester(provider, channelSettings, Channels.TEST_GAP, Clock.systemUTC()))
                .withAttention(digests, digestStore, id -> repository.listRecent(1000).stream().filter(e -> e.getId().equals(id)).findFirst(),
                        Duration.ZERO, accounts)
                .withSingleSignOn(singleSignOn(config), new Oidc.Policy(
                        config.sso().authSecret().getBytes(StandardCharsets.UTF_8), config.sso().consoleUrl(),
                        config.sso().allowedDomains()))
                .start(0);
    }

    private void replay(String base, JsonNode contract) throws Exception {
        HttpClient client = HttpClient.newHttpClient();
        Map<String, String> vars = new HashMap<>();
        for (JsonNode step : contract.get("steps")) {
            if (step.path("goOnly").asBoolean(false)) {
                continue; // reported as its own skipped test
            }
            String name = step.get("name").asText();
            JsonNode req = step.get("request");
            String path = req.get("path").asText();
            for (Map.Entry<String, String> v : vars.entrySet()) {
                path = path.replace("{{" + v.getKey() + "}}", v.getValue());
            }
            byte[] body = new byte[0];
            if (req.has("rawBody")) {
                body = req.get("rawBody").asText().getBytes(StandardCharsets.UTF_8);
            } else if (req.has("body")) {
                body = JSON.writeValueAsBytes(req.get("body"));
            }
            String bodyText = new String(body, StandardCharsets.UTF_8);
            for (Map.Entry<String, String> v : vars.entrySet()) {
                bodyText = bodyText.replace("{{" + v.getKey() + "}}", v.getValue());
            }
            body = bodyText.getBytes(StandardCharsets.UTF_8);
            HttpRequest.Builder builder = HttpRequest.newBuilder(URI.create(base + path))
                    .method(req.get("method").asText(), HttpRequest.BodyPublishers.ofByteArray(body));
            if (req.has("headers")) {
                for (Iterator<Map.Entry<String, JsonNode>> it = req.get("headers").fields(); it.hasNext(); ) {
                    Map.Entry<String, JsonNode> h = it.next();
                    builder.header(h.getKey(), h.getValue().asText());
                }
            }
            if (req.path("sign").asBoolean(false)) {
                builder.header("X-Hub-Signature-256", Signature.sign(SECRET, body));
            }
            HttpResponse<String> response = client.send(builder.build(), HttpResponse.BodyHandlers.ofString());
            check(name, step.get("expect"), response);
            if (step.has("save")) {
                JsonNode answer = JSON.readTree(response.body());
                for (Iterator<Map.Entry<String, JsonNode>> it = step.get("save").fields(); it.hasNext(); ) {
                    Map.Entry<String, JsonNode> s = it.next();
                    vars.put(s.getKey(), lookup(answer, s.getValue().asText()));
                }
            }
        }
    }

    /** Follows a dotted path through the answer; a number selects an array element ("rules.0.id"). */
    private static String lookup(JsonNode node, String path) {
        JsonNode current = node;
        for (String part : path.split("\\.")) {
            current = current.isArray() ? current.get(Integer.parseInt(part)) : current.get(part);
            assertTrue(current != null, "no value at " + path);
        }
        return current.asText();
    }

    private void check(String step, JsonNode expect, HttpResponse<String> response) throws Exception {
        assertEquals(expect.get("status").asInt(), response.statusCode(), step + ": status (body " + response.body() + ")");
        if (expect.has("traceparent")) {
            JsonNode tp = expect.get("traceparent");
            String header = response.headers().firstValue("traceparent").orElse("");
            if (!tp.path("present").asBoolean(false)) {
                assertTrue(header.isEmpty(), step + ": want no traceparent, got " + header);
            } else {
                java.util.Optional<com.agentpulse.notification.application.Telemetry.SpanContext> sc =
                        com.agentpulse.notification.application.Telemetry.parseTraceparent(header);
                assertTrue(sc.isPresent(), step + ": want a valid traceparent, got " + header);
                if (tp.has("traceId")) {
                    assertEquals(tp.get("traceId").asText(), sc.get().traceId(), step + ": trace id (" + header + ")");
                }
                if (tp.has("notTraceId")) {
                    assertFalse(tp.get("notTraceId").asText().equals(sc.get().traceId()), step + ": the trace must be new (" + header + ")");
                }
                if (tp.has("notSpanId")) {
                    assertFalse(tp.get("notSpanId").asText().equals(sc.get().spanId()), step + ": the span must be new (" + header + ")");
                }
                if (tp.has("sampled")) {
                    assertEquals(tp.get("sampled").asBoolean(), sc.get().sampled(), step + ": sampled (" + header + ")");
                }
            }
        }
        if (expect.path("bodyEmpty").asBoolean(false)) {
            assertTrue(response.body().isEmpty(), step + ": want no body, got " + response.body());
        }
        for (Iterator<Map.Entry<String, JsonNode>> it = expect.path("headers").fields(); it.hasNext(); ) {
            Map.Entry<String, JsonNode> h = it.next();
            assertEquals(h.getValue().asText(), response.headers().firstValue(h.getKey()).orElse(""),
                    step + ": header " + h.getKey());
        }
        // For bodies that are not JSON, as in the Go runner: each entry is one whole line.
        for (JsonNode want : expect.path("textContains")) {
            assertTrue(("\n" + response.body()).contains("\n" + want.asText() + "\n"),
                    step + ": no line " + want.asText() + " in:\n" + response.body());
        }
        for (JsonNode never : expect.path("textAbsent")) {
            assertFalse(response.body().contains(never.asText()),
                    step + ": " + never.asText() + " must not appear in:\n" + response.body());
        }
        if (expect.has("redirect")) {
            checkRedirect(step, expect.get("redirect"), response.headers().firstValue("Location").orElse(""));
        }
        boolean needsJson = expect.has("json") || expect.has("absent") || expect.has("present") || expect.has("absentInEach")
                || expect.has("textJson");
        if (!needsJson) {
            return;
        }
        JsonNode got = JSON.readTree(response.body());
        if (expect.has("textJson")) {
            // An MCP tool result carries its answer as JSON text in result.content[0].text.
            JsonNode text = got.path("result").path("content").path(0).path("text");
            assertTrue(text.isTextual(), step + ": no tool result text in " + response.body());
            String problem = subsetOf(expect.get("textJson"), JSON.readTree(text.asText()), "$text");
            assertTrue(problem.isEmpty(), step + ": " + problem + " (text " + text.asText() + ")");
        }
        if (expect.has("json")) {
            String problem = subsetOf(expect.get("json"), got, "$");
            assertTrue(problem.isEmpty(), step + ": " + problem + " (body " + response.body() + ")");
        }
        for (JsonNode key : expect.path("absent")) {
            assertFalse(got.has(key.asText()), step + ": " + key.asText() + " must be absent");
        }
        for (JsonNode key : expect.path("present")) {
            assertTrue(got.has(key.asText()), step + ": " + key.asText() + " must be present");
        }
        if (expect.has("absentInEach")) {
            for (Iterator<Map.Entry<String, JsonNode>> it = expect.get("absentInEach").fields(); it.hasNext(); ) {
                Map.Entry<String, JsonNode> e = it.next();
                for (JsonNode item : got.path(e.getKey())) {
                    for (JsonNode key : e.getValue()) {
                        assertFalse(item.has(key.asText()), step + ": " + e.getKey() + " element must not have " + key.asText());
                    }
                }
            }
        }
    }

    private static void checkRedirect(String step, JsonNode want, String location) {
        int mark = location.indexOf('?');
        assertEquals(want.get("to").asText(), mark < 0 ? location : location.substring(0, mark), step + ": redirect to");
        Map<String, String> query = Query.parse(mark < 0 ? "" : location.substring(mark + 1));
        for (Iterator<Map.Entry<String, JsonNode>> it = want.path("query").fields(); it.hasNext(); ) {
            Map.Entry<String, JsonNode> e = it.next();
            String got = query.getOrDefault(e.getKey(), "");
            if ("*".equals(e.getValue().asText())) {
                assertFalse(got.isEmpty(), step + ": " + e.getKey() + " must be present in " + location);
            } else {
                assertEquals(e.getValue().asText(), got, step + ": query " + e.getKey());
            }
        }
    }

    /** Empty when every key written in {@code want} matches {@code got}; arrays must match element by element. */
    private static String subsetOf(JsonNode want, JsonNode got, String at) {
        if (want.isObject()) {
            if (!got.isObject()) {
                return at + ": want an object, got " + got;
            }
            for (Iterator<Map.Entry<String, JsonNode>> it = want.fields(); it.hasNext(); ) {
                Map.Entry<String, JsonNode> e = it.next();
                if (!got.has(e.getKey())) {
                    return at + "." + e.getKey() + ": missing";
                }
                String problem = subsetOf(e.getValue(), got.get(e.getKey()), at + "." + e.getKey());
                if (!problem.isEmpty()) {
                    return problem;
                }
            }
            return "";
        }
        if (want.isArray()) {
            if (!got.isArray() || got.size() != want.size()) {
                return at + ": want " + want.size() + " elements, got " + got;
            }
            List<String> problems = new ArrayList<>();
            for (int i = 0; i < want.size(); i++) {
                String problem = subsetOf(want.get(i), got.get(i), at + "[" + i + "]");
                if (!problem.isEmpty()) {
                    problems.add(problem);
                }
            }
            return problems.isEmpty() ? "" : problems.get(0);
        }
        return want.equals(got) ? "" : at + ": want " + want + ", got " + got;
    }

    static {
        if (!Files.isDirectory(CONTRACT_DIR)) {
            fail("contract directory not found: " + CONTRACT_DIR.toAbsolutePath());
        }
    }
}
