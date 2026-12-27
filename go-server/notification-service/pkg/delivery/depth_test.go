package delivery

import (
	"context"
	"maps"
	"testing"
	"time"
)

// depthContract holds the rules of Store.Depth. It needs an empty store of its own.
func depthContract(t *testing.T, s Store) {
	t.Helper()
	ctx := context.Background()
	check := func(want map[Status]int) {
		t.Helper()
		got, err := s.Depth(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if !maps.Equal(got, want) {
			t.Fatalf("depth = %v, want %v", got, want)
		}
	}
	check(map[Status]int{})

	tenant := job("depth-tenant", ChannelEmail)
	tenant.TenantID, tenant.RecipientID = "acme", "u1"
	sent, dead, leased := job("depth-sent", ChannelSlack), job("depth-dead", ChannelSlack), job("depth-leased", ChannelSlack)
	// Due first, so the claim below takes exactly this one.
	leased.NextAttemptAt = t0.Add(-time.Hour)
	for _, j := range []Job{tenant, sent, dead, leased} {
		if ok, err := s.Enqueue(ctx, j); err != nil || !ok {
			t.Fatalf("enqueue: %v %v", ok, err)
		}
	}
	if claimed, err := s.Claim(ctx, t0, time.Minute, 1); err != nil || len(claimed) != 1 || claimed[0].ID != leased.ID {
		t.Fatalf("claim = %+v, %v", claimed, err)
	}
	if err := s.Complete(ctx, sent.ID, t0); err != nil {
		t.Fatal(err)
	}
	if err := s.Fail(ctx, dead.ID, "gone", nil, t0); err != nil {
		t.Fatal(err)
	}
	// Every tenant counts, and a sent job does not.
	check(map[Status]int{StatusPending: 1, StatusSending: 1, StatusDead: 1})
}

func TestMemoryStoreDepth(t *testing.T) { depthContract(t, NewMemoryStore()) }
