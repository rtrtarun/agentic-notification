package orgs

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/agentpulse/notification-service/pkg/tenant"
)

func TestMemoryStoreContract(t *testing.T) { storeContract(t, NewMemoryStore()) }

type clock struct{ at time.Time }

func (c *clock) now() time.Time { return c.at }

func newService(t *testing.T, hosted bool) (*Service, *clock, *MemoryStore) {
	t.Helper()
	c := &clock{at: time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)}
	store := NewMemoryStore()
	return NewService(store, c.now, hosted), c, store
}

func TestCreateOrgNeedsHostedMode(t *testing.T) {
	s, _, store := newService(t, false)
	if _, _, err := s.CreateOrg(context.Background(), "Acme"); !errors.Is(err, ErrHostedModeOff) {
		t.Fatalf("err = %v, want ErrHostedModeOff", err)
	}
	if list, _ := store.ListOrgs(context.Background()); len(list) != 0 {
		t.Fatalf("an organisation was saved with hosted mode off: %+v", list)
	}
}

func TestCreateOrgMakesAConsoleTenantThatIsNeverAnExternalID(t *testing.T) {
	s, _, _ := newService(t, true)
	ctx := context.Background()
	seen := map[string]bool{}
	for i := 0; i < 50; i++ {
		org, console, err := s.CreateOrg(ctx, "  Acme  ")
		if err != nil {
			t.Fatal(err)
		}
		if org.Name != "Acme" || org.Status != StatusActive || !strings.HasPrefix(org.ID, "org_") {
			t.Fatalf("org = %+v", org)
		}
		if console.OrgID != org.ID || console.Kind != KindConsole || console.ExternalID != ConsoleExternalID {
			t.Fatalf("console = %+v", console)
		}
		if !IsHostedTenant(console.ID) || len(console.ID) != 1+idChars {
			t.Fatalf("console id %q has the wrong form", console.ID)
		}
		// A hosted id can never be an id that an app sends, and is never the console workspace.
		if tenant.ValidateID(console.ID) == nil || strings.EqualFold(console.ID, "default") {
			t.Fatalf("console id %q is a valid external id", console.ID)
		}
		if seen[console.ID] || seen[org.ID] {
			t.Fatalf("id repeated: %s %s", org.ID, console.ID)
		}
		seen[console.ID], seen[org.ID] = true, true
	}
	if IsHostedTenant("default") || IsHostedTenant("tenant_dev") {
		t.Fatal("IsHostedTenant is true for a self-hosted tenant")
	}
}

func TestNamesAreValidated(t *testing.T) {
	s, _, _ := newService(t, true)
	ctx := context.Background()
	for _, name := range []string{"", "   ", strings.Repeat("x", maxName+1), "a\x00b", "a\nb"} {
		if _, _, err := s.CreateOrg(ctx, name); !errors.Is(err, ErrInvalid) {
			t.Errorf("CreateOrg(%q) = %v, want ErrInvalid", name, err)
		}
	}
	org, _, err := s.CreateOrg(ctx, "Acme")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.CreateKey(ctx, org.ID, "", "op"); !errors.Is(err, ErrInvalid) {
		t.Errorf("CreateKey with no name = %v", err)
	}
	if _, err := s.UpdateOrg(ctx, org.ID, Changes{Status: text("deleted")}); !errors.Is(err, ErrInvalid) {
		t.Errorf("UpdateOrg with a bad status = %v", err)
	}
	if _, err := s.UpdateOrg(ctx, org.ID, Changes{Name: text("")}); !errors.Is(err, ErrInvalid) {
		t.Errorf("UpdateOrg with an empty name = %v", err)
	}
}

func TestKeysAreShownOnceAndStoredAsAHash(t *testing.T) {
	s, _, store := newService(t, true)
	ctx := context.Background()
	org, console, _ := s.CreateOrg(ctx, "Acme")
	key, secret, err := s.CreateKey(ctx, org.ID, "ci", "op")
	if err != nil {
		t.Fatal(err)
	}
	if !LooksLikeKey(secret) || !strings.HasPrefix(secret, key.Prefix+"_") {
		t.Fatalf("key %q does not start with its prefix %q", secret, key.Prefix)
	}
	if key.TenantID != console.ID || key.OrgID != org.ID || key.CreatedBy != "op" {
		t.Fatalf("key = %+v", key)
	}
	stored, err := store.KeyByHash(ctx, HashKey(secret))
	if err != nil || stored.ID != key.ID {
		t.Fatalf("stored = %+v, %v", stored, err)
	}
	for hash := range store.hashes {
		if strings.Contains(hash, secret) || hash == secret {
			t.Fatal("the store holds the key")
		}
	}
	if _, _, err := s.CreateKey(ctx, "org_unknown", "ci", "op"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("key for an unknown organisation: %v", err)
	}
}

func TestAuthenticate(t *testing.T) {
	s, c, store := newService(t, true)
	ctx := context.Background()
	a, ta, _ := s.CreateOrg(ctx, "A")
	b, tb, _ := s.CreateOrg(ctx, "B")
	keyA, secretA, _ := s.CreateKey(ctx, a.ID, "ci", "op")
	_, secretB, _ := s.CreateKey(ctx, b.ID, "ci", "op")

	p, err := s.Authenticate(ctx, secretA)
	if err != nil || p.OrgID != a.ID || p.TenantID != ta.ID || p.KeyID != keyA.ID {
		t.Fatalf("A = %+v, %v", p, err)
	}
	if p, err := s.Authenticate(ctx, secretB); err != nil || p.TenantID != tb.ID {
		t.Fatalf("B = %+v, %v", p, err)
	}

	for _, bad := range []string{"", "ak_", "ak_short_x", "local-dev-key", secretA + "x", strings.Replace(secretA, "ak_", "AK_", 1)} {
		if _, err := s.Authenticate(ctx, bad); !errors.Is(err, ErrBadKey) {
			t.Errorf("Authenticate(%q) = %v, want ErrBadKey", bad, err)
		}
	}

	// A revoked key fails at once.
	if err := s.RevokeKey(ctx, a.ID, keyA.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Authenticate(ctx, secretA); !errors.Is(err, ErrBadKey) {
		t.Fatalf("revoked key = %v", err)
	}
	// B cannot revoke a key of A, and a suspended organisation's keys fail.
	if err := s.RevokeKey(ctx, b.ID, keyA.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("revoke across organisations = %v", err)
	}
	if _, err := s.UpdateOrg(ctx, b.ID, Changes{Status: text(StatusSuspended)}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Authenticate(ctx, secretB); !errors.Is(err, ErrBadKey) {
		t.Fatalf("key of a suspended organisation = %v", err)
	}
	if _, err := s.UpdateOrg(ctx, b.ID, Changes{Status: text(StatusActive)}); err != nil {
		t.Fatal(err)
	}

	// last_used_at is written at most once a minute.
	keys, _ := store.ListKeys(ctx, b.ID)
	first := keys[0].LastUsedAt
	if first == nil {
		t.Fatal("last used was not written")
	}
	c.at = c.at.Add(30 * time.Second)
	_, _ = s.Authenticate(ctx, secretB)
	keys, _ = store.ListKeys(ctx, b.ID)
	if !keys[0].LastUsedAt.Equal(*first) {
		t.Fatal("last used was written again within a minute")
	}
	c.at = c.at.Add(TouchInterval)
	_, _ = s.Authenticate(ctx, secretB)
	keys, _ = store.ListKeys(ctx, b.ID)
	if !keys[0].LastUsedAt.Equal(c.at) {
		t.Fatalf("last used = %v, want %v", keys[0].LastUsedAt, c.at)
	}
}

func TestRandomFailureIsAnError(t *testing.T) {
	s, _, _ := newService(t, true)
	s.WithRandom(bytes.NewReader(nil))
	if _, _, err := s.CreateOrg(context.Background(), "A"); err == nil {
		t.Fatal("no error when random bytes fail")
	}
}
