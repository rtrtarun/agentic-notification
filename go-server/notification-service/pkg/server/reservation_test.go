package server

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/agentpulse/notification-service/pkg/appnotify"
	"github.com/agentpulse/notification-service/pkg/delivery"
	"github.com/agentpulse/notification-service/pkg/event"
	"github.com/agentpulse/notification-service/pkg/notification"
	"github.com/agentpulse/notification-service/pkg/pipeline"
	"github.com/agentpulse/notification-service/pkg/policy"
	"github.com/agentpulse/notification-service/pkg/tenant"
)

// Every entry point answers an event that another request is still sending with a retryable
// answer, never "duplicate", and sends nothing.
func TestEntryPointsAnswerInProgressForAnEventBeingSent(t *testing.T) {
	const busy = `{"error":"event is being delivered; retry shortly"}`
	hold := func(t *testing.T, s *Server, evt event.Event) {
		t.Helper()
		if err := s.eventRepo.(pipeline.EventStore).Reserve(context.Background(), evt, time.Minute); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		name, path, body, id, tenantID string
		headers                        map[string]string
	}{
		{name: "github webhook", path: "/webhooks/github", body: `{}`, id: "github-push-d1",
			headers: map[string]string{githubEventHeader: "push", githubDeliveryHdr: "d1"}},
		{name: "agent event", path: "/api/events", body: `{"id":"step-1","eventType":"tool.call.failed"}`, id: "step-1"},
		{name: "app notify", path: "/v1/notify", body: notifyBody("k1", "task.assigned", nil),
			id: tenant.EventID(notifyTenant, "k1"), tenantID: notifyTenant},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newNotifyEnv(t, nil)
			hold(t, e.s, event.Event{ID: tc.id, TenantID: tc.tenantID})
			rr := call(e.s, http.MethodPost, tc.path, tc.body, func(r *http.Request) {
				withBearer(r)
				for k, v := range tc.headers {
					r.Header.Set(k, v)
				}
			})
			if rr.Code != http.StatusServiceUnavailable || rr.Header().Get("Retry-After") != "5" || strings.TrimSpace(rr.Body.String()) != busy {
				t.Fatalf("= %d retry-after %q %s", rr.Code, rr.Header().Get("Retry-After"), rr.Body.String())
			}
			if len(e.mail.sent()) != 0 {
				t.Fatal("nothing may be sent")
			}
		})
	}

	t.Run("mcp publish_event", func(t *testing.T) {
		e := newNotifyEnv(t, nil)
		hold(t, e.s, event.Event{ID: "step-1"})
		rr := e.do(http.MethodPost, "/api/mcp",
			`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"publish_event","arguments":{"id":"step-1","eventType":"tool.call.failed"}}}`)
		if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), `"isError":true`) ||
			!strings.Contains(rr.Body.String(), "event is being delivered; retry shortly") {
			t.Fatalf("= %d %s", rr.Code, rr.Body.String())
		}
	})
}

// A critical event that cannot be reserved is still sent (owner decision, 2026-12-27). The
// answer then follows the save after the send: accepted when it works, and the failed-save
// answer (webhook and agent event 500, app notify 503, MCP tool error) when it does not.
func TestReserveErrorStillSendsAndAnswersFromTheSave(t *testing.T) {
	critical := func(source string) policy.Rule {
		return policy.Rule{Name: source, Locked: true, When: policy.RuleCondition{Source: source},
			Then: policy.RuleOutcome{AttentionClass: event.AttentionCritical, Reason: "page"}}
	}
	for _, tc := range []struct {
		name                   string
		saveErr                error
		webhook, agent, notify int
		mcpError               bool
	}{
		{name: "save works", webhook: http.StatusAccepted, agent: http.StatusAccepted, notify: http.StatusAccepted},
		{name: "save fails", saveErr: errors.New("db down"), webhook: http.StatusInternalServerError,
			agent: http.StatusInternalServerError, notify: http.StatusServiceUnavailable, mcpError: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newNotifyEnv(t, nil)
			e.setUpTaskify(t)
			provider := &countingProvider{}
			e.s.eventPipeline = pipeline.New(
				policy.NewEngine([]policy.Rule{critical("github"), critical("agent"), critical("taskify")}),
				delivery.NewService(provider),
				failingRepo{err: tc.saveErr, reserveErr: errors.New("db read only")},
				pipeline.Config{DefaultEmailRecipients: []string{workspaceAdr}},
			).WithTenants(pipeline.Tenants{Contacts: e.s.contacts, EmailConfigured: true})
			e.s.appNotify = appnotify.NewService(e.s.eventPipeline, nil)

			sends := 0
			for _, entry := range []struct {
				name, path, body string
				want             int
			}{
				{"github webhook", "/webhooks/github", `{}`, tc.webhook},
				{"agent event", "/api/events", `{"id":"step-1","eventType":"tool.call.failed"}`, tc.agent},
				{"app notify", "/v1/notify", notifyBody("k1", "task.assigned", nil), tc.notify},
			} {
				rr := call(e.s, http.MethodPost, entry.path, entry.body, func(r *http.Request) {
					withBearer(r)
					r.Header.Set(githubEventHeader, "push")
				})
				sends++
				if rr.Code != entry.want || provider.sends != sends {
					t.Errorf("%s = %d %s, sends %d; want %d and %d sends", entry.name, rr.Code, rr.Body.String(), provider.sends, entry.want, sends)
				}
			}

			// MCP answers 200 for every JSON-RPC message: a failure is the tool result.
			rr := e.do(http.MethodPost, "/api/mcp",
				`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"publish_event","arguments":{"id":"step-2","eventType":"tool.call.failed"}}}`)
			if got := strings.Contains(rr.Body.String(), `"isError":true`); got != tc.mcpError || provider.sends != sends+1 {
				t.Errorf("mcp = %d %s, sends %d", rr.Code, rr.Body.String(), provider.sends)
			}
		})
	}
}

type countingProvider struct{ sends int }

func (c *countingProvider) Send(context.Context, notification.NotificationRequest) error {
	c.sends++
	return nil
}

func (c *countingProvider) Name() string { return "counting" }
