// Package config loads service configuration from environment variables. A secret setting can
// also come from a file (see Secret).
package config

import (
	"errors"
	"fmt"
	"log/slog"
	"net/netip"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/agentpulse/notification-service/pkg/telemetry"
)

// Defaults for settings that have one. Exported so docs and tests can refer to them.
const (
	DefaultPort            = 8080
	DefaultSMTPPort        = 587
	DefaultDedupWindow     = 10 * time.Minute
	DefaultMaxBodyBytes    = int64(1 << 20)
	DefaultRequestTimeout  = 25 * time.Second
	DefaultEventRetention  = 90 * 24 * time.Hour
	DefaultDBMaxOpenConns  = 25
	DefaultDBMaxIdleConns  = 5
	DefaultDBConnLifetime  = 30 * time.Minute
	DefaultConfigRefresh   = 10 * time.Second
	minConfigRefresh       = time.Second
	defaultWebhookHostList = "hooks.slack.com,outlook.office.com,outlook.office365.com,*.webhook.office.com"
)

// Config holds every runtime setting. Zero values are safe: they fail closed.
type Config struct {
	Address              string
	APIKey               string
	AllowUnauthenticated bool
	APIDocsEnabled       bool // serve /openapi.json and Swagger UI at /docs, with no auth; off by default
	DatabaseURL          string
	RedisURL             string
	RulesPath            string
	DedupWindow          time.Duration
	DefaultNotifyEmail   string
	SMTPHost             string
	SMTPPort             int
	SMTPUsername         string
	SMTPPassword         string
	// SMTPRequireSTARTTLS refuses to send mail over a connection that is not upgraded to TLS.
	SMTPRequireSTARTTLS bool
	// NovuAPIKey turns on Novu for email (with SMTP as the fallback when SMTP is configured). NovuAPIURL defaults
	// to Novu's cloud and NovuWorkflowID names the workflow that renders the message.
	NovuAPIKey      string
	NovuAPIURL      string
	NovuWorkflowID  string
	SMTPSender      string
	SlackWebhookURL string
	TeamsWebhookURL string
	// SMSGateway selects how texts leave the service: "" (off), "mock", "http" or "sns".
	SMSGateway     string
	SMSRecipients  []string
	SMSHTTPURL     string
	SMSHTTPHeaders map[string]string
	SMSHTTPBody    string
	// SMSDailyLimit caps queued SMS per UTC day. 0 means no cap. Critical events are never capped.
	SMSDailyLimit int
	// RateLimitPerMinute caps the inbound requests of one caller to one route group. 0 turns it off.
	RateLimitPerMinute int
	// TrustedProxies holds the addresses of TRUSTED_PROXY. Only they can name the client in X-Forwarded-For.
	// If it is empty, the client address is the address of the connection.
	TrustedProxies     []netip.Prefix
	AWSRegion          string
	AWSAccessKeyID     string
	AWSSecretAccessKey string
	AWSSessionToken    string
	// StandardChannels and BackgroundChannels list the channels that receive
	// those attention classes. Empty (the default) means the class is only recorded.
	StandardChannels   []string
	BackgroundChannels []string
	// Accounts and sign-in (all optional). The API key keeps working for services.
	AuthBootstrapEmail    string
	AuthBootstrapPassword string
	AuthSessionTTL        time.Duration
	// AuthCookieSecure is "auto" (secure when the request arrived over HTTPS), "true" or "false".
	AuthCookieSecure string
	// AuthCookieSameSite is "lax" (default), "strict" or "none" (needed when the console is on another site; forces Secure).
	AuthCookieSameSite string
	// AppVersion is the release this build belongs to (APP_VERSION, set by the image build). It is
	// reported by /health so a running service can be identified without a commit hash.
	AppVersion string
	// PersonalDelivery is true when PERSONAL_DELIVERY is on. The service can then create personal jobs
	// for console people.
	PersonalDelivery bool
	// HostedMode is true when HOSTED_MODE is on (milestone 50, MVP path). Only then can hosted
	// organisations be made. Off (the default) keeps a self-hosted deployment as it was.
	HostedMode bool
	// HostedSignupLimit is HOSTED_SIGNUP_LIMIT: the maximum number of people who can sign up
	// for a hosted workspace through single sign-on. 0 closes sign-up. Default 100.
	HostedSignupLimit int
	// AuthSignup is "off" (default) or "approval": people may ask for an account and
	// an admin must approve it before it can sign in.
	AuthSignup string
	// AuthEmailVerification is "off" (default) or "required". With "required", a self sign-up must
	// verify its email address. This needs CONSOLE_URL and an email provider.
	AuthEmailVerification string
	// AuthSecret signs the short-lived sign-in state. Set it when running several replicas.
	AuthSecret string
	// PublicURL is this service's own public address, used to build the identity provider callback.
	PublicURL string
	// ConsoleURL is where the browser is sent after single sign-on.
	ConsoleURL string
	// Single sign-on through any OpenID Connect provider. EntraTenantID is a shortcut for Microsoft Entra ID.
	EntraTenantID      string
	OIDCIssuer         string
	OIDCName           string
	OIDCClientID       string
	OIDCClientSecret   string
	OIDCAllowedDomains []string
	// OverridesAdminOnly stops members from creating always/never notify overrides (their feedback is then only a signal).
	OverridesAdminOnly bool
	// AttentionClassify lets Attention Intelligence refine events whose rule allows it (default on).
	AttentionClassify bool
	// AttentionDigestEvery is how often a digest is generated; zero means only on request.
	AttentionDigestEvery time.Duration
	// AttentionProvider chooses what powers Attention Intelligence: "heuristic" (default, no model),
	// "ollama" or "claude". A model that is down or invalid falls back to the heuristic.
	AttentionProvider string
	// OllamaURL and OllamaModel locate a local Ollama server (provider "ollama").
	OllamaURL   string
	OllamaModel string
	// AnthropicAPIKey is required for provider "claude" and is never logged or returned by the API.
	AnthropicAPIKey string
	// AttentionModel overrides the Claude model name (provider "claude").
	AttentionModel string
	// AttentionTimeout bounds one model call.
	AttentionTimeout time.Duration
	// AttentionAsync makes the attention step (classification, preferences, budget, delivery) run in a background
	// worker instead of while an event is ingested. Critical events are never deferred.
	AttentionAsync bool
	// AttentionWorkerInterval is how often the worker polls for pending and delayed events.
	AttentionWorkerInterval time.Duration
	// AttentionBudgetPerHour caps standard interruptions per rolling hour for the workspace; 0 turns the budget off.
	AttentionBudgetPerHour int
	// LearningMinSignals is how many dismissed or never signals (with no positive one) justify a suggestion.
	LearningMinSignals int
	// LearningLookback is how far back feedback is read for suggestions.
	LearningLookback time.Duration
	// LearningMinPeople is how many distinct people a score adjustment needs signals from.
	LearningMinPeople int
	// LearningMaxAdjustment is the most points a learned score adjustment may add or take away.
	LearningMaxAdjustment int
	// LearningHalfLife is the age at which a feedback signal counts half as much.
	LearningHalfLife time.Duration
	// LearningTrainEvery is how often a learning run is made; zero means only on request.
	LearningTrainEvery time.Duration
	// AttentionMaxCallsPerMin caps model calls per minute.
	AttentionMaxCallsPerMin int
	// DigestChannels lists the channels a digest is delivered to; empty means digests are only stored.
	DigestChannels        []string
	GitHubWebhookSecret   string
	AllowUnsignedWebhooks bool
	// DispatcherDisabled stops this process claiming queued deliveries (DISPATCHER_ENABLED=false), so one
	// service can own the queue when two share a database. Critical delivery is inline and unaffected.
	DispatcherDisabled bool
	// MigrateOnStartDisabled stops this process creating or updating the schema when it starts
	// (MIGRATE_ON_START=false; the default true keeps the old behaviour). Use it when the service runs
	// with a database role without DDL rights and cmd/migrate runs as a one-off job before each rollout
	// (milestone 49h, decision D5). The zero value migrates, like DispatcherDisabled.
	MigrateOnStartDisabled bool
	// OTLPEndpoint is the collector the service sends spans to (OTEL_EXPORTER_OTLP_ENDPOINT);
	// empty turns span export off. OTLPHeaders go with every export and are never logged.
	OTLPEndpoint string
	OTLPHeaders  map[string]string
	// OTELServiceName names this service in exported spans (OTEL_SERVICE_NAME).
	OTELServiceName string
	// OTELExportBatch and OTELExportBuffer bound one export request and the spans waiting.
	OTELExportBatch     int
	OTELExportBuffer    int
	MaxBodyBytes        int64
	RequestTimeout      time.Duration
	CORSAllowedOrigins  []string
	AllowedWebhookHosts []string
	AllowedEmailDomains []string
	// ActionsCallbackAllowedHosts lists the hosts a tenant callback URL may use (exact or "*.suffix"; empty
	// refuses every URL). ActionsCallbackAllowInsecure also allows http and private addresses, for local
	// development. ActionsCallbackSecret signs callbacks (at least 32 bytes, never logged); unset means
	// no callback is sent.
	ActionsCallbackAllowedHosts  []string
	ActionsCallbackAllowInsecure bool
	ActionsCallbackSecret        string
	// ActionsPublicBaseURL is where action links point (https, or http for localhost; no query,
	// fragment or user info; a path prefix is allowed), without a trailing slash. Unset means no
	// links. ActionsSigningSecret signs the tokens in them (at least 32 bytes, required with the
	// base URL, never logged, different from ActionsCallbackSecret).
	ActionsPublicBaseURL string
	ActionsSigningSecret string
	// SlackBotToken is the bot token (xoxb-..., never logged) that sends direct messages to app
	// users; unset means no Slack direct messages. SlackAPIURL is Slack's API base, only ever
	// changed in tests (milestone 40d-2).
	SlackBotToken  string
	SlackAPIURL    string
	EventRetention time.Duration
	// ConfigRefreshInterval is how often the cached rules, overrides and workspace preferences
	// are reloaded from the store. Zero turns the reload off.
	ConfigRefreshInterval time.Duration
	DBMaxOpenConns        int
	DBMaxIdleConns        int
	DBConnMaxLifetime     time.Duration
	LogLevel              slog.Level
}

// LoadConfig reads configuration from the environment and validates it.
func LoadConfig() (*Config, error) {
	var (
		cfg Config
		err error
	)

	secrets, err := loadSecrets()
	if err != nil {
		return nil, err
	}

	port, err := envInt("PORT", DefaultPort, 1, 65535)
	if err != nil {
		return nil, err
	}
	cfg.Address = ":" + strconv.Itoa(port)

	if cfg.SMTPPort, err = envInt("SMTP_PORT", DefaultSMTPPort, 1, 65535); err != nil {
		return nil, err
	}
	if cfg.DedupWindow, err = envDuration("DEDUP_WINDOW", DefaultDedupWindow, false); err != nil {
		return nil, err
	}
	if cfg.RequestTimeout, err = envDuration("REQUEST_TIMEOUT", DefaultRequestTimeout, false); err != nil {
		return nil, err
	}
	// Zero disables retention, so zero is a legal value here.
	if cfg.EventRetention, err = envDuration("EVENT_RETENTION", DefaultEventRetention, true); err != nil {
		return nil, err
	}
	if cfg.ConfigRefreshInterval, err = envDuration("CONFIG_REFRESH_INTERVAL", DefaultConfigRefresh, true); err != nil {
		return nil, err
	}
	if cfg.ConfigRefreshInterval > 0 && cfg.ConfigRefreshInterval < minConfigRefresh {
		return nil, fmt.Errorf("invalid CONFIG_REFRESH_INTERVAL: at least %s, or 0 to turn it off", minConfigRefresh)
	}
	if cfg.DBConnMaxLifetime, err = envDuration("DB_CONN_MAX_LIFETIME", DefaultDBConnLifetime, false); err != nil {
		return nil, err
	}
	if cfg.DBMaxOpenConns, err = envInt("DB_MAX_OPEN_CONNS", DefaultDBMaxOpenConns, 1, 1000); err != nil {
		return nil, err
	}
	if cfg.DBMaxIdleConns, err = envInt("DB_MAX_IDLE_CONNS", DefaultDBMaxIdleConns, 0, 1000); err != nil {
		return nil, err
	}
	maxBody, err := envInt("MAX_BODY_BYTES", int(DefaultMaxBodyBytes), 1, 1<<30)
	if err != nil {
		return nil, err
	}
	cfg.MaxBodyBytes = int64(maxBody)

	logLevel := slog.LevelInfo
	if v := os.Getenv("LOG_LEVEL"); v != "" {
		if err := logLevel.UnmarshalText([]byte(v)); err != nil {
			return nil, fmt.Errorf("invalid LOG_LEVEL: %q", v)
		}
	}
	cfg.LogLevel = logLevel

	if cfg.AllowUnsignedWebhooks, err = envBool("ALLOW_UNSIGNED_WEBHOOKS"); err != nil {
		return nil, err
	}
	if cfg.AllowUnauthenticated, err = envBool("ALLOW_UNAUTHENTICATED_API"); err != nil {
		return nil, err
	}
	if cfg.APIDocsEnabled, err = envBool("API_DOCS_ENABLED"); err != nil {
		return nil, err
	}
	dispatcherOn := true
	if os.Getenv("DISPATCHER_ENABLED") != "" {
		if dispatcherOn, err = envBool("DISPATCHER_ENABLED"); err != nil {
			return nil, err
		}
	}
	cfg.DispatcherDisabled = !dispatcherOn
	migrateOn := true
	if os.Getenv("MIGRATE_ON_START") != "" {
		if migrateOn, err = envBool("MIGRATE_ON_START"); err != nil {
			return nil, err
		}
	}
	cfg.MigrateOnStartDisabled = !migrateOn
	if err = loadOTLP(&cfg, secrets["OTEL_EXPORTER_OTLP_HEADERS"]); err != nil {
		return nil, err
	}

	cfg.APIKey = secrets["API_KEY"]
	cfg.DatabaseURL = secrets["DATABASE_URL"]
	cfg.RedisURL = secrets["REDIS_URL"]
	cfg.RulesPath = os.Getenv("RULES_PATH")
	cfg.DefaultNotifyEmail = os.Getenv("DEFAULT_NOTIFY_EMAIL")
	cfg.SMTPHost = os.Getenv("SMTP_HOST")
	cfg.SMTPUsername = os.Getenv("SMTP_USERNAME")
	cfg.NovuAPIKey = secrets["NOVU_API_KEY"]
	cfg.NovuAPIURL = strings.TrimSpace(os.Getenv("NOVU_API_URL"))
	cfg.NovuWorkflowID = strings.TrimSpace(os.Getenv("NOVU_WORKFLOW_ID"))
	if cfg.NovuAPIURL != "" {
		if u, perr := url.Parse(cfg.NovuAPIURL); perr != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
			return nil, errors.New("invalid NOVU_API_URL: use an http or https address")
		}
	}
	if v := os.Getenv("SMTP_REQUIRE_STARTTLS"); v != "" {
		if cfg.SMTPRequireSTARTTLS, err = envBool("SMTP_REQUIRE_STARTTLS"); err != nil {
			return nil, err
		}
	}
	cfg.SMTPPassword = secrets["SMTP_PASSWORD"]
	cfg.SMTPSender = os.Getenv("SMTP_SENDER")
	cfg.SlackWebhookURL = secrets["SLACK_WEBHOOK_URL"]
	cfg.TeamsWebhookURL = secrets["TEAMS_WEBHOOK_URL"]
	cfg.GitHubWebhookSecret = secrets["GITHUB_WEBHOOK_SECRET"]

	cfg.AuthBootstrapEmail = strings.TrimSpace(os.Getenv("AUTH_BOOTSTRAP_EMAIL"))
	cfg.AuthBootstrapPassword = secrets["AUTH_BOOTSTRAP_PASSWORD"]
	if (cfg.AuthBootstrapEmail == "") != (cfg.AuthBootstrapPassword == "") {
		return nil, errors.New("AUTH_BOOTSTRAP_EMAIL and AUTH_BOOTSTRAP_PASSWORD must be set together")
	}
	if cfg.AuthSessionTTL, err = envDuration("AUTH_SESSION_TTL", 12*time.Hour, false); err != nil {
		return nil, err
	}
	cfg.AuthCookieSecure = strings.ToLower(strings.TrimSpace(envDefault("AUTH_COOKIE_SECURE", "auto")))
	if cfg.AuthCookieSecure != "auto" && cfg.AuthCookieSecure != "true" && cfg.AuthCookieSecure != "false" {
		return nil, fmt.Errorf("invalid AUTH_COOKIE_SECURE: %q (use auto, true or false)", cfg.AuthCookieSecure)
	}
	cfg.AuthCookieSameSite = strings.ToLower(strings.TrimSpace(envDefault("AUTH_COOKIE_SAMESITE", "lax")))
	switch cfg.AuthCookieSameSite {
	case "lax", "strict", "none":
	default:
		return nil, fmt.Errorf("invalid AUTH_COOKIE_SAMESITE: %q (use lax, strict or none)", cfg.AuthCookieSameSite)
	}
	cfg.AppVersion = envDefault("APP_VERSION", "dev")
	switch v := strings.ToLower(strings.TrimSpace(envDefault("PERSONAL_DELIVERY", "off"))); v {
	case "off":
	case "on":
		cfg.PersonalDelivery = true
	default:
		return nil, fmt.Errorf("invalid PERSONAL_DELIVERY: %q (use off or on)", v)
	}
	switch v := strings.ToLower(strings.TrimSpace(envDefault("HOSTED_MODE", "off"))); v {
	case "off":
	case "on":
		cfg.HostedMode = true
	default:
		return nil, fmt.Errorf("invalid HOSTED_MODE: %q (use off or on)", v)
	}
	if cfg.HostedSignupLimit, err = envInt("HOSTED_SIGNUP_LIMIT", 100, 0, 1000000); err != nil {
		return nil, err
	}
	cfg.AuthSignup = strings.ToLower(strings.TrimSpace(envDefault("AUTH_SIGNUP", "off")))
	switch cfg.AuthSignup {
	case "off", "approval":
	default:
		return nil, fmt.Errorf("invalid AUTH_SIGNUP: %q (use off or approval)", cfg.AuthSignup)
	}
	cfg.AuthEmailVerification = strings.ToLower(strings.TrimSpace(envDefault("AUTH_EMAIL_VERIFICATION", "off")))
	switch cfg.AuthEmailVerification {
	case "off", "required":
	default:
		return nil, fmt.Errorf("invalid AUTH_EMAIL_VERIFICATION: %q (use off or required)", cfg.AuthEmailVerification)
	}
	cfg.AuthSecret = secrets["AUTH_SECRET"]
	if cfg.OverridesAdminOnly, err = envBool("OVERRIDES_ADMIN_ONLY"); err != nil {
		return nil, err
	}
	cfg.PublicURL = strings.TrimRight(strings.TrimSpace(os.Getenv("PUBLIC_URL")), "/")
	cfg.ConsoleURL = strings.TrimSpace(os.Getenv("CONSOLE_URL"))
	cfg.EntraTenantID = strings.TrimSpace(os.Getenv("ENTRA_TENANT_ID"))
	cfg.OIDCIssuer = strings.TrimSpace(os.Getenv("OIDC_ISSUER"))
	cfg.OIDCName = strings.TrimSpace(os.Getenv("OIDC_NAME"))
	cfg.OIDCClientID = strings.TrimSpace(os.Getenv("OIDC_CLIENT_ID"))
	cfg.OIDCClientSecret = secrets["OIDC_CLIENT_SECRET"]
	cfg.OIDCAllowedDomains = envList("OIDC_ALLOWED_DOMAINS", "")

	cfg.SMSGateway = strings.ToLower(strings.TrimSpace(os.Getenv("SMS_GATEWAY")))
	switch cfg.SMSGateway {
	case "", "mock", "http", "sns":
	default:
		return nil, fmt.Errorf("invalid SMS_GATEWAY: %q (use mock, http or sns)", cfg.SMSGateway)
	}
	cfg.SMSRecipients = envList("SMS_RECIPIENTS", "")
	cfg.SMSHTTPURL = os.Getenv("SMS_HTTP_URL")
	cfg.SMSHTTPBody = os.Getenv("SMS_HTTP_BODY")
	if cfg.SMSHTTPHeaders, err = parseHeaders(secrets["SMS_HTTP_HEADERS"]); err != nil {
		return nil, err
	}
	if cfg.SMSDailyLimit, err = envInt("SMS_DAILY_LIMIT", defaultSMSDailyLimit, 0, 100000); err != nil {
		return nil, err
	}
	if cfg.RateLimitPerMinute, err = envInt("RATE_LIMIT_PER_MINUTE", DefaultRateLimitPerMinute, 0, maxRateLimitPerMinute); err != nil {
		return nil, err
	}
	if cfg.TrustedProxies, err = ParseTrustedProxies(os.Getenv("TRUSTED_PROXY")); err != nil {
		return nil, err
	}
	cfg.AWSRegion = os.Getenv("AWS_REGION")
	cfg.AWSAccessKeyID = secrets["AWS_ACCESS_KEY_ID"]
	cfg.AWSSecretAccessKey = secrets["AWS_SECRET_ACCESS_KEY"]
	cfg.AWSSessionToken = secrets["AWS_SESSION_TOKEN"]
	cfg.StandardChannels = envList("NOTIFY_STANDARD_CHANNELS", "")
	cfg.DigestChannels = envList("NOTIFY_DIGEST_CHANNELS", "")
	cfg.AttentionClassify = true
	if v := os.Getenv("ATTENTION_CLASSIFY"); v != "" {
		if cfg.AttentionClassify, err = envBool("ATTENTION_CLASSIFY"); err != nil {
			return nil, err
		}
	}
	if cfg.AttentionDigestEvery, err = envDuration("ATTENTION_DIGEST_EVERY", 0, true); err != nil {
		return nil, err
	}
	cfg.BackgroundChannels = envList("NOTIFY_BACKGROUND_CHANNELS", "")
	cfg.AttentionProvider = strings.ToLower(envDefault("ATTENTION_PROVIDER", ProviderHeuristic))
	switch cfg.AttentionProvider {
	case ProviderHeuristic, ProviderOllama, ProviderClaude:
	default:
		return nil, fmt.Errorf("invalid ATTENTION_PROVIDER: %q (use heuristic, ollama or claude)", cfg.AttentionProvider)
	}
	cfg.OllamaURL = os.Getenv("OLLAMA_URL")
	cfg.OllamaModel = os.Getenv("OLLAMA_MODEL")
	cfg.AnthropicAPIKey = secrets["ANTHROPIC_API_KEY"]
	cfg.AttentionModel = os.Getenv("ATTENTION_MODEL")
	if cfg.AttentionProvider == ProviderClaude && strings.TrimSpace(cfg.AnthropicAPIKey) == "" {
		return nil, errors.New("ATTENTION_PROVIDER=claude requires ANTHROPIC_API_KEY")
	}
	if cfg.AttentionTimeout, err = envDuration("ATTENTION_TIMEOUT", defaultAttentionTimeout, false); err != nil {
		return nil, err
	}
	if v := os.Getenv("ATTENTION_ASYNC"); v != "" {
		if cfg.AttentionAsync, err = envBool("ATTENTION_ASYNC"); err != nil {
			return nil, err
		}
	}
	if cfg.AttentionWorkerInterval, err = envDuration("ATTENTION_WORKER_INTERVAL", defaultAttentionWorkerInterval, false); err != nil {
		return nil, err
	}
	if cfg.AttentionBudgetPerHour, err = envInt("ATTENTION_BUDGET_PER_HOUR", defaultAttentionBudgetPerHour, 0, 100000); err != nil {
		return nil, err
	}
	if cfg.LearningMinSignals, err = envInt("LEARNING_MIN_SIGNALS", defaultLearningMinSignals, 1, 10000); err != nil {
		return nil, err
	}
	if cfg.LearningLookback, err = envDuration("LEARNING_LOOKBACK", defaultLearningLookback, false); err != nil {
		return nil, err
	}
	if cfg.LearningMinPeople, err = envInt("LEARNING_MIN_PEOPLE", defaultLearningMinPeople, 1, 1000); err != nil {
		return nil, err
	}
	if cfg.LearningMaxAdjustment, err = envInt("LEARNING_MAX_ADJUSTMENT", defaultLearningMaxAdjustment, 1, 50); err != nil {
		return nil, err
	}
	if cfg.LearningHalfLife, err = envDuration("LEARNING_HALF_LIFE", defaultLearningHalfLife, false); err != nil {
		return nil, err
	}
	if cfg.LearningTrainEvery, err = envDuration("LEARNING_TRAIN_EVERY", 0, true); err != nil {
		return nil, err
	}
	if cfg.AttentionMaxCallsPerMin, err = envInt("ATTENTION_MAX_CALLS_PER_MIN", defaultAttentionMaxCalls, 1, 100000); err != nil {
		return nil, err
	}
	cfg.CORSAllowedOrigins = envList("CORS_ALLOWED_ORIGINS", "")
	cfg.AllowedWebhookHosts = envList("NOTIFY_ALLOWED_WEBHOOK_HOSTS", defaultWebhookHostList)
	cfg.AllowedEmailDomains = envList("NOTIFY_ALLOWED_EMAIL_DOMAINS", "")
	cfg.ActionsCallbackAllowedHosts = envList("ACTIONS_CALLBACK_ALLOWED_HOSTS", "")
	if cfg.ActionsCallbackAllowInsecure, err = envBool("ACTIONS_CALLBACK_ALLOW_INSECURE"); err != nil {
		return nil, err
	}
	cfg.ActionsCallbackSecret = secrets["ACTIONS_CALLBACK_SECRET"]
	if n := len(cfg.ActionsCallbackSecret); n > 0 && n < MinActionsCallbackSecretLen {
		// Never repeat the value: report only that it is too short.
		return nil, fmt.Errorf("ACTIONS_CALLBACK_SECRET must be at least %d bytes", MinActionsCallbackSecretLen)
	}
	if err := loadActionLinks(&cfg, secrets["ACTIONS_SIGNING_SECRET"]); err != nil {
		return nil, err
	}
	if err := loadSlackBot(&cfg, secrets["SLACK_BOT_TOKEN"]); err != nil {
		return nil, err
	}

	return &cfg, nil
}

// MinActionsSigningSecretLen is the shortest ACTIONS_SIGNING_SECRET accepted, in bytes.
const MinActionsSigningSecretLen = 32

// loadActionLinks reads and checks the action link settings (milestone 40b-3). Errors name the
// setting and never repeat a value.
func loadActionLinks(cfg *Config, signingSecret string) error {
	cfg.ActionsSigningSecret = signingSecret
	raw := strings.TrimSpace(os.Getenv("ACTIONS_PUBLIC_BASE_URL"))
	if n := len(cfg.ActionsSigningSecret); n > 0 && n < MinActionsSigningSecretLen {
		return fmt.Errorf("ACTIONS_SIGNING_SECRET must be at least %d bytes", MinActionsSigningSecretLen)
	}
	if cfg.ActionsSigningSecret != "" && cfg.ActionsSigningSecret == cfg.ActionsCallbackSecret {
		return errors.New("ACTIONS_SIGNING_SECRET must differ from ACTIONS_CALLBACK_SECRET")
	}
	if raw == "" {
		return nil
	}
	if cfg.ActionsSigningSecret == "" {
		return errors.New("ACTIONS_SIGNING_SECRET is required when ACTIONS_PUBLIC_BASE_URL is set")
	}
	base, err := validActionsBaseURL(raw)
	if err != nil {
		return err
	}
	cfg.ActionsPublicBaseURL = base
	return nil
}

// validActionsBaseURL checks the public base URL of action links and returns it without a
// trailing slash. The error never repeats the value.
func validActionsBaseURL(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" {
		return "", errors.New("ACTIONS_PUBLIC_BASE_URL must be an absolute url")
	}
	local := u.Hostname() == "localhost" || u.Hostname() == "127.0.0.1"
	if u.Scheme != "https" && (u.Scheme != "http" || !local) {
		return "", errors.New("ACTIONS_PUBLIC_BASE_URL must use https (http only for localhost or 127.0.0.1)")
	}
	if u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || strings.Contains(raw, "#") {
		return "", errors.New("ACTIONS_PUBLIC_BASE_URL must not contain user info, a query or a fragment")
	}
	return strings.TrimRight(raw, "/"), nil
}

// MinActionsCallbackSecretLen is the shortest ACTIONS_CALLBACK_SECRET accepted, in bytes.
const MinActionsCallbackSecretLen = 32

// DefaultEmailRecipients returns DEFAULT_NOTIFY_EMAIL as a trimmed list.
func (c *Config) DefaultEmailRecipients() []string {
	return splitList(c.DefaultNotifyEmail)
}

// SlackWebhookURLs returns the configured Slack webhook, if any.
func (c *Config) SlackWebhookURLs() []string {
	if c.SlackWebhookURL == "" {
		return nil
	}
	return []string{c.SlackWebhookURL}
}

// TeamsWebhookURLs returns the configured Teams webhook, if any.
func (c *Config) TeamsWebhookURLs() []string {
	if c.TeamsWebhookURL == "" {
		return nil
	}
	return []string{c.TeamsWebhookURL}
}

// WebhookHostAllowList returns the hosts outbound webhooks may target: the
// configured allow-list plus the hosts of the operator-configured webhook URLs.
func (c *Config) WebhookHostAllowList() []string {
	hosts := append([]string{}, c.AllowedWebhookHosts...)
	for _, raw := range []string{c.SlackWebhookURL, c.TeamsWebhookURL} {
		if u, err := url.Parse(raw); err == nil && u.Hostname() != "" {
			hosts = append(hosts, u.Hostname())
		}
	}
	return hosts
}

func envInt(name string, def, min, max int) (int, error) {
	v := os.Getenv(name)
	if v == "" {
		return def, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return 0, fmt.Errorf("invalid %s: %w", name, err)
	}
	if n < min || n > max {
		return 0, fmt.Errorf("invalid %s: out of range", name)
	}
	return n, nil
}

func envDuration(name string, def time.Duration, allowZero bool) (time.Duration, error) {
	v := os.Getenv(name)
	if v == "" {
		return def, nil
	}
	d, err := time.ParseDuration(v)
	if err != nil || d < 0 || (d == 0 && !allowZero) {
		return 0, fmt.Errorf("invalid %s: %q", name, v)
	}
	return d, nil
}

func envBool(name string) (bool, error) {
	v := os.Getenv(name)
	if v == "" {
		return false, nil
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		return false, fmt.Errorf("invalid %s: %q", name, v)
	}
	return b, nil
}

// DefaultRateLimitPerMinute is the default of RATE_LIMIT_PER_MINUTE.
const DefaultRateLimitPerMinute = 600

// maxRateLimitPerMinute bounds the setting so that the time of one token stays a sensible number.
const maxRateLimitPerMinute = 1_000_000

// defaultSMSDailyLimit bounds queued SMS spend until an operator chooses otherwise.
const defaultSMSDailyLimit = 50

// parseHeaders reads "Name=value,Name2=value2" into a map.
func parseHeaders(s string) (map[string]string, error) {
	out := map[string]string{}
	for _, pair := range splitList(s) {
		name, value, ok := strings.Cut(pair, "=")
		if name = strings.TrimSpace(name); !ok || name == "" {
			return nil, errors.New("invalid SMS_HTTP_HEADERS entry (use Name=value)")
		}
		out[name] = strings.TrimSpace(value)
	}
	return out, nil
}

func envDefault(name, def string) string {
	if v, ok := os.LookupEnv(name); ok && v != "" {
		return v
	}
	return def
}

func envList(name, def string) []string {
	v, ok := os.LookupEnv(name)
	if !ok {
		v = def
	}
	return splitList(v)
}

// splitList splits a comma-separated list, trimming blanks and dropping empties.
func splitList(s string) []string {
	var out []string
	for _, part := range strings.Split(s, ",") {
		if part = strings.TrimSpace(part); part != "" {
			out = append(out, part)
		}
	}
	return out
}

// Attention Intelligence providers for ATTENTION_PROVIDER.
const (
	ProviderHeuristic = "heuristic"
	ProviderOllama    = "ollama"
	ProviderClaude    = "claude"
)

const (
	defaultAttentionTimeout        = 5 * time.Second
	defaultAttentionMaxCalls       = 60
	defaultAttentionWorkerInterval = 2 * time.Second
	defaultAttentionBudgetPerHour  = 10
	defaultLearningMinSignals      = 5
	defaultLearningLookback        = 30 * 24 * time.Hour
	defaultLearningMinPeople       = 2
	defaultLearningMaxAdjustment   = 20
	defaultLearningHalfLife        = 14 * 24 * time.Hour
)

// loadOTLP reads the span export settings. Nothing is exported unless an endpoint is set.
func loadOTLP(cfg *Config, rawHeaders string) error {
	if v := os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT"); v != "" {
		endpoint, err := telemetry.ParseOTLPEndpoint(v)
		if err != nil {
			return fmt.Errorf("invalid OTEL_EXPORTER_OTLP_ENDPOINT: %w", err)
		}
		cfg.OTLPEndpoint = endpoint
	}
	headers, err := parseOTLPHeaders(rawHeaders)
	if err != nil {
		return err
	}
	cfg.OTLPHeaders = headers
	cfg.OTELServiceName = envDefault("OTEL_SERVICE_NAME", "notification-service")
	if cfg.OTELExportBuffer, err = envInt("OTEL_EXPORT_BUFFER", telemetry.DefaultExportBuffer, 1, telemetry.MaxExportBuffer); err != nil {
		return err
	}
	if cfg.OTELExportBatch, err = envInt("OTEL_EXPORT_BATCH", telemetry.DefaultExportBatch, 1, telemetry.MaxExportBatch); err != nil {
		return err
	}
	if cfg.OTELExportBatch > cfg.OTELExportBuffer {
		return errors.New("invalid OTEL_EXPORT_BATCH: larger than OTEL_EXPORT_BUFFER")
	}
	return nil
}

// parseOTLPHeaders reads OTEL_EXPORTER_OTLP_HEADERS, "name=value,name2=value2" with
// URL-encoded values as the OpenTelemetry specification defines. A mistake is reported by
// position only, because the value may be a credential.
func parseOTLPHeaders(s string) (map[string]string, error) {
	out := map[string]string{}
	for i, pair := range splitList(s) {
		name, value, ok := strings.Cut(pair, "=")
		name = strings.TrimSpace(name)
		decoded, err := url.QueryUnescape(strings.TrimSpace(value))
		if !ok || name == "" || err != nil {
			return nil, fmt.Errorf("invalid OTEL_EXPORTER_OTLP_HEADERS: entry %d must be name=value", i+1)
		}
		out[name] = decoded
	}
	return out, nil
}
