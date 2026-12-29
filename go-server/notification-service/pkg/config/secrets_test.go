package config

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// sentinel stands for a secret value. It must never appear in an error or a warning.
const sentinel = "sentinel-value-5d1c"

// writeSecret writes content to a new file and returns its path.
func writeSecret(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write secret file: %v", err)
	}
	return path
}

func TestEverySecretSettingAcceptsAFile(t *testing.T) {
	for _, name := range secretSettings() {
		t.Run(name, func(t *testing.T) {
			t.Setenv(name+"_FILE", writeSecret(t, sentinel+"\n"))
			got, err := loadSecrets()
			if err != nil {
				t.Fatalf("load: %v", err)
			}
			if got[name] != sentinel {
				t.Fatalf("%s: the value of the file was not read", name)
			}
		})
	}
}

func TestLoadConfigReadsSecretFiles(t *testing.T) {
	set := func(name, value string) { t.Setenv(name+"_FILE", writeSecret(t, value+"\r\n")) }
	set("API_KEY", "key-from-file")
	set("SMTP_PASSWORD", "password-from-file")
	set("SMS_HTTP_HEADERS", "X-Token=from-file")
	set("OTEL_EXPORTER_OTLP_HEADERS", "authorization=from-file")
	set("SLACK_BOT_TOKEN", "xoxb-from-file")
	set("ACTIONS_SIGNING_SECRET", strings.Repeat("s", MinActionsSigningSecretLen))

	cfg, err := LoadConfig()
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if cfg.APIKey != "key-from-file" || cfg.SMTPPassword != "password-from-file" ||
		cfg.SMSHTTPHeaders["X-Token"] != "from-file" || cfg.OTLPHeaders["authorization"] != "from-file" ||
		cfg.SlackBotToken != "xoxb-from-file" || len(cfg.ActionsSigningSecret) != MinActionsSigningSecretLen {
		t.Fatal("a secret file was not applied")
	}
}

func TestSecretFileTrimsOnlyOneNewline(t *testing.T) {
	t.Setenv("API_KEY_FILE", writeSecret(t, " padded \n\n"))
	got, err := Secret("API_KEY")
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if got != " padded \n" {
		t.Fatalf("want only the last newline removed, got %q", got)
	}
}

func TestSecretRefusesBadSettingsWithoutTheValue(t *testing.T) {
	missing := filepath.Join(t.TempDir(), sentinel)
	tests := []struct {
		name, setting, value, file, want string
	}{
		{name: "both forms", setting: "API_KEY", value: sentinel, file: writeSecret(t, sentinel), want: "not both"},
		{name: "missing file", setting: "API_KEY", file: missing, want: "cannot be read"},
		{name: "a value in the file variable", setting: "API_KEY", file: sentinel, want: "cannot be read"},
		{name: "a directory", setting: "API_KEY", file: t.TempDir(), want: "cannot be read"},
		{name: "empty file", setting: "API_KEY", file: writeSecret(t, ""), want: "empty file"},
		{name: "blank file", setting: "API_KEY", file: writeSecret(t, " \t\n"), want: "empty file"},
		{name: "too large", setting: "API_KEY", file: writeSecret(t, strings.Repeat("a", maxSecretFileBytes+1)), want: "larger than"},
		{name: "placeholder", setting: "GITHUB_WEBHOOK_SECRET", value: "change-me", want: "placeholder"},
		{name: "placeholder in a file", setting: "SMTP_PASSWORD", file: writeSecret(t, "change-me\n"), want: "placeholder"},
		{name: "database url", setting: "DATABASE_URL", value: "postgres://u:" + sentinel + "@host\n/db", want: "not a valid URL"},
		{name: "redis url from a file", setting: "REDIS_URL", file: writeSecret(t, "redis://:"+sentinel+"@host\n\n"), want: "not a valid URL"},
		{name: "sms header entry", setting: "SMS_HTTP_HEADERS", value: sentinel, want: "invalid SMS_HTTP_HEADERS"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(tc.setting, tc.value)
			t.Setenv(tc.setting+"_FILE", tc.file)
			_, err := LoadConfig()
			if err == nil {
				t.Fatal("want the start to fail")
			}
			msg := err.Error()
			if !strings.Contains(msg, tc.setting) || !strings.Contains(msg, tc.want) {
				t.Fatalf("want %s and %q in %q", tc.setting, tc.want, msg)
			}
			if strings.Contains(msg, sentinel) || (tc.file != "" && strings.Contains(msg, tc.file)) {
				t.Fatalf("the error must not hold a value or a path: %q", msg)
			}
		})
	}
}

func TestSecretWarnings(t *testing.T) {
	long := strings.Repeat("k", minAPIKeyLen)
	tests := []struct {
		name, apiKey, webhook, smtp string
		want                        []string
	}{
		{name: "nothing set"},
		{name: "long key", apiKey: long, webhook: "a-webhook-value"},
		{name: "short key", apiKey: sentinel, want: []string{"API_KEY is shorter"}},
		{name: "local defaults", apiKey: "local-dev-key", webhook: "local-dev-webhook-secret",
			want: []string{"API_KEY is a published", "GITHUB_WEBHOOK_SECRET is a published", "API_KEY is shorter"}},
		{name: "compose smtp password", smtp: "password", want: []string{"SMTP_PASSWORD is a published"}},
		{name: "own smtp password", smtp: sentinel},
		{name: "contract key", apiKey: "contract-key", want: []string{"API_KEY is a published", "API_KEY is shorter"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := (&Config{APIKey: tc.apiKey, GitHubWebhookSecret: tc.webhook, SMTPPassword: tc.smtp}).SecretWarnings()
			if !slices.EqualFunc(got, tc.want, strings.HasPrefix) {
				t.Fatalf("want %q, got %q", tc.want, got)
			}
			for _, warning := range got {
				// "password" is also a word of the setting name, so the check does not apply to it.
				for _, value := range []string{tc.apiKey, tc.webhook} {
					if value != "" && strings.Contains(warning, value) {
						t.Fatalf("a warning must not hold a value: %q", warning)
					}
				}
			}
		})
	}
}
