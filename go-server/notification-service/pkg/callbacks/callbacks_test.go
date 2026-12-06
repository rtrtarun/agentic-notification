package callbacks

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/agentpulse/notification-service/pkg/tenant"
)

func TestMemoryStoreContract(t *testing.T) { storeContract(t, NewMemoryStore()) }

func TestMemoryStoreHonoursCancelledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	m := NewMemoryStore()
	if m.Put(ctx, "t", "u") == nil || m.Delete(ctx, "t") == nil {
		t.Fatal("a cancelled context must fail Put and Delete")
	}
	if _, err := m.Get(ctx, "t"); err == nil {
		t.Fatal("a cancelled context must fail Get")
	}
}

func TestPolicyValidate(t *testing.T) {
	prod := Policy{AllowedHosts: []string{"taskify.example.com", "*.apps.example.org"}}
	dev := Policy{AllowedHosts: []string{"127.0.0.1"}, AllowInsecure: true}
	cases := []struct {
		name   string
		policy Policy
		url    string
		field  string // "" means valid
		want   string // part of the message
	}{
		{"exact host", prod, "https://taskify.example.com/api/v1/webhooks/agentpulse", "", ""},
		{"upper-case host", prod, "https://TASKIFY.example.com/x", "", ""},
		{"wildcard host", prod, "https://a.apps.example.org/x", "", ""},
		{"wildcard does not match the bare suffix", prod, "https://apps.example.org/x", "url", "not allowed"},
		{"wildcard does not match a lookalike", prod, "https://evilapps.example.org/x", "url", "not allowed"},
		{"empty", prod, "", "url", "required"},
		{"empty allow-list refuses everything", Policy{}, "https://taskify.example.com/x", "url", "not allowed"},
		{"http refused", prod, "http://taskify.example.com/x", "url", "https"},
		{"http refused in dev for other schemes", dev, "ftp://127.0.0.1/x", "url", "https"},
		{"http allowed in dev", dev, "http://127.0.0.1:8080/x", "", ""},
		{"dev still needs the allow-list", Policy{AllowInsecure: true}, "http://127.0.0.1/x", "url", "not allowed"},
		{"user info", prod, "https://u:p@taskify.example.com/x", "url", "user info"},
		{"fragment", prod, "https://taskify.example.com/x#frag", "url", "fragment"},
		{"empty fragment", prod, "https://taskify.example.com/x#", "url", "fragment"},
		{"relative", prod, "/x", "url", "absolute"},
		{"no host", prod, "https:///x", "url", "absolute"},
		{"unparseable", prod, "https://taskify.example.com/%zz", "url", "absolute"},
		{"too long", prod, "https://taskify.example.com/" + strings.Repeat("a", MaxURLLen), "url", "at most"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := c.policy.Validate(c.url)
			if c.field == "" {
				if err != nil {
					t.Fatalf("Validate = %v", err)
				}
				return
			}
			var ve *ValidationError
			if !errors.As(err, &ve) || ve.Field != c.field || !strings.Contains(ve.Message, c.want) {
				t.Fatalf("Validate = %v, want %s containing %q", err, c.field, c.want)
			}
			if strings.Contains(err.Error(), "taskify.example.com/") && c.name != "too long" {
				t.Fatalf("the error repeats the url: %v", err)
			}
		})
	}
}

func TestServiceSetGetDelete(t *testing.T) {
	ctx := context.Background()
	svc := NewService(NewMemoryStore(), Policy{AllowedHosts: []string{"taskify.example.com"}})
	if _, err := svc.Get(ctx, "acme"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Get = %v", err)
	}
	cb, err := svc.Set(ctx, "acme", "https://taskify.example.com/hook")
	if err != nil || cb.URL != "https://taskify.example.com/hook" || cb.UpdatedAt.IsZero() {
		t.Fatalf("Set = %+v, %v", cb, err)
	}
	again, _ := svc.Set(ctx, "acme", "https://taskify.example.com/hook")
	if !again.UpdatedAt.Equal(cb.UpdatedAt) {
		t.Fatal("an identical Set must not change updatedAt")
	}
	if err := svc.Delete(ctx, "acme"); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Get(ctx, "acme"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Get after delete = %v", err)
	}
}

func TestServiceRefusesDefaultAndBadTenants(t *testing.T) {
	ctx := context.Background()
	svc := NewService(NewMemoryStore(), Policy{AllowedHosts: []string{"taskify.example.com"}})
	for _, id := range []string{"default", "Default", "DEFAULT", "dEfAuLt", "", "bad/id", " acme"} {
		if _, err := svc.Set(ctx, id, "https://taskify.example.com/h"); !errors.Is(err, tenant.ErrInvalid) {
			t.Errorf("Set(%q) = %v", id, err)
		}
		if _, err := svc.Get(ctx, id); !errors.Is(err, tenant.ErrInvalid) {
			t.Errorf("Get(%q) = %v", id, err)
		}
		if err := svc.Delete(ctx, id); !errors.Is(err, tenant.ErrInvalid) {
			t.Errorf("Delete(%q) = %v", id, err)
		}
	}
}

func TestServiceSetRefusesBadURLWithoutStoring(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryStore()
	svc := NewService(store, Policy{AllowedHosts: []string{"taskify.example.com"}})
	if _, err := svc.Set(ctx, "acme", "https://evil.example/h"); err == nil {
		t.Fatal("a host off the allow-list must be refused")
	}
	if _, err := store.Get(ctx, "acme"); !errors.Is(err, ErrNotFound) {
		t.Fatal("a refused url must not be stored")
	}
}

type failingStore struct{ *MemoryStore }

func (*failingStore) Put(context.Context, string, string) error { return errors.New("db down") }

func TestServiceWrapsStoreErrors(t *testing.T) {
	svc := NewService(&failingStore{NewMemoryStore()}, Policy{AllowedHosts: []string{"taskify.example.com"}})
	_, err := svc.Set(context.Background(), "acme", "https://taskify.example.com/h")
	if err == nil || !strings.Contains(err.Error(), "store callback") {
		t.Fatalf("Set = %v", err)
	}
}

func TestHost(t *testing.T) {
	if got := Host("https://Taskify.Example.com:8443/secret/path?x=1"); got != "taskify.example.com" {
		t.Fatalf("Host = %q", got)
	}
	if Host("%zz") != "" {
		t.Fatal("an unparseable url has no host")
	}
}
