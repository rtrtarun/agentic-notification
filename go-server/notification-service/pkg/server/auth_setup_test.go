package server

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/agentpulse/notification-service/pkg/config"
)

// Sentinel values that must never appear in a start-up log line.
const (
	sentinelAPIKey     = "sentinel-api-key-7f3a"
	sentinelAuthSecret = "sentinel-auth-secret-91bd"
	sentinelPassword   = "sentinel-password-c4e2-long-enough"
	sentinelEmail      = "admin-sentinel@example.com"
)

func initAuthWithLogs(t *testing.T, sameSite string) (*Server, *bytes.Buffer) {
	t.Helper()
	logs := &bytes.Buffer{}
	s := &Server{
		cfg: &config.Config{
			APIKey:                sentinelAPIKey,
			AuthSecret:            sentinelAuthSecret,
			AuthBootstrapEmail:    sentinelEmail,
			AuthBootstrapPassword: sentinelPassword,
			AuthCookieSameSite:    sameSite,
			AuthSessionTTL:        time.Hour,
		},
		logger: slog.New(slog.NewTextHandler(logs, nil)),
	}
	if err := s.initAuth(context.Background()); err != nil {
		t.Fatalf("initAuth: %v", err)
	}
	return s, logs
}

func TestInitAuthWarnsWhenSameSiteIsNone(t *testing.T) {
	s, buf := initAuthWithLogs(t, "none")
	logs := buf.String()
	if got := strings.Count(logs, "AUTH_COOKIE_SAMESITE=none"); got != 1 {
		t.Fatalf("want one cross-site cookie warning, got %d in %q", got, logs)
	}
	if !strings.Contains(logs, "level=WARN") || !strings.Contains(logs, "guide="+oneSiteGuide) {
		t.Fatalf("the warning must be a WARN line that points to the one-site guide: %q", logs)
	}

	// Sign in and set the cookie, then check everything logged so far.
	token, session, _, err := s.auth.Login(context.Background(), sentinelEmail, sentinelPassword, "192.0.2.1")
	if err != nil {
		t.Fatalf("login: %v", err)
	}
	rr := httptest.NewRecorder()
	s.setSessionCookie(rr, httptest.NewRequest(http.MethodPost, "/api/auth/login", nil), token, session.ExpiresAt)
	logs = buf.String()
	for _, secret := range []string{sentinelAPIKey, sentinelAuthSecret, sentinelPassword, token} {
		if strings.Contains(logs, secret) {
			t.Fatalf("start-up logs must not hold secrets or cookie values; found %q in %q", secret, logs)
		}
	}
}

func TestInitAuthDoesNotWarnForSameSiteSettings(t *testing.T) {
	for _, sameSite := range []string{"lax", "strict"} {
		_, logs := initAuthWithLogs(t, sameSite)
		if strings.Contains(logs.String(), "AUTH_COOKIE_SAMESITE") {
			t.Fatalf("SameSite %s must not warn: %q", sameSite, logs.String())
		}
	}
}
