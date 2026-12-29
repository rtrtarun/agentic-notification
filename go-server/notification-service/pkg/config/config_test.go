package config

import (
	"log/slog"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestLoadConfigDefaults(t *testing.T) {
	cfg, err := LoadConfig()
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if cfg.Address != ":8080" || cfg.SMTPPort != 587 {
		t.Fatalf("unexpected port defaults: %q %d", cfg.Address, cfg.SMTPPort)
	}
	if cfg.DedupWindow != 10*time.Minute || cfg.MaxBodyBytes != 1<<20 || cfg.LogLevel != slog.LevelInfo {
		t.Fatalf("unexpected defaults: %+v", cfg)
	}
	if cfg.AllowUnsignedWebhooks || cfg.GitHubWebhookSecret != "" {
		t.Fatal("webhooks must be locked down by default")
	}
	if cfg.DispatcherDisabled {
		t.Fatal("the dispatcher must run by default")
	}
}

func TestLoadConfigReadsEnvironment(t *testing.T) {
	t.Setenv("PORT", "9090")
	t.Setenv("SMTP_PORT", "2525")
	t.Setenv("DEDUP_WINDOW", "30s")
	t.Setenv("MAX_BODY_BYTES", "2048")
	t.Setenv("LOG_LEVEL", "debug")
	t.Setenv("GITHUB_WEBHOOK_SECRET", "shh")
	t.Setenv("ALLOW_UNSIGNED_WEBHOOKS", "true")

	cfg, err := LoadConfig()
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if cfg.Address != ":9090" || cfg.SMTPPort != 2525 || cfg.DedupWindow != 30*time.Second ||
		cfg.MaxBodyBytes != 2048 || cfg.LogLevel != slog.LevelDebug ||
		cfg.GitHubWebhookSecret != "shh" || !cfg.AllowUnsignedWebhooks {
		t.Fatalf("environment not applied: %+v", cfg)
	}
}

func TestLoadConfigRejectsInvalidValues(t *testing.T) {
	tests := []struct{ env, value string }{
		{"PORT", "abc"},
		{"PORT", "0"},
		{"PORT", "70000"},
		{"SMTP_PORT", "x"},
		{"SMTP_PORT", "0"},
		{"DEDUP_WINDOW", "soon"},
		{"DEDUP_WINDOW", "-1m"},
		{"MAX_BODY_BYTES", "0"},
		{"MAX_BODY_BYTES", "lots"},
		{"LOG_LEVEL", "loud"},
		{"ALLOW_UNSIGNED_WEBHOOKS", "maybe"},
		{"DISPATCHER_ENABLED", "maybe"},
		{"MIGRATE_ON_START", "maybe"},
	}
	for _, tt := range tests {
		t.Run(tt.env+"="+tt.value, func(t *testing.T) {
			t.Setenv(tt.env, tt.value)
			if _, err := LoadConfig(); err == nil {
				t.Fatalf("expected error for %s=%s", tt.env, tt.value)
			}
		})
	}
}

func TestRecipientHelpers(t *testing.T) {
	tests := []struct {
		name  string
		cfg   Config
		email []string
		slack []string
	}{
		{"empty", Config{}, nil, nil},
		{"configured", Config{DefaultNotifyEmail: "a@x.com,b@x.com", SlackWebhookURL: "https://hooks"},
			[]string{"a@x.com", "b@x.com"}, []string{"https://hooks"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.cfg.DefaultEmailRecipients(); !reflect.DeepEqual(got, tt.email) {
				t.Fatalf("email = %v, want %v", got, tt.email)
			}
			if got := tt.cfg.SlackWebhookURLs(); !reflect.DeepEqual(got, tt.slack) {
				t.Fatalf("slack = %v, want %v", got, tt.slack)
			}
		})
	}
}

func TestSMSAndRoutingSettings(t *testing.T) {
	t.Setenv("SMS_GATEWAY", " Mock ")
	t.Setenv("SMS_RECIPIENTS", "+14155550100, +14155550101")
	t.Setenv("SMS_HTTP_HEADERS", "Authorization=Bearer abc, X-Key=1")
	t.Setenv("SMS_DAILY_LIMIT", "5")
	t.Setenv("NOTIFY_STANDARD_CHANNELS", "slack, email")
	cfg, err := LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.SMSGateway != "mock" || len(cfg.SMSRecipients) != 2 || cfg.SMSDailyLimit != 5 {
		t.Fatalf("sms settings = %+v", cfg)
	}
	if cfg.SMSHTTPHeaders["Authorization"] != "Bearer abc" || cfg.SMSHTTPHeaders["X-Key"] != "1" {
		t.Fatalf("headers = %v", cfg.SMSHTTPHeaders)
	}
	if len(cfg.StandardChannels) != 2 || len(cfg.BackgroundChannels) != 0 {
		t.Fatalf("routes = %v / %v", cfg.StandardChannels, cfg.BackgroundChannels)
	}
}

func TestSMSSettingsAreValidated(t *testing.T) {
	t.Setenv("SMS_GATEWAY", "carrier-pigeon")
	if _, err := LoadConfig(); err == nil {
		t.Fatal("an unknown gateway must be rejected")
	}
	t.Setenv("SMS_GATEWAY", "")
	t.Setenv("SMS_HTTP_HEADERS", "no-equals-sign")
	if _, err := LoadConfig(); err == nil {
		t.Fatal("a malformed header must be rejected")
	}
}

func TestSMSDefaults(t *testing.T) {
	cfg, err := LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.SMSGateway != "" || cfg.SMSDailyLimit != 50 || len(cfg.StandardChannels) != 0 {
		t.Fatalf("defaults = %+v", cfg)
	}
}

func TestAttentionProviderSettings(t *testing.T) {
	cfg, err := LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.AttentionProvider != ProviderHeuristic || cfg.AttentionTimeout != 5*time.Second || cfg.AttentionMaxCallsPerMin != 60 {
		t.Fatalf("defaults wrong: %q %v %d", cfg.AttentionProvider, cfg.AttentionTimeout, cfg.AttentionMaxCallsPerMin)
	}

	t.Setenv("ATTENTION_PROVIDER", "Ollama")
	t.Setenv("OLLAMA_URL", "http://ollama:11434")
	t.Setenv("OLLAMA_MODEL", "llama3.2")
	t.Setenv("ATTENTION_TIMEOUT", "8s")
	t.Setenv("ATTENTION_MAX_CALLS_PER_MIN", "10")
	cfg, err = LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.AttentionProvider != ProviderOllama || cfg.OllamaURL != "http://ollama:11434" || cfg.OllamaModel != "llama3.2" ||
		cfg.AttentionTimeout != 8*time.Second || cfg.AttentionMaxCallsPerMin != 10 {
		t.Fatalf("settings not read: %+v", cfg)
	}
}

func TestAttentionProviderValidation(t *testing.T) {
	cases := map[string]map[string]string{
		"unknown provider":   {"ATTENTION_PROVIDER": "gpt"},
		"claude without key": {"ATTENTION_PROVIDER": "claude"},
		"claude blank key":   {"ATTENTION_PROVIDER": "claude", "ANTHROPIC_API_KEY": "  "},
		"bad timeout":        {"ATTENTION_TIMEOUT": "soon"},
		"zero timeout":       {"ATTENTION_TIMEOUT": "0s"},
		"zero calls per min": {"ATTENTION_MAX_CALLS_PER_MIN": "0"},
		"calls not a number": {"ATTENTION_MAX_CALLS_PER_MIN": "many"},
	}
	for name, env := range cases {
		t.Run(name, func(t *testing.T) {
			for k, v := range env {
				t.Setenv(k, v)
			}
			if _, err := LoadConfig(); err == nil {
				t.Fatal("expected an error")
			}
		})
	}
	t.Setenv("ATTENTION_PROVIDER", "claude")
	t.Setenv("ANTHROPIC_API_KEY", "sk-test")
	if _, err := LoadConfig(); err != nil {
		t.Fatalf("claude with a key should load: %v", err)
	}
}

func TestLearningTuningSettings(t *testing.T) {
	cfg, err := LoadConfig()
	if err != nil || cfg.LearningMinPeople != 2 || cfg.LearningMaxAdjustment != 20 || cfg.LearningHalfLife != 14*24*time.Hour || cfg.LearningTrainEvery != 0 {
		t.Fatalf("defaults wrong: %v %+v", err, cfg)
	}
	t.Setenv("LEARNING_MIN_PEOPLE", "3")
	t.Setenv("LEARNING_MAX_ADJUSTMENT", "10")
	t.Setenv("LEARNING_HALF_LIFE", "72h")
	t.Setenv("LEARNING_TRAIN_EVERY", "6h")
	cfg, err = LoadConfig()
	if err != nil || cfg.LearningMinPeople != 3 || cfg.LearningMaxAdjustment != 10 || cfg.LearningHalfLife != 72*time.Hour || cfg.LearningTrainEvery != 6*time.Hour {
		t.Fatalf("settings not read: %v %+v", err, cfg)
	}
	for name, env := range map[string]map[string]string{
		"zero people":      {"LEARNING_MIN_PEOPLE": "0"},
		"too large offset": {"LEARNING_MAX_ADJUSTMENT": "51"},
		"zero offset":      {"LEARNING_MAX_ADJUSTMENT": "0"},
		"zero half-life":   {"LEARNING_HALF_LIFE": "0s"},
		"bad schedule":     {"LEARNING_TRAIN_EVERY": "often"},
		"negative":         {"LEARNING_TRAIN_EVERY": "-1h"},
	} {
		t.Run(name, func(t *testing.T) {
			for k, v := range env {
				t.Setenv(k, v)
			}
			if _, err := LoadConfig(); err == nil {
				t.Fatal("expected an error")
			}
		})
	}
}

func TestLearningSettings(t *testing.T) {
	cfg, err := LoadConfig()
	if err != nil || cfg.LearningMinSignals != 5 || cfg.LearningLookback != 30*24*time.Hour {
		t.Fatalf("defaults wrong: %v %+v", err, cfg)
	}
	t.Setenv("LEARNING_MIN_SIGNALS", "8")
	t.Setenv("LEARNING_LOOKBACK", "168h")
	cfg, err = LoadConfig()
	if err != nil || cfg.LearningMinSignals != 8 || cfg.LearningLookback != 168*time.Hour {
		t.Fatalf("settings not read: %v %+v", err, cfg)
	}
	for name, env := range map[string]map[string]string{
		"zero signals": {"LEARNING_MIN_SIGNALS": "0"},
		"bad lookback": {"LEARNING_LOOKBACK": "forever"},
		"zero look":    {"LEARNING_LOOKBACK": "0s"},
	} {
		t.Run(name, func(t *testing.T) {
			for k, v := range env {
				t.Setenv(k, v)
			}
			if _, err := LoadConfig(); err == nil {
				t.Fatal("expected an error")
			}
		})
	}
}

func TestAttentionWorkerAndBudgetSettings(t *testing.T) {
	cfg, err := LoadConfig()
	if err != nil || cfg.AttentionAsync || cfg.AttentionWorkerInterval != 2*time.Second || cfg.AttentionBudgetPerHour != 10 {
		t.Fatalf("defaults wrong: %v %+v", err, cfg)
	}
	t.Setenv("ATTENTION_ASYNC", "true")
	t.Setenv("ATTENTION_WORKER_INTERVAL", "500ms")
	t.Setenv("ATTENTION_BUDGET_PER_HOUR", "0")
	cfg, err = LoadConfig()
	if err != nil || !cfg.AttentionAsync || cfg.AttentionWorkerInterval != 500*time.Millisecond || cfg.AttentionBudgetPerHour != 0 {
		t.Fatalf("settings not read: %v %+v", err, cfg)
	}
	for name, env := range map[string]map[string]string{
		"bad async":      {"ATTENTION_ASYNC": "maybe"},
		"bad interval":   {"ATTENTION_WORKER_INTERVAL": "often"},
		"zero interval":  {"ATTENTION_WORKER_INTERVAL": "0s"},
		"negative cap":   {"ATTENTION_BUDGET_PER_HOUR": "-3"},
		"cap not number": {"ATTENTION_BUDGET_PER_HOUR": "lots"},
	} {
		t.Run(name, func(t *testing.T) {
			for k, v := range env {
				t.Setenv(k, v)
			}
			if _, err := LoadConfig(); err == nil {
				t.Fatal("expected an error")
			}
		})
	}
}

func TestSMTPRequireSTARTTLSSetting(t *testing.T) {
	if cfg, err := LoadConfig(); err != nil || cfg.SMTPRequireSTARTTLS {
		t.Fatalf("strict STARTTLS must be off by default: %v", err)
	}
	t.Setenv("SMTP_REQUIRE_STARTTLS", "true")
	if cfg, err := LoadConfig(); err != nil || !cfg.SMTPRequireSTARTTLS {
		t.Fatalf("not read: %v", err)
	}
	t.Setenv("SMTP_REQUIRE_STARTTLS", "sometimes")
	if _, err := LoadConfig(); err == nil {
		t.Fatal("an unreadable value must be refused")
	}
}

func TestLoadConfigCanDisableTheDispatcher(t *testing.T) {
	t.Setenv("DISPATCHER_ENABLED", "false")
	cfg, err := LoadConfig()
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if !cfg.DispatcherDisabled {
		t.Fatal("DISPATCHER_ENABLED=false must disable the dispatcher")
	}
}

// TestMigrateOnStartDefaultsOnAndCanBeTurnedOff (milestone 49h, D5): the service migrates at start
// unless MIGRATE_ON_START=false, so a runtime role without DDL rights can run it.
func TestMigrateOnStartDefaultsOnAndCanBeTurnedOff(t *testing.T) {
	cfg, err := LoadConfig()
	if err != nil || cfg.MigrateOnStartDisabled {
		t.Fatalf("default: disabled=%v err=%v, want migrations on", cfg != nil && cfg.MigrateOnStartDisabled, err)
	}
	t.Setenv("MIGRATE_ON_START", "false")
	if cfg, err = LoadConfig(); err != nil || !cfg.MigrateOnStartDisabled {
		t.Fatalf("MIGRATE_ON_START=false must turn migrations off: %v", err)
	}
	t.Setenv("MIGRATE_ON_START", "true")
	if cfg, err = LoadConfig(); err != nil || cfg.MigrateOnStartDisabled {
		t.Fatalf("MIGRATE_ON_START=true must keep migrations on: %v", err)
	}
}

// TestSpanExportSettings (milestone 39c): off unless an endpoint is set; headers are URL-decoded
// and a bad entry is reported by position, never by its value.
func TestSpanExportSettings(t *testing.T) {
	cfg, err := LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.OTLPEndpoint != "" || cfg.OTELServiceName != "notification-service" || cfg.OTELExportBatch != 100 || cfg.OTELExportBuffer != 2048 {
		t.Fatalf("defaults: %q %q %d %d", cfg.OTLPEndpoint, cfg.OTELServiceName, cfg.OTELExportBatch, cfg.OTELExportBuffer)
	}

	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "http://jaeger:4318/")
	t.Setenv("OTEL_EXPORTER_OTLP_HEADERS", "x-api-key=a%2Cb%3Dc, X-Team = ops ")
	t.Setenv("OTEL_SERVICE_NAME", "agentpulse-go")
	t.Setenv("OTEL_EXPORT_BATCH", "10")
	t.Setenv("OTEL_EXPORT_BUFFER", "50")
	cfg, err = LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"x-api-key": "a,b=c", "X-Team": "ops"}
	if cfg.OTLPEndpoint != "http://jaeger:4318" || !reflect.DeepEqual(cfg.OTLPHeaders, want) || cfg.OTELServiceName != "agentpulse-go" ||
		cfg.OTELExportBatch != 10 || cfg.OTELExportBuffer != 50 {
		t.Fatalf("read: %+v %v", cfg.OTLPEndpoint, cfg.OTLPHeaders)
	}

	for name, value := range map[string]string{
		"OTEL_EXPORTER_OTLP_ENDPOINT": "http://user:pw@jaeger:4318",
		"OTEL_EXPORT_BATCH":           "0",
		"OTEL_EXPORT_BUFFER":          "100001",
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv(name, value)
			if _, err := LoadConfig(); err == nil {
				t.Fatalf("%s=%s should be refused", name, value)
			}
		})
	}
	t.Setenv("OTEL_EXPORT_BATCH", "60")
	if _, err := LoadConfig(); err == nil {
		t.Fatal("a batch larger than the buffer is refused")
	}
	t.Setenv("OTEL_EXPORT_BATCH", "10")
	t.Setenv("OTEL_EXPORTER_OTLP_HEADERS", "good=1,sup3r-s3cret-no-equals")
	_, err = LoadConfig()
	if err == nil || strings.Contains(err.Error(), "sup3r") || !strings.Contains(err.Error(), "entry 2") {
		t.Fatalf("a bad header entry is named by position only: %v", err)
	}
}

// TestActionsCallbackSettings (milestone 40b-2): the allow-list is empty and the secret unset by
// default, a short secret is refused without being repeated, and a bad boolean is an error.
func TestActionsCallbackSettings(t *testing.T) {
	cfg, err := LoadConfig()
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if len(cfg.ActionsCallbackAllowedHosts) != 0 || cfg.ActionsCallbackAllowInsecure || cfg.ActionsCallbackSecret != "" {
		t.Fatalf("callbacks must be off by default: %+v", cfg)
	}

	secret := strings.Repeat("s", MinActionsCallbackSecretLen)
	t.Setenv("ACTIONS_CALLBACK_ALLOWED_HOSTS", "taskify.example.com, *.apps.example.org")
	t.Setenv("ACTIONS_CALLBACK_ALLOW_INSECURE", "true")
	t.Setenv("ACTIONS_CALLBACK_SECRET", secret)
	cfg, err = LoadConfig()
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if len(cfg.ActionsCallbackAllowedHosts) != 2 || cfg.ActionsCallbackAllowedHosts[1] != "*.apps.example.org" ||
		!cfg.ActionsCallbackAllowInsecure || cfg.ActionsCallbackSecret != secret {
		t.Fatalf("settings = %+v", cfg)
	}

	short := "too-short-secret"
	t.Setenv("ACTIONS_CALLBACK_SECRET", short)
	if _, err = LoadConfig(); err == nil || strings.Contains(err.Error(), short) {
		t.Fatalf("a short secret must be refused without repeating it, got %v", err)
	}

	t.Setenv("ACTIONS_CALLBACK_SECRET", "")
	t.Setenv("ACTIONS_CALLBACK_ALLOW_INSECURE", "maybe")
	if _, err = LoadConfig(); err == nil {
		t.Fatal("a bad ACTIONS_CALLBACK_ALLOW_INSECURE must be refused")
	}
}

func TestLoadConfigReadsTheConfigRefreshInterval(t *testing.T) {
	tests := []struct {
		value string
		want  time.Duration
		bad   bool
	}{
		{value: "", want: 10 * time.Second},
		{value: "0", want: 0},
		{value: "1s", want: time.Second},
		{value: "500ms", bad: true},
		{value: "-1s", bad: true},
		{value: "soon", bad: true},
	}
	for _, tt := range tests {
		t.Run(tt.value, func(t *testing.T) {
			t.Setenv("CONFIG_REFRESH_INTERVAL", tt.value)
			cfg, err := LoadConfig()
			if tt.bad {
				if err == nil {
					t.Fatal("want an error")
				}
				return
			}
			if err != nil || cfg.ConfigRefreshInterval != tt.want {
				t.Fatalf("want %v, got err %v", tt.want, err)
			}
		})
	}
}

func TestPersonalDeliveryIsOffUntilSetOn(t *testing.T) {
	for value, want := range map[string]bool{"": false, "off": false, " ON ": true} {
		t.Setenv("PERSONAL_DELIVERY", value)
		cfg, err := LoadConfig()
		if err != nil || cfg.PersonalDelivery != want {
			t.Fatalf("PERSONAL_DELIVERY=%q: %v, %v", value, cfg, err)
		}
	}
	t.Setenv("PERSONAL_DELIVERY", "yes")
	if _, err := LoadConfig(); err == nil {
		t.Fatal("an unknown value was accepted")
	}
}

func TestHostedSignupLimit(t *testing.T) {
	for value, want := range map[string]int{"": 100, "0": 0, "250": 250} {
		t.Setenv("HOSTED_SIGNUP_LIMIT", value)
		cfg, err := LoadConfig()
		if err != nil || cfg.HostedSignupLimit != want {
			t.Fatalf("HOSTED_SIGNUP_LIMIT=%q: %v, %v", value, cfg, err)
		}
	}
	for _, bad := range []string{"-1", "many", "1000001"} {
		t.Setenv("HOSTED_SIGNUP_LIMIT", bad)
		if _, err := LoadConfig(); err == nil {
			t.Fatalf("HOSTED_SIGNUP_LIMIT=%q was accepted", bad)
		}
	}
}
