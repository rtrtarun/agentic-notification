package rules

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/agentpulse/notification-service/pkg/policy"
	"github.com/agentpulse/notification-service/pkg/tenant"
)

func validTenantRule(tenantID, name string) policy.TenantRule {
	return policy.TenantRule{TenantID: tenantID, Name: name,
		MatchAny: []policy.TenantMatch{{PayloadMatch: map[string]any{"priority": "p4_low"}}}, Channels: []string{ChannelDigest}}
}

// tenantStoreContract is the behaviour every TenantStore must have; the PostgreSQL run is
// in tenant_postgres_integration_test.go.
func tenantStoreContract(t *testing.T, store TenantStore) {
	t.Helper()
	ctx := context.Background()
	svc := NewTenantService(store)

	if list, err := svc.List(ctx, "t1"); err != nil || len(list) != 0 {
		t.Fatalf("empty list = %v %v", list, err)
	}
	full := policy.TenantRule{
		TenantID: "t1", Name: "taskify:ws-1:critical-or-blocked", AttentionClass: "critical", BypassDigest: true,
		MatchAny: []policy.TenantMatch{
			{PayloadMatch: map[string]any{"workspaceId": "ws-1", "priority": "p1_critical", "isMentioned": true, "count": float64(2)}},
			{EventTypes: []string{"task.escalated"}},
		},
		Channels: []string{ChannelSlack, ChannelEmail, ChannelInApp},
	}
	first, err := svc.Create(ctx, full)
	if err != nil || !strings.HasPrefix(first.ID, "tr-") {
		t.Fatalf("create = %+v %v", first, err)
	}
	second, err := svc.Create(ctx, validTenantRule("t1", "low"))
	if err != nil {
		t.Fatal(err)
	}

	// An identical repeat, as after a lost response, returns the same rule.
	again, err := svc.Create(ctx, full)
	if err != nil || again.ID != first.ID {
		t.Fatalf("identical repeat = %+v %v, want id %s", again, err, first.ID)
	}
	changed := full
	changed.Channels = []string{ChannelEmail}
	if _, err := svc.Create(ctx, changed); !errors.Is(err, ErrConflict) {
		t.Fatalf("same name, different rule = %v, want ErrConflict", err)
	}
	// Names compare with case, so two workspaces named ws-a and ws-A do not collide.
	if _, err := svc.Create(ctx, validTenantRule("t1", "LOW")); err != nil {
		t.Fatalf("a name differing in case is another rule: %v", err)
	}

	list, err := svc.List(ctx, "t1")
	if err != nil || len(list) != 3 || list[0].ID != first.ID || list[1].ID != second.ID {
		t.Fatalf("list in creation order = %+v %v", list, err)
	}
	got := list[0]
	if got.TenantID != "t1" || got.AttentionClass != "critical" || !got.BypassDigest || len(got.MatchAny) != 2 ||
		got.MatchAny[0].PayloadMatch["count"] != float64(2) || got.MatchAny[0].PayloadMatch["isMentioned"] != true || len(got.Channels) != 3 {
		t.Fatalf("round trip lost something: %+v", got)
	}

	// Two tenants never see or touch each other's rules, even with the same name.
	if list, _ := svc.List(ctx, "t2"); len(list) != 0 {
		t.Fatalf("t2 sees t1's rules: %+v", list)
	}
	other, err := svc.Create(ctx, validTenantRule("t2", "low"))
	if err != nil || other.ID == second.ID {
		t.Fatalf("t2 create = %+v %v", other, err)
	}
	if err := svc.Delete(ctx, "t2", second.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("t2 deleting t1's rule = %v, want ErrNotFound", err)
	}
	if list, _ := svc.List(ctx, "t1"); len(list) != 3 {
		t.Fatalf("t1 lost a rule to t2: %d", len(list))
	}

	if err := svc.Delete(ctx, "t1", second.ID); err != nil {
		t.Fatal(err)
	}
	if err := svc.Delete(ctx, "t1", second.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second delete = %v", err)
	}
	list, _ = svc.List(ctx, "t1")
	if len(list) != 2 || list[0].ID != first.ID {
		t.Fatalf("after delete = %+v", list)
	}
}

func TestTenantStoreContractMemory(t *testing.T) { tenantStoreContract(t, NewMemoryTenantStore()) }

func TestTenantRuleRefusals(t *testing.T) {
	svc := NewTenantService(NewMemoryTenantStore())
	ctx := context.Background()
	base := func() policy.TenantRule { return validTenantRule("t1", "r") }
	long := strings.Repeat("x", 201)
	cases := map[string]struct {
		edit func(*policy.TenantRule)
		want string
	}{
		"default tenant":   {func(r *policy.TenantRule) { r.TenantID = "Default" }, "reserved"},
		"bad tenant":       {func(r *policy.TenantRule) { r.TenantID = "a b" }, "tenantId"},
		"no name":          {func(r *policy.TenantRule) { r.Name = "  " }, "name"},
		"long name":        {func(r *policy.TenantRule) { r.Name = long }, "name"},
		"control in name":  {func(r *policy.TenantRule) { r.Name = "a\x00b" }, "name"},
		"class":            {func(r *policy.TenantRule) { r.AttentionClass = "critcal" }, "attentionClass"},
		"no matchAny":      {func(r *policy.TenantRule) { r.MatchAny = nil }, "matchAny"},
		"too many entries": {func(r *policy.TenantRule) { r.MatchAny = make([]policy.TenantMatch, 21) }, "matchAny"},
		"empty event type": {func(r *policy.TenantRule) { r.MatchAny[0].EventTypes = []string{""} }, "event type"},
		"bad pattern":      {func(r *policy.TenantRule) { r.MatchAny[0].EventTypes = []string{"["} }, "event type"},
		"too many types":   {func(r *policy.TenantRule) { r.MatchAny[0].EventTypes = make([]string, 21) }, "eventTypes"},
		"bad field":        {func(r *policy.TenantRule) { r.MatchAny[0].PayloadMatch = map[string]any{"a b": 1.0} }, "dotted"},
		"null value":       {func(r *policy.TenantRule) { r.MatchAny[0].PayloadMatch = map[string]any{"a": nil} }, "string, number or boolean"},
		"object value":     {func(r *policy.TenantRule) { r.MatchAny[0].PayloadMatch = map[string]any{"a": map[string]any{}} }, "string, number or boolean"},
		"long value":       {func(r *policy.TenantRule) { r.MatchAny[0].PayloadMatch = map[string]any{"a": long} }, "payloadMatch.a"},
		"nul value":        {func(r *policy.TenantRule) { r.MatchAny[0].PayloadMatch = map[string]any{"a": "x\x00"} }, "payloadMatch.a"},
		"too many fields": {func(r *policy.TenantRule) {
			m := map[string]any{}
			for i := 0; i < 11; i++ {
				m[fmt.Sprintf("f%d", i)] = "v"
			}
			r.MatchAny[0].PayloadMatch = m
		}, "at most"},
		"unknown channel": {func(r *policy.TenantRule) { r.Channels = []string{"pager"} }, "channels"},
		"upper channel":   {func(r *policy.TenantRule) { r.Channels = []string{"Email"} }, "channels"},
		"repeat channel":  {func(r *policy.TenantRule) { r.Channels = []string{"email", "email"} }, "twice"},
	}
	for name, tc := range cases {
		r := base()
		tc.edit(&r)
		_, err := svc.Create(ctx, r)
		if (!errors.Is(err, ErrInvalid) && !errors.Is(err, tenant.ErrInvalid)) || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want a refusal mentioning %q", name, err, tc.want)
		}
	}
	if list, _ := svc.List(ctx, "t1"); len(list) != 0 {
		t.Fatalf("a refused rule was stored: %+v", list)
	}
}

func TestCriticalTenantRuleNeedsAConditionInEveryEntry(t *testing.T) {
	svc := NewTenantService(NewMemoryTenantStore())
	ctx := context.Background()
	real := policy.TenantMatch{EventTypes: []string{"task.escalated"}}
	for name, bad := range map[string]policy.TenantMatch{
		"empty": {}, "star": {EventTypes: []string{"*"}}, "star among types": {EventTypes: []string{"a", "*"}}, "empty map": {PayloadMatch: map[string]any{}},
	} {
		for _, entries := range [][]policy.TenantMatch{{bad}, {real, bad}} {
			r := policy.TenantRule{TenantID: "t1", Name: name, AttentionClass: "critical", MatchAny: entries}
			if _, err := svc.Create(ctx, r); !errors.Is(err, ErrInvalid) {
				t.Errorf("%s (%d entries): err = %v, want ErrInvalid", name, len(entries), err)
			}
		}
		// The same entry is fine on a rule that is not critical.
		r := policy.TenantRule{TenantID: "t1", Name: "std " + name, MatchAny: []policy.TenantMatch{bad}}
		if _, err := svc.Create(ctx, r); err != nil {
			t.Errorf("%s non-critical: %v", name, err)
		}
	}
}

func TestEmptyAndMissingChannelsAreTheSameRule(t *testing.T) {
	svc := NewTenantService(NewMemoryTenantStore())
	ctx := context.Background()
	r := validTenantRule("t1", "r")
	r.Channels = []string{}
	a, err := svc.Create(ctx, r)
	if err != nil {
		t.Fatal(err)
	}
	r.Channels = nil
	if b, err := svc.Create(ctx, r); err != nil || b.ID != a.ID {
		t.Fatalf("repeat = %+v %v", b, err)
	}
}

func TestCreateDoesNotEditTheCallersRule(t *testing.T) {
	svc := NewTenantService(NewMemoryTenantStore())
	r := validTenantRule("t1", " padded ")
	got, err := svc.Create(context.Background(), r)
	if err != nil || got.Name != "padded" || r.Name != " padded " || r.ID != "" {
		t.Fatalf("got %+v, caller %+v, err %v", got, r, err)
	}
}

func TestTenantRuleLimitStillAllowsARepeat(t *testing.T) {
	svc := NewTenantService(NewMemoryTenantStore())
	ctx := context.Background()
	for i := 0; i < MaxTenantRules; i++ {
		if _, err := svc.Create(ctx, validTenantRule("t1", fmt.Sprint("r", i))); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := svc.Create(ctx, validTenantRule("t1", "one-too-many")); !errors.Is(err, ErrInvalid) {
		t.Fatalf("over the limit = %v", err)
	}
	if _, err := svc.Create(ctx, validTenantRule("t1", "r0")); err != nil {
		t.Fatalf("a repeat at the limit = %v", err)
	}
	if _, err := svc.Create(ctx, validTenantRule("t2", "r0")); err != nil {
		t.Fatalf("the limit is per tenant: %v", err)
	}
}

func TestTenantDeleteRefusesBadInput(t *testing.T) {
	svc := NewTenantService(NewMemoryTenantStore())
	ctx := context.Background()
	if err := svc.Delete(ctx, "default", "tr-1"); !errors.Is(err, tenant.ErrInvalid) {
		t.Errorf("default = %v", err)
	}
	if err := svc.Delete(ctx, "t1", "a\x00b"); !errors.Is(err, ErrNotFound) {
		t.Errorf("odd id = %v", err)
	}
	if _, err := svc.List(ctx, ""); !errors.Is(err, tenant.ErrInvalid) {
		t.Errorf("no tenant = %v", err)
	}
}

// failingTenantStore fails every call, and raceStore loses the name to "another replica".
type failingTenantStore struct{ TenantStore }

func (failingTenantStore) List(context.Context, string) ([]policy.TenantRule, error) {
	return nil, errors.New("down")
}
func (failingTenantStore) Delete(context.Context, string, string) (bool, error) {
	return false, errors.New("down")
}

type raceStore struct {
	*MemoryTenantStore
	winner policy.TenantRule
}

func (r raceStore) Insert(ctx context.Context, _ policy.TenantRule) (bool, error) {
	if _, err := r.MemoryTenantStore.Insert(ctx, r.winner); err != nil {
		return false, err
	}
	return false, nil
}

func TestTenantServiceStoreFailuresAndRaces(t *testing.T) {
	ctx := context.Background()
	down := NewTenantService(failingTenantStore{})
	if _, err := down.Create(ctx, validTenantRule("t1", "r")); err == nil {
		t.Error("create must report a store failure")
	}
	if err := down.Delete(ctx, "t1", "tr-1"); err == nil || errors.Is(err, ErrNotFound) {
		t.Errorf("delete = %v", err)
	}

	same := validTenantRule("t1", "r")
	same.ID = "tr-winner"
	got, err := NewTenantService(raceStore{NewMemoryTenantStore(), same}).Create(ctx, validTenantRule("t1", "r"))
	if err != nil || got.ID != "tr-winner" {
		t.Fatalf("identical winner = %+v %v", got, err)
	}
	different := same
	different.BypassDigest = true
	if _, err := NewTenantService(raceStore{NewMemoryTenantStore(), different}).Create(ctx, validTenantRule("t1", "r")); !errors.Is(err, ErrConflict) {
		t.Fatalf("different winner = %v", err)
	}
}
