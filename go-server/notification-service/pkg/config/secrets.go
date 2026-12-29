package config

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"slices"
	"strings"
)

const (
	// secretFileSuffix names the variable that holds the path of a file with the value of a secret setting.
	secretFileSuffix = "_FILE"
	// maxSecretFileBytes bounds one secret file, so that a wrong path cannot fill the memory.
	maxSecretFileBytes = 64 << 10
	// placeholderSecret is the value in the committed examples. The service refuses it.
	placeholderSecret = "change-me"
	// minAPIKeyLen is the API_KEY length below which the service logs a warning.
	minAPIKeyLen = 32
)

// secretSettings lists each setting that also accepts the form <NAME>_FILE (milestone 45g).
func secretSettings() []string {
	return []string{
		"ACTIONS_CALLBACK_SECRET", "ACTIONS_SIGNING_SECRET", "ANTHROPIC_API_KEY", "API_KEY",
		"AUTH_BOOTSTRAP_PASSWORD", "AUTH_SECRET", "AWS_ACCESS_KEY_ID", "AWS_SECRET_ACCESS_KEY", "AWS_SESSION_TOKEN",
		"DATABASE_URL", "GITHUB_WEBHOOK_SECRET", "NOVU_API_KEY", "OIDC_CLIENT_SECRET",
		"OTEL_EXPORTER_OTLP_HEADERS", "REDIS_URL", "SLACK_BOT_TOKEN", "SLACK_WEBHOOK_URL",
		"SMS_HTTP_HEADERS", "SMTP_PASSWORD", "TEAMS_WEBHOOK_URL",
	}
}

// Secret reads one secret setting from the variable name, or from the file that the variable
// <name>_FILE names (the Docker and Kubernetes secret-mount convention). One trailing newline of
// the file is removed. An empty variable counts as unset. Secret refuses both forms together, a
// file that it cannot read, an empty file, the placeholder "change-me" and a database or Redis URL
// that does not parse. An error names the setting. It never repeats a value or a path, because a
// value can be in the wrong variable.
func Secret(name string) (string, error) {
	value := os.Getenv(name)
	if path := os.Getenv(name + secretFileSuffix); path != "" {
		if value != "" {
			return "", fmt.Errorf("set %s or %s%s, not both", name, name, secretFileSuffix)
		}
		var err error
		if value, err = readSecretFile(name+secretFileSuffix, path); err != nil {
			return "", err
		}
	}
	if strings.TrimSpace(value) == placeholderSecret {
		return "", fmt.Errorf("%s is the placeholder %q; set a real value", name, placeholderSecret)
	}
	// The URL parser of a driver quotes a bad URL, with its password, in the error. Stop first.
	if (name == "DATABASE_URL" || name == "REDIS_URL") && strings.Contains(value, "://") {
		if _, err := url.Parse(value); err != nil {
			return "", fmt.Errorf("%s is not a valid URL", name)
		}
	}
	return value, nil
}

// readSecretFile returns the content of the file at path without one trailing newline.
func readSecretFile(setting, path string) (string, error) {
	file, err := os.Open(path) //nolint:gosec // the operator names the secret file
	if err != nil {
		return "", unreadable(setting, err)
	}
	defer func() { _ = file.Close() }() // read only: a close error loses nothing
	raw, err := io.ReadAll(io.LimitReader(file, maxSecretFileBytes+1))
	if err != nil {
		return "", unreadable(setting, err)
	}
	if len(raw) > maxSecretFileBytes {
		return "", fmt.Errorf("%s names a file larger than %d bytes", setting, maxSecretFileBytes)
	}
	value := string(raw)
	if trimmed, found := strings.CutSuffix(value, "\n"); found {
		value = strings.TrimSuffix(trimmed, "\r")
	}
	if strings.TrimSpace(value) == "" {
		return "", fmt.Errorf("%s names an empty file", setting)
	}
	return value, nil
}

// unreadable reports the cause of a file error without the path.
func unreadable(setting string, err error) error {
	var pathErr *fs.PathError
	if errors.As(err, &pathErr) {
		err = pathErr.Err
	}
	return fmt.Errorf("%s names a file that cannot be read: %w", setting, err)
}

// loadSecrets reads every secret setting.
func loadSecrets() (map[string]string, error) {
	out := map[string]string{}
	for _, name := range secretSettings() {
		value, err := Secret(name)
		if err != nil {
			return nil, err
		}
		out[name] = value
	}
	return out, nil
}

// SecretWarnings returns the warnings to log at start-up about weak secrets. A warning names the
// setting and never holds its value.
func (c *Config) SecretWarnings() []string {
	published := []string{"local-dev-key", "local-dev-webhook-secret", "contract-key"}
	var out []string
	for _, s := range []struct {
		name, value string
		defaults    []string
	}{
		{"API_KEY", c.APIKey, published},
		{"GITHUB_WEBHOOK_SECRET", c.GitHubWebhookSecret, published},
		{"SMTP_PASSWORD", c.SMTPPassword, []string{"password"}},
	} {
		if slices.Contains(s.defaults, s.value) {
			out = append(out, s.name+" is a published local default; use it only on your own computer")
		}
	}
	if c.APIKey != "" && len(c.APIKey) < minAPIKeyLen {
		out = append(out, fmt.Sprintf("API_KEY is shorter than %d characters; use a long random value", minAPIKeyLen))
	}
	return out
}
