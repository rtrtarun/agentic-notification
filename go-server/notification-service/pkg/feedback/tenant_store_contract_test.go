package feedback

import (
	"context"
	"testing"
	"time"
)

// tenantStoreContract is the behaviour every TenantStore (and the console Store next to it)
// must have: tenants never see each other's rows, the console reads only the default
// workspace, ids are idempotent, and the tenant-only columns round-trip. It runs on the memory
// store always and on PostgreSQL in the integration test.
func tenantStoreContract(t *testing.T, s interface {
	Store
	TenantStore
}) {
	t.Helper()
	ctx := context.Background()
	at := func(m int) time.Time { return contractNow.Add(time.Duration(m) * time.Minute) }

	if err := s.Add(ctx, EventFeedback{ID: "tc-console", EventID: "e1", UserID: "u1", Action: "dismissed", CreatedAt: at(0)}); err != nil {
		t.Fatal(err)
	}
	rows := []struct {
		tenant string
		f      EventFeedback
	}{
		{"acme", EventFeedback{ID: "tc-a1", EventID: "n-1", UserID: "u1", Action: SignalSnoozed, SnoozeDuration: "2h", TaskID: "T-1", Source: "taskify", EventType: "task.assigned", Repository: "board", Reason: "later", CreatedAt: at(1)}},
		{"acme", EventFeedback{ID: "tc-a2", EventID: "n-2", UserID: "u2", Action: SignalOpened, CreatedAt: at(2)}},
		{"acme", EventFeedback{ID: "tc-a3", UserID: "u1", Action: SignalActed, TaskID: "T-9", CreatedAt: at(3)}},
		{"globex", EventFeedback{ID: "tc-g1", EventID: "n-1", UserID: "u1", Action: SignalMuted, CreatedAt: at(4)}},
	}
	for _, r := range rows {
		added, err := s.AddTenant(ctx, r.tenant, r.f)
		if err != nil || !added {
			t.Fatalf("AddTenant %s = %v, %v", r.f.ID, added, err)
		}
	}
	ids := func(list []EventFeedback) string {
		out := ""
		for _, f := range list {
			out += f.ID + " "
		}
		return out
	}

	t.Run("a tenant reads only its own rows", func(t *testing.T) {
		if got, err := s.ListTenant(ctx, "acme", Filter{}); err != nil || ids(got) != "tc-a3 tc-a2 tc-a1 " {
			t.Fatalf("acme = %q %v", ids(got), err)
		}
		if got, _ := s.ListTenant(ctx, "globex", Filter{}); ids(got) != "tc-g1 " {
			t.Fatalf("globex = %q", ids(got))
		}
		if got, _ := s.ListTenant(ctx, "nobody", Filter{}); len(got) != 0 {
			t.Fatalf("unknown tenant = %q", ids(got))
		}
	})

	t.Run("the console store never sees tenant rows", func(t *testing.T) {
		got, err := s.List(ctx, Filter{})
		if err != nil || ids(got) != "tc-console " {
			t.Fatalf("console List = %q %v", ids(got), err)
		}
		if got, _ := s.List(ctx, Filter{EventID: "n-1"}); len(got) != 0 {
			t.Fatalf("console List by a tenant event id = %q", ids(got))
		}
		if got, _ := s.List(ctx, Filter{UserID: "u2"}); len(got) != 0 {
			t.Fatalf("console List by a tenant user = %q", ids(got))
		}
	})

	t.Run("a tenant never sees console rows", func(t *testing.T) {
		if got, _ := s.ListTenant(ctx, "acme", Filter{EventID: "e1"}); len(got) != 0 {
			t.Fatalf("acme saw a console row: %q", ids(got))
		}
	})

	t.Run("filters by event, person, time and limit", func(t *testing.T) {
		if got, _ := s.ListTenant(ctx, "acme", Filter{EventID: "n-1"}); ids(got) != "tc-a1 " {
			t.Fatalf("by event = %q", ids(got))
		}
		if got, _ := s.ListTenant(ctx, "acme", Filter{UserID: "u1"}); ids(got) != "tc-a3 tc-a1 " {
			t.Fatalf("by user = %q", ids(got))
		}
		if got, _ := s.ListTenant(ctx, "acme", Filter{Since: at(2)}); ids(got) != "tc-a3 tc-a2 " {
			t.Fatalf("since = %q", ids(got))
		}
		if got, _ := s.ListTenant(ctx, "acme", Filter{Limit: 1}); ids(got) != "tc-a3 " {
			t.Fatalf("limit = %q", ids(got))
		}
	})

	t.Run("duration, task id and attribution round-trip; unattributed keeps its task", func(t *testing.T) {
		got, _ := s.ListTenant(ctx, "acme", Filter{UserID: "u1"})
		un, one := got[0], got[1]
		if un.EventID != "" || un.TaskID != "T-9" || un.Action != SignalActed {
			t.Fatalf("unattributed row = %+v", un)
		}
		if one.SnoozeDuration != "2h" || one.TaskID != "T-1" || one.Source != "taskify" || one.EventType != "task.assigned" ||
			one.Repository != "board" || one.Reason != "later" || !one.CreatedAt.Equal(at(1)) {
			t.Fatalf("attributed row = %+v", one)
		}
	})

	t.Run("an existing id is a no-op and the first row wins", func(t *testing.T) {
		added, err := s.AddTenant(ctx, "acme", EventFeedback{ID: "tc-a1", EventID: "n-1", UserID: "u1", Action: SignalDismissed, CreatedAt: at(9)})
		if err != nil || added {
			t.Fatalf("repeat = %v, %v; want false, nil", added, err)
		}
		got, _ := s.ListTenant(ctx, "acme", Filter{EventID: "n-1"})
		if len(got) != 1 || got[0].Action != SignalSnoozed {
			t.Fatalf("after repeat = %+v", got)
		}
	})

	t.Run("the same time is ordered by higher id first", func(t *testing.T) {
		for _, id := range []string{"tc-tie-a", "tc-tie-b"} {
			if _, err := s.AddTenant(ctx, "tie", EventFeedback{ID: id, EventID: "n-t", UserID: "u1", Action: SignalOpened, CreatedAt: at(5)}); err != nil {
				t.Fatal(err)
			}
		}
		if got, _ := s.ListTenant(ctx, "tie", Filter{}); ids(got) != "tc-tie-b tc-tie-a " {
			t.Fatalf("tie order = %q", ids(got))
		}
	})
}

func TestMemoryTenantStoreContract(t *testing.T) { tenantStoreContract(t, NewMemoryStore()) }
