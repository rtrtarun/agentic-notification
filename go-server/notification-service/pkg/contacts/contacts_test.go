package contacts

import (
	"context"
	"errors"
	"testing"

	"github.com/agentpulse/notification-service/pkg/tenant"
)

func TestValidateAcceptsTaskifySamples(t *testing.T) {
	cases := []Contact{
		{Email: "asha@example.com", SlackUserID: "U0123ABCD", Phone: "+919876543210"},
		{SlackUserID: "W0123ABCD"},
		{Email: "first.last+tag@sub.example.co"},
		{},
	}
	for _, c := range cases {
		if err := c.Validate(); err != nil {
			t.Errorf("Validate(%+v) = %v", c, err)
		}
	}
}

func TestValidateNamesTheBadField(t *testing.T) {
	cases := []struct {
		c     Contact
		field string
	}{
		{Contact{Email: "Asha <asha@example.com>"}, "email"},
		{Contact{Email: "<asha@example.com>"}, "email"},
		{Contact{Email: "not-an-address"}, "email"},
		{Contact{Email: " asha@example.com"}, "email"},
		{Contact{Email: string(make([]byte, 0)) + "a@" + longLabel(260) + ".com"}, "email"},
		{Contact{SlackUserID: "u0123abcd"}, "slackUserId"},
		{Contact{SlackUserID: "C0123ABCD"}, "slackUserId"},
		{Contact{SlackUserID: "U" + longLabel(40)}, "slackUserId"},
		{Contact{Phone: "919876543210"}, "phone"},
		{Contact{Phone: "+0123456"}, "phone"},
		{Contact{Phone: "+1234567890123456"}, "phone"},
		{Contact{Phone: "+91 98765 43210"}, "phone"},
	}
	for _, tc := range cases {
		var ve *ValidationError
		err := tc.c.Validate()
		if !errors.As(err, &ve) || ve.Field != tc.field {
			t.Errorf("Validate(%+v) = %v, want a %s error", tc.c, err, tc.field)
		}
	}
}

func longLabel(n int) string {
	b := make([]byte, n)
	for i := range b {
		b[i] = 'A'
	}
	return string(b)
}

func TestServiceRefusesDefaultTenantAndBadIDs(t *testing.T) {
	s := NewService(NewMemoryStore())
	ctx := context.Background()
	c := Contact{Email: "a@example.com"}
	for _, tn := range []string{"default", "DEFAULT", "", "bad tenant"} {
		if err := s.Replace(ctx, tn, "u1", c); !errors.Is(err, tenant.ErrInvalid) {
			t.Errorf("Replace tenant %q = %v, want ErrInvalid", tn, err)
		}
	}
	if err := s.Replace(ctx, "t1", "a/b", c); !errors.Is(err, tenant.ErrInvalid) {
		t.Errorf("bad user id = %v", err)
	}
	if _, err := s.Get(ctx, "default", "u1"); !errors.Is(err, tenant.ErrInvalid) {
		t.Errorf("Get default = %v", err)
	}
	if err := s.Delete(ctx, "default", "u1"); !errors.Is(err, tenant.ErrInvalid) {
		t.Errorf("Delete default = %v", err)
	}
}

func TestBadFieldSavesNothing(t *testing.T) {
	s := NewService(NewMemoryStore())
	ctx := context.Background()
	if err := s.Replace(ctx, "t1", "u1", Contact{Email: "a@example.com", Phone: "nope"}); err == nil {
		t.Fatal("expected refusal")
	}
	if _, err := s.Get(ctx, "t1", "u1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("nothing may be half-saved, Get = %v", err)
	}
}

func TestStoreContractMemory(t *testing.T) { storeContract(t, NewMemoryStore()) }

func TestAddressPerChannel(t *testing.T) {
	s := NewService(NewMemoryStore())
	ctx := context.Background()
	if err := s.Replace(ctx, "t1", "u1", Contact{Email: "a@example.com", SlackUserID: "U0123ABCD", Phone: "+919876543210"}); err != nil {
		t.Fatal(err)
	}
	if err := s.Replace(ctx, "t1", "u2", Contact{SlackUserID: "U0123ABCD"}); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ tenant, user, channel, want string }{
		{"t1", "u1", "email", "a@example.com"},
		{"t1", "u1", "slack", "U0123ABCD"},
		{"t1", "u1", "sms", "+919876543210"},
		{"t1", "u1", "teams", ""},     // no address for this channel
		{"t1", "u2", "email", ""},     // field unset
		{"t1", "nobody", "email", ""}, // no contact
		{"t2", "u1", "email", ""},     // another tenant's person
	} {
		got, err := s.Address(ctx, c.tenant, c.user, c.channel)
		if err != nil || got != c.want {
			t.Errorf("Address(%s,%s,%s) = %q, %v; want %q", c.tenant, c.user, c.channel, got, err, c.want)
		}
	}
}

type failingStore struct{ Store }

func (failingStore) Get(context.Context, string, string) (Contact, error) {
	return Contact{}, errors.New("db down")
}

func TestAddressReportsStoreFailure(t *testing.T) {
	if got, err := NewService(failingStore{}).Address(context.Background(), "t1", "u1", "email"); err == nil || got != "" {
		t.Fatalf("Address = %q, %v; want an error and no address", got, err)
	}
}
