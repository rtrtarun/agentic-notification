package auth

import (
	"encoding/json"
	"os"
	"testing"
)

// The Java service reads the same fixture, so a sign-in that starts on one service can finish on the
// other behind one address (milestone 47c).
func TestTheTransactionCookieMatchesTheSharedFixture(t *testing.T) {
	raw, err := os.ReadFile("../../../../docs/contract/providers/oidc-transaction.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixture struct {
		Secret      string `json:"secret"`
		Transaction struct {
			State    string `json:"state"`
			Nonce    string `json:"nonce"`
			Verifier string `json:"verifier"`
			Expires  int64  `json:"expires"`
		} `json:"transaction"`
		Sealed string `json:"sealed"`
	}
	if err := json.Unmarshal(raw, &fixture); err != nil {
		t.Fatal(err)
	}
	tx := Transaction{State: fixture.Transaction.State, Nonce: fixture.Transaction.Nonce,
		Verifier: fixture.Transaction.Verifier, Expires: fixture.Transaction.Expires}

	if got := SealTransaction([]byte(fixture.Secret), tx); got != fixture.Sealed {
		t.Fatalf("sealed = %s, want %s", got, fixture.Sealed)
	}
	got, err := OpenTransaction([]byte(fixture.Secret), fixture.Sealed)
	if err != nil || got != tx {
		t.Fatalf("opened = %+v, %v", got, err)
	}
}
