package delivery

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/agentpulse/notification-service/pkg/notification"
)

// TestSMSTextMatchesSharedFixture holds the text folding and 320-character cut to the shared fixture the Java service also reads.
func TestSMSTextMatchesSharedFixture(t *testing.T) {
	raw, err := os.ReadFile("../../../../docs/contract/providers/sms-http.json")
	if err != nil {
		t.Fatal(err)
	}
	var f struct {
		Text []struct{ Name, Title, Message, Text string } `json:"text"`
	}
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatal(err)
	}
	if len(f.Text) == 0 {
		t.Fatal("fixture has no text cases")
	}
	for _, c := range f.Text {
		got := smsText(notification.NotificationRequest{Title: c.Title, Message: c.Message})
		if got != c.Text {
			t.Errorf("%s: text = %q, want %q", c.Name, got, c.Text)
		}
	}
}
