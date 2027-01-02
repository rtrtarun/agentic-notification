package server

import (
	"context"
	"encoding/json"
	"github.com/agentpulse/notification-service/pkg/event/eventtest"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/agentpulse/notification-service/pkg/auth"
	"github.com/agentpulse/notification-service/pkg/config"
	"github.com/agentpulse/notification-service/pkg/notification"
)

// linkMailer records account mail. If block is set, Send waits until block closes.
type linkMailer struct {
	mu    sync.Mutex
	texts []string
	to    []string
	block chan struct{}
}

func (m *linkMailer) Send(ctx context.Context, to, _, text string) error {
	if m.block != nil {
		select {
		case <-m.block:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.to, m.texts = append(m.to, to), append(m.texts, text)
	return nil
}

var tokenPattern = regexp.MustCompile(`\?token=([A-Za-z0-9_-]+)`)

// token waits for mail n and returns the token in its link.
func (m *linkMailer) token(t *testing.T, n int) string {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		m.mu.Lock()
		if len(m.texts) >= n {
			found := tokenPattern.FindStringSubmatch(m.texts[n-1])
			m.mu.Unlock()
			if found == nil {
				t.Fatal("the mail has no link")
			}
			return found[1]
		}
		m.mu.Unlock()
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("mail %d never came", n)
	return ""
}

func withMailSettings(c *config.Config) {
	c.ConsoleURL = "http://console.test"
	c.SMTPHost, c.SMTPPort, c.SMTPSender = "127.0.0.1", 1, "noreply@corp.com"
	c.AuthSignup = "approval"
}

// useMailer replaces the SMTP sender of s with a fake.
func useMailer(t *testing.T, s *Server, mailer auth.Mailer, logger *slog.Logger, required bool) {
	t.Helper()
	s.mailSender.Close(time.Second)
	s.mailSender = auth.NewMailSender(mailer, logger)
	s.auth.WithAccountMail(auth.AccountMail{Sender: s.mailSender, ConsoleURL: "http://console.test", RequireVerification: required})
}

func newLinkServer(t *testing.T, required bool, mutate func(*config.Config)) (*Server, *linkMailer) {
	t.Helper()
	s := newAuthServer(t, func(c *config.Config) {
		withMailSettings(c)
		if mutate != nil {
			mutate(c)
		}
	})
	mailer := &linkMailer{}
	useMailer(t, s, mailer, quietLogger(), required)
	return s, mailer
}

func TestAccountLinkAnswersNeverSayWhetherAnAccountExists(t *testing.T) {
	s, _ := newLinkServer(t, true, nil)
	ctx := context.Background()
	account := func(email, password string) auth.User {
		u, err := s.auth.CreateUser(ctx, "test", email, "", auth.RoleMember, password)
		if err != nil {
			t.Fatal(err)
		}
		return u
	}
	account("active@corp.com", memberPass)
	account("sso@corp.com", "")
	yes, no := true, auth.StatusRejected
	if _, err := s.auth.UpdateUser(ctx, "test", account("disabled@corp.com", memberPass).ID, auth.UserPatch{Disabled: &yes}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.auth.UpdateUser(ctx, "test", account("rejected@corp.com", memberPass).ID, auth.UserPatch{Status: &no}); err != nil {
		t.Fatal(err)
	}
	if err := s.auth.SignUp(ctx, "pending@corp.com", "", memberPass, "ip"); err != nil {
		t.Fatal(err)
	}

	for _, path := range []string{"/api/auth/password-reset", "/api/auth/verify-email/resend"} {
		want := ""
		for _, email := range []string{"unknown@corp.com", "active@corp.com", "disabled@corp.com", "pending@corp.com", "rejected@corp.com", "sso@corp.com"} {
			rr := call(s, http.MethodPost, path, `{"email":"`+email+`"}`, nil)
			if rr.Code != http.StatusAccepted {
				t.Fatalf("%s %s = %d %s", path, email, rr.Code, rr.Body.String())
			}
			if want == "" {
				want = rr.Body.String()
			} else if rr.Body.String() != want {
				t.Fatalf("%s %s: body %q differs from %q", path, email, rr.Body.String(), want)
			}
		}
	}
}

func TestAccountLinkAnswersBeforeTheMailIsSent(t *testing.T) {
	s, _ := newLinkServer(t, false, nil)
	mailer := &linkMailer{block: make(chan struct{})}
	useMailer(t, s, mailer, quietLogger(), false)

	start := time.Now()
	rr := call(s, http.MethodPost, "/api/auth/password-reset", `{"email":"`+adminEmail+`"}`, nil)
	if rr.Code != http.StatusAccepted || time.Since(start) > 2*time.Second {
		t.Fatalf("%d after %v", rr.Code, time.Since(start))
	}

	// The service sends a critical event immediately while the mail sender cannot continue.
	start = time.Now()
	rr = call(s, http.MethodPost, "/webhooks/github", `{"action":"published","repository":{"full_name":"acme/api"}}`, func(r *http.Request) {
		r.Header.Set(githubEventHeader, "security_advisory")
		r.Header.Set(githubDeliveryHdr, "crit-during-mail")
	})
	if rr.Code != http.StatusAccepted || !strings.Contains(rr.Body.String(), `"status":"sent"`) || !strings.Contains(rr.Body.String(), `"attentionClass":"critical"`) {
		t.Fatalf("critical = %d %s", rr.Code, rr.Body.String())
	}
	if time.Since(start) > 2*time.Second {
		t.Fatalf("a critical event waited %v for account mail", time.Since(start))
	}
	mailer.mu.Lock()
	sent := len(mailer.texts)
	mailer.mu.Unlock()
	if sent != 0 {
		t.Fatal("the mail was not blocked; the test proves nothing")
	}
	close(mailer.block)
	mailer.token(t, 1)
}

func TestAccountLinkRequestQueuesNoEventOrDelivery(t *testing.T) {
	s, mailer := newLinkServer(t, false, nil)
	if rr := call(s, http.MethodPost, "/api/auth/password-reset", `{"email":"`+adminEmail+`"}`, nil); rr.Code != http.StatusAccepted {
		t.Fatalf("%d", rr.Code)
	}
	mailer.token(t, 1)
	events, err := eventtest.All(context.Background(), s.eventRepo)
	if err != nil || len(events) != 0 {
		t.Fatalf("events = %v %v", events, err)
	}
	depth, err := s.deliveryStore.Depth(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for status, n := range depth {
		if n != 0 {
			t.Fatalf("%d jobs with status %v", n, status)
		}
	}
}

func TestPasswordResetOverHTTPEndsSessionsAndLogsNoSecret(t *testing.T) {
	var logs lockedBuffer
	s := newAuthServer(t, withMailSettings)
	s.logger = slog.New(slog.NewJSONHandler(&logs, nil))
	mailer := &linkMailer{}
	useMailer(t, s, mailer, s.logger, false)
	if _, err := s.auth.CreateUser(context.Background(), "test", "person@corp.com", "", auth.RoleMember, memberPass); err != nil {
		t.Fatal(err)
	}
	old := signIn(t, s, "person@corp.com", memberPass)

	call(s, http.MethodPost, "/api/auth/password-reset", `{"email":"person@corp.com"}`, nil)
	token := mailer.token(t, 1)
	confirm := func(password string) (int, string) {
		rr := call(s, http.MethodPost, "/api/auth/password-reset/confirm", `{"token":"`+token+`","password":"`+password+`"}`, nil)
		return rr.Code, rr.Body.String()
	}
	if code, body := confirm("short"); code != http.StatusBadRequest {
		t.Fatalf("weak = %d %s", code, body)
	}
	if code, body := confirm("a brand new password"); code != http.StatusNoContent {
		t.Fatalf("confirm = %d %s", code, body)
	}
	if code, body := confirm("a brand new password"); code != http.StatusBadRequest || !strings.Contains(body, "this link is invalid or has expired") {
		t.Fatalf("second use = %d %s", code, body)
	}
	if rr := call(s, http.MethodGet, "/api/auth/me", "", old.apply(false)); rr.Code != http.StatusUnauthorized {
		t.Fatalf("the old session = %d", rr.Code)
	}
	signIn(t, s, "person@corp.com", "a brand new password")

	out := logs.String()
	if !strings.Contains(out, "/api/auth/password-reset/confirm") {
		t.Fatalf("the capture is not working: %s", out)
	}
	for _, never := range []string{token, "person@corp.com", "a brand new password"} {
		if strings.Contains(out, never) {
			t.Fatalf("%q is in the log", never)
		}
	}
}

func TestEmailVerificationOverHTTP(t *testing.T) {
	s, mailer := newLinkServer(t, true, nil)
	rr := call(s, http.MethodPost, "/api/auth/signup", `{"email":"new@corp.com","password":"`+memberPass+`"}`, nil)
	if rr.Code != http.StatusAccepted || !strings.Contains(rr.Body.String(), "check your email") {
		t.Fatalf("signup = %d %s", rr.Code, rr.Body.String())
	}
	login := func() string {
		rr := call(s, http.MethodPost, "/api/auth/login", `{"email":"new@corp.com","password":"`+memberPass+`"}`, nil)
		var body struct{ Code string }
		_ = json.Unmarshal(rr.Body.Bytes(), &body)
		return body.Code
	}
	if code := login(); code != "unverified" {
		t.Fatalf("code = %q", code)
	}
	verified := func() bool {
		rr := call(s, http.MethodGet, "/api/users", "", func(r *http.Request) { r.Header.Set("X-API-Key", testAPIKey) })
		var body struct {
			Users []struct {
				Email         string
				EmailVerified bool
			}
		}
		if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		for _, u := range body.Users {
			if u.Email == "new@corp.com" {
				return u.EmailVerified
			}
		}
		t.Fatal("the account is not listed")
		return false
	}
	if verified() {
		t.Fatal("a new sign-up must be unverified")
	}
	token := mailer.token(t, 1)
	if rr := call(s, http.MethodPost, "/api/auth/verify-email", `{"token":"`+token+`"}`, nil); rr.Code != http.StatusNoContent {
		t.Fatalf("verify = %d %s", rr.Code, rr.Body.String())
	}
	if !verified() || login() != "pending" {
		t.Fatal("a verified sign-up waits for approval")
	}
}

func TestAccountLinkRefusals(t *testing.T) {
	s, _ := newLinkServer(t, true, func(c *config.Config) { c.MaxBodyBytes = 64 })
	paths := []string{"/api/auth/password-reset", "/api/auth/password-reset/confirm", "/api/auth/verify-email", "/api/auth/verify-email/resend"}
	for _, path := range paths {
		if rr := call(s, http.MethodGet, path, "", nil); rr.Code != http.StatusMethodNotAllowed {
			t.Fatalf("GET %s = %d", path, rr.Code)
		}
		if rr := call(s, http.MethodPost, path, "not json", nil); rr.Code != http.StatusBadRequest {
			t.Fatalf("bad JSON %s = %d", path, rr.Code)
		}
		if rr := call(s, http.MethodPost, path, `{"email":"`+strings.Repeat("a", 200)+`"}`, nil); rr.Code != http.StatusRequestEntityTooLarge {
			t.Fatalf("large %s = %d", path, rr.Code)
		}
	}
	for _, path := range []string{"/api/auth/password-reset", "/api/auth/verify-email/resend"} {
		if rr := call(s, http.MethodPost, path, `{}`, nil); rr.Code != http.StatusBadRequest {
			t.Fatalf("no email %s = %d", path, rr.Code)
		}
	}
	var last int
	var retry string
	for i := 0; i < 30; i++ {
		rr := call(s, http.MethodPost, "/api/auth/password-reset", `{"email":"x@corp.com"}`, nil)
		last, retry = rr.Code, rr.Header().Get("Retry-After")
	}
	if last != http.StatusTooManyRequests || retry != "3600" {
		t.Fatalf("throttle = %d, Retry-After %q", last, retry)
	}
}

func TestAccountLinkFeaturesNeedAConsoleAndAProvider(t *testing.T) {
	cases := map[string]func(*config.Config){
		"no console":  func(c *config.Config) { withMailSettings(c); c.ConsoleURL = "" },
		"bad console": func(c *config.Config) { withMailSettings(c); c.ConsoleURL = "/console" },
		"no provider": func(c *config.Config) { c.ConsoleURL = "http://console.test" },
		"nothing set": func(*config.Config) {},
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			s := newAuthServer(t, func(c *config.Config) {
				mutate(c)
				c.AuthEmailVerification = "required"
			})
			rr := call(s, http.MethodGet, "/api/auth/status", "", nil)
			if !strings.Contains(rr.Body.String(), `"passwordReset":false`) || !strings.Contains(rr.Body.String(), `"emailVerification":"off"`) {
				t.Fatalf("status = %s", rr.Body.String())
			}
			if rr := call(s, http.MethodPost, "/api/auth/password-reset", `{"email":"a@corp.com"}`, nil); rr.Code != http.StatusServiceUnavailable {
				t.Fatalf("reset = %d", rr.Code)
			}
		})
	}
	s := newAuthServer(t, func(c *config.Config) { withMailSettings(c); c.AuthEmailVerification = "required" })
	rr := call(s, http.MethodGet, "/api/auth/status", "", nil)
	if !strings.Contains(rr.Body.String(), `"passwordReset":true`) || !strings.Contains(rr.Body.String(), `"emailVerification":"required"`) {
		t.Fatalf("status = %s", rr.Body.String())
	}
}

func TestAccountMailGoesThroughTheEmailProviderWithoutAnAgentFooter(t *testing.T) {
	provider := &oneSend{}
	if err := (accountMailer{provider}).Send(context.Background(), "a@corp.com", "Subject", "Body"); err != nil {
		t.Fatal(err)
	}
	got := provider.last
	if got.Title != "Subject" || got.Message != "Body" || len(got.EmailRecipients) != 1 || got.EmailRecipients[0] != "a@corp.com" {
		t.Fatalf("got %+v", got)
	}
}

type lockedBuffer struct {
	mu sync.Mutex
	b  strings.Builder
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// oneSend keeps the last request that the provider got.
type oneSend struct {
	last notification.NotificationRequest
}

func (p *oneSend) Name() string { return "one-send" }

func (p *oneSend) Send(_ context.Context, req notification.NotificationRequest) error {
	p.last = req
	return nil
}
