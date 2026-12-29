package auth

import (
	"context"
	"errors"
	"testing"
)

func TestOpenSignupMakesAnAccountOnlyAfterTheWorkspace(t *testing.T) {
	svc, store, _ := newSvc()
	if _, err := svc.Bootstrap(ctx, "root@corp.com", goodPassword); err != nil {
		t.Fatal(err)
	}
	allowed := []string{"corp.com"}
	var prepared []User
	full := false
	svc.WithOpenSignup(func(_ context.Context, u User) error {
		if full {
			return ErrSignupClosed
		}
		if _, err := store.UserByID(ctx, u.ID); !errors.Is(err, ErrNotFound) {
			t.Errorf("the account exists before its workspace: %v", err)
		}
		prepared = append(prepared, u)
		return nil
	})
	if !svc.OpenSignupEnabled() {
		t.Fatal("OpenSignupEnabled = false")
	}

	// A new person from any domain gets an account, as a member, after the workspace.
	_, _, u, err := svc.LoginFederated(ctx, "iss", "sub-a", "Ann@Gmail.com", true, "Ann", allowed, "ip-1")
	if err != nil || u.Email != "ann@gmail.com" || u.Role != RoleMember || !u.EmailVerified {
		t.Fatalf("open sign-up = %+v, %v", u, err)
	}
	if len(prepared) != 1 || prepared[0].ID != u.ID {
		t.Fatalf("prepared = %+v, want the account %s", prepared, u.ID)
	}
	// The next sign-in finds the account and does not prepare a second workspace.
	if _, _, again, err := svc.LoginFederated(ctx, "iss", "sub-a", "ann@gmail.com", true, "", allowed, "ip-1"); err != nil || again.ID != u.ID {
		t.Fatalf("second sign-in = %+v, %v", again, err)
	}
	// People of the deployment do not get a workspace: an existing account and an allowed domain.
	if _, _, root, err := svc.LoginFederated(ctx, "iss", "sub-root", "root@corp.com", true, "", allowed, "ip-1"); err != nil || root.Role != RoleAdmin {
		t.Fatalf("existing admin = %+v, %v", root, err)
	}
	if _, _, m, err := svc.LoginFederated(ctx, "iss", "sub-m", "m@corp.com", true, "", allowed, "ip-1"); err != nil || m.Role != RoleMember {
		t.Fatalf("allowed domain = %+v, %v", m, err)
	}
	if len(prepared) != 1 {
		t.Fatalf("prepared %d workspaces, want 1", len(prepared))
	}
	// An email that the provider did not verify never signs up.
	if _, _, _, err := svc.LoginFederated(ctx, "iss", "sub-x", "x@gmail.com", false, "", allowed, "ip-1"); !errors.Is(err, ErrNotAllowed) {
		t.Fatalf("unverified email: %v, want ErrNotAllowed", err)
	}

	// When the workspace cannot be made, no account is saved.
	full = true
	if _, _, _, err := svc.LoginFederated(ctx, "iss", "sub-b", "bob@gmail.com", true, "", allowed, "ip-1"); !errors.Is(err, ErrSignupClosed) {
		t.Fatalf("full: %v, want ErrSignupClosed", err)
	}
	if _, err := store.UserByEmail(ctx, "bob@gmail.com"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a refused sign-up saved an account: %v", err)
	}
	full = false
	boom := errors.New("database down")
	svc.WithOpenSignup(func(context.Context, User) error { return boom })
	if _, _, _, err := svc.LoginFederated(ctx, "iss", "sub-b", "bob@gmail.com", true, "", allowed, "ip-1"); !errors.Is(err, boom) {
		t.Fatalf("failed workspace: %v, want the error", err)
	}
	if _, err := store.UserByEmail(ctx, "bob@gmail.com"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a failed sign-up saved an account: %v", err)
	}
}

func TestOpenSignupIsThrottledForEachAddress(t *testing.T) {
	svc, _, _ := newSvc()
	svc.WithOpenSignup(func(context.Context, User) error { return ErrSignupClosed })
	for i := 0; i < signupMaxPerWindow; i++ {
		if _, _, _, err := svc.LoginFederated(ctx, "iss", "sub", "a@gmail.com", true, "", nil, "ip-1"); !errors.Is(err, ErrSignupClosed) {
			t.Fatalf("try %d: %v", i, err)
		}
	}
	if _, _, _, err := svc.LoginFederated(ctx, "iss", "sub", "a@gmail.com", true, "", nil, "ip-1"); !errors.Is(err, ErrTooManySignups) {
		t.Fatalf("over the limit: %v, want ErrTooManySignups", err)
	}
	if _, _, _, err := svc.LoginFederated(ctx, "iss", "sub", "a@gmail.com", true, "", nil, "ip-2"); !errors.Is(err, ErrSignupClosed) {
		t.Fatalf("another address: %v", err)
	}
}
