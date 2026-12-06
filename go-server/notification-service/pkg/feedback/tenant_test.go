package feedback

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/agentpulse/notification-service/pkg/event"
	"github.com/agentpulse/notification-service/pkg/tenant"
)

var tenantNow = time.Date(2026, 4, 1, 9, 0, 0, 0, time.UTC)

type tenantFixture struct {
	svc    *TenantService
	store  *MemoryStore
	events *event.InMemoryRepository
}

func newTenantFixture(t *testing.T) tenantFixture {
	t.Helper()
	store, events := NewMemoryStore(), event.NewInMemoryRepository()
	f := tenantFixture{svc: NewTenantService(store, events).WithClock(func() time.Time { return tenantNow }), store: store, events: events}
	save := func(id, tenantID, userID string, taskID any, at time.Time) {
		t.Helper()
		err := events.Save(context.Background(), event.Event{
			ID: id, Source: "taskify", EventType: "task.assigned", Repository: "board", AttentionClass: event.AttentionStandard,
			TenantID: tenantID, RecipientID: userID, CreatedAt: at, Payload: map[string]any{"taskId": taskID},
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	save("n-old", "acme", "u1", "T-1", tenantNow.Add(-2*time.Hour))
	save("n-new", "acme", "u1", "T-1", tenantNow.Add(-time.Hour))
	save("n-theirs", "globex", "u9", "T-1", tenantNow.Add(-time.Minute))
	return f
}

func (f tenantFixture) rows(t *testing.T, tenantID string) []EventFeedback {
	t.Helper()
	got, err := f.store.ListTenant(context.Background(), tenantID, Filter{})
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func TestTenantRecordByNotificationID(t *testing.T) {
	f := newTenantFixture(t)
	err := f.svc.Record(context.Background(), TenantInput{TenantID: "acme", UserID: "u1", NotificationID: "n-old", Signal: SignalOpened, Reason: "  seen  "})
	if err != nil {
		t.Fatal(err)
	}
	rows := f.rows(t, "acme")
	if len(rows) != 1 {
		t.Fatalf("rows = %+v", rows)
	}
	got := rows[0]
	if got.EventID != "n-old" || got.UserID != "u1" || got.Action != SignalOpened || got.Source != "taskify" || got.EventType != "task.assigned" ||
		got.Repository != "board" || got.Reason != "seen" || !got.CreatedAt.Equal(tenantNow) || len(got.ID) != 24 {
		t.Fatalf("row = %+v", got)
	}
}

func TestTenantRecordNotificationWinsOverTaskAndStoresTaskID(t *testing.T) {
	f := newTenantFixture(t)
	err := f.svc.Record(context.Background(), TenantInput{TenantID: "acme", UserID: "u1", NotificationID: "n-old", TaskID: "T-1", Signal: SignalActed})
	if err != nil {
		t.Fatal(err)
	}
	if got := f.rows(t, "acme")[0]; got.EventID != "n-old" || got.TaskID != "T-1" {
		t.Fatalf("row = %+v", got)
	}
}

func TestTenantRecordByTaskPicksLatestAndUnattributedIsKept(t *testing.T) {
	f := newTenantFixture(t)
	ctx := context.Background()
	if err := f.svc.Record(ctx, TenantInput{TenantID: "acme", UserID: "u1", TaskID: "T-1", Signal: SignalSnoozed, SnoozeDuration: "2h"}); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.Record(ctx, TenantInput{TenantID: "acme", UserID: "u1", TaskID: "T-none", Signal: SignalDismissed}); err != nil {
		t.Fatal(err)
	}
	rows := f.rows(t, "acme")
	unattributed, attributed := rows[0], rows[1]
	if attributed.EventID != "n-new" || attributed.SnoozeDuration != "2h" || attributed.TaskID != "T-1" {
		t.Fatalf("attributed = %+v", attributed)
	}
	if unattributed.EventID != "" || unattributed.TaskID != "T-none" || unattributed.Source != "" {
		t.Fatalf("unattributed = %+v", unattributed)
	}
}

func TestTenantRecordEmptyNotificationIDMeansMissing(t *testing.T) {
	f := newTenantFixture(t)
	if err := f.svc.Record(context.Background(), TenantInput{TenantID: "acme", UserID: "u1", NotificationID: "", Signal: SignalOpened}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("no ids = %v, want ErrInvalid", err)
	}
	if err := f.svc.Record(context.Background(), TenantInput{TenantID: "acme", UserID: "u1", NotificationID: "", TaskID: "T-1", Signal: SignalOpened}); err != nil {
		t.Fatalf("task only = %v", err)
	}
}

// One answer for unknown, another tenant's and another person's notification.
func TestTenantRecordNotFoundIsTheSameForEveryCase(t *testing.T) {
	f := newTenantFixture(t)
	for name, in := range map[string]TenantInput{
		"unknown":        {TenantID: "acme", UserID: "u1", NotificationID: "n-missing", Signal: SignalOpened},
		"other tenant":   {TenantID: "acme", UserID: "u1", NotificationID: "n-theirs", Signal: SignalOpened},
		"other user":     {TenantID: "acme", UserID: "u2", NotificationID: "n-new", Signal: SignalOpened},
		"wrong tenant":   {TenantID: "globex", UserID: "u1", NotificationID: "n-new", Signal: SignalOpened},
		"with a task id": {TenantID: "acme", UserID: "u2", NotificationID: "n-new", TaskID: "T-1", Signal: SignalOpened},
	} {
		if err := f.svc.Record(context.Background(), in); !errors.Is(err, ErrNotificationNotFound) {
			t.Errorf("%s: err = %v, want ErrNotificationNotFound", name, err)
		}
	}
	for _, id := range []string{"acme", "globex"} {
		if rows := f.rows(t, id); len(rows) != 0 {
			t.Errorf("%s stored %d rows for a refused request", id, len(rows))
		}
	}
}

func TestTenantRecordAttributionNeverCrossesUsersOrTenants(t *testing.T) {
	f := newTenantFixture(t)
	// globex/u9 owns the newest T-1 notification; acme/u1's task feedback must not pick it.
	if err := f.svc.Record(context.Background(), TenantInput{TenantID: "acme", UserID: "u1", TaskID: "T-1", Signal: SignalOpened}); err != nil {
		t.Fatal(err)
	}
	if got := f.rows(t, "acme")[0]; got.EventID != "n-new" {
		t.Fatalf("attributed to %q", got.EventID)
	}
	if err := f.svc.Record(context.Background(), TenantInput{TenantID: "acme", UserID: "u2", TaskID: "T-1", Signal: SignalOpened}); err != nil {
		t.Fatal(err)
	}
	if got := f.rows(t, "acme")[0]; got.EventID != "" {
		t.Fatalf("u2 was attributed to %q", got.EventID)
	}
}

func TestTenantRecordRefusals(t *testing.T) {
	long := func(n int) string { return strings.Repeat("a", n) }
	base := TenantInput{TenantID: "acme", UserID: "u1", TaskID: "T-1", Signal: SignalOpened}
	with := func(edit func(*TenantInput)) TenantInput { in := base; edit(&in); return in }
	cases := map[string]struct {
		in      TenantInput
		invalid error
		field   string
	}{
		"empty tenant":            {with(func(i *TenantInput) { i.TenantID = "" }), tenant.ErrInvalid, "tenantId"},
		"default tenant":          {with(func(i *TenantInput) { i.TenantID = "default" }), tenant.ErrInvalid, "tenantId"},
		"default in any case":     {with(func(i *TenantInput) { i.TenantID = "DeFaUlT" }), tenant.ErrInvalid, "tenantId"},
		"bad user":                {with(func(i *TenantInput) { i.UserID = "a b" }), tenant.ErrInvalid, "userId"},
		"no ids":                  {with(func(i *TenantInput) { i.TaskID = "" }), ErrInvalid, "notificationId or taskId"},
		"task too long":           {with(func(i *TenantInput) { i.TaskID = long(MaxTaskIDLength + 1) }), ErrInvalid, "taskId"},
		"task with control":       {with(func(i *TenantInput) { i.TaskID = "T\n1" }), ErrInvalid, "taskId"},
		"unknown signal":          {with(func(i *TenantInput) { i.Signal = "liked" }), ErrInvalid, "signal"},
		"empty signal":            {with(func(i *TenantInput) { i.Signal = "" }), ErrInvalid, "signal"},
		"snoozed without time":    {with(func(i *TenantInput) { i.Signal = SignalSnoozed }), ErrInvalid, "snoozeDuration"},
		"duration on other":       {with(func(i *TenantInput) { i.SnoozeDuration = "2h" }), ErrInvalid, "snoozeDuration"},
		"duration zero":           {with(func(i *TenantInput) { i.Signal, i.SnoozeDuration = SignalSnoozed, "0h" }), ErrInvalid, "snoozeDuration"},
		"duration bad unit":       {with(func(i *TenantInput) { i.Signal, i.SnoozeDuration = SignalSnoozed, "2w" }), ErrInvalid, "snoozeDuration"},
		"duration five digits":    {with(func(i *TenantInput) { i.Signal, i.SnoozeDuration = SignalSnoozed, "10000m" }), ErrInvalid, "snoozeDuration"},
		"duration with space":     {with(func(i *TenantInput) { i.Signal, i.SnoozeDuration = SignalSnoozed, "2 h" }), ErrInvalid, "snoozeDuration"},
		"reason too long":         {with(func(i *TenantInput) { i.Reason = long(MaxReasonLength + 1) }), ErrInvalid, "reason"},
		"idempotency key invalid": {with(func(i *TenantInput) { i.IdempotencyKey = "bad\nkey" }), tenant.ErrInvalid, "idempotencyKey"},
		"idempotency key long":    {with(func(i *TenantInput) { i.IdempotencyKey = long(321) }), tenant.ErrInvalid, "idempotencyKey"},
	}
	for name, c := range cases {
		f := newTenantFixture(t)
		err := f.svc.Record(context.Background(), c.in)
		if !errors.Is(err, c.invalid) || !strings.Contains(err.Error(), c.field) {
			t.Errorf("%s: err = %v, want %v naming %s", name, err, c.invalid, c.field)
		}
		if rows := f.rows(t, "acme"); len(rows) != 0 {
			t.Errorf("%s: a refused request was stored", name)
		}
	}
	// Edges that are accepted.
	for name, in := range map[string]TenantInput{
		"reason at the limit": with(func(i *TenantInput) { i.Reason = long(MaxReasonLength) }),
		"task at the limit":   with(func(i *TenantInput) { i.TaskID = long(MaxTaskIDLength) }),
		"snooze 30m":          with(func(i *TenantInput) { i.Signal, i.SnoozeDuration = SignalSnoozed, "30m" }),
		"snooze 9999d":        with(func(i *TenantInput) { i.Signal, i.SnoozeDuration = SignalSnoozed, "9999d" }),
		"task with space":     with(func(i *TenantInput) { i.TaskID = "my task" }),
	} {
		if err := newTenantFixture(t).svc.Record(context.Background(), in); err != nil {
			t.Errorf("%s refused: %v", name, err)
		}
	}
}

func TestTenantRecordValidationNeverRepeatsTheValue(t *testing.T) {
	err := newTenantFixture(t).svc.Record(context.Background(), TenantInput{TenantID: "acme", UserID: "u1", TaskID: "T-1", Signal: "secret-signal-value"})
	if err == nil || strings.Contains(err.Error(), "secret-signal-value") {
		t.Fatalf("err = %v", err)
	}
}

func TestTenantRecordAllSignalsAreStored(t *testing.T) {
	f := newTenantFixture(t)
	for _, sig := range []string{SignalOpened, SignalActed, SignalDismissed, SignalMuted} {
		if err := f.svc.Record(context.Background(), TenantInput{TenantID: "acme", UserID: "u1", NotificationID: "n-new", Signal: sig}); err != nil {
			t.Fatalf("%s: %v", sig, err)
		}
	}
	if err := f.svc.Record(context.Background(), TenantInput{TenantID: "acme", UserID: "u1", NotificationID: "n-new", Signal: SignalSnoozed, SnoozeDuration: "1d"}); err != nil {
		t.Fatal(err)
	}
	if n := len(f.rows(t, "acme")); n != 5 {
		t.Fatalf("stored %d rows, want 5", n)
	}
}

func TestTenantRecordIdempotencyKey(t *testing.T) {
	f := newTenantFixture(t)
	ctx := context.Background()
	in := TenantInput{TenantID: "acme", UserID: "u1", NotificationID: "n-new", Signal: SignalOpened, IdempotencyKey: "fb-1"}
	for i := 0; i < 3; i++ {
		if err := f.svc.Record(ctx, in); err != nil {
			t.Fatalf("attempt %d: %v", i, err)
		}
	}
	rows := f.rows(t, "acme")
	if len(rows) != 1 || rows[0].ID != IdempotentID("acme", "fb-1") {
		t.Fatalf("rows = %+v", rows)
	}
	// The first body wins.
	in.Signal = SignalDismissed
	if err := f.svc.Record(ctx, in); err != nil {
		t.Fatal(err)
	}
	if rows := f.rows(t, "acme"); len(rows) != 1 || rows[0].Action != SignalOpened {
		t.Fatalf("after a repeat with another body: %+v", rows)
	}
	// A different tenant with the same key is a different row.
	other := in
	other.TenantID = "globex"
	other.NotificationID = "n-theirs"
	other.UserID = "u9"
	if err := f.svc.Record(ctx, other); err != nil {
		t.Fatal(err)
	}
	if len(f.rows(t, "globex")) != 1 {
		t.Fatal("the same key in another tenant must be stored separately")
	}
}

func TestIdempotentIDShape(t *testing.T) {
	id := IdempotentID("acme", "k")
	if !strings.HasPrefix(id, "f-") || len(id) != 34 {
		t.Fatalf("id = %q", id)
	}
	if id == IdempotentID("acme2", "k") || id == IdempotentID("acme", "k2") || id == IdempotentID("acm", "ek") {
		t.Fatal("distinct pairs must not collide")
	}
	if len(newID()) != 24 || strings.HasPrefix(newID(), "f-") {
		t.Fatal("random ids must stay distinct from idempotent ids")
	}
}

type failingEvents struct{}

func (failingEvents) GetForRecipient(context.Context, string, string, string) (event.Event, bool, error) {
	return event.Event{}, false, errors.New("db down")
}
func (failingEvents) LatestForTask(context.Context, string, string, string) (event.Event, bool, error) {
	return event.Event{}, false, errors.New("db down")
}

type failingStore struct{ MemoryStore }

func (*failingStore) AddTenant(context.Context, string, EventFeedback) (bool, error) {
	return false, errors.New("disk full")
}

func TestTenantRecordWrapsStoreAndLookupFailures(t *testing.T) {
	ctx := context.Background()
	for name, in := range map[string]TenantInput{
		"by id":   {TenantID: "acme", UserID: "u1", NotificationID: "n-1", Signal: SignalOpened},
		"by task": {TenantID: "acme", UserID: "u1", TaskID: "T-1", Signal: SignalOpened},
	} {
		err := NewTenantService(NewMemoryStore(), failingEvents{}).Record(ctx, in)
		if err == nil || errors.Is(err, ErrNotificationNotFound) || !strings.Contains(err.Error(), "db down") {
			t.Errorf("%s lookup failure = %v", name, err)
		}
	}
	err := NewTenantService(&failingStore{}, event.NewInMemoryRepository()).Record(ctx, TenantInput{TenantID: "acme", UserID: "u1", TaskID: "T-1", Signal: SignalOpened})
	if err == nil || !strings.Contains(err.Error(), "disk full") {
		t.Fatalf("store failure = %v", err)
	}
}

// Feedback is layer 4 and has no way to change routing: the service holds no override store, so a
// muted or dismissed signal on a critical notification changes nothing.
func TestTenantRecordOnCriticalEventChangesNothing(t *testing.T) {
	f := newTenantFixture(t)
	ctx := context.Background()
	crit := event.Event{
		ID: "n-crit", Source: "taskify", EventType: "task.overdue", AttentionClass: event.AttentionCritical,
		TenantID: "acme", RecipientID: "u1", Payload: map[string]any{"taskId": "T-C"},
		DecisionState: &event.DecisionState{Status: event.DecisionSent, Reason: "rule"},
	}
	if err := f.events.Save(ctx, crit); err != nil {
		t.Fatal(err)
	}
	for _, sig := range []string{SignalMuted, SignalDismissed} {
		if err := f.svc.Record(ctx, TenantInput{TenantID: "acme", UserID: "u1", NotificationID: "n-crit", Signal: sig}); err != nil {
			t.Fatal(err)
		}
	}
	got, ok, _ := f.events.GetForRecipient(ctx, "acme", "u1", "n-crit")
	if !ok || got.AttentionClass != event.AttentionCritical || got.DecisionState.Status != event.DecisionSent {
		t.Fatalf("a signal changed the critical event: %+v", got)
	}
}
