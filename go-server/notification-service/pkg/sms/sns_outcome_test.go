package sms_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/agentpulse/notification-service/pkg/delivery"
	"github.com/agentpulse/notification-service/pkg/notification"
	"github.com/agentpulse/notification-service/pkg/sms"
)

// TestSNSOutcomesMatchSharedFixture runs the shared status table through the SMS
// provider, which is what decides between a retry and a permanent failure.
func TestSNSOutcomesMatchSharedFixture(t *testing.T) {
	raw, err := os.ReadFile("../../../../docs/contract/providers/sns-publish.json")
	if err != nil {
		t.Fatal(err)
	}
	var f struct {
		Outcomes []struct {
			Status        int
			Result, Error string
		}
		InvalidNumber struct{ To, ProviderError string }
	}
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatal(err)
	}
	if len(f.Outcomes) == 0 {
		t.Fatal("the fixture has no outcomes")
	}

	var status, calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls++
		w.Header().Set("Location", "/elsewhere")
		w.WriteHeader(status)
	}))
	defer srv.Close()
	g, err := sms.NewSNS("eu-west-1", sms.Credentials{AccessKeyID: "AKIDEXAMPLE", SecretAccessKey: "DO-NOT-LOG"}, srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	p := delivery.NewSMSProvider(g)
	send := func(to string) error {
		return p.Send(context.Background(), notification.NotificationRequest{Title: "t", SMSRecipients: []string{to}})
	}

	for _, c := range f.Outcomes {
		status, calls = c.Status, 0
		err := send("+14155550100")
		result, message := "ok", ""
		if err != nil {
			result, message = "retry", err.Error()
		}
		if errors.Is(err, delivery.ErrPermanent) {
			result = "permanent"
		}
		if result != c.Result || message != c.Error {
			t.Errorf("status %d: %s %q, want %s %q", c.Status, result, message, c.Result, c.Error)
		}
		if calls != 1 {
			t.Errorf("status %d: %d requests, a redirect must not be followed", c.Status, calls)
		}
	}

	calls = 0
	err = send(f.InvalidNumber.To)
	if !errors.Is(err, delivery.ErrPermanent) || err.Error() != f.InvalidNumber.ProviderError || calls != 0 {
		t.Fatalf("invalid number: %v after %d requests", err, calls)
	}
}
