package config

import (
	"strings"
	"testing"
)

const (
	signingSecret  = "an-action-signing-secret-of-32-bytes-or-more"
	callbackSecret = "a-callback-secret-of-at-least-32-bytes!"
)

func TestActionLinkSettings(t *testing.T) {
	cases := []struct {
		name, base, signing, callback string
		wantBase                      string
		wantErr                       string
	}{
		{name: "all unset"},
		{name: "https with a prefix and a trailing slash", base: "https://app.example.com/agentpulse/", signing: signingSecret, wantBase: "https://app.example.com/agentpulse"},
		{name: "http on localhost", base: "http://localhost:8080", signing: signingSecret, wantBase: "http://localhost:8080"},
		{name: "http on 127.0.0.1", base: "http://127.0.0.1:8080", signing: signingSecret, wantBase: "http://127.0.0.1:8080"},
		{name: "secret alone is fine (no links, route still checks tokens)", signing: signingSecret},
		{name: "http on another host", base: "http://app.example.com", signing: signingSecret, wantErr: "ACTIONS_PUBLIC_BASE_URL must use https"},
		{name: "not absolute", base: "/v1/actions", signing: signingSecret, wantErr: "ACTIONS_PUBLIC_BASE_URL must be an absolute url"},
		{name: "query", base: "https://a.example.com/?x=1", signing: signingSecret, wantErr: "must not contain"},
		{name: "empty query mark", base: "https://a.example.com/?", signing: signingSecret, wantErr: "must not contain"},
		{name: "fragment", base: "https://a.example.com/#x", signing: signingSecret, wantErr: "must not contain"},
		{name: "user info", base: "https://user:pw@a.example.com", signing: signingSecret, wantErr: "must not contain"},
		{name: "base without a secret", base: "https://a.example.com", wantErr: "ACTIONS_SIGNING_SECRET is required"},
		{name: "short secret", base: "https://a.example.com", signing: "short", wantErr: "ACTIONS_SIGNING_SECRET must be at least 32 bytes"},
		{name: "same as the callback secret", base: "https://a.example.com", signing: callbackSecret, callback: callbackSecret, wantErr: "must differ"},
		{name: "different from the callback secret", base: "https://a.example.com", signing: signingSecret, callback: callbackSecret, wantBase: "https://a.example.com"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Setenv("ACTIONS_PUBLIC_BASE_URL", c.base)
			t.Setenv("ACTIONS_SIGNING_SECRET", c.signing)
			t.Setenv("ACTIONS_CALLBACK_SECRET", c.callback)
			cfg, err := LoadConfig()
			if c.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), c.wantErr) {
					t.Fatalf("LoadConfig = %v, want an error containing %q", err, c.wantErr)
				}
				for _, secret := range []string{c.signing, c.callback, c.base} {
					if secret != "" && len(secret) > 8 && strings.Contains(err.Error(), secret) {
						t.Fatalf("the error repeats a setting: %v", err)
					}
				}
				return
			}
			if err != nil {
				t.Fatalf("LoadConfig: %v", err)
			}
			if cfg.ActionsPublicBaseURL != c.wantBase || cfg.ActionsSigningSecret != c.signing {
				t.Fatalf("base %q secret %q, want %q", cfg.ActionsPublicBaseURL, cfg.ActionsSigningSecret, c.wantBase)
			}
		})
	}
}
