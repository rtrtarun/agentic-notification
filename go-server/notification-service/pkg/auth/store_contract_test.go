package auth

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

var contractNow = time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)

// storeContract is the behaviour every Store must have. It runs against the
// memory store always and against PostgreSQL in the integration test.
func storeContract(t *testing.T, s Store) {
	t.Helper()
	ctx := context.Background()

	admin := User{ID: "u-admin", Email: "admin@corp.com", Name: "Ada", Role: RoleAdmin, PasswordHash: "hash", CreatedAt: contractNow}
	member := User{ID: "u-member", Email: "member@corp.com", Name: "Max", Role: RoleMember, CreatedAt: contractNow}
	for _, u := range []User{admin, member} {
		if err := s.CreateUser(ctx, u); err != nil {
			t.Fatalf("create %s: %v", u.ID, err)
		}
	}

	t.Run("a second account with the same email is refused", func(t *testing.T) {
		dup := User{ID: "u-dup", Email: "admin@corp.com", Role: RoleMember, CreatedAt: contractNow}
		if err := s.CreateUser(ctx, dup); !errors.Is(err, ErrEmailTaken) {
			t.Fatalf("got %v, want ErrEmailTaken", err)
		}
	})

	t.Run("users are found by id and email, and a missing one is ErrNotFound", func(t *testing.T) {
		got, err := s.UserByID(ctx, "u-admin")
		if err != nil || got.Email != "admin@corp.com" || got.Role != RoleAdmin || got.PasswordHash != "hash" {
			t.Fatalf("by id: %+v %v", got, err)
		}
		if got, err = s.UserByEmail(ctx, "member@corp.com"); err != nil || got.ID != "u-member" {
			t.Fatalf("by email: %+v %v", got, err)
		}
		if _, err = s.UserByID(ctx, "nobody"); !errors.Is(err, ErrNotFound) {
			t.Fatalf("missing id: %v", err)
		}
		if _, err = s.UserByEmail(ctx, "nobody@corp.com"); !errors.Is(err, ErrNotFound) {
			t.Fatalf("missing email: %v", err)
		}
	})

	t.Run("counts and listing", func(t *testing.T) {
		if n, err := s.CountUsers(ctx); err != nil || n != 2 {
			t.Fatalf("CountUsers = %d, %v", n, err)
		}
		if n, err := s.CountActiveAdmins(ctx); err != nil || n != 1 {
			t.Fatalf("CountActiveAdmins = %d, %v", n, err)
		}
		list, err := s.ListUsers(ctx)
		if err != nil || len(list) != 2 {
			t.Fatalf("ListUsers = %d, %v", len(list), err)
		}
	})

	t.Run("a disabled admin no longer counts, and updates persist", func(t *testing.T) {
		admin.Disabled, admin.Name = true, "Ada L."
		if err := s.UpdateUser(ctx, admin); err != nil {
			t.Fatal(err)
		}
		got, _ := s.UserByID(ctx, "u-admin")
		if !got.Disabled || got.Name != "Ada L." {
			t.Fatalf("update not stored: %+v", got)
		}
		if n, _ := s.CountActiveAdmins(ctx); n != 0 {
			t.Fatalf("a disabled admin must not count, got %d", n)
		}
		admin.Disabled = false
		if err := s.UpdateUser(ctx, admin); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("an account's approval status is stored and changes persist", func(t *testing.T) {
		pending := User{ID: "u-pending", Email: "pending@corp.com", Role: RoleMember, Status: StatusPending, PasswordHash: "hash", CreatedAt: contractNow}
		if err := s.CreateUser(ctx, pending); err != nil {
			t.Fatal(err)
		}
		got, err := s.UserByEmail(ctx, "pending@corp.com")
		if err != nil || got.Status != StatusPending || got.Active() {
			t.Fatalf("a pending account must read back pending and not active: %+v, %v", got, err)
		}
		got.Status = StatusActive
		if err := s.UpdateUser(ctx, got); err != nil {
			t.Fatal(err)
		}
		if again, _ := s.UserByID(ctx, "u-pending"); again.Status != StatusActive || !again.Active() {
			t.Fatalf("approval not stored: %+v", again)
		}
		if n, _ := s.CountActiveAdmins(ctx); n < 0 {
			t.Fatal("unreachable")
		}
	})

	t.Run("an identity links to one user and signs them in", func(t *testing.T) {
		if err := s.LinkIdentity(ctx, "u-member", "https://login.example", "sub-1"); err != nil {
			t.Fatal(err)
		}
		got, err := s.UserByIdentity(ctx, "https://login.example", "sub-1")
		if err != nil || got.ID != "u-member" {
			t.Fatalf("by identity: %+v %v", got, err)
		}
		if _, err = s.UserByIdentity(ctx, "https://login.example", "other"); !errors.Is(err, ErrNotFound) {
			t.Fatalf("unknown identity: %v", err)
		}
		// Linking the same identity again must not fail or create a second link.
		if err := s.LinkIdentity(ctx, "u-member", "https://login.example", "sub-1"); err != nil {
			t.Fatalf("relinking: %v", err)
		}
	})

	t.Run("email verification is stored, and only SetEmailVerified changes it", func(t *testing.T) {
		u := User{ID: "u-unverified", Email: "unverified@corp.com", Name: "Una", Role: RoleMember, PasswordHash: "hash", Status: StatusPending, CreatedAt: contractNow}
		if err := s.CreateUser(ctx, u); err != nil {
			t.Fatal(err)
		}
		if got, _ := s.UserByID(ctx, u.ID); got.EmailVerified {
			t.Fatal("an account created unverified must read back unverified")
		}
		if err := s.SetEmailVerified(ctx, u.ID); err != nil {
			t.Fatal(err)
		}
		// An old copy, for example from an admin edit, must not set the account to unverified.
		u.Name = "Una B."
		if err := s.UpdateUser(ctx, u); err != nil {
			t.Fatal(err)
		}
		if got, _ := s.UserByID(ctx, u.ID); !got.EmailVerified || got.Name != "Una B." {
			t.Fatalf("after update: %+v", got)
		}
		if err := s.SetEmailVerified(ctx, "nobody"); !errors.Is(err, ErrNotFound) {
			t.Fatalf("missing user: %v", err)
		}
	})

	t.Run("SetPassword changes only the password", func(t *testing.T) {
		before, _ := s.UserByID(ctx, "u-member")
		if err := s.SetPassword(ctx, "u-member", "new-hash"); err != nil {
			t.Fatal(err)
		}
		after, _ := s.UserByID(ctx, "u-member")
		before.PasswordHash = "new-hash"
		before.CreatedAt, after.CreatedAt = time.Time{}, time.Time{}
		if after != before {
			t.Fatalf("got %+v, want %+v", after, before)
		}
		if err := s.SetPassword(ctx, "nobody", "h"); !errors.Is(err, ErrNotFound) {
			t.Fatalf("missing user: %v", err)
		}
	})

	t.Run("account link tokens", func(t *testing.T) { tokenContract(t, s) })

	t.Run("session lifecycle", func(t *testing.T) {
		live := Session{Hash: "h-live", UserID: "u-admin", CSRF: "csrf", ExpiresAt: contractNow.Add(time.Hour), CreatedAt: contractNow}
		old := Session{Hash: "h-old", UserID: "u-admin", CSRF: "csrf2", ExpiresAt: contractNow.Add(-time.Hour), CreatedAt: contractNow.Add(-2 * time.Hour)}
		other := Session{Hash: "h-other", UserID: "u-member", CSRF: "csrf3", ExpiresAt: contractNow.Add(time.Hour), CreatedAt: contractNow}
		for _, sess := range []Session{live, old, other} {
			if err := s.CreateSession(ctx, sess); err != nil {
				t.Fatal(err)
			}
		}
		got, err := s.SessionByHash(ctx, "h-live")
		if err != nil || got.UserID != "u-admin" || got.CSRF != "csrf" || !got.ExpiresAt.Equal(live.ExpiresAt) {
			t.Fatalf("session = %+v %v", got, err)
		}
		if _, err = s.SessionByHash(ctx, "nope"); !errors.Is(err, ErrNotFound) {
			t.Fatalf("unknown session: %v", err)
		}
		if err := s.DeleteExpiredSessions(ctx, contractNow); err != nil {
			t.Fatal(err)
		}
		if _, err = s.SessionByHash(ctx, "h-old"); !errors.Is(err, ErrNotFound) {
			t.Fatal("an expired session must be removed")
		}
		if _, err = s.SessionByHash(ctx, "h-live"); err != nil {
			t.Fatal("a live session must survive clean-up")
		}
		if err := s.DeleteSession(ctx, "h-live"); err != nil {
			t.Fatal(err)
		}
		if _, err = s.SessionByHash(ctx, "h-live"); !errors.Is(err, ErrNotFound) {
			t.Fatal("a deleted session must be gone")
		}
		if err := s.DeleteUserSessions(ctx, "u-member"); err != nil {
			t.Fatal(err)
		}
		if _, err = s.SessionByHash(ctx, "h-other"); !errors.Is(err, ErrNotFound) {
			t.Fatal("signing a user out everywhere must remove their sessions")
		}
	})

	t.Run("the audit trail is kept newest first and can be limited", func(t *testing.T) {
		for i, action := range []string{"login", "rule.updated", "digest.generated"} {
			e := AuditEntry{At: contractNow.Add(time.Duration(i) * time.Minute), Actor: "admin@corp.com", Action: action, Target: "t", IP: "10.0.0.1", Detail: "d"}
			if err := s.AddAudit(ctx, e); err != nil {
				t.Fatal(err)
			}
		}
		all, err := s.ListAudit(ctx, 10)
		if err != nil || len(all) != 3 || all[0].Action != "digest.generated" || all[2].Action != "login" {
			t.Fatalf("audit = %+v %v", all, err)
		}
		if all[0].IP != "10.0.0.1" || all[0].Target != "t" || all[0].Detail != "d" {
			t.Fatalf("audit fields lost: %+v", all[0])
		}
		if two, _ := s.ListAudit(ctx, 2); len(two) != 2 {
			t.Fatalf("limit ignored: %d", len(two))
		}
	})
}

// tokenContract holds the rules for account link tokens. The users u-admin and u-member exist.
func tokenContract(t *testing.T, s Store) {
	t.Helper()
	ctx := context.Background()
	issue := func(hash, user, purpose string, at time.Time, ttl time.Duration, void bool) bool {
		t.Helper()
		ok, err := s.IssueToken(ctx, TokenIssue{
			Token: Token{Hash: hash, UserID: user, Purpose: purpose, CreatedAt: at, ExpiresAt: at.Add(ttl)},
			Since: at.Add(-time.Hour), Max: 3, VoidEarlier: void,
		})
		if err != nil {
			t.Fatalf("issue %s: %v", hash, err)
		}
		return ok
	}
	consume := func(hash, purpose string, at time.Time) (string, error) {
		return s.ConsumeToken(ctx, hash, purpose, at)
	}
	refused := func(hash, purpose string, at time.Time, why string) {
		t.Helper()
		if _, err := consume(hash, purpose, at); !errors.Is(err, ErrNotFound) {
			t.Fatalf("%s: got %v, want ErrNotFound", why, err)
		}
	}

	issue("r1", "u-admin", PurposeResetPassword, contractNow, time.Hour, true)
	issue("v1", "u-admin", PurposeVerifyEmail, contractNow, time.Hour, false)
	refused("r1", PurposeVerifyEmail, contractNow, "the wrong purpose")
	refused("unknown", PurposeResetPassword, contractNow, "an unknown token")
	refused("r1", PurposeResetPassword, contractNow.Add(time.Hour), "an expired token")
	issue("r2", "u-admin", PurposeResetPassword, contractNow.Add(time.Minute), time.Hour, true)
	refused("r1", PurposeResetPassword, contractNow.Add(time.Minute), "a voided token")

	// The limit counts cancelled tokens and counts each purpose alone. It resets after the window.
	if !issue("r2b", "u-admin", PurposeResetPassword, contractNow.Add(90*time.Second), time.Hour, false) {
		t.Fatal("a verification token must not use the reset limit")
	}
	if issue("r3", "u-admin", PurposeResetPassword, contractNow.Add(2*time.Minute), time.Hour, true) {
		t.Fatal("a fourth mail within the hour must be refused")
	}
	if id, err := consume("r2", PurposeResetPassword, contractNow.Add(2*time.Minute)); err != nil || id != "u-admin" {
		t.Fatalf("a refused request must not void the live link: %q %v", id, err)
	}
	refused("r2", PurposeResetPassword, contractNow.Add(2*time.Minute), "a used token")
	if _, err := consume("v1", PurposeVerifyEmail, contractNow.Add(2*time.Minute)); err != nil {
		t.Fatalf("voiding reset links must not void verification links: %v", err)
	}
	if !issue("r4", "u-admin", PurposeResetPassword, contractNow.Add(2*time.Hour), time.Hour, true) {
		t.Fatal("the limit must free up after the window")
	}

	// Many uses at the same time: only one is successful.
	var wins atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := consume("r4", PurposeResetPassword, contractNow.Add(2*time.Hour)); err == nil {
				wins.Add(1)
			}
		}()
	}
	wg.Wait()
	if wins.Load() != 1 {
		t.Fatalf("a token was used %d times", wins.Load())
	}

	// Many issues at the same time: the store obeys the limit.
	var saved atomic.Int32
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			ok, err := s.IssueToken(ctx, TokenIssue{
				Token: Token{Hash: fmt.Sprintf("c%d", i), UserID: "u-member", Purpose: PurposeVerifyEmail, CreatedAt: contractNow, ExpiresAt: contractNow.Add(time.Hour)},
				Since: contractNow.Add(-time.Hour), Max: 3,
			})
			if err == nil && ok {
				saved.Add(1)
			}
		}(i)
	}
	wg.Wait()
	if saved.Load() != 3 {
		t.Fatalf("saved %d tokens, want 3", saved.Load())
	}

	// The store deletes old used or expired tokens and keeps live tokens.
	issue("live", "u-admin", PurposeVerifyEmail, contractNow.Add(5*time.Hour), 100*time.Hour, false)
	if err := s.DeleteStaleTokens(ctx, contractNow.Add(50*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err := consume("live", PurposeVerifyEmail, contractNow.Add(6*time.Hour)); err != nil {
		t.Fatalf("a live token was deleted: %v", err)
	}
	refused("c0", PurposeVerifyEmail, contractNow, "a deleted expired token")
}

func TestMemoryStoreContract(t *testing.T) { storeContract(t, NewMemoryStore()) }
