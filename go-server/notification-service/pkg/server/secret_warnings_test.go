package server

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"

	"github.com/agentpulse/notification-service/pkg/config"
)

func TestNewServerWarnsOnLocalDefaultSecretsWithoutTheValue(t *testing.T) {
	logs := &bytes.Buffer{}
	svc, err := NewServer(context.Background(), &config.Config{APIKey: "local-dev-key", GitHubWebhookSecret: "local-dev-webhook-secret"},
		slog.New(slog.NewTextHandler(logs, nil)))
	if err != nil {
		t.Fatalf("new server: %v", err)
	}
	t.Cleanup(svc.releaseOnStartupFailure)
	got := logs.String()
	for _, want := range []string{"API_KEY is a published", "GITHUB_WEBHOOK_SECRET is a published", "API_KEY is shorter"} {
		if !strings.Contains(got, want) {
			t.Fatalf("want the warning %q in %q", want, got)
		}
	}
	if strings.Contains(got, "local-dev-key") || strings.Contains(got, "local-dev-webhook-secret") {
		t.Fatalf("a log line holds a secret value: %q", got)
	}
}
