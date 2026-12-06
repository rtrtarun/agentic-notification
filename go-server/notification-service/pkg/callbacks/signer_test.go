package callbacks

import (
	"errors"
	"strings"
	"testing"
)

// The test vector below is in the README, so an app developer can check their own code.
const (
	vectorSecret    = "0123456789abcdef0123456789abcdef"
	vectorTimestamp = int64(1790000000)
	vectorBody      = `{"callbackId":"cb-0123456789abcdef0123456789abcdef","tenantId":"acme"}`
	vectorSignature = "sha256=26b1234125cf0eb20d65c6555a5dd1fa3056d4f9b966c3b011c1abb53a973736"
)

func TestSignerMatchesTheDocumentedVector(t *testing.T) {
	s, err := NewSigner(vectorSecret)
	if err != nil {
		t.Fatal(err)
	}
	if got := s.Sign(vectorTimestamp, []byte(vectorBody)); got != vectorSignature {
		t.Fatalf("Sign = %s, want %s", got, vectorSignature)
	}
	if !s.Verify(vectorTimestamp, []byte(vectorBody), vectorSignature) {
		t.Fatal("the vector must verify")
	}
}

func TestSignerVerifyRejectsTampering(t *testing.T) {
	s, _ := NewSigner(vectorSecret)
	sig := s.Sign(vectorTimestamp, []byte(vectorBody))
	other, _ := NewSigner(strings.Repeat("x", MinSecretLen))
	for name, ok := range map[string]bool{
		"body":      s.Verify(vectorTimestamp, []byte(vectorBody+" "), sig),
		"timestamp": s.Verify(vectorTimestamp+1, []byte(vectorBody), sig),
		"secret":    other.Verify(vectorTimestamp, []byte(vectorBody), sig),
		"prefix":    s.Verify(vectorTimestamp, []byte(vectorBody), strings.TrimPrefix(sig, "sha256=")),
		"empty":     s.Verify(vectorTimestamp, []byte(vectorBody), ""),
	} {
		if ok {
			t.Errorf("a changed %s must not verify", name)
		}
	}
}

func TestNewSignerRefusesAShortSecretWithoutRepeatingIt(t *testing.T) {
	short := "short-secret-value"
	_, err := NewSigner(short)
	if !errors.Is(err, ErrSecretTooShort) {
		t.Fatalf("NewSigner = %v", err)
	}
	if strings.Contains(err.Error(), short) {
		t.Fatal("the error must not repeat the secret")
	}
	if _, err := NewSigner(strings.Repeat("a", MinSecretLen)); err != nil {
		t.Fatalf("exactly %d bytes must be accepted: %v", MinSecretLen, err)
	}
}
