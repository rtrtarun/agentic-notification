package config

import (
	"strings"
	"testing"
)

func TestSlackBotSettings(t *testing.T) {
	const token = "xoxb-123-secret-abc"
	cases := []struct {
		name, token, url string
		wantToken        string
		wantURL          string
		wantErr          string
	}{
		{name: "unset means the channel is off", wantURL: DefaultSlackAPIURL},
		{name: "token only", token: token, wantToken: token, wantURL: DefaultSlackAPIURL},
		{name: "token with spaces is trimmed", token: "  " + token + " ", wantToken: token, wantURL: DefaultSlackAPIURL},
		{name: "slack.com", token: token, url: "https://slack.com/api/", wantToken: token, wantURL: "https://slack.com/api"},
		{name: "a slack subdomain", token: token, url: "https://wss.slack.com/api", wantToken: token, wantURL: "https://wss.slack.com/api"},
		{name: "http on localhost", token: token, url: "http://127.0.0.1:9999", wantToken: token, wantURL: "http://127.0.0.1:9999"},
		{name: "http on localhost name", token: token, url: "http://localhost:9999/api", wantToken: token, wantURL: "http://localhost:9999/api"},
		{name: "a user token", token: "xoxp-1-secret", wantErr: "SLACK_BOT_TOKEN must be a bot token"},
		{name: "a webhook url by mistake", token: "https://hooks.slack.com/services/T/B/SECRET", wantErr: "SLACK_BOT_TOKEN must be a bot token"},
		{name: "another host", token: token, url: "https://evil.example/api", wantErr: "SLACK_API_URL must be https on slack.com"},
		{name: "a lookalike host", token: token, url: "https://notslack.com/api", wantErr: "SLACK_API_URL must be https on slack.com"},
		{name: "http on slack.com", token: token, url: "http://slack.com/api", wantErr: "SLACK_API_URL must be https on slack.com"},
		{name: "not absolute", token: token, url: "/api", wantErr: "SLACK_API_URL must be an absolute url"},
		{name: "query", token: token, url: "https://slack.com/api?x=1", wantErr: "must not contain"},
		{name: "user info", token: token, url: "https://u:p@slack.com/api", wantErr: "must not contain"},
		{name: "fragment", token: token, url: "https://slack.com/api#x", wantErr: "must not contain"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Setenv("SLACK_BOT_TOKEN", c.token)
			t.Setenv("SLACK_API_URL", c.url)
			cfg, err := LoadConfig()
			if c.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), c.wantErr) {
					t.Fatalf("LoadConfig = %v, want an error containing %q", err, c.wantErr)
				}
				for _, secret := range []string{strings.TrimSpace(c.token), c.url} {
					if len(secret) > 8 && strings.Contains(err.Error(), secret) {
						t.Fatalf("the error repeats a setting: %v", err)
					}
				}
				return
			}
			if err != nil {
				t.Fatalf("LoadConfig: %v", err)
			}
			if cfg.SlackBotToken != c.wantToken || cfg.SlackAPIURL != c.wantURL {
				t.Fatalf("token %q url %q, want %q %q", cfg.SlackBotToken, cfg.SlackAPIURL, c.wantToken, c.wantURL)
			}
		})
	}
}
