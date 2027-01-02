package com.agentpulse.notification;

import com.agentpulse.notification.application.Accounts;
import com.agentpulse.notification.application.MailSender;
import com.agentpulse.notification.application.TokenPurge;
import com.agentpulse.notification.application.Budgets;
import com.agentpulse.notification.application.ConfigRefresh;
import com.agentpulse.notification.application.Dedup;
import com.agentpulse.notification.application.Digests;
import com.agentpulse.notification.application.Leases;
import com.agentpulse.notification.application.Feedback;
import com.agentpulse.notification.application.Insights;
import com.agentpulse.notification.application.Overrides;
import com.agentpulse.notification.application.Dispatcher;
import com.agentpulse.notification.application.GuardedClassifier;
import com.agentpulse.notification.application.Learning;
import com.agentpulse.notification.application.Telemetry;
import com.agentpulse.notification.application.Tuning;
import com.agentpulse.notification.application.Heuristic;
import com.agentpulse.notification.application.MemoryDeduper;
import com.agentpulse.notification.application.Notify;
import com.agentpulse.notification.application.Oidc;
import com.agentpulse.notification.application.Pipeline;
import com.agentpulse.notification.application.PolicyEngine;
import com.agentpulse.notification.application.Ports;
import com.agentpulse.notification.application.Ports.Budget;
import com.agentpulse.notification.application.Ports.DeliveryStore;
import com.agentpulse.notification.application.Ports.EventRepository;
import com.agentpulse.notification.application.Ports.InboxStateReader;
import com.agentpulse.notification.application.Ports.NotificationProvider;
import com.agentpulse.notification.application.Ports.RuleStore;
import com.agentpulse.notification.application.Ports.SmsGateway;
import com.agentpulse.notification.application.QueueOutbox;
import com.agentpulse.notification.application.Retention;
import com.agentpulse.notification.application.RulesLoader;
import com.agentpulse.notification.application.RulesService;
import com.agentpulse.notification.application.Targets;
import com.agentpulse.notification.domain.Rule;
import com.agentpulse.notification.infrastructure.Config;
import com.agentpulse.notification.infrastructure.Database;
import com.agentpulse.notification.infrastructure.DigestStores;
import com.agentpulse.notification.infrastructure.FeedbackStores;
import com.agentpulse.notification.infrastructure.InMemoryEventRepository;
import com.agentpulse.notification.infrastructure.InboxStateStores;
import com.agentpulse.notification.infrastructure.JedisKeyStore;
import com.agentpulse.notification.infrastructure.LearningStores;
import com.agentpulse.notification.infrastructure.ScheduleLeases;
import com.agentpulse.notification.infrastructure.TuningStores;
import com.agentpulse.notification.infrastructure.MemoryAccountStore;
import com.agentpulse.notification.infrastructure.MemoryStores;
import com.agentpulse.notification.infrastructure.Metrics;
import com.agentpulse.notification.infrastructure.OidcHttp;
import com.agentpulse.notification.infrastructure.OtlpExporter;
import com.agentpulse.notification.infrastructure.PostgresAccountStore;
import com.agentpulse.notification.infrastructure.PostgresDeliveryStore;
import com.agentpulse.notification.infrastructure.PostgresEventRepository;
import com.agentpulse.notification.infrastructure.PostgresRuleStore;
import com.agentpulse.notification.infrastructure.Providers;
import com.agentpulse.notification.infrastructure.RedisDeduper;
import com.agentpulse.notification.infrastructure.SmsGateways;
import com.agentpulse.notification.interfaces.HttpApi;
import com.sun.net.httpserver.HttpServer;
import com.zaxxer.hikari.HikariDataSource;
import org.slf4j.Logger;
import org.slf4j.LoggerFactory;

import java.nio.charset.StandardCharsets;
import java.nio.file.Path;
import java.security.SecureRandom;
import java.time.Clock;
import java.time.Duration;
import java.util.ArrayList;
import java.util.HashMap;
import java.util.List;
import java.util.Map;

/** Wires the service together. This is the only place that constructs concrete implementations. */
public final class Main {
    private static final Logger LOG = LoggerFactory.getLogger(Main.class);
    private static final Duration SCHEMA_WAIT = Duration.ofSeconds(60);
    /** How many recent events feedback looks through to find the one it is about, as in the Go service. */
    private static final int FEEDBACK_LOOKUP_WINDOW = 1000;
    private static final int SHUTDOWN_SECONDS = 5;

    private Main() {}

    public static void main(String[] args) throws Exception {
        // Read the <NAME>_FILE secrets one time, for both loaders.
        Map<String, String> env = Config.resolveSecrets(System.getenv());
        Config config = Config.load(env);
        Clock clock = Clock.systemUTC();
        // Span export is off unless OTEL_EXPORTER_OTLP_ENDPOINT is set; a bad setting stops the start, as Go does.
        OtlpExporter.Settings otel = OtlpExporter.Settings.load(env);
        OtlpExporter spanExporter = otel.enabled() ? new OtlpExporter(otel, config.appVersion()) : null;
        Telemetry.Tracer tracer = new Telemetry.Tracer(clock, spanExporter);
        if (spanExporter != null) {
            spanExporter.start();
            LOG.info("span export on service={} batch={} buffer={}", otel.serviceName(), otel.batch(), otel.buffer());
        }

        List<Rule> seed = config.rulesPath().isEmpty() ? defaultRules() : RulesLoader.loadFile(Path.of(config.rulesPath()));

        HikariDataSource database = null;
        EventRepository repository;
        RuleStore ruleStore;
        DeliveryStore deliveryStore;
        Accounts.Store accountStore;
        Overrides.Store overrideStore;
        Feedback.Store feedbackStore;
        Digests.Store digestStore;
        Learning.Repository learningRepository;
        Tuning.AdjustmentRepository adjustmentRepository;
        Tuning.RunRepository runRepository;
        InboxStateReader inboxState;
        Leases leases;
        if (config.databaseUrl().isEmpty()) {
            LOG.warn("DATABASE_URL unset; events, rules and deliveries are kept in memory and lost on restart");
            repository = new InMemoryEventRepository(clock);
            ruleStore = new MemoryStores.Rules();
            deliveryStore = new MemoryStores.Deliveries();
            accountStore = new MemoryAccountStore();
            overrideStore = new FeedbackStores.MemoryOverrides();
            feedbackStore = new FeedbackStores.MemoryFeedback();
            digestStore = new DigestStores.Memory();
            learningRepository = new LearningStores.Memory();
            adjustmentRepository = new TuningStores.MemoryAdjustments();
            runRepository = new TuningStores.MemoryRuns();
            inboxState = new InboxStateStores.Memory();
            leases = new Leases.Memory(clock);
        } else {
            database = Database.connect(config.databaseUrl());
            Database.waitForSchema(database, SCHEMA_WAIT);
            repository = new PostgresEventRepository(database);
            ruleStore = new PostgresRuleStore(database);
            deliveryStore = new PostgresDeliveryStore(database);
            accountStore = new PostgresAccountStore(database);
            overrideStore = new FeedbackStores.PostgresOverrides(database);
            feedbackStore = new FeedbackStores.PostgresFeedback(database);
            digestStore = new DigestStores.Postgres(database);
            learningRepository = new LearningStores.Postgres(database);
            adjustmentRepository = new TuningStores.PostgresAdjustments(database);
            runRepository = new TuningStores.PostgresRuns(database);
            inboxState = new InboxStateStores.Postgres(database);
            leases = new ScheduleLeases(database);
        }
        Accounts.Service accounts = new Accounts.Service(accountStore, config.authSessionTtl(), clock)
                .withSignup("approval".equals(config.authSignup()));
        MailSender accountMail = withAccountMail(accounts, config);
        if (config.bootstrapConfigured()) {
            if (accounts.bootstrap(config.authBootstrapEmail(), config.authBootstrapPassword())) {
                LOG.info("created the first admin account from AUTH_BOOTSTRAP_EMAIL");
            }
        }

        Metrics metrics = new Metrics().withQueueDepth(deliveryStore::depth);
        if (spanExporter != null) {
            metrics.withSpanStats(spanExporter::stats);
        }

        PolicyEngine engine = new PolicyEngine(List.of());
        RulesService rules = new RulesService(ruleStore, engine, seed);
        metrics.withRulesRefused(rules::refused);

        JedisKeyStore redis = null;
        Dedup.Deduper deduper;
        if (config.redisUrl().isEmpty()) {
            deduper = new MemoryDeduper(config.dedupWindow(), clock);
        } else {
            redis = JedisKeyStore.connect(config.redisUrl());
            LOG.info("using Redis for deduplication");
            deduper = new RedisDeduper(redis, config.dedupWindow());
        }

        Channels channels = channels(config);
        Targets targets = channels.targets();
        NotificationProvider provider = channels.provider();
        Map<String, NotificationProvider> byChannel = channels.byChannel();
        if (!config.sms().enabled() && !config.sms().recipients().isEmpty()) {
            LOG.warn("SMS_RECIPIENTS is set but SMS_GATEWAY is not; text messages stay off");
        }
        if (targets.channels().isEmpty()) {
            LOG.warn("no delivery channel configured; critical events will be recorded but not delivered");
        }

        Map<String, List<String>> routes = Map.of("standard", config.standardChannels(),
                "background", config.backgroundChannels());
        QueueOutbox outbox = new QueueOutbox(deliveryStore, targets, routes, clock);
        Overrides.Service overrides = new Overrides.Service(overrideStore, clock);
        Tuning.Snapshot tuningSnapshot = new Tuning.Snapshot(Tuning.DEFAULT_MAX_AGE, clock);
        Heuristic heuristic = new Heuristic().withTuning(tuningSnapshot);
        Budget budget = null;
        if (config.attentionBudgetPerHour() > 0) {
            budget = redis == null
                    ? new Budgets.Memory(config.attentionBudgetPerHour(), Budgets.DEFAULT_WINDOW, clock)
                    : new Budgets.Redis(redis, config.attentionBudgetPerHour(), Budgets.DEFAULT_WINDOW, clock);
        }
        EventRepository eventsForLookup = repository;
        Feedback.Service feedback = new Feedback.Service(feedbackStore,
                id -> eventsForLookup.listRecent(FEEDBACK_LOOKUP_WINDOW).stream().filter(e -> e.getId().equals(id)).findFirst(),
                overrides, clock);
        Pipeline pipeline = new Pipeline(engine, provider, repository)
                .withDeduper(deduper)
                .withOverrides(overrides)
                .withBudget(budget)
                .withOutbox(outbox)
                .withCriticalTargets(targets)
                .withTracer(tracer)
                .withRecorder(metrics);
        if (config.attentionClassify()) {
            pipeline.withClassifier(GuardedClassifier.of(heuristic));
        }
        Digests.Generator digests = new Digests.Generator(() -> eventsForLookup.listRecent(FEEDBACK_LOOKUP_WINDOW), digestStore,
                heuristic, heuristic, clock).withRecorder(metrics);
        Duration digestEvery = Digests.scheduleEvery(config.attentionDigestEvery(), database != null);
        if (!digestEvery.equals(config.attentionDigestEvery())) {
            LOG.warn("ATTENTION_DIGEST_EVERY has no effect with a database: the Go service makes the scheduled digest");
        }
        Digests.Scheduler digestScheduler = new Digests.Scheduler(digests, digestEvery);
        Learning.Service learning = new Learning.Service(learningRepository, feedbackStore::list,
                () -> eventsForLookup.listRecent(FEEDBACK_LOOKUP_WINDOW), Learning.ruleEditor(rules), overrides::upsert,
                new Learning.Config(config.learningMinSignals(), 0, config.learningLookback()), clock);
        Tuning.Tuner tuner = new Tuning.Tuner(adjustmentRepository, runRepository, feedbackStore::list,
                () -> eventsForLookup.listRecent(FEEDBACK_LOOKUP_WINDOW), rules::list, tuningSnapshot,
                new Tuning.Config(config.learningMinSignals(), config.learningMinPeople(), config.learningMaxAdjustment(),
                        config.learningLookback(), config.learningHalfLife()), clock);
        try {
            tuner.refreshSnapshot();
        } catch (RuntimeException e) {
            // The service starts and scores as it did without learning until the next refresh works.
            LOG.warn("loading the learned adjustments failed; scoring without them error={}", e.getMessage());
        }
        Tuning.Background tuningBackground = new Tuning.Background(tuner, config.learningTrainEvery()).withLeases(leases);
        Dispatcher dispatcher = new Dispatcher(deliveryStore, targets, byChannel, clock,
                Dispatcher.DEFAULT_MAX_ATTEMPTS, Dispatcher.DEFAULT_BACKOFF_BASE)
                .withDailyCap(Targets.SMS, config.sms().dailyLimit())
                .withRecorder(metrics);

        for (String warning : config.startupWarnings()) {
            LOG.warn(warning);
        }
        if (config.githubWebhookSecret().isEmpty() && config.allowUnsignedWebhooks()) {
            LOG.warn("GITHUB_WEBHOOK_SECRET unset; accepting unsigned webhooks (ALLOW_UNSIGNED_WEBHOOKS=true)");
        }
        if (config.apiKey().isEmpty() && config.allowUnauthenticated()) {
            LOG.warn("API_KEY unset; serving the API without authentication (ALLOW_UNAUTHENTICATED_API=true)");
        }

        // Built here so that a bad single sign-on setting stops the start, as in Go.
        Oidc oidc = singleSignOn(config.sso());
        Oidc.Policy ssoPolicy = new Oidc.Policy(cookieSecret(config.sso()), config.sso().consoleUrl(),
                config.sso().allowedDomains());

        Notify.Service notify = new Notify.Service(config.notifyLimits(), provider);
        var channelSettings = channelSettings(config);
        HttpServer server = new HttpApi(config, pipeline, repository, notify, rules, deliveryStore, clock, accounts, overrides, feedback)
                .withLearning(learning, accounts)
                .withTuning(tuner, accounts, config.learningTrainEvery())
                .withTracer(tracer)
                .withMetrics(metrics)
                .withInsights(new Insights.Service(repository, inboxState, clock))
                .withChannels(channelSettings, new com.agentpulse.notification.application.Channels.Tester(provider, channelSettings,
                        com.agentpulse.notification.application.Channels.TEST_GAP, clock))
                .withAttention(digests, digestStore, id -> eventsForLookup.listRecent(FEEDBACK_LOOKUP_WINDOW).stream()
                        .filter(e -> e.getId().equals(id)).findFirst(), digestEvery, accounts)
                .withDigestGenerationRefused(database != null)
                .withSingleSignOn(oidc, ssoPolicy)
                .start(config.port());
        // As in Go: only a store that can purge (PostgreSQL) gets retention, whatever DISPATCHER_ENABLED says.
        Retention retention = new Retention(repository instanceof Ports.EventPurger purger ? purger : null,
                config.eventRetention(), clock).withLeases(leases);
        retention.start();
        TokenPurge tokenPurge = new TokenPurge(accounts);
        tokenPurge.start();
        digestScheduler.start();
        tuningBackground.start();
        ConfigRefresh configRefresh = new ConfigRefresh(config.configRefreshInterval(),
                Map.of("rules", rules::refresh, "overrides", overrides::refresh));
        configRefresh.start();
        if (config.dispatcherEnabled()) {
            dispatcher.start();
        } else {
            LOG.warn("DISPATCHER_ENABLED=false; this process will not claim queued deliveries");
        }
        LOG.info("notification service listening port={} rules={}", config.port(), rules.list().size());

        HikariDataSource db = database;
        JedisKeyStore cache = redis;
        Runtime.getRuntime().addShutdownHook(new Thread(() -> {
            dispatcher.stop();
            digestScheduler.stop();
            tuningBackground.stop();
            retention.stop();
            tokenPurge.stop();
            configRefresh.stop();
            server.stop(SHUTDOWN_SECONDS);
            if (accountMail != null && accounts.drainMail(Duration.ofSeconds(SHUTDOWN_SECONDS)) > 0) {
                LOG.warn("shutdown did not send every account mail");
            }
            channels.close();
            if (spanExporter != null) {
                spanExporter.shutdown(Duration.ofSeconds(SHUTDOWN_SECONDS));
            }
            if (cache != null) {
                cache.close();
            }
            if (db != null) {
                db.close();
            }
        }));
    }

    /**
     * The single sign-on flow, or null when it is off. {@code ENTRA_TENANT_ID} is a shortcut for Microsoft Entra ID;
     * any other OpenID Connect provider uses {@code OIDC_ISSUER}. The refusal texts are the Go service's.
     */
    public static Oidc singleSignOn(Config.Sso sso) {
        if (!sso.enabled()) {
            return null;
        }
        if (sso.publicUrl().isEmpty()) {
            throw new Config.InvalidConfigException(
                    "single sign-on needs PUBLIC_URL, the service's public address, to build the callback");
        }
        String callback = sso.publicUrl() + "/api/auth/oidc/callback";
        try {
            Oidc oidc = Oidc.create(oidcSettings(sso, callback), new OidcHttp(false), Clock.systemUTC());
            LOG.info("single sign-on enabled provider={} callback={}", oidc.name(), callback);
            return oidc;
        } catch (IllegalArgumentException e) {
            throw new Config.InvalidConfigException("single sign-on: " + e.getMessage());
        }
    }

    /** The provider settings for these environment settings. */
    public static Oidc.Settings oidcSettings(Config.Sso sso, String callback) {
        String issuer = sso.issuer();
        String name = sso.name();
        if (issuer.isEmpty() && !sso.entraTenantId().isEmpty()) {
            issuer = Oidc.entraIssuer(sso.entraTenantId());
            if (name.isEmpty()) {
                name = "Microsoft";
            }
        }
        return new Oidc.Settings(name, issuer, sso.clientId(), sso.clientSecret(), callback);
    }

    /** {@code AUTH_SECRET}, or a random secret for this process when it is not set. */
    private static byte[] cookieSecret(Config.Sso sso) {
        if (!sso.authSecret().isEmpty()) {
            return sso.authSecret().getBytes(StandardCharsets.UTF_8);
        }
        if (!sso.clientId().isEmpty()) {
            LOG.warn("AUTH_SECRET is not set; single sign-on in progress will fail if the service restarts or several replicas run");
        }
        byte[] secret = new byte[32];
        new SecureRandom().nextBytes(secret);
        return secret;
    }

    /** The delivery side built from the settings: where to send, the provider for critical events, one per channel. */
    public record Channels(Targets targets, Providers.FanOut provider, Map<String, NotificationProvider> byChannel)
            implements AutoCloseable {
        /** Releases the sending threads. */
        @Override
        public void close() {
            provider.close();
        }
    }

    /**
     * Builds the delivery providers and targets from the settings. Kept here, with the other construction of
     * concrete classes, so the contract test builds the same delivery side the service runs.
     */
    public static Channels channels(Config config) {
        NotificationProvider webhook = Providers.webhook(true);
        List<NotificationProvider> all = new ArrayList<>(List.of(webhook));
        Map<String, NotificationProvider> byChannel = new HashMap<>(Map.of(Targets.SLACK, webhook, Targets.TEAMS, webhook));
        if (config.emailConfigured()) {
            NotificationProvider email = emailProvider(config);
            all.add(email);
            byChannel.put(Targets.EMAIL, email);
        }
        if (config.sms().enabled()) {
            NotificationProvider sms = Providers.sms(smsGateway(config.sms()));
            all.add(sms);
            byChannel.put(Targets.SMS, sms);
        }
        return new Channels(config.targets(), Providers.all(all), byChannel);
    }

    /** What the channels API describes: the same settings the delivery side is built from. */
    public static com.agentpulse.notification.application.Channels.Settings channelSettings(Config config) {
        return new com.agentpulse.notification.application.Channels.Settings(config.smtpHost(), config.smtpSender(),
                config.novu().enabled(), config.emailRecipients(), config.slackWebhookUrl(), config.teamsWebhookUrl(),
                config.sms().gateway(), config.sms().recipients(), config.standardChannels(),
                config.backgroundChannels());
    }

    /**
     * Turns on password reset, and email verification when it is asked for. This needs an email provider and an
     * http or https CONSOLE_URL. Without them both features stay off. The same provider sends critical email; account
     * mail uses its own sender, so a critical delivery never waits for it. Returns the sender, or null.
     */
    public static MailSender withAccountMail(Accounts.Service accounts, Config config) {
        NotificationProvider provider = config.emailConfigured() ? emailProvider(config) : null;
        String console = config.sso().consoleUrl();
        boolean required = "required".equals(config.authEmailVerification());
        if (provider == null || !usableConsoleUrl(console)) {
            if (required) {
                LOG.warn("AUTH_EMAIL_VERIFICATION=required is ignored: it needs an email provider and an http or https "
                        + "CONSOLE_URL; sign-ups are NOT asked to verify their address");
            }
            return null;
        }
        MailSender sender = new MailSender(Providers.accountMailer(provider));
        accounts.withAccountMail(sender, console, required);
        return sender;
    }

    private static boolean usableConsoleUrl(String value) {
        try {
            java.net.URI uri = java.net.URI.create(value);
            return ("https".equals(uri.getScheme()) || "http".equals(uri.getScheme())) && uri.getHost() != null;
        } catch (IllegalArgumentException e) {
            return false;
        }
    }

    /** The one provider that owns email: Novu with SMTP behind it, Novu alone, or SMTP. */
    private static NotificationProvider emailProvider(Config config) {
        NotificationProvider smtp = config.smtpConfigured()
                ? Providers.email(new Providers.Smtp(config.smtpHost(), config.smtpPort(), config.smtpUsername(),
                        config.smtpPassword(), config.smtpSender(), config.smtpRequireStartTls()))
                : null;
        if (!config.novu().enabled()) {
            return smtp;
        }
        NotificationProvider novu = Providers.novu(config.novu().apiUrl(), config.novu().apiKey(),
                config.novu().workflowId());
        return smtp == null ? novu : Providers.fallback(novu, smtp);
    }

    private static SmsGateway smsGateway(Config.Sms sms) {
        return switch (sms.gateway()) {
            case "http" -> new SmsGateways.Http(sms.httpUrl(), sms.httpHeaders(), sms.httpBody());
            case "sns" -> new SmsGateways.Sns(sms.aws(), Clock.systemUTC());
            default -> new SmsGateways.Mock();
        };
    }

    /** The rules used when RULES_PATH is unset; the same two as the Go service's built-in defaults. */
    private static List<Rule> defaultRules() {
        return List.of(
                new Rule("builtin-security-advisory", "github-security-advisory", "",
                        new Rule.Condition("github", "security_advisory", ""),
                        new Rule.Outcome("critical", "security vulnerability detected", false), false, true),
                new Rule("builtin-default-github", "default-github", "",
                        new Rule.Condition("github", "", ""),
                        new Rule.Outcome("standard", "default routing", true), false, false));
    }
}
