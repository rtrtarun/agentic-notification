package com.agentpulse.notification.infrastructure;

import com.agentpulse.notification.application.Notify;
import com.agentpulse.notification.application.Targets;

import java.io.IOException;
import java.io.InputStream;
import java.net.URI;
import java.nio.charset.StandardCharsets;
import java.nio.file.AccessDeniedException;
import java.nio.file.Files;
import java.nio.file.InvalidPathException;
import java.nio.file.NoSuchFileException;
import java.nio.file.Path;
import java.time.Duration;
import java.util.ArrayList;
import java.util.Arrays;
import java.util.List;
import java.util.Map;
import java.util.regex.Matcher;
import java.util.regex.Pattern;

/**
 * Settings read from environment variables, with the same names as the Go service. Zero values fail closed:
 * with no API key the API refuses requests, and with no webhook secret the webhook refuses them, unless the
 * matching ALLOW_* switch is set.
 */
public record Config(
        int port,
        String apiKey,
        boolean allowUnauthenticated,
        String githubWebhookSecret,
        boolean allowUnsignedWebhooks,
        boolean dispatcherEnabled,
        Duration configRefreshInterval,
        boolean overridesAdminOnly,
        boolean attentionClassify,
        Duration attentionDigestEvery,
        int attentionBudgetPerHour,
        int learningMinSignals,
        Duration learningLookback,
        int learningMinPeople,
        int learningMaxAdjustment,
        Duration learningHalfLife,
        Duration learningTrainEvery,
        String databaseUrl,
        String redisUrl,
        String rulesPath,
        Duration dedupWindow,
        Duration eventRetention,
        long maxBodyBytes,
        String defaultNotifyEmail,
        String smtpHost,
        int smtpPort,
        String smtpUsername,
        String smtpPassword,
        String smtpSender,
        boolean smtpRequireStartTls,
        String slackWebhookUrl,
        String teamsWebhookUrl,
        List<String> allowedWebhookHosts,
        List<String> allowedEmailDomains,
        List<String> standardChannels,
        List<String> backgroundChannels,
        Sms sms,
        Novu novu,
        String authBootstrapEmail,
        String authBootstrapPassword,
        Duration authSessionTtl,
        String authCookieSecure,
        String authCookieSameSite,
        String authSignup,
        Sso sso,
        String appVersion,
        List<IpRange> trustedProxies,
        int rateLimitPerMinute) {

    /** The default of RATE_LIMIT_PER_MINUTE, as in Go. 0 turns the limit off. */
    public static final int DEFAULT_RATE_LIMIT_PER_MINUTE = 600;
    /** The largest value of RATE_LIMIT_PER_MINUTE, as in Go. */
    public static final int MAX_RATE_LIMIT_PER_MINUTE = 1_000_000;
    public static final int DEFAULT_PORT = 8080;
    public static final long DEFAULT_MAX_BODY_BYTES = 1L << 20;
    public static final int DEFAULT_SMTP_PORT = 587;
    public static final Duration DEFAULT_CONFIG_REFRESH = Duration.ofSeconds(10);
    public static final Duration DEFAULT_RETENTION = Duration.ofDays(90);
    static final String DEFAULT_WEBHOOK_HOSTS = "hooks.slack.com,outlook.office.com,outlook.office365.com,*.webhook.office.com";
    private static final Pattern DURATION_PART = Pattern.compile("(\\d+)(s|m|h)");

    /**
     * The single sign-on settings, with Go's names. {@code authSecret} signs the transaction cookie; set the same
     * value on both services when both serve one address.
     */
    public record Sso(String authSecret, String publicUrl, String consoleUrl, String entraTenantId, String issuer,
                      String name, String clientId, String clientSecret, List<String> allowedDomains) {
        /** Whether single sign-on is asked for: an issuer, a tenant or a client id is set, as in Go. */
        public boolean enabled() {
            return !issuer.isEmpty() || !entraTenantId.isEmpty() || !clientId.isEmpty();
        }

        /** Never prints the secrets. */
        @Override
        public String toString() {
            return "Sso[enabled=" + enabled() + "]";
        }
    }

    /** The text message settings, with Go's names and defaults. */
    public record Sms(String gateway, List<String> recipients, String httpUrl, Map<String, String> httpHeaders,
                      String httpBody, int dailyLimit, Aws aws) {
        public static final int DEFAULT_DAILY_LIMIT = 50;

        /** Whether texts can be sent: a gateway and at least one number. */
        public boolean enabled() {
            return !gateway.isEmpty() && !recipients.isEmpty();
        }
    }

    /** The AWS settings for the SNS gateway, with Go's names; taken as they are, never trimmed. */
    public record Aws(String region, String accessKeyId, String secretAccessKey, String sessionToken) {
        /** Refusal text shared with the Go service. */
        static final String SNS_NEEDS = "sns needs AWS_REGION, AWS_ACCESS_KEY_ID and AWS_SECRET_ACCESS_KEY";

        /** Whether SNS has what it needs; the session token is only for temporary credentials. */
        public boolean complete() {
            return !region.isEmpty() && !accessKeyId.isEmpty() && !secretAccessKey.isEmpty();
        }

        /** Never prints the keys or the token. */
        @Override
        public String toString() {
            return "Aws[region=" + region + "]";
        }
    }

    /** The Novu settings, with Go's names and defaults. With a key, email goes through Novu. */
    public record Novu(String apiKey, String apiUrl, String workflowId) {
        public static final String DEFAULT_API_URL = "https://api.novu.co";
        public static final String DEFAULT_WORKFLOW_ID = "attention-orchestration";

        public boolean enabled() {
            return !apiKey.isEmpty();
        }

        /** Never prints the key. */
        @Override
        public String toString() {
            return "Novu[enabled=" + enabled() + "]";
        }
    }

    /** Thrown for a setting that is present but not usable. */
    public static final class InvalidConfigException extends RuntimeException {
        public InvalidConfigException(String message) {
            super(message);
        }
    }

    /** The secret settings this service reads. Each one also accepts {@code <NAME>_FILE} (milestone 45g). */
    static final List<String> SECRET_SETTINGS = List.of("API_KEY", "AUTH_BOOTSTRAP_PASSWORD", "AWS_ACCESS_KEY_ID",
            "AWS_SECRET_ACCESS_KEY",
            "AWS_SESSION_TOKEN", "DATABASE_URL", "GITHUB_WEBHOOK_SECRET", "NOVU_API_KEY", "OTEL_EXPORTER_OTLP_HEADERS",
            "REDIS_URL", "SLACK_WEBHOOK_URL", "SMS_HTTP_HEADERS", "SMTP_PASSWORD", "TEAMS_WEBHOOK_URL");

    private static final String FILE_SUFFIX = "_FILE";
    private static final int MAX_SECRET_FILE_BYTES = 64 << 10;
    private static final String PLACEHOLDER = "change-me";
    private static final int MIN_API_KEY_LENGTH = 32;
    private static final List<String> PUBLISHED_DEFAULTS = List.of("local-dev-key", "local-dev-webhook-secret", "contract-key");

    /**
     * Returns a copy of the settings in which each secret given as {@code <NAME>_FILE} holds the content of that
     * file, without one trailing newline. The {@code _FILE} names are removed, so a second call changes nothing.
     * Refuses both forms together, a file that cannot be read, an empty file, the placeholder {@code change-me}
     * and a database or Redis URL that does not parse. A message names the setting, never a value or a path.
     */
    public static Map<String, String> resolveSecrets(Map<String, String> env) {
        Map<String, String> out = new java.util.HashMap<>(env);
        for (String name : SECRET_SETTINGS) {
            String value = env.getOrDefault(name, "");
            String path = out.remove(name + FILE_SUFFIX);
            if (path != null && !path.isEmpty()) {
                if (!value.isEmpty()) {
                    throw new InvalidConfigException("set " + name + " or " + name + FILE_SUFFIX + ", not both");
                }
                value = readSecretFile(name + FILE_SUFFIX, path);
                out.put(name, value);
            }
            if (value.trim().equals(PLACEHOLDER)) {
                throw new InvalidConfigException(name + " is the placeholder \"" + PLACEHOLDER + "\"; set a real value");
            }
            // The URL parser of a driver quotes a bad URL, with its password, in the error. Stop first.
            if (name.equals("DATABASE_URL") || name.equals("REDIS_URL")) {
                try {
                    URI.create(value.trim());
                } catch (IllegalArgumentException e) {
                    throw new InvalidConfigException(name + " is not a valid URL");
                }
            }
        }
        return out;
    }

    private static String readSecretFile(String setting, String path) {
        byte[] raw;
        try (InputStream in = Files.newInputStream(Path.of(path))) {
            raw = in.readNBytes(MAX_SECRET_FILE_BYTES + 1);
        } catch (IOException | InvalidPathException e) {
            // The cause is left out on purpose: its message holds the path, which can be a misplaced value.
            String reason = e instanceof NoSuchFileException ? "no such file"
                    : e instanceof AccessDeniedException ? "permission denied" : e.getClass().getSimpleName();
            throw new InvalidConfigException(setting + " names a file that cannot be read: " + reason);
        }
        if (raw.length > MAX_SECRET_FILE_BYTES) {
            throw new InvalidConfigException(setting + " names a file larger than " + MAX_SECRET_FILE_BYTES + " bytes");
        }
        String value = new String(raw, StandardCharsets.UTF_8);
        if (value.endsWith("\n")) {
            value = value.substring(0, value.length() - (value.endsWith("\r\n") ? 2 : 1));
        }
        if (value.isBlank()) {
            throw new InvalidConfigException(setting + " names an empty file");
        }
        return value;
    }

    /** Reads the settings from a map, normally {@code System.getenv()}. */
    public static Config load(Map<String, String> source) {
        Map<String, String> env = resolveSecrets(source);
        String provider = choice(env, "ATTENTION_PROVIDER", "heuristic", "heuristic", "ollama", "claude");
        if (!provider.equals("heuristic")) {
            throw new InvalidConfigException("ATTENTION_PROVIDER=" + provider
                    + " is not supported by this service yet; only the built-in heuristic is");
        }
        List<String> standard = channels(env, "NOTIFY_STANDARD_CHANNELS");
        List<String> background = channels(env, "NOTIFY_BACKGROUND_CHANNELS");
        return new Config(
                intValue(env, "PORT", DEFAULT_PORT, 1, 65535),
                text(env, "API_KEY"),
                bool(env, "ALLOW_UNAUTHENTICATED_API"),
                text(env, "GITHUB_WEBHOOK_SECRET"),
                bool(env, "ALLOW_UNSIGNED_WEBHOOKS"),
                text(env, "DISPATCHER_ENABLED").isEmpty() || bool(env, "DISPATCHER_ENABLED"),
                configRefresh(env),
                bool(env, "OVERRIDES_ADMIN_ONLY"),
                text(env, "ATTENTION_CLASSIFY").isEmpty() || bool(env, "ATTENTION_CLASSIFY"),
                duration(env, "ATTENTION_DIGEST_EVERY", Duration.ZERO, true),
                intValue(env, "ATTENTION_BUDGET_PER_HOUR", 10, 0, 100000),
                intValue(env, "LEARNING_MIN_SIGNALS", 5, 1, 10000),
                duration(env, "LEARNING_LOOKBACK", Duration.ofDays(30), false),
                intValue(env, "LEARNING_MIN_PEOPLE", 2, 1, 1000),
                intValue(env, "LEARNING_MAX_ADJUSTMENT", 20, 1, 50),
                duration(env, "LEARNING_HALF_LIFE", Duration.ofDays(14), false),
                duration(env, "LEARNING_TRAIN_EVERY", Duration.ZERO, true),
                text(env, "DATABASE_URL"),
                text(env, "REDIS_URL"),
                text(env, "RULES_PATH"),
                duration(env, "DEDUP_WINDOW", Duration.ZERO, false),
                retention(env),
                intValue(env, "MAX_BODY_BYTES", (int) DEFAULT_MAX_BODY_BYTES, 1, 1 << 30),
                text(env, "DEFAULT_NOTIFY_EMAIL"),
                text(env, "SMTP_HOST"),
                intValue(env, "SMTP_PORT", DEFAULT_SMTP_PORT, 1, 65535),
                text(env, "SMTP_USERNAME"),
                text(env, "SMTP_PASSWORD"),
                text(env, "SMTP_SENDER"),
                bool(env, "SMTP_REQUIRE_STARTTLS"),
                text(env, "SLACK_WEBHOOK_URL"),
                text(env, "TEAMS_WEBHOOK_URL"),
                list(env, "NOTIFY_ALLOWED_WEBHOOK_HOSTS", DEFAULT_WEBHOOK_HOSTS),
                list(env, "NOTIFY_ALLOWED_EMAIL_DOMAINS", ""),
                standard,
                background,
                sms(env),
                novu(env),
                text(env, "AUTH_BOOTSTRAP_EMAIL"),
                env.getOrDefault("AUTH_BOOTSTRAP_PASSWORD", ""),
                duration(env, "AUTH_SESSION_TTL", Duration.ofHours(12), false),
                choice(env, "AUTH_COOKIE_SECURE", "auto", "auto", "true", "false"),
                choice(env, "AUTH_COOKIE_SAMESITE", "lax", "lax", "strict", "none"),
                choice(env, "AUTH_SIGNUP", "off", "off", "approval"),
                sso(env),
                text(env, "APP_VERSION").isEmpty() ? "dev" : text(env, "APP_VERSION"),
                IpRange.parseList(text(env, "TRUSTED_PROXY")),
                intValue(env, "RATE_LIMIT_PER_MINUTE", DEFAULT_RATE_LIMIT_PER_MINUTE, 0, MAX_RATE_LIMIT_PER_MINUTE));
    }

    /**
     * The start-up warning for AUTH_COOKIE_SAMESITE=none (milestone 45h, finding F12), with the same text as the Go
     * service. It is a constant: it never holds a setting's value, a secret or a cookie.
     */
    public static final String CROSS_SITE_COOKIE_WARNING = "AUTH_COOKIE_SAMESITE=none: Safari and strict privacy settings "
            + "block this cross-site session cookie, so people cannot stay signed in. Put the console and the API on one site "
            + "(for example console.<domain> and api.<domain>) and set AUTH_COOKIE_SAMESITE=lax "
            + "guide=docs/deployment.md#console-and-api-on-one-site";

    /** The warnings to log at start-up about these settings; empty when there is nothing to say. */
    public List<String> startupWarnings() {
        List<String> out = new ArrayList<>();
        if ("none".equals(authCookieSameSite)) {
            out.add(CROSS_SITE_COOKIE_WARNING);
        }
        if (PUBLISHED_DEFAULTS.contains(apiKey)) {
            out.add("API_KEY is a published local default; use it only on your own computer");
        }
        if (PUBLISHED_DEFAULTS.contains(githubWebhookSecret)) {
            out.add("GITHUB_WEBHOOK_SECRET is a published local default; use it only on your own computer");
        }
        if ("password".equals(smtpPassword)) {
            out.add("SMTP_PASSWORD is a published local default; use it only on your own computer");
        }
        if (!apiKey.isEmpty() && apiKey.length() < MIN_API_KEY_LENGTH) {
            out.add("API_KEY is shorter than " + MIN_API_KEY_LENGTH + " characters; use a long random value");
        }
        return List.copyOf(out);
    }

    /** Recipients of critical email: DEFAULT_NOTIFY_EMAIL may hold several addresses separated by commas. */
    public List<String> emailRecipients() {
        return split(defaultNotifyEmail);
    }

    /** Whether SMTP is configured well enough to send. */
    public boolean smtpConfigured() {
        return !smtpHost.isEmpty() && !smtpSender.isEmpty();
    }

    /** Whether anything can send email: SMTP or Novu. */
    public boolean emailConfigured() {
        return smtpConfigured() || novu.enabled();
    }

    /** Where critical events (and routed standard and background events) are delivered. */
    public Targets targets() {
        return new Targets(emailConfigured() ? emailRecipients() : List.of(),
                slackWebhookUrl.isEmpty() ? List.of() : List.of(slackWebhookUrl),
                teamsWebhookUrl.isEmpty() ? List.of() : List.of(teamsWebhookUrl),
                sms.enabled() ? sms.recipients() : List.of());
    }

    /** The hosts outbound webhooks may target: the allow-list plus the hosts of the operator's own webhook URLs. */
    public List<String> webhookHostAllowList() {
        List<String> hosts = new ArrayList<>(allowedWebhookHosts);
        for (String raw : List.of(slackWebhookUrl, teamsWebhookUrl)) {
            if (!raw.isEmpty()) {
                try {
                    String host = URI.create(raw).getHost();
                    if (host != null) {
                        hosts.add(host);
                    }
                } catch (IllegalArgumentException ignored) {
                    // an unusable operator URL simply adds no host
                }
            }
        }
        return hosts;
    }

    /** The limits applied to what a /notify caller may ask the service to contact. */
    public Notify.Limits notifyLimits() {
        return new Notify.Limits(webhookHostAllowList(), allowedEmailDomains);
    }

    /** How often the cached rules and overrides are reloaded: at least one second, or 0 for never, as in Go. */
    private static Duration configRefresh(Map<String, String> env) {
        if (text(env, "CONFIG_REFRESH_INTERVAL").equals("0")) {
            return Duration.ZERO;
        }
        return duration(env, "CONFIG_REFRESH_INTERVAL", DEFAULT_CONFIG_REFRESH, true);
    }

    private static Novu novu(Map<String, String> env) {
        String url = text(env, "NOVU_API_URL");
        if (!url.isEmpty() && !httpAddress(url)) {
            throw new InvalidConfigException("NOVU_API_URL must be an http or https address");
        }
        String workflow = text(env, "NOVU_WORKFLOW_ID");
        return new Novu(text(env, "NOVU_API_KEY"), url.isEmpty() ? Novu.DEFAULT_API_URL : url,
                workflow.isEmpty() ? Novu.DEFAULT_WORKFLOW_ID : workflow);
    }

    private static boolean httpAddress(String raw) {
        try {
            URI uri = URI.create(raw);
            return uri.getHost() != null && ("http".equalsIgnoreCase(uri.getScheme()) || "https".equalsIgnoreCase(uri.getScheme()));
        } catch (IllegalArgumentException e) {
            return false;
        }
    }

    private static Sso sso(Map<String, String> env) {
        return new Sso(env.getOrDefault("AUTH_SECRET", ""), text(env, "PUBLIC_URL").replaceAll("/+$", ""),
                text(env, "CONSOLE_URL"), text(env, "ENTRA_TENANT_ID"), text(env, "OIDC_ISSUER"), text(env, "OIDC_NAME"),
                text(env, "OIDC_CLIENT_ID"), env.getOrDefault("OIDC_CLIENT_SECRET", ""),
                list(env, "OIDC_ALLOWED_DOMAINS", ""));
    }

    private static Sms sms(Map<String, String> env) {
        String gateway = choice(env, "SMS_GATEWAY", "", "", "mock", "http", "sns");
        Aws aws = new Aws(env.getOrDefault("AWS_REGION", ""), env.getOrDefault("AWS_ACCESS_KEY_ID", ""),
                env.getOrDefault("AWS_SECRET_ACCESS_KEY", ""), env.getOrDefault("AWS_SESSION_TOKEN", ""));
        if (gateway.equals("sns") && !aws.complete()) {
            throw new InvalidConfigException(Aws.SNS_NEEDS);
        }
        if (gateway.equals("sns")) {
            requirePrintable("AWS_ACCESS_KEY_ID", aws.accessKeyId());
            requirePrintable("AWS_SECRET_ACCESS_KEY", aws.secretAccessKey());
            requirePrintable("AWS_SESSION_TOKEN", aws.sessionToken());
        }
        List<String> recipients = list(env, "SMS_RECIPIENTS", "");
        for (String number : recipients) {
            if (!com.agentpulse.notification.application.Sms.validNumber(number)) {
                throw new InvalidConfigException("SMS_RECIPIENTS must be E.164 numbers such as +14155550100");
            }
        }
        String url = text(env, "SMS_HTTP_URL");
        if (gateway.equals("http")) {
            URI uri;
            try {
                uri = URI.create(url);
            } catch (IllegalArgumentException e) {
                uri = null;
            }
            if (uri == null || uri.getHost() == null || !(("http".equals(uri.getScheme())) || "https".equals(uri.getScheme()))) {
                throw new InvalidConfigException("SMS_HTTP_URL must be an http or https address when SMS_GATEWAY=http");
            }
        }
        return new Sms(gateway, recipients, url, headers(text(env, "SMS_HTTP_HEADERS")), text(env, "SMS_HTTP_BODY"),
                intValue(env, "SMS_DAILY_LIMIT", Sms.DEFAULT_DAILY_LIMIT, 0, 100000), aws);
    }

    /**
     * AWS credentials are printable ASCII. A stray newline would otherwise pass the start and then fail every send,
     * first noticed when a critical alert is due. The error names the setting, never its value.
     */
    private static void requirePrintable(String name, String value) {
        if (value.chars().anyMatch(c -> c < 0x20 || c > 0x7E)) {
            throw new InvalidConfigException(name
                    + " holds a character that cannot be sent, such as a newline or another control character");
        }
    }

    /** {@code Name=value,Name2=value2}; a pair with no name or no equals sign is refused. */
    private static Map<String, String> headers(String raw) {
        Map<String, String> out = new java.util.LinkedHashMap<>();
        for (String pair : split(raw)) {
            int eq = pair.indexOf('=');
            if (eq <= 0) {
                throw new InvalidConfigException("SMS_HTTP_HEADERS entries must look like Name=value");
            }
            out.put(pair.substring(0, eq).trim(), pair.substring(eq + 1).trim());
        }
        return out;
    }

    /** The first of the given words, lower-cased; a setting must be one of them. */
    private static String choice(Map<String, String> env, String name, String fallback, String... allowed) {
        String v = text(env, name).toLowerCase(java.util.Locale.ROOT);
        if (v.isEmpty()) {
            return fallback;
        }
        for (String a : allowed) {
            if (a.equals(v)) {
                return v;
            }
        }
        throw new InvalidConfigException(name + " must be one of " + String.join(", ", allowed));
    }

    /** Whether the bootstrap pair is usable: both set or both empty. */
    public boolean bootstrapConfigured() {
        return !authBootstrapEmail.isEmpty();
    }

    private static String text(Map<String, String> env, String name) {
        String v = env.get(name);
        return v == null ? "" : v.trim();
    }

    private static List<String> split(String raw) {
        return Arrays.stream(raw.split(",")).map(String::trim).filter(s -> !s.isEmpty()).toList();
    }

    private static List<String> list(Map<String, String> env, String name, String fallback) {
        String v = text(env, name);
        return split(v.isEmpty() ? fallback : v);
    }

    private static List<String> channels(Map<String, String> env, String name) {
        try {
            return Targets.parseChannels(list(env, name, ""));
        } catch (IllegalArgumentException e) {
            throw new InvalidConfigException(name + ": " + e.getMessage());
        }
    }

    private static boolean bool(Map<String, String> env, String name) {
        String v = text(env, name);
        if (v.isEmpty()) {
            return false;
        }
        if (v.equalsIgnoreCase("true")) {
            return true;
        }
        if (v.equalsIgnoreCase("false")) {
            return false;
        }
        throw new InvalidConfigException(name + " must be true or false");
    }

    private static int intValue(Map<String, String> env, String name, int fallback, int min, int max) {
        String v = text(env, name);
        if (v.isEmpty()) {
            return fallback;
        }
        try {
            int n = Integer.parseInt(v);
            if (n >= min && n <= max) {
                return n;
            }
        } catch (NumberFormatException ignored) {
            // reported below
        }
        throw new InvalidConfigException(name + " must be a whole number from " + min + " to " + max);
    }

    /** {@code EVENT_RETENTION}. A bare {@code 0} turns retention off, as in Go. */
    private static Duration retention(Map<String, String> env) {
        return "0".equals(text(env, "EVENT_RETENTION")) ? Duration.ZERO
                : duration(env, "EVENT_RETENTION", DEFAULT_RETENTION, true);
    }

    private static Duration duration(Map<String, String> env, String name, Duration fallback, boolean allowZero) {
        String v = text(env, name);
        if (v.isEmpty()) {
            return fallback;
        }
        try {
            Duration d = parseGoDuration(v);
            if (d.isNegative() || (d.isZero() && !allowZero)) {
                throw new IllegalArgumentException("not positive");
            }
            return d;
        } catch (RuntimeException e) {
            throw new InvalidConfigException(name + " must be a duration such as 10m, 30s or 2160h");
        }
    }

    /** Accepts the Go forms the shared settings use: 90s, 10m, 2h and combinations such as 1h30m. */
    static Duration parseGoDuration(String v) {
        Matcher m = DURATION_PART.matcher(v);
        Duration total = Duration.ZERO;
        int end = 0;
        while (m.find()) {
            if (m.start() != end) {
                throw new IllegalArgumentException("unexpected text");
            }
            long n = Long.parseLong(m.group(1));
            total = total.plus(switch (m.group(2)) {
                case "s" -> Duration.ofSeconds(n);
                case "m" -> Duration.ofMinutes(n);
                default -> Duration.ofHours(n);
            });
            end = m.end();
        }
        if (end == 0 || end != v.length()) {
            throw new IllegalArgumentException("unexpected text");
        }
        return total;
    }
}
