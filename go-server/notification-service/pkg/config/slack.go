package config

import (
	"errors"
	"net/url"
	"os"
	"strings"
)

// DefaultSlackAPIURL is Slack's Web API base.
const DefaultSlackAPIURL = "https://slack.com/api"

// slackBotTokenPrefix is how every Slack bot token starts.
const slackBotTokenPrefix = "xoxb-"

// loadSlackBot reads the settings of Slack direct messages for app users (milestone 40d-2).
// Errors name the setting and never repeat a value: the token is a secret.
func loadSlackBot(cfg *Config) error {
	cfg.SlackBotToken = strings.TrimSpace(os.Getenv("SLACK_BOT_TOKEN"))
	cfg.SlackAPIURL = DefaultSlackAPIURL
	if cfg.SlackBotToken != "" && !strings.HasPrefix(cfg.SlackBotToken, slackBotTokenPrefix) {
		return errors.New("SLACK_BOT_TOKEN must be a bot token that starts with xoxb-")
	}
	raw := strings.TrimSpace(os.Getenv("SLACK_API_URL"))
	if raw == "" {
		return nil
	}
	if err := ValidateSlackAPIURL(raw); err != nil {
		return err
	}
	cfg.SlackAPIURL = strings.TrimRight(raw, "/")
	return nil
}

// ValidateSlackAPIURL accepts https on slack.com or a subdomain of it, and http or https on
// localhost or 127.0.0.1 (a fake Slack in tests). Nothing else can receive the bot token. The
// configuration and the Slack provider constructor both use it, so the rule cannot drift.
func ValidateSlackAPIURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" {
		return errors.New("SLACK_API_URL must be an absolute url")
	}
	host := u.Hostname()
	local := host == "localhost" || host == "127.0.0.1"
	slack := host == "slack.com" || strings.HasSuffix(host, ".slack.com")
	switch {
	case local && (u.Scheme == "http" || u.Scheme == "https"):
	case slack && u.Scheme == "https":
	default:
		return errors.New("SLACK_API_URL must be https on slack.com (http only for localhost or 127.0.0.1)")
	}
	if u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || strings.Contains(raw, "#") {
		return errors.New("SLACK_API_URL must not contain user info, a query or a fragment")
	}
	return nil
}
