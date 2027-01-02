package server

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/agentpulse/notification-service/pkg/actions"
	"github.com/agentpulse/notification-service/pkg/agents"
	"github.com/agentpulse/notification-service/pkg/apidocs"
	"github.com/agentpulse/notification-service/pkg/appnotify"
	"github.com/agentpulse/notification-service/pkg/attention"
	"github.com/agentpulse/notification-service/pkg/attention/llm"
	"github.com/agentpulse/notification-service/pkg/auth"
	"github.com/agentpulse/notification-service/pkg/budget"
	"github.com/agentpulse/notification-service/pkg/callbacks"
	"github.com/agentpulse/notification-service/pkg/channels"
	"github.com/agentpulse/notification-service/pkg/config"
	"github.com/agentpulse/notification-service/pkg/contacts"
	"github.com/agentpulse/notification-service/pkg/db"
	"github.com/agentpulse/notification-service/pkg/dedup"
	"github.com/agentpulse/notification-service/pkg/delivery"
	"github.com/agentpulse/notification-service/pkg/event"
	"github.com/agentpulse/notification-service/pkg/feed"
	"github.com/agentpulse/notification-service/pkg/feedback"
	"github.com/agentpulse/notification-service/pkg/inbox"
	"github.com/agentpulse/notification-service/pkg/insights"
	"github.com/agentpulse/notification-service/pkg/learning"
	"github.com/agentpulse/notification-service/pkg/mcp"
	"github.com/agentpulse/notification-service/pkg/metrics"
	"github.com/agentpulse/notification-service/pkg/notification"
	"github.com/agentpulse/notification-service/pkg/notification/impl"
	"github.com/agentpulse/notification-service/pkg/orgs"
	"github.com/agentpulse/notification-service/pkg/overrides"
	"github.com/agentpulse/notification-service/pkg/pipeline"
	"github.com/agentpulse/notification-service/pkg/policy"
	"github.com/agentpulse/notification-service/pkg/preferences"
	"github.com/agentpulse/notification-service/pkg/ratelimit"
	"github.com/agentpulse/notification-service/pkg/recipients"
	"github.com/agentpulse/notification-service/pkg/rules"
	"github.com/agentpulse/notification-service/pkg/schedule"
	"github.com/agentpulse/notification-service/pkg/sms"
	"github.com/agentpulse/notification-service/pkg/stream"
	"github.com/agentpulse/notification-service/pkg/telemetry"
)

const (
	readHeaderTimeout = 10 * time.Second
	readTimeout       = 30 * time.Second
	// writeTimeout must exceed the request timeout so handlers can still answer
	// after a slow delivery hits its own deadline.
	writeTimeout    = 40 * time.Second
	idleTimeout     = 120 * time.Second
	shutdownTimeout = 10 * time.Second
	// backgroundDrainTimeout bounds the wait, at shutdown, for the best-effort Slack sends of
	// critical events to finish before the database closes.
	backgroundDrainTimeout = 10 * time.Second
	redisConnectTimeout    = 5 * time.Second
	githubEventHeader      = "X-GitHub-Event"
	githubDeliveryHdr      = "X-GitHub-Delivery"
	maxDeliveryIDLen       = 64
	errInternal            = "internal error"
	errInvalidPayload      = "invalid request payload"
	errTooLarge            = "request body too large"
	errMethod              = "method not allowed"
)

// Server wires the HTTP layer to the pipeline and its dependencies.
// spanFlushTimeout bounds how long shutdown waits to send the spans still buffered.
const spanFlushTimeout = 5 * time.Second

type Server struct {
	cfg             *config.Config
	logger          *slog.Logger
	service         notification.NotificationService
	deliveryService *delivery.Service
	deliveryStore   delivery.Store
	dispatcher      *delivery.Dispatcher
	smsGateway      sms.Gateway
	auth            *auth.Service
	// mailSender sends password reset and verification links. It is nil if the two features are off.
	mailSender *auth.MailSender
	oidc       *auth.OIDC
	authSecret []byte
	eventRepo  event.Repository
	sqlDB      *sql.DB
	inbox      *inbox.Service
	// inboxState is the inbox state of the console workspace; workspaceViews scopes it.
	inboxState inbox.Repository
	insights   *insights.Service
	// agents is the agent registry. It only describes agents; the pipeline does not read it.
	agents *agents.Service
	// orgs holds the hosted workspaces and their keys (milestone 50, MVP path).
	orgs          *orgs.Service
	rules         *rules.Service
	channelTester *channels.Tester
	routes        map[string][]string // parsed (lower-cased) route table, per attention class
	preferences   *preferences.Service
	contacts      *contacts.Service
	// accounts is the account store. The resolver reads it when the service sends to a console person.
	accounts auth.Store
	// personal serves the delivery views of a console person.
	personal *recipients.Personal
	// tenantPreferences are app integration people's preferences, applied to their non-critical events.
	tenantPreferences *preferences.TenantService
	tenantRules       *rules.TenantService
	// appNotify serves POST /v1/notify.
	appNotify *appnotify.Service
	// inAppFeed serves GET /v1/tenants/{tenantId}/users/{userId}/in-app-feed; it only reads.
	inAppFeed *feed.Service
	// apiDocs serves /docs and /openapi.json; nil unless API_DOCS_ENABLED is true.
	apiDocs *apidocs.Handler

	// callbacks holds each tenant's callback URL; the signed sender is registered on the dispatcher.
	callbacks *callbacks.Service
	// actionLinker makes the action links of tenant emails; nil without ACTIONS_PUBLIC_BASE_URL.
	actionLinker *actions.Linker
	// slackBot sends Slack direct messages to app users; nil without SLACK_BOT_TOKEN.
	slackBot delivery.Provider
	// actions serves GET and POST /v1/actions/{token}; nil without ACTIONS_SIGNING_SECRET.
	actions     *actions.Service
	actionPages *actions.Pages
	broker      *stream.Broker
	// shutdown is closed when the server stops, so live streams end instead of delaying shutdown.
	shutdown      chan struct{}
	shutdownOnce  sync.Once
	feedback      *feedback.Service
	feedbackStore feedback.Store
	// tenantFeedback records app integration people's signals (POST /v1/feedback); it only stores them.
	tenantFeedback *feedback.TenantService
	// tenantAnalytics serves GET /v1/analytics/feedback; it only reads.
	tenantAnalytics *insights.TenantFeedback
	// tenantLearning serves /v1/learning/suggestions: app-submitted score suggestions.
	tenantLearning  *learning.AppSuggestions
	learning        *learning.Service
	tuner           *learning.Tuner
	tuning          *attention.Tuning
	digests         *attention.Generator
	digestStore     attention.DigestStore
	digestScheduler *attention.Scheduler
	// leases lets only one replica run each scheduled job (digest, learning run, retention).
	leases          schedule.Store
	explainer       attention.Explainer
	classifier      attention.Classifier
	attentionWorker *attention.Worker
	mcp             *mcp.Server
	tracer          *telemetry.Tracer
	redisClient     *redis.Client
	attentionLLM    *llm.Model
	overrides       *overrides.Service
	policyEngine    *policy.Engine
	eventPipeline   *pipeline.Pipeline
	metrics         *metrics.Registry
	// limiter limits inbound requests; nil when RATE_LIMIT_PER_MINUTE is 0.
	limiter ratelimit.Limiter
	purger  event.Purger
	http    *http.Server
	closers []func() error
}

// NewServer wires the service. ctx bounds start-up work such as the database connection.
func NewServer(ctx context.Context, cfg *config.Config, logger *slog.Logger) (*Server, error) {
	if logger == nil {
		logger = slog.Default()
	}
	if cfg == nil {
		return nil, errors.New("config is required")
	}

	s := &Server{cfg: cfg, logger: logger, metrics: metrics.NewRegistry(), shutdown: make(chan struct{}), broker: stream.NewBroker(maxLiveConnections)}

	for _, warning := range cfg.SecretWarnings() {
		logger.Warn(warning)
	}

	if cfg.RateLimitPerMinute > 0 {
		s.limiter = ratelimit.NewMemoryLimiter(cfg.RateLimitPerMinute, time.Now)
	}

	eventRepo, err := s.initEventRepository(ctx)
	if err != nil {
		s.releaseOnStartupFailure()
		return nil, fmt.Errorf("init event repository: %w", err)
	}
	deduper, err := s.initDeduper(ctx)
	if err != nil {
		s.releaseOnStartupFailure()
		return nil, fmt.Errorf("init deduper: %w", err)
	}
	seedRules, err := loadPolicyRules(cfg, logger)
	if err != nil {
		s.releaseOnStartupFailure()
		return nil, fmt.Errorf("load policy rules: %w", err)
	}

	smsGateway, err := buildSMSGateway(cfg, logger)
	if err != nil {
		s.releaseOnStartupFailure()
		return nil, fmt.Errorf("init sms gateway: %w", err)
	}
	targets, err := buildTargets(cfg, smsGateway)
	if err != nil {
		s.releaseOnStartupFailure()
		return nil, err
	}
	routes, err := buildRoutes(cfg)
	if err != nil {
		s.releaseOnStartupFailure()
		return nil, err
	}
	s.routes = routes
	provider := newProviderWith(cfg, logger, smsGateway)
	policyEngine := policy.NewEngine(seedRules)
	deliverySvc := delivery.NewService(provider)

	ruleService, err := rules.NewService(ctx, s.initRulesStore(), policyEngine, seedRules)
	if err != nil {
		s.releaseOnStartupFailure()
		return nil, fmt.Errorf("init rules: %w", err)
	}

	s.eventRepo = eventRepo
	// The logger is set here too, so a refused save warns through it when the refresh interval is 0.
	s.rules = ruleService.WithLogger(logger)
	s.metrics.SetRulesRefused(ruleService.Refused)
	s.smsGateway = smsGateway
	if err := s.initAuth(ctx); err != nil {
		s.releaseOnStartupFailure()
		return nil, err
	}
	s.deliveryStore = s.initDeliveryStore()
	outbox := delivery.NewOutbox(s.deliveryStore, targets, routes)
	s.leases = s.initScheduleStore()
	s.initAttention(outbox)
	s.contacts = contacts.NewService(s.initContactsStore())
	s.dispatcher = delivery.NewDispatcher(s.deliveryStore, targets, channelProviders(cfg, smsGateway), logger).
		WithDailyCap(delivery.ChannelSMS, cfg.SMSDailyLimit).
		WithRecorder(s.metrics)
	s.metrics.SetQueueDepth(queueDepth(s.deliveryStore))
	if err := s.initCallbacks(); err != nil {
		s.releaseOnStartupFailure()
		return nil, err
	}
	s.channelTester = channels.NewTester(deliverySvc, s.channelSettings(), channelTestGap)
	prefService, err := preferences.NewService(ctx, s.initPreferencesStore())
	if prefService != nil {
		prefService.WithPersonal(s.initPersonalPreferencesStore())
	}
	if err != nil {
		s.releaseOnStartupFailure()
		return nil, fmt.Errorf("init preferences: %w", err)
	}
	s.preferences = prefService
	s.tenantPreferences = preferences.NewTenantService(s.initTenantPreferencesStore())
	s.tenantRules = rules.NewTenantService(s.initTenantRuleStore())
	inboxState := s.initInboxRepository()
	s.inboxState = inboxState
	s.inbox = inbox.NewService(eventRepo, inboxState, s.initInboxStore(eventRepo, inboxState))
	s.insights = insights.NewService(s.initInsightsStore(eventRepo), s.inbox)
	s.agents = agents.NewService(s.initAgentStore(), eventRepo, time.Now)
	s.orgs = orgs.NewService(s.initOrgStore(), time.Now, s.cfg.HostedMode)
	s.initOpenSignup()
	s.deliveryService = deliverySvc
	s.policyEngine = policyEngine
	if err := s.initFeedback(ctx); err != nil {
		s.releaseOnStartupFailure()
		return nil, fmt.Errorf("init feedback: %w", err)
	}
	if err := s.initActions(); err != nil {
		s.releaseOnStartupFailure()
		return nil, fmt.Errorf("init actions: %w", err)
	}
	if err := s.initSlackBot(); err != nil {
		s.releaseOnStartupFailure()
		return nil, err
	}
	s.initRecipients()
	if cfg.APIDocsEnabled {
		if s.apiDocs, err = apidocs.New(); err != nil {
			s.releaseOnStartupFailure()
			return nil, fmt.Errorf("init api docs: %w", err)
		}
	}
	s.initLearning()
	s.initTuning(ctx)
	s.mcp = mcp.New(mcpBackend{s}, "service")
	s.tracer = telemetry.NewTracer(logger)
	if cfg.OTLPEndpoint != "" {
		exporter, err := telemetry.NewOTLPExporter(telemetry.OTLPConfig{
			Endpoint: cfg.OTLPEndpoint, Headers: cfg.OTLPHeaders, ServiceName: cfg.OTELServiceName,
			ServiceVersion: cfg.AppVersion, BatchSize: cfg.OTELExportBatch, BufferSize: cfg.OTELExportBuffer, Logger: logger,
		})
		if err != nil {
			s.releaseOnStartupFailure()
			return nil, fmt.Errorf("init span export: %w", err)
		}
		exporter.Start()
		s.tracer.WithExporter(exporter)
		s.metrics.SetSpanStats(exporter.Stats)
		s.closers = append(s.closers, func() error {
			ctx, cancel := context.WithTimeout(context.Background(), spanFlushTimeout)
			defer cancel()
			return exporter.Shutdown(ctx)
		})
		logger.Info("span export on", "service", cfg.OTELServiceName, "batch", cfg.OTELExportBatch, "buffer", cfg.OTELExportBuffer)
	}
	s.service = notification.NewValidatingService(
		impl.NewNotificationServiceWith(provider),
		notification.Limits{
			AllowedWebhookHosts: cfg.WebhookHostAllowList(),
			AllowedEmailDomains: cfg.AllowedEmailDomains,
		},
	)
	// No fallback to check-then-act: a store that cannot reserve a critical event is refused.
	eventStore, ok := eventRepo.(pipeline.EventStore)
	if !ok {
		s.releaseOnStartupFailure()
		return nil, errors.New("the event store cannot reserve critical events")
	}
	s.eventPipeline = pipeline.New(
		policyEngine,
		deliverySvc,
		eventStore,
		pipeline.Config{
			DefaultEmailRecipients: cfg.DefaultEmailRecipients(),
			SlackWebhookURLs:       cfg.SlackWebhookURLs(),
			TeamsWebhookURLs:       cfg.TeamsWebhookURLs(),
			SMSRecipients:          targets.SMS,
		},
	).WithOutbox(outbox).WithOverrides(s.overrides).WithDeduper(deduper).WithLogger(logger).WithPreferences(s.preferences).WithPublisher(s.broker).WithTracer(s.tracer).WithRecorder(s.metrics)
	if cfg.AttentionClassify {
		s.eventPipeline.WithClassifier(s.classifier)
	}
	attentionBudget, err := s.initBudget(ctx)
	if err != nil {
		s.releaseOnStartupFailure()
		return nil, fmt.Errorf("init attention budget: %w", err)
	}
	if attentionBudget != nil {
		s.eventPipeline.WithBudget(attentionBudget)
	}
	s.initTenantNotify(eventRepo, cfg)
	if err := s.initStream(ctx); err != nil {
		s.releaseOnStartupFailure()
		return nil, fmt.Errorf("init live updates: %w", err)
	}
	if queue, ok := eventRepo.(event.WorkQueue); ok {
		s.attentionWorker = attention.NewWorker(queue, s.eventPipeline, logger).WithInterval(cfg.AttentionWorkerInterval)
		if cfg.AttentionAsync {
			s.eventPipeline.WithAsyncAttention()
		}
	} else if cfg.AttentionAsync {
		s.releaseOnStartupFailure()
		return nil, errors.New("ATTENTION_ASYNC needs an event store that supports a work queue")
	}
	if purger, ok := eventRepo.(event.Purger); ok {
		s.purger = purger
	}
	return s, nil
}

// newProvider builds the delivery provider: email when SMTP is configured, plus
// webhooks, which refuse private addresses so a webhook URL cannot reach internal hosts.
func newProvider(cfg *config.Config, logger *slog.Logger) delivery.Provider {
	return newProviderWith(cfg, logger, nil)
}

// emailProvider is how email leaves the service: through Novu when NOVU_API_KEY is set, with
// SMTP behind it when SMTP is configured too, otherwise through SMTP alone, otherwise nowhere.
// Novu goes first and SMTP only when Novu fails. If Novu fails for some recipients only, SMTP sends
// to all of them, so a recipient that Novu accepted can get a second email. No alert is lost.
func emailProvider(cfg *config.Config) delivery.Provider {
	var smtpProvider delivery.Provider
	if cfg.SMTPHost != "" && cfg.SMTPSender != "" {
		smtpProvider = delivery.NewSMTPProvider(cfg)
	}
	if cfg.NovuAPIKey == "" {
		return smtpProvider
	}
	novu, err := delivery.NewNovuProvider(cfg.NovuAPIURL, cfg.NovuAPIKey, cfg.NovuWorkflowID)
	if err != nil {
		return smtpProvider // LoadConfig already validated the settings; keep email working if they are somehow wrong
	}
	if smtpProvider == nil {
		return novu
	}
	return delivery.NewFallbackProvider(novu, smtpProvider)
}

// newProviderWith is newProvider plus SMS when a gateway is configured.
func newProviderWith(cfg *config.Config, logger *slog.Logger, gw sms.Gateway) delivery.Provider {
	providers := []delivery.Provider{delivery.NewWebhookProvider(true)}
	if email := emailProvider(cfg); email != nil {
		providers = append(providers, email)
	}
	if gw != nil {
		providers = append(providers, delivery.NewSMSProvider(gw))
	}
	if len(providers) == 1 && cfg.SlackWebhookURL == "" && cfg.TeamsWebhookURL == "" {
		logger.Warn("no delivery channel configured; critical events will be recorded but not delivered")
	}
	return delivery.NewMultiProvider(providers...)
}

// channelProviders maps each channel to the provider that sends it, for the queue worker.
func channelProviders(cfg *config.Config, gw sms.Gateway) map[string]delivery.Provider {
	webhook := delivery.NewWebhookProvider(true)
	out := map[string]delivery.Provider{delivery.ChannelSlack: webhook, delivery.ChannelTeams: webhook}
	if email := emailProvider(cfg); email != nil {
		out[delivery.ChannelEmail] = email
	}
	if gw != nil {
		out[delivery.ChannelSMS] = delivery.NewSMSProvider(gw)
	}
	return out
}

func (s *Server) initEventRepository(ctx context.Context) (event.Repository, error) {
	if s.cfg.DatabaseURL == "" {
		return event.NewInMemoryRepository(), nil
	}

	sqlDB, err := db.Connect(ctx, s.cfg.DatabaseURL, db.PoolConfig{
		MaxOpenConns:    s.cfg.DBMaxOpenConns,
		MaxIdleConns:    s.cfg.DBMaxIdleConns,
		ConnMaxLifetime: s.cfg.DBConnMaxLifetime,
	})
	if err != nil {
		return nil, err
	}
	s.closers = append(s.closers, sqlDB.Close)
	s.sqlDB = sqlDB
	if s.cfg.MigrateOnStartDisabled {
		// The schema is the job of cmd/migrate, run before the rollout with a role that has DDL rights.
		s.logger.Info("connected to PostgreSQL; migrations skipped (MIGRATE_ON_START=false)")
		return event.NewPostgresRepository(sqlDB), nil
	}
	s.logger.Info("connected to PostgreSQL; running migrations")
	if err := db.MigrateLocked(ctx, sqlDB); err != nil {
		return nil, err
	}
	// The indexes make queries faster and nothing needs them to be correct, so a failed build
	// does not stop the service.
	if err := db.BuildIndexes(ctx, sqlDB); err != nil {
		s.logger.Warn("index build failed; the next start tries again", "error", err)
	}
	s.logger.Info("ran migrations")
	return event.NewPostgresRepository(sqlDB), nil
}

// initInboxRepository keeps inbox state in PostgreSQL when the events are there, otherwise in memory.
func (s *Server) initInboxRepository() inbox.Repository {
	if s.sqlDB == nil {
		return inbox.NewMemoryRepository()
	}
	return inbox.NewPostgresRepository(s.sqlDB)
}

// initInboxStore answers the inbox queries in SQL, or in memory when the events are kept there.
func (s *Server) initInboxStore(events event.Repository, state inbox.Repository) inbox.Store {
	if mem, ok := events.(*event.InMemoryRepository); ok {
		return inbox.NewMemoryStore(mem, state)
	}
	return inbox.NewPostgresStore(s.sqlDB)
}

// initInsightsStore computes analytics in SQL, or in memory when the events are kept there.
func (s *Server) initInsightsStore(events event.Repository) insights.Store {
	if mem, ok := events.(*event.InMemoryRepository); ok {
		return insights.NewMemoryStore(inbox.NewMemoryStore(mem, s.inboxState))
	}
	return insights.NewPostgresStore(s.sqlDB)
}

// initOrgStore keeps hosted workspaces in PostgreSQL when there is a database, otherwise in memory.
func (s *Server) initOrgStore() orgs.Store {
	if s.sqlDB == nil {
		return orgs.NewMemoryStore()
	}
	return orgs.NewPostgresStore(s.sqlDB)
}

// initAgentStore keeps agent registrations in PostgreSQL when there is a database, otherwise in memory.
func (s *Server) initAgentStore() agents.Store {
	if s.sqlDB == nil {
		return agents.NewMemoryStore()
	}
	return agents.NewPostgresStore(s.sqlDB)
}

// initRulesStore keeps editable rules in PostgreSQL when there is a database, otherwise in memory.
func (s *Server) initRulesStore() rules.Store {
	if s.sqlDB == nil {
		return rules.NewMemoryStore()
	}
	return rules.NewPostgresStore(s.sqlDB)
}

// initPreferencesStore keeps preferences in PostgreSQL when there is a database, otherwise in memory.
func (s *Server) initPreferencesStore() preferences.Store {
	if s.sqlDB == nil {
		return preferences.NewMemoryStore()
	}
	return preferences.NewPostgresStore(s.sqlDB)
}

func (s *Server) initScheduleStore() schedule.Store {
	if s.sqlDB == nil {
		return schedule.NewMemoryStore()
	}
	return schedule.NewPostgresStore(s.sqlDB)
}

func (s *Server) initContactsStore() contacts.Store {
	if s.sqlDB == nil {
		return contacts.NewMemoryStore()
	}
	return contacts.NewPostgresStore(s.sqlDB)
}

func (s *Server) initTenantPreferencesStore() preferences.TenantStore {
	if s.sqlDB == nil {
		return preferences.NewMemoryTenantStore()
	}
	return preferences.NewPostgresTenantStore(s.sqlDB)
}

func (s *Server) initTenantRuleStore() rules.TenantStore {
	if s.sqlDB == nil {
		return rules.NewMemoryTenantStore()
	}
	return rules.NewPostgresTenantStore(s.sqlDB)
}

// connectRedis opens the shared Redis client once, for every feature that needs it
// (deduplication and the attention budget), and closes it on shutdown.
func (s *Server) connectRedis(ctx context.Context) (*redis.Client, error) {
	if s.redisClient != nil {
		return s.redisClient, nil
	}
	opts, err := dedup.RedisOptions(s.cfg.RedisURL)
	if err != nil {
		return nil, fmt.Errorf("parse REDIS_URL: %w", err)
	}
	client := redis.NewClient(opts)
	s.closers = append(s.closers, client.Close)
	pingCtx, cancel := context.WithTimeout(ctx, redisConnectTimeout)
	defer cancel()
	if err := client.Ping(pingCtx).Err(); err != nil {
		return nil, fmt.Errorf("ping redis: %w", err)
	}
	s.redisClient = client
	return client, nil
}

// initStream shares live update cues between replicas through Redis when REDIS_URL is set.
// Without it, cues stay in this process. The bus has its own client: a publish is bounded by
// its context and is never retried, and a slow one cannot use up the dedup and budget pool.
func (s *Server) initStream(ctx context.Context) error {
	if s.cfg.RedisURL == "" {
		return nil
	}
	if _, err := s.connectRedis(ctx); err != nil {
		return err
	}
	opts, err := redis.ParseURL(s.cfg.RedisURL)
	if err != nil {
		return fmt.Errorf("parse REDIS_URL: %w", err)
	}
	opts.ContextTimeoutEnabled = true
	opts.MaxRetries = -1
	client := redis.NewClient(opts)
	s.closers = append(s.closers, client.Close)
	s.broker.WithBus(stream.NewRedisBus(client, stream.ChannelDefault), s.logger)
	return nil
}

// initBudget builds the attention budget: shared through Redis when REDIS_URL is set,
// so replicas count one budget together, otherwise per process. A cap of 0 turns it off.
func (s *Server) initBudget(ctx context.Context) (budget.Budget, error) {
	n := s.cfg.AttentionBudgetPerHour
	if n <= 0 {
		return nil, nil
	}
	if s.cfg.RedisURL == "" {
		return budget.NewMemoryBudget(n, budget.DefaultWindow), nil
	}
	client, err := s.connectRedis(ctx)
	if err != nil {
		return nil, err
	}
	return budget.NewRedisBudget(budget.NewRedisStore(client), n, budget.DefaultWindow), nil
}

// initDeduper shares the dedup window through Redis when REDIS_URL is set, so
// replicas agree on duplicates; otherwise it dedups within this process only.
func (s *Server) initDeduper(ctx context.Context) (dedup.Deduper, error) {
	if s.cfg.RedisURL == "" {
		return dedup.NewMemoryDeduper(s.cfg.DedupWindow), nil
	}
	client, err := s.connectRedis(ctx)
	if err != nil {
		return nil, err
	}
	s.logger.Info("using Redis for deduplication")
	return dedup.NewRedisDeduper(dedup.NewRedisStore(client), s.cfg.DedupWindow), nil
}

// stopStreams ends every live stream. Safe to call more than once.
func (s *Server) stopStreams() {
	s.shutdownOnce.Do(func() {
		if s.shutdown != nil {
			close(s.shutdown)
		}
	})
}

// releaseOnStartupFailure closes what NewServer opened before it gave up, logging
// any close error because the caller only sees the original failure.
func (s *Server) releaseOnStartupFailure() {
	if err := s.closeAll(); err != nil {
		s.logger.Warn("release resources after failed start-up", "error", err)
	}
}

// drainBackground waits, up to backgroundDrainTimeout, for the pipeline's background Slack sends
// to finish, so their delivery-log rows are written before the database closes. On timeout it
// logs how many were left (a count only) and carries on: shutdown is never held up by Slack.
func (s *Server) drainBackground() {
	if s.eventPipeline == nil {
		return
	}
	if left := s.eventPipeline.WaitBackgroundFor(backgroundDrainTimeout); left > 0 {
		s.logger.Warn("shutdown did not wait for every critical slack send", "unfinished", left)
	}
}

// closeAll releases the resources opened by NewServer, joining any errors.
func (s *Server) closeAll() error {
	s.drainBackground()
	s.drainMail()
	var errs []error
	for _, closeFn := range s.closers {
		errs = append(errs, closeFn())
	}
	s.closers = nil
	return errors.Join(errs...)
}

func loadPolicyRules(cfg *config.Config, logger *slog.Logger) ([]policy.Rule, error) {
	if cfg != nil && cfg.RulesPath != "" {
		rules, err := policy.LoadRulesFromFile(cfg.RulesPath)
		if err != nil {
			return nil, err
		}
		logger.Info("loaded policy rules", "count", len(rules), "path", cfg.RulesPath)
		return rules, nil
	}
	rules := policy.DefaultRules()
	logger.Info("using built-in default policy rules", "count", len(rules))
	return rules, nil
}

func (s *Server) initPersonalPreferencesStore() preferences.PersonalStore {
	if s.sqlDB == nil {
		return preferences.NewMemoryPersonalStore()
	}
	return preferences.NewPostgresPersonalStore(s.sqlDB)
}

// initTenantNotify turns on tenant events in the pipeline and builds the service behind
// POST /v1/notify. Email is available to app users when an email provider is configured; the
// provider list is the same one the dispatcher sends tenant jobs with.
func (s *Server) initTenantNotify(repo event.Repository, cfg *config.Config) {
	tenants := pipeline.Tenants{
		Rules:           s.tenantRules,
		Preferences:     s.tenantPreferences,
		Contacts:        s.contacts,
		EmailConfigured: emailProvider(cfg) != nil,
		Tuning:          s.tuning,
	}
	if s.actionLinker != nil {
		tenants.Links = s.actionLinker
		tenants.SlackLinks = s.actionLinker
	}
	if s.slackBot != nil {
		tenants.Slack = s.slackBot
	}
	s.eventPipeline.WithTenants(tenants)
	reader, _ := repo.(event.TenantDecisionReader)
	s.appNotify = appnotify.NewService(s.eventPipeline, reader)
	if feedReader, ok := repo.(feed.Reader); ok {
		var links feed.Linker
		if s.actionLinker != nil {
			links = s.actionLinker
		}
		s.inAppFeed = feed.NewService(feedReader, links)
	}
}
