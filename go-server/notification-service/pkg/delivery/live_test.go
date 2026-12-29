//go:build live

// The live checks of the delivery providers (milestone 49c). They send real messages through real
// accounts. Each test is skipped unless its LIVE_* variables are set. See docs/runbook.md,
// "Check the delivery providers with real accounts".
//
// A failure message never prints a raw provider error, because it can quote an address.
package delivery_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/agentpulse/notification-service/pkg/config"
	"github.com/agentpulse/notification-service/pkg/delivery"
	"github.com/agentpulse/notification-service/pkg/event"
	"github.com/agentpulse/notification-service/pkg/notification"
	"github.com/agentpulse/notification-service/pkg/pipeline"
	"github.com/agentpulse/notification-service/pkg/policy"
	"github.com/agentpulse/notification-service/pkg/sms"
)

const liveTimeout = 90 * time.Second

// liveEnv returns the values of names, and skips the test when one of them is not set.
func liveEnv(t *testing.T, names ...string) map[string]string {
	t.Helper()
	values := make(map[string]string, len(names))
	for _, name := range names {
		if values[name] = os.Getenv(name); values[name] == "" {
			t.Skipf("set %s to run this check", strings.Join(names, ", "))
		}
	}
	return values
}

func liveContext(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), liveTimeout)
	t.Cleanup(cancel)
	return ctx
}

// liveSMTP returns the settings of the real mail server. STARTTLS is required.
func liveSMTP(t *testing.T) (*config.Config, string) {
	t.Helper()
	env := liveEnv(t, "LIVE_SMTP_HOST", "LIVE_SMTP_USERNAME", "LIVE_SMTP_PASSWORD", "LIVE_SMTP_SENDER", "LIVE_EMAIL_TO")
	port := config.DefaultSMTPPort
	if v := os.Getenv("LIVE_SMTP_PORT"); v != "" {
		var err error
		if port, err = strconv.Atoi(v); err != nil {
			t.Fatal("LIVE_SMTP_PORT must be a number")
		}
	}
	return &config.Config{
		SMTPHost: env["LIVE_SMTP_HOST"], SMTPPort: port, SMTPUsername: env["LIVE_SMTP_USERNAME"],
		SMTPPassword: env["LIVE_SMTP_PASSWORD"], SMTPSender: env["LIVE_SMTP_SENDER"], SMTPRequireSTARTTLS: true,
	}, env["LIVE_EMAIL_TO"]
}

// liveNovu returns a provider for the real Novu account with the given API key and workflow.
func liveNovu(t *testing.T, apiKey, workflow string) delivery.Provider {
	t.Helper()
	p, err := delivery.NewNovuProvider(os.Getenv("LIVE_NOVU_API_URL"), apiKey, workflow)
	if err != nil {
		t.Fatalf("build the novu provider: %v", err)
	}
	return p
}

// liveSNS returns an SMS provider for the real Amazon SNS service.
func liveSNS(t *testing.T) (delivery.Provider, string) {
	t.Helper()
	env := liveEnv(t, "LIVE_AWS_REGION", "LIVE_AWS_ACCESS_KEY_ID", "LIVE_AWS_SECRET_ACCESS_KEY", "LIVE_SMS_TO")
	gw, err := sms.NewSNS(env["LIVE_AWS_REGION"], sms.Credentials{
		AccessKeyID: env["LIVE_AWS_ACCESS_KEY_ID"], SecretAccessKey: env["LIVE_AWS_SECRET_ACCESS_KEY"],
		SessionToken: os.Getenv("LIVE_AWS_SESSION_TOKEN"),
	}, "")
	if err != nil {
		t.Fatalf("build the sns gateway: %v", err)
	}
	return delivery.NewSMSProvider(gw), env["LIVE_SMS_TO"]
}

func emailRequest(to, title string) notification.NotificationRequest {
	return notification.NotificationRequest{
		Agent: notification.AgentInfo{Name: "live-check", Group: "milestone-49c"},
		Title: title, Message: "A live check of the delivery providers. No action is necessary.",
		EmailRecipients: []string{to},
	}
}

func mustSend(t *testing.T, p delivery.Provider, req notification.NotificationRequest) {
	t.Helper()
	if err := p.Send(liveContext(t), req); err != nil {
		t.Fatalf("%s did not accept the message: %s", p.Name(), delivery.RedactError(err))
	}
}

// mustNotQuote fails when the error text holds one of the secrets or contact addresses.
func mustNotQuote(t *testing.T, err error, values ...string) {
	t.Helper()
	text := delivery.RedactError(err)
	for i, v := range values {
		if v != "" && strings.Contains(text, v) {
			t.Fatalf("the error quotes value %d of the list that it must not quote", i+1)
		}
	}
}

// sendCritical proves the invariant on a real provider: the pipeline sends a critical event inline,
// so the provider has answered before Handle returns.
func sendCritical(t *testing.T, provider delivery.Provider, cfg pipeline.Config) {
	t.Helper()
	rule := policy.Rule{
		Name: "live-critical",
		When: policy.RuleCondition{Source: "github", EventType: "security_advisory"},
		Then: policy.RuleOutcome{AttentionClass: "critical", Reason: "live check of milestone 49c"},
	}
	p := pipeline.New(policy.NewEngine([]policy.Rule{rule}), delivery.NewService(provider), event.NewInMemoryRepository(), cfg).
		WithLogger(slog.New(slog.NewTextHandler(io.Discard, nil)))
	start := time.Now()
	result, err := p.Handle(liveContext(t), event.Event{
		ID: fmt.Sprintf("live-%d", start.UnixNano()), Source: "github", EventType: "security_advisory",
		Repository: "live/check", Payload: map[string]interface{}{},
	})
	if err != nil {
		t.Fatalf("the critical event was not delivered through %s: %s", provider.Name(), delivery.RedactError(err))
	}
	if result.DecisionState == nil || result.DecisionState.Status != event.DecisionSent {
		t.Fatal("the critical event is not marked sent")
	}
	t.Logf("critical event delivered inline through %s in %s", provider.Name(), time.Since(start).Round(time.Millisecond))
}

func TestLiveSMTP(t *testing.T) {
	cfg, to := liveSMTP(t)

	t.Run("delivers with STARTTLS required", func(t *testing.T) {
		mustSend(t, delivery.NewSMTPProvider(cfg), emailRequest(to, "Live check: SMTP"))
	})
	t.Run("delivers a critical event inline", func(t *testing.T) {
		sendCritical(t, delivery.NewSMTPProvider(cfg), pipeline.Config{DefaultEmailRecipients: []string{to}})
	})
	t.Run("refuses a wrong password without quoting it", func(t *testing.T) {
		wrong := *cfg
		wrong.SMTPPassword = "wrong-password-for-the-live-check"
		err := delivery.NewSMTPProvider(&wrong).Send(liveContext(t), emailRequest(to, "Live check: must not arrive"))
		if err == nil {
			t.Fatal("the server accepted a wrong password")
		}
		mustNotQuote(t, err, wrong.SMTPPassword, to)
		t.Logf("wrong password: %s", delivery.RedactError(err))
	})
}

func TestLiveNovu(t *testing.T) {
	env := liveEnv(t, "LIVE_NOVU_API_KEY", "LIVE_EMAIL_TO")
	key, to := env["LIVE_NOVU_API_KEY"], env["LIVE_EMAIL_TO"]
	workflow := os.Getenv("LIVE_NOVU_WORKFLOW_ID")

	t.Run("triggers the workflow", func(t *testing.T) {
		mustSend(t, liveNovu(t, key, workflow), emailRequest(to, "Live check: Novu"))
	})
	t.Run("delivers a critical event inline", func(t *testing.T) {
		sendCritical(t, liveNovu(t, key, workflow), pipeline.Config{DefaultEmailRecipients: []string{to}})
	})
	// Novu can answer 2xx and then not run the workflow. That failure is not permanent.
	for name, c := range map[string]struct {
		key, workflow string
		permanent     bool
	}{
		"refuses a wrong API key as permanent": {key: "wrong-key-for-the-live-check", workflow: workflow, permanent: true},
		"does not count an unknown workflow":   {key: key, workflow: "live-check-no-such-workflow"},
	} {
		t.Run(name, func(t *testing.T) {
			err := liveNovu(t, c.key, c.workflow).Send(liveContext(t), emailRequest(to, "Live check: must not arrive"))
			if err == nil {
				t.Fatal("the service counts this trigger as sent; record a finding")
			}
			mustNotQuote(t, err, c.key, to)
			if c.permanent && !errors.Is(err, delivery.ErrPermanent) {
				t.Fatalf("want a permanent failure, got: %s", delivery.RedactError(err))
			}
			t.Log(delivery.RedactError(err))
		})
	}
}

func TestLiveNovuFallsBackToSMTP(t *testing.T) {
	liveEnv(t, "LIVE_NOVU_API_KEY") // Run only when a Novu account is part of the check.
	cfg, to := liveSMTP(t)
	refused := liveNovu(t, "wrong-key-for-the-live-check", "")
	sendCritical(t, delivery.NewFallbackProvider(refused, delivery.NewSMTPProvider(cfg)),
		pipeline.Config{DefaultEmailRecipients: []string{to}})
}

func TestLiveSNSCritical(t *testing.T) {
	provider, to := liveSNS(t)
	sendCritical(t, provider, pipeline.Config{SMSRecipients: []string{to}})
}

func TestLiveCriticalEmailAndSMS(t *testing.T) {
	cfg, email := liveSMTP(t)
	text, number := liveSNS(t)
	sendCritical(t, delivery.NewMultiProvider(delivery.NewSMTPProvider(cfg), text),
		pipeline.Config{DefaultEmailRecipients: []string{email}, SMSRecipients: []string{number}})
}
