package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/agentpulse/notification-service/pkg/channels"
	"github.com/agentpulse/notification-service/pkg/integrations"
	"github.com/agentpulse/notification-service/pkg/notification"
)

type captureSender struct {
	reqs []notification.NotificationRequest
	err  error
}

func (c *captureSender) Send(_ context.Context, r notification.NotificationRequest) error {
	c.reqs = append(c.reqs, r)
	return c.err
}

const testSlack = "https://hooks.slack.com/services/T0/B0/TOPSECRET"

func newChannelsServer(t *testing.T) (*Server, *captureSender) {
	t.Helper()
	s := newInboxServer(t)
	s.cfg.SlackWebhookURL = testSlack
	s.cfg.SMTPHost, s.cfg.SMTPSender, s.cfg.DefaultNotifyEmail = "smtp.example.com", "a@example.com", "oncall@example.com"
	sender := &captureSender{}
	s.channelTester = channels.NewTester(sender, s.channelSettings(), time.Hour)
	return s, sender
}

func TestChannelsListMasksSecrets(t *testing.T) {
	s, _ := newChannelsServer(t)
	rr := inboxCall(s, http.MethodGet, "/api/channels", "")
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d", rr.Code)
	}
	body := rr.Body.String()
	for _, secret := range []string{"TOPSECRET", "oncall@", "T0/B0"} {
		if strings.Contains(body, secret) {
			t.Fatalf("response leaks %q: %s", secret, body)
		}
	}
	list := decode[struct {
		Channels []channels.Channel `json:"channels"`
	}](t, rr).Channels
	if len(list) != 4 || !list[0].Configured || !list[1].Configured || list[2].Configured || list[3].Configured {
		t.Fatalf("channels = %+v", list)
	}
}

func TestChannelTestSendsAndMapsErrors(t *testing.T) {
	s, sender := newChannelsServer(t)

	if rr := inboxCall(s, http.MethodPost, "/api/channels/slack/test", ""); rr.Code != http.StatusOK || len(sender.reqs) != 1 {
		t.Fatalf("slack test = %d sent=%d %s", rr.Code, len(sender.reqs), rr.Body.String())
	}
	rr := inboxCall(s, http.MethodPost, "/api/channels/slack/test", "")
	if rr.Code != http.StatusTooManyRequests || rr.Header().Get("Retry-After") == "" {
		t.Fatalf("second test = %d", rr.Code)
	}
	if rr := inboxCall(s, http.MethodPost, "/api/channels/teams/test", ""); rr.Code != http.StatusConflict {
		t.Fatalf("unconfigured = %d", rr.Code)
	}
	if rr := inboxCall(s, http.MethodPost, "/api/channels/pager/test", ""); rr.Code != http.StatusNotFound {
		t.Fatalf("unknown = %d", rr.Code)
	}
}

func TestChannelTestFailureDoesNotLeakDetail(t *testing.T) {
	s, sender := newChannelsServer(t)
	sender.err = errors.New("dial tcp 10.0.0.5:587: connection refused for oncall@example.com")
	rr := inboxCall(s, http.MethodPost, "/api/channels/email/test", "")
	if rr.Code != http.StatusBadGateway {
		t.Fatalf("status = %d", rr.Code)
	}
	if strings.Contains(rr.Body.String(), "10.0.0.5") || strings.Contains(rr.Body.String(), "oncall@") {
		t.Fatalf("leaked: %s", rr.Body.String())
	}
}

func TestChannelRoutesValidateMethodsPathsAndAuth(t *testing.T) {
	s, _ := newChannelsServer(t)
	cases := []struct {
		method, path string
		want         int
	}{
		{http.MethodPost, "/api/channels", http.StatusMethodNotAllowed},
		{http.MethodGet, "/api/channels/slack/test", http.StatusMethodNotAllowed},
		{http.MethodPost, "/api/channels/slack/other", http.StatusNotFound},
		{http.MethodPost, "/api/channels/slack", http.StatusNotFound},
	}
	for _, c := range cases {
		if rr := inboxCall(s, c.method, c.path, ""); rr.Code != c.want {
			t.Errorf("%s %s = %d, want %d", c.method, c.path, rr.Code, c.want)
		}
	}
	rr := httptest.NewRecorder()
	s.Handler().ServeHTTP(rr, httptest.NewRequest(http.MethodPost, "/api/channels/slack/test", nil))
	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("no key = %d", rr.Code)
	}
	s.channelTester = nil
	if rr := inboxCall(s, http.MethodPost, "/api/channels/slack/test", ""); rr.Code != http.StatusServiceUnavailable {
		t.Fatalf("no tester = %d", rr.Code)
	}
}

func TestIntegrationsReportGitHubStateWithoutSecrets(t *testing.T) {
	s := newInboxServer(t)
	s.cfg.GitHubWebhookSecret = "supersecret"
	rr := inboxCall(s, http.MethodGet, "/api/integrations", "")
	if rr.Code != http.StatusOK || strings.Contains(rr.Body.String(), "supersecret") {
		t.Fatalf("status = %d body = %s", rr.Code, rr.Body.String())
	}
	got := decode[struct {
		Integrations []integrations.Integration `json:"integrations"`
	}](t, rr).Integrations
	if len(got) != 1 || got[0].Status != integrations.StatusReady || !got[0].SecretConfigured || got[0].EventsReceived != 3 {
		t.Fatalf("integrations = %+v", got)
	}

	s.cfg.GitHubWebhookSecret = ""
	rr = inboxCall(s, http.MethodGet, "/api/integrations", "")
	if g := decode[struct {
		Integrations []integrations.Integration `json:"integrations"`
	}](t, rr).Integrations; g[0].Status != integrations.StatusBlocked {
		t.Fatalf("no secret should be blocked: %+v", g[0])
	}
	if rr := inboxCall(s, http.MethodPost, "/api/integrations", ""); rr.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST = %d", rr.Code)
	}
}

// The route table lower-cases channel names, so the list must report what is routed, not the raw
// setting. Slack direct messages to app users are not a workspace channel and are not listed.
func TestChannelsReceivesFollowsTheParsedRoutes(t *testing.T) {
	handler := newContractServer(t, map[string]string{
		"SMS_GATEWAY": "mock", "SMS_RECIPIENTS": "+14155550100", "SLACK_WEBHOOK_URL": "", "SLACK_BOT_TOKEN": "xoxb-test",
		"NOTIFY_STANDARD_CHANNELS": "SMS", "NOTIFY_BACKGROUND_CHANNELS": "Slack, Email",
	}, nil)
	req := httptest.NewRequest(http.MethodGet, "/api/channels", nil)
	req.Header.Set("X-API-Key", contractKey)
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)
	list := decode[struct {
		Channels []channels.Channel `json:"channels"`
	}](t, rr).Channels
	want := map[string]string{
		channels.IDEmail: "critical,background", channels.IDSlack: "critical,background",
		channels.IDTeams: "critical", channels.IDSMS: "critical,standard",
	}
	if len(list) != len(want) {
		t.Fatalf("channels = %+v", list)
	}
	for _, c := range list {
		if got := strings.Join(c.Receives, ","); got != want[c.ID] {
			t.Errorf("%s receives %q, want %q", c.ID, got, want[c.ID])
		}
		if c.ID == channels.IDSlack && c.Configured {
			t.Error("the Slack bot must not configure the workspace Slack channel")
		}
	}
}

func TestChannelTestFailureLogsNoAddress(t *testing.T) {
	s, sender := newChannelsServer(t)
	var log bytes.Buffer
	s.logger = slog.New(slog.NewTextHandler(&log, nil))
	sender.err = errors.New("smtp rcpt: 550 <oncall@example.com>")
	if rr := inboxCall(s, http.MethodPost, "/api/channels/email/test", ""); rr.Code != http.StatusBadGateway {
		t.Fatalf("status = %d", rr.Code)
	}
	if got := log.String(); !strings.Contains(got, "channel test failed") || strings.Contains(got, "oncall@") {
		t.Fatalf("log = %s", got)
	}
}

func TestChannelTestNeedsAdminAndCSRF(t *testing.T) {
	s := newAuthServer(t, nil)
	sender := &captureSender{}
	s.channelTester = channels.NewTester(sender, channels.Settings{SlackWebhookURL: testSlack}, channelTestGap)
	member := addMember(t, s, "member@example.com")
	admin := signIn(t, s, adminEmail, adminPass)
	const path = "/api/channels/slack/test"

	for name, c := range map[string]struct {
		edit func(*http.Request)
		want string
	}{
		"member":             {member.apply(true), "admin access required"},
		"admin without csrf": {admin.apply(false), "missing or invalid csrf token"},
	} {
		rr := call(s, http.MethodPost, path, "", c.edit)
		if rr.Code != http.StatusForbidden || !strings.Contains(rr.Body.String(), c.want) {
			t.Errorf("%s = %d %s", name, rr.Code, rr.Body.String())
		}
	}
	if len(sender.reqs) != 0 {
		t.Fatalf("a refused test sent %d messages", len(sender.reqs))
	}
	// A refused call must not start the gap, so the admin's test goes out at once.
	if rr := call(s, http.MethodPost, path, "", admin.apply(true)); rr.Code != http.StatusOK || len(sender.reqs) != 1 {
		t.Fatalf("admin test = %d sent=%d %s", rr.Code, len(sender.reqs), rr.Body.String())
	}
}

func TestChannelTestStoresNoEventAndQueuesNothing(t *testing.T) {
	handler := newContractServer(t, map[string]string{
		"SMS_GATEWAY": "mock", "SMS_RECIPIENTS": "+14155550100", "NOTIFY_STANDARD_CHANNELS": "sms",
	}, nil)
	do := func(method, path string) string {
		req := httptest.NewRequest(method, path, nil)
		req.Header.Set("X-API-Key", contractKey)
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, req)
		if rr.Code != http.StatusOK {
			t.Fatalf("%s %s = %d %s", method, path, rr.Code, rr.Body.String())
		}
		return rr.Body.String()
	}
	do(http.MethodPost, "/api/channels/sms/test")
	for path, key := range map[string]string{"/events": "events", "/api/deliveries": "deliveries"} {
		var body map[string]any
		if err := json.Unmarshal([]byte(do(http.MethodGet, path)), &body); err != nil {
			t.Fatal(err)
		}
		if list, ok := body[key].([]any); !ok || len(list) != 0 {
			t.Errorf("%s: %s = %v, want an empty list", path, key, body[key])
		}
	}
}
