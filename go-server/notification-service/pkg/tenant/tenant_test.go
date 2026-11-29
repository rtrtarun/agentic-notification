package tenant

import (
	"errors"
	"strings"
	"testing"
)

func TestValidateID(t *testing.T) {
	good := []string{"a", "tenant_dev", "Acme-1", "a.b_c-d", "0abc", strings.Repeat("a", 64)}
	for _, id := range good {
		if err := ValidateID(id); err != nil {
			t.Errorf("ValidateID(%q) = %v, want nil", id, err)
		}
	}
	bad := []string{"", " a", "a ", "-a", ".a", "_a", "a/b", "a b", "é", "a\x00b", "a\n", strings.Repeat("a", 65)}
	for _, id := range bad {
		err := ValidateID(id)
		if !errors.Is(err, ErrInvalid) {
			t.Errorf("ValidateID(%q) = %v, want ErrInvalid", id, err)
		}
	}
}

func TestValidateExternalRefusesDefaultInAnyCase(t *testing.T) {
	for _, id := range []string{"default", "Default", "DEFAULT", "dEfAuLt"} {
		if err := ValidateExternal(id); !errors.Is(err, ErrInvalid) {
			t.Errorf("ValidateExternal(%q) = %v, want refusal", id, err)
		}
	}
	if err := ValidateExternal("default2"); err != nil {
		t.Errorf("default2 is a normal id: %v", err)
	}
	if err := ValidateID(Default); err != nil {
		t.Errorf("ValidateID must accept the workspace id itself: %v", err)
	}
}

func TestTenantIDsAreCaseSensitiveAndNeverRewritten(t *testing.T) {
	if EventID("Acme", "k") == EventID("acme", "k") {
		t.Fatal("tenant ids differing in case must stay different tenants")
	}
}

func TestValidateUserID(t *testing.T) {
	for _, id := range []string{"u1", "3f2a-uuid", "a@b.com", "org:u_1", strings.Repeat("x", 128)} {
		if err := ValidateUserID(id); err != nil {
			t.Errorf("ValidateUserID(%q) = %v", id, err)
		}
	}
	for _, id := range []string{"", "a/b", "a b", "-x", "a\x00", "../x", strings.Repeat("x", 129)} {
		if err := ValidateUserID(id); !errors.Is(err, ErrInvalid) {
			t.Errorf("ValidateUserID(%q) = %v, want ErrInvalid", id, err)
		}
	}
}

func TestValidateIdempotencyKey(t *testing.T) {
	for _, k := range []string{"k", "task-1:created:2026-11-23T10:00:00Z", " spaces are printable ", strings.Repeat("k", 320)} {
		if err := ValidateIdempotencyKey(k); err != nil {
			t.Errorf("ValidateIdempotencyKey(%q) = %v", k, err)
		}
	}
	for _, k := range []string{"", strings.Repeat("k", 321), "a\x00b", "tab\t", "new\nline", "é", "\x7f"} {
		if err := ValidateIdempotencyKey(k); !errors.Is(err, ErrInvalid) {
			t.Errorf("ValidateIdempotencyKey(%q) = %v, want ErrInvalid", k, err)
		}
	}
}

func TestEventIDShapeAndStability(t *testing.T) {
	id := EventID("tenant_dev", "key-1")
	if !strings.HasPrefix(id, "n-") || len(id) != 2+32 {
		t.Fatalf("unexpected id %q", id)
	}
	if id != EventID("tenant_dev", "key-1") {
		t.Fatal("id must be stable for the same pair")
	}
	if id == EventID("tenant_dev", "key-2") || id == EventID("tenant_2", "key-1") {
		t.Fatal("different pairs must give different ids")
	}
}

// ("a", "b\x00c") and ("a\x00b", "c") hash the same bytes; the validators exist so that
// such a pair can never both be accepted.
func TestSplitCollisionIsImpossibleThroughValidation(t *testing.T) {
	if EventID("a", "b\x00c") != EventID("a\x00b", "c") {
		t.Skip("hash inputs differ; nothing to guard")
	}
	if ValidateID("a\x00b") == nil || ValidateIdempotencyKey("b\x00c") == nil {
		t.Fatal("a NUL byte must be refused in both the tenant id and the key")
	}
}
