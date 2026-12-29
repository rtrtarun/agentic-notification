package server

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/agentpulse/notification-service/pkg/config"
)

// clientAddressFixture is the file that ClientAddressTest in Java also reads.
const clientAddressFixture = "../../../../docs/contract/fixtures/client-address.json"

type addressFixture struct {
	Cases []struct {
		Name         string   `json:"name"`
		Trusted      string   `json:"trusted"`
		Peer         string   `json:"peer"`
		ForwardedFor []string `json:"forwardedFor"`
		Expected     string   `json:"expected"`
	} `json:"cases"`
}

func loadAddressFixture(t *testing.T) addressFixture {
	t.Helper()
	raw, err := os.ReadFile(clientAddressFixture)
	if err != nil {
		t.Fatal(err)
	}
	var f addressFixture
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatal(err)
	}
	if len(f.Cases) == 0 {
		t.Fatal("empty fixture")
	}
	return f
}

func TestClientAddressFixture(t *testing.T) {
	for _, c := range loadAddressFixture(t).Cases {
		t.Run(c.Name, func(t *testing.T) {
			trusted, err := config.ParseTrustedProxies(c.Trusted)
			if err != nil {
				t.Fatal(err)
			}
			if got, _ := resolveClientAddress(c.Peer, c.ForwardedFor, trusted); got != c.Expected {
				t.Errorf("address = %q, want %q", got, c.Expected)
			}
		})
	}
}

// testPeer is the peer address of each httptest request in these tests.
const testPeer = "192.0.2.1"

func behindProxy(t *testing.T, trusted string) *Server {
	t.Helper()
	t.Setenv("TRUSTED_PROXY", trusted)
	return newAuthServer(t, func(c *config.Config) { c.AuthSignup = "approval" })
}

func from(client string) func(*http.Request) {
	return func(r *http.Request) { r.Header.Set(forwardedForHeader, client) }
}

func signInFrom(s *Server, client, email, password string) *httptest.ResponseRecorder {
	return call(s, http.MethodPost, "/api/auth/login", `{"email":"`+email+`","password":"`+password+`"}`, from(client))
}

// failSignIns fills the limit for one address. It uses a different account for each attempt.
func failSignIns(t *testing.T, s *Server, client func(int) string) {
	t.Helper()
	for i := 0; i < 25; i++ {
		if rr := signInFrom(s, client(i), fmt.Sprintf("nobody%d@corp.com", i), "wrong password"); rr.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d = %d %s", i, rr.Code, rr.Body.String())
		}
	}
}

func TestASpoofedHeaderDoesNotChangeTheSignInLockKey(t *testing.T) {
	for name, trusted := range map[string]string{"no trusted proxy": "", "peer not in the list": "10.0.0.0/8"} {
		t.Run(name, func(t *testing.T) {
			s := behindProxy(t, trusted)
			failSignIns(t, s, func(i int) string { return fmt.Sprintf("203.0.113.%d", i%2+1) })
			if rr := signInFrom(s, "203.0.113.99", adminEmail, adminPass); rr.Code != http.StatusTooManyRequests {
				t.Errorf("sign-in from the same peer = %d, want 429", rr.Code)
			}
		})
	}
}

func TestClientsBehindATrustedProxyLockIndependently(t *testing.T) {
	s := behindProxy(t, testPeer)
	failSignIns(t, s, func(int) string { return "203.0.113.1" })
	if rr := signInFrom(s, "203.0.113.1", adminEmail, adminPass); rr.Code != http.StatusTooManyRequests {
		t.Errorf("first client = %d, want 429", rr.Code)
	}
	if rr := signInFrom(s, "203.0.113.2", adminEmail, adminPass); rr.Code != http.StatusOK {
		t.Errorf("second client = %d %s, want 200", rr.Code, rr.Body.String())
	}
}

func TestSignUpLimitAndAuditUseTheClientAddress(t *testing.T) {
	s := behindProxy(t, testPeer)
	signUp := func(client string, n int) int {
		body := fmt.Sprintf(`{"email":"p%d@corp.com","name":"P","password":"%s"}`, n, memberPass)
		return call(s, http.MethodPost, "/api/auth/signup", body, from(client)).Code
	}
	for i := 0; i < 20; i++ {
		if code := signUp("203.0.113.1", i); code != http.StatusAccepted {
			t.Fatalf("sign-up %d = %d", i, code)
		}
	}
	if code := signUp("203.0.113.1", 20); code != http.StatusTooManyRequests {
		t.Errorf("first client = %d, want 429", code)
	}
	if code := signUp("203.0.113.2", 21); code != http.StatusAccepted {
		t.Errorf("second client = %d, want 202", code)
	}
	body := call(s, http.MethodGet, "/api/audit?limit=100", "", withKey).Body.String()
	if !strings.Contains(body, `"ip":"203.0.113.2"`) || strings.Contains(body, `"ip":"`+testPeer+`"`) {
		t.Errorf("audit does not hold the client address: %s", body)
	}
}

func TestRejectedWebhookLogsTheResolvedAddress(t *testing.T) {
	for name, c := range map[string]struct{ trusted, want string }{
		"no trusted proxy": {"", "remote=" + testPeer + ":1234"},
		"trusted proxy":    {testPeer, "remote=203.0.113.7"},
	} {
		t.Run(name, func(t *testing.T) {
			var logs strings.Builder
			s := behindProxy(t, c.trusted)
			s.cfg.GitHubWebhookSecret = "s3cret"
			s.logger = slog.New(slog.NewTextHandler(&logs, nil))
			call(s, http.MethodPost, "/webhooks/github", `{}`, func(r *http.Request) {
				r.Header.Set(forwardedForHeader, "203.0.113.7")
				r.Header.Set(signatureHeader, signaturePrefix+"00")
			})
			if !strings.Contains(logs.String(), c.want) {
				t.Errorf("log = %q, want %q", logs.String(), c.want)
			}
		})
	}
}

// C3: the limits of the account email links use the client address (milestone 45c and 47a).
func TestAccountLinkLimitsUseTheClientAddress(t *testing.T) {
	routes := map[string]struct {
		body string
		ok   int
	}{
		"/api/auth/password-reset":         {`{"email":"x@corp.com"}`, http.StatusAccepted},
		"/api/auth/verify-email/resend":    {`{"email":"x@corp.com"}`, http.StatusAccepted},
		"/api/auth/password-reset/confirm": {`{"token":"wrong","password":"correct horse battery"}`, http.StatusBadRequest},
		"/api/auth/verify-email":           {`{"token":"wrong"}`, http.StatusBadRequest},
	}
	for path, route := range routes {
		for name, c := range map[string]struct {
			trusted     string
			otherClient int
		}{
			"trusted proxy":    {testPeer, route.ok},
			"no trusted proxy": {"", http.StatusTooManyRequests},
		} {
			t.Run(name+" "+path, func(t *testing.T) {
				t.Setenv("TRUSTED_PROXY", c.trusted)
				s, _ := newLinkServer(t, true, nil)
				post := func(client string) int {
					return call(s, http.MethodPost, path, route.body, from(client)).Code
				}
				for i := 0; i < 20; i++ {
					if code := post("203.0.113.1"); code != route.ok {
						t.Fatalf("request %d = %d, want %d", i, code, route.ok)
					}
				}
				if code := post("203.0.113.1"); code != http.StatusTooManyRequests {
					t.Fatalf("first client = %d, want 429", code)
				}
				if code := post("203.0.113.2"); code != c.otherClient {
					t.Errorf("second client = %d, want %d", code, c.otherClient)
				}
			})
		}
	}
}
