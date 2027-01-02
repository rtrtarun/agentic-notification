package attention

import (
	"testing"
	"time"
)

var sched0 = time.Date(2027, 1, 4, 9, 0, 0, 0, time.UTC)

func ids(list []ScheduleEntry) []string {
	out := []string{}
	for _, e := range list {
		out = append(out, e.UserID)
	}
	return out
}

// scheduleStoreContract holds every rule a ScheduleStore keeps. The memory store and the
// PostgreSQL store both run it.
func scheduleStoreContract(t *testing.T, s ScheduleStore) {
	t.Helper()
	lease := 5 * time.Minute

	if _, ok, err := s.Get(ctx, "ann"); err != nil || ok {
		t.Fatalf("an unknown person has no row: %v %v", ok, err)
	}
	if err := s.Put(ctx, "ann", sched0); err != nil {
		t.Fatal(err)
	}
	if err := s.Put(ctx, "bob", sched0.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := s.Put(ctx, "cy", sched0.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	if e, ok, _ := s.Get(ctx, "ann"); !ok || !e.NextDueAt.Equal(sched0) {
		t.Fatalf("get = %+v %v", e, ok)
	}

	// Only due rows are claimed, oldest due time first, and at most limit of them.
	got, err := s.Claim(ctx, sched0, lease, 1)
	if err != nil || len(got) != 1 || got[0].UserID != "cy" {
		t.Fatalf("first claim = %v %v", ids(got), err)
	}
	got, _ = s.Claim(ctx, sched0, lease, 10)
	if len(got) != 1 || got[0].UserID != "ann" {
		t.Fatalf("a leased row is not claimed again; bob is not due: %v", ids(got))
	}
	if got, _ := s.Claim(ctx, sched0, lease, 10); len(got) != 0 {
		t.Fatalf("nothing is left to claim: %v", ids(got))
	}
	// A lease that has ended lets another caller take the row.
	if got, _ := s.Claim(ctx, sched0.Add(lease), lease, 10); len(got) != 2 {
		t.Fatalf("after the lease, ann and cy are claimable: %v", ids(got))
	}

	// Complete ends the lease, moves the due time and keeps the time of the digest.
	if err := s.Complete(ctx, "ann", sched0.Add(24*time.Hour), sched0); err != nil {
		t.Fatal(err)
	}
	e, _, _ := s.Get(ctx, "ann")
	if !e.NextDueAt.Equal(sched0.Add(24*time.Hour)) || !e.LastDigestAt.Equal(sched0) || e.Attempts != 0 {
		t.Fatalf("after complete = %+v", e)
	}
	if got, _ := s.Claim(ctx, sched0.Add(time.Hour), lease, 10); len(got) != 2 || got[0].UserID != "cy" || got[1].UserID != "bob" {
		t.Fatalf("ann is not due until tomorrow; cy and bob are: %v", ids(got))
	}
	if err := s.Complete(ctx, "ann", sched0.Add(48*time.Hour), time.Time{}); err != nil {
		t.Fatal(err)
	}
	if e, _, _ := s.Get(ctx, "ann"); !e.LastDigestAt.Equal(sched0) {
		t.Fatalf("a zero digest time keeps the last one: %+v", e)
	}

	// Retry counts the failure, and a new Put resets the count and keeps the last digest time.
	if err := s.Retry(ctx, "cy", sched0.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if e, _, _ := s.Get(ctx, "cy"); e.Attempts != 1 || !e.NextDueAt.Equal(sched0.Add(time.Minute)) {
		t.Fatalf("after retry = %+v", e)
	}
	if err := s.Put(ctx, "ann", sched0.Add(72*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if e, _, _ := s.Get(ctx, "ann"); !e.LastDigestAt.Equal(sched0) || !e.NextDueAt.Equal(sched0.Add(72*time.Hour)) {
		t.Fatalf("put keeps the last digest: %+v", e)
	}

	// Delete removes the row, also a leased one, and is safe to repeat.
	if err := s.Delete(ctx, "cy"); err != nil {
		t.Fatal(err)
	}
	if err := s.Delete(ctx, "cy"); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := s.Get(ctx, "cy"); ok {
		t.Fatal("cy must be gone")
	}
	// Complete and Retry for a missing row change nothing and do not fail.
	if err := s.Complete(ctx, "cy", sched0, sched0); err != nil {
		t.Fatal(err)
	}
	if err := s.Retry(ctx, "cy", sched0); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := s.Get(ctx, "cy"); ok {
		t.Fatal("complete and retry must not create a row")
	}
}

func TestMemoryScheduleStoreContract(t *testing.T) {
	scheduleStoreContract(t, NewMemoryScheduleStore())
}
