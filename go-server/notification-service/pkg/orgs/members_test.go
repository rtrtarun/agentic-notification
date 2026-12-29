package orgs

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"
)

func TestMemoryMembersContract(t *testing.T) { membersContract(t, NewMemoryStore()) }

func TestMemorySignUpLimitHoldsUnderLoad(t *testing.T) { signUpLimitUnderLoad(t, NewMemoryStore()) }

// membersContract holds the rules of memberships and of the sign-up limit for each Store.
func membersContract(t *testing.T, s Store) {
	t.Helper()
	ctx := context.Background()
	at := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	org := func(n string) (Org, Tenant, Membership) {
		o := Org{ID: "org_" + n, Name: n, Status: StatusActive, Plan: "free", CreatedAt: at}
		return o, Tenant{ID: "~" + n, OrgID: o.ID, ExternalID: ConsoleExternalID, Kind: KindConsole, CreatedAt: at},
			Membership{UserID: "user_" + n, OrgID: o.ID, Role: RoleOwner, CreatedAt: at}
	}

	if _, err := s.MembershipOf(ctx, "user_a"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("membership of an unknown person: %v", err)
	}
	if n, err := s.CountMembers(ctx); err != nil || n != 0 {
		t.Fatalf("count of an empty store = %d, %v", n, err)
	}
	a, ta, ma := org("a")
	if err := s.CreateOrgForMember(ctx, a, ta, ma, 2); err != nil {
		t.Fatal(err)
	}
	got, err := s.MembershipOf(ctx, "user_a")
	if err != nil || got.OrgID != "org_a" || got.Role != RoleOwner || !got.CreatedAt.Equal(at) {
		t.Fatalf("membership = %+v, %v", got, err)
	}
	if c, err := s.ConsoleTenant(ctx, "org_a"); err != nil || c.ID != "~a" {
		t.Fatalf("console tenant = %+v, %v", c, err)
	}

	// The same person cannot sign up two times, and the failed try saves no organisation.
	dup, tdup, _ := org("dup")
	if err := s.CreateOrgForMember(ctx, dup, tdup, Membership{UserID: "user_a", OrgID: dup.ID, Role: RoleOwner, CreatedAt: at}, 10); err == nil {
		t.Fatal("a second membership for one person was saved")
	}
	if _, err := s.GetOrg(ctx, "org_dup"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a failed sign-up saved its organisation: %v", err)
	}

	b, tb, mb := org("b")
	if err := s.CreateOrgForMember(ctx, b, tb, mb, 2); err != nil {
		t.Fatal(err)
	}
	// At the limit, nothing is saved.
	c, tc, mc := org("c")
	if err := s.CreateOrgForMember(ctx, c, tc, mc, 2); !errors.Is(err, ErrSignupFull) {
		t.Fatalf("sign-up over the limit: %v, want ErrSignupFull", err)
	}
	if _, err := s.GetOrg(ctx, "org_c"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a refused sign-up saved its organisation: %v", err)
	}
	if _, err := s.MembershipOf(ctx, "user_c"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a refused sign-up saved its membership: %v", err)
	}
	if n, err := s.CountMembers(ctx); err != nil || n != 2 {
		t.Fatalf("count = %d, %v; want 2", n, err)
	}
	// An organisation that an operator made is not a member and does not count.
	d, td, _ := org("d")
	if err := s.CreateOrg(ctx, d, td); err != nil {
		t.Fatal(err)
	}
	if n, _ := s.CountMembers(ctx); n != 2 {
		t.Fatalf("count = %d after an operator organisation; want 2", n)
	}
}

// signUpLimitUnderLoad starts more sign-ups than the limit at the same time. Exactly the limit pass.
func signUpLimitUnderLoad(t *testing.T, s Store) {
	t.Helper()
	const limit, tries = 3, 12
	ctx := context.Background()
	at := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	var wg sync.WaitGroup
	errs := make(chan error, tries)
	for i := 0; i < tries; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			o := Org{ID: fmt.Sprintf("org_%d", i), Name: "n", Status: StatusActive, Plan: "free", CreatedAt: at}
			c := Tenant{ID: fmt.Sprintf("~%d", i), OrgID: o.ID, ExternalID: ConsoleExternalID, Kind: KindConsole, CreatedAt: at}
			m := Membership{UserID: fmt.Sprintf("user_%d", i), OrgID: o.ID, Role: RoleOwner, CreatedAt: at}
			errs <- s.CreateOrgForMember(ctx, o, c, m, limit)
		}(i)
	}
	wg.Wait()
	close(errs)
	passed := 0
	for err := range errs {
		switch {
		case err == nil:
			passed++
		case !errors.Is(err, ErrSignupFull):
			t.Errorf("unexpected error: %v", err)
		}
	}
	if n, _ := s.CountMembers(ctx); passed != limit || n != limit {
		t.Fatalf("%d sign-ups passed and %d members saved; want %d", passed, n, limit)
	}
}

func TestSignUpNeedsHostedModeAndAnOpenLimit(t *testing.T) {
	ctx := context.Background()
	off, _, store := newService(t, false)
	if _, err := off.SignUp(ctx, "user_a", "a@example.com", 100); !errors.Is(err, ErrHostedModeOff) {
		t.Fatalf("hosted mode off: %v", err)
	}
	on, _, _ := newService(t, true)
	if _, err := on.SignUp(ctx, "user_a", "a@example.com", 0); !errors.Is(err, ErrSignupFull) {
		t.Fatalf("limit 0: %v, want ErrSignupFull", err)
	}
	if _, err := on.SignUp(ctx, "", "a@example.com", 10); !errors.Is(err, ErrInvalid) {
		t.Fatalf("empty user id: %v, want ErrInvalid", err)
	}
	if n, _ := store.CountMembers(ctx); n != 0 {
		t.Fatalf("members = %d, want 0", n)
	}
}

func TestWorkspaceOf(t *testing.T) {
	ctx := context.Background()
	s, _, _ := newService(t, true)
	if _, err := s.WorkspaceOf(ctx, "user_a"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a person of the deployment: %v, want ErrNotFound", err)
	}
	org, err := s.SignUp(ctx, "user_a", "a@example.com", 10)
	if err != nil {
		t.Fatal(err)
	}
	ws, err := s.WorkspaceOf(ctx, "user_a")
	if err != nil || ws.OrgID != org.ID || ws.OrgName != "a@example.com" || !IsHostedTenant(ws.TenantID) || ws.Role != RoleOwner {
		t.Fatalf("workspace = %+v, %v", ws, err)
	}
	if _, err := s.UpdateOrg(ctx, org.ID, Changes{Status: text(StatusSuspended)}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.WorkspaceOf(ctx, "user_a"); !errors.Is(err, ErrSuspended) {
		t.Fatalf("suspended organisation: %v, want ErrSuspended", err)
	}
	// A person who signed up stays a hosted person after HOSTED_MODE goes off.
	later := NewService(s.store, s.now, false)
	if _, err := later.WorkspaceOf(ctx, "user_a"); !errors.Is(err, ErrSuspended) {
		t.Fatalf("hosted mode off: %v, want the membership to still apply", err)
	}
}
