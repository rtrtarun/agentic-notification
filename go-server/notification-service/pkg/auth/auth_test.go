package auth

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"
)

var ctx = context.Background()

const goodPassword = "correct horse battery"

func newSvc() (*Service, *MemoryStore, *clockT) {
	store := NewMemoryStore()
	clk := &clockT{t: time.Date(2026, 6, 1, 9, 0, 0, 0, time.UTC)}
	return NewService(store, time.Hour).WithClock(clk.now), store, clk
}

type clockT struct{ t time.Time }

func (c *clockT) now() time.Time { return c.t }

func TestPasswordHashingAndChecks(t *testing.T) {
	h, err := HashPassword(goodPassword)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(h, "argon2id$") || strings.Contains(h, goodPassword) {
		t.Fatalf("hash = %q", h)
	}
	if !VerifyPassword(h, goodPassword) || VerifyPassword(h, goodPassword+"x") {
		t.Fatal("verify must accept only the right password")
	}
	h2, _ := HashPassword(goodPassword)
	if h == h2 {
		t.Fatal("salts must differ")
	}
	for _, bad := range []string{"", "argon2id$m=0,t=0,p=0$a$b", "bcrypt$x$y$z", "argon2id$m=1,t=1,p=1$!!$!!", "plain"} {
		if VerifyPassword(bad, goodPassword) {
			t.Fatalf("a malformed hash %q must never verify", bad)
		}
	}
	if CheckPassword("short") == nil || CheckPassword(strings.Repeat("a", 300)) == nil || CheckPassword(goodPassword) != nil {
		t.Fatal("password length rules")
	}
}

func TestBootstrapCreatesOnlyTheFirstAdmin(t *testing.T) {
	svc, _, _ := newSvc()
	if made, err := svc.Bootstrap(ctx, "Admin@Example.com", goodPassword); err != nil || !made {
		t.Fatalf("bootstrap = %v, %v", made, err)
	}
	if made, _ := svc.Bootstrap(ctx, "other@example.com", "another long password"); made {
		t.Fatal("a second bootstrap must do nothing, or a restart could reset a password")
	}
	users, _ := svc.Users(ctx)
	if len(users) != 1 || users[0].Email != "admin@example.com" || users[0].Role != RoleAdmin {
		t.Fatalf("users = %+v", users)
	}
	if _, err := svc.Bootstrap(ctx, "x", "y"); err != nil {
		t.Fatalf("with users present the arguments are not even read: %v", err)
	}
	empty, _, _ := newSvc()
	if _, err := empty.Bootstrap(ctx, "not-an-email", goodPassword); err == nil {
		t.Fatal("a bad bootstrap email must be rejected")
	}
}

func TestLoginStartsAndEndsASession(t *testing.T) {
	svc, store, clk := newSvc()
	svc.Bootstrap(ctx, "a@example.com", goodPassword)

	token, sess, user, err := svc.Login(ctx, " A@Example.com ", goodPassword, "1.2.3.4")
	if err != nil || user.Email != "a@example.com" || sess.CSRF == "" {
		t.Fatalf("login = %v %+v", err, user)
	}
	if _, err := store.SessionByHash(ctx, token); err == nil {
		t.Fatal("the raw token must not be what is stored")
	}
	if got, gotSess, err := svc.Authenticate(ctx, token); err != nil || got.ID != user.ID || gotSess.CSRF != sess.CSRF {
		t.Fatalf("authenticate = %v", err)
	}

	clk.t = clk.t.Add(2 * time.Hour)
	if _, _, err := svc.Authenticate(ctx, token); !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("an expired session must be refused: %v", err)
	}

	clk.t = clk.t.Add(-2 * time.Hour)
	svc.Logout(ctx, token)
	if _, _, err := svc.Authenticate(ctx, token); err == nil {
		t.Fatal("a logged-out session must be refused")
	}
	if _, _, err := svc.Authenticate(ctx, ""); err == nil {
		t.Fatal("no token")
	}
	if svc.Logout(ctx, "") != nil {
		t.Fatal("logging out without a session is not an error")
	}
}

func TestLoginErrorsDoNotRevealWhichAccountsExist(t *testing.T) {
	svc, _, _ := newSvc()
	svc.Bootstrap(ctx, "a@example.com", goodPassword)
	svc.CreateUser(ctx, "a", "sso@example.com", "", RoleMember, "") // no password
	off := true
	u, _ := svc.CreateUser(ctx, "a", "off@example.com", "", RoleMember, goodPassword)
	svc.UpdateUser(ctx, "a", u.ID, UserPatch{Disabled: &off})

	for _, c := range []struct{ email, pw string }{
		{"a@example.com", "wrong password here"}, {"nobody@example.com", goodPassword},
		{"sso@example.com", goodPassword}, {"off@example.com", goodPassword},
	} {
		if _, _, _, err := svc.Login(ctx, c.email, c.pw, "ip"); !errors.Is(err, ErrInvalidCredentials) {
			t.Errorf("%s: err = %v, want the same generic error", c.email, err)
		}
	}
}

func TestRepeatedFailuresLockTheAccountAndTheAddress(t *testing.T) {
	svc, _, clk := newSvc()
	svc.Bootstrap(ctx, "a@example.com", goodPassword)
	for i := 0; i < DefaultMaxFailures; i++ {
		svc.Login(ctx, "a@example.com", "wrong password here", "9.9.9.9")
	}
	if _, _, _, err := svc.Login(ctx, "a@example.com", goodPassword, "1.1.1.1"); !errors.Is(err, ErrLocked) {
		t.Fatalf("the right password must not get in while locked: %v", err)
	}
	if _, _, _, err := svc.Login(ctx, "other@example.com", goodPassword, "9.9.9.9"); errors.Is(err, ErrLocked) {
		t.Fatal("one account's typos must not lock a shared address for everyone")
	}
	// One address trying many accounts (spraying) is locked.
	for i := 0; i < DefaultMaxFailures*ipFactor; i++ {
		svc.Login(ctx, fmt.Sprintf("user%d@example.com", i), "wrong password here", "6.6.6.6")
	}
	if _, _, _, err := svc.Login(ctx, "fresh@example.com", goodPassword, "6.6.6.6"); !errors.Is(err, ErrLocked) {
		t.Fatalf("a spraying address must be refused for every email: %v", err)
	}
	clk.t = clk.t.Add(DefaultLockout + time.Second)
	if _, _, _, err := svc.Login(ctx, "a@example.com", goodPassword, "1.1.1.1"); err != nil {
		t.Fatalf("the lock must expire: %v", err)
	}
}

func TestASuccessfulLoginClearsTheFailureCount(t *testing.T) {
	svc, _, _ := newSvc()
	svc.Bootstrap(ctx, "a@example.com", goodPassword)
	for round := 0; round < 3; round++ {
		for i := 0; i < DefaultMaxFailures-1; i++ {
			svc.Login(ctx, "a@example.com", "wrong password here", "ip")
		}
		if _, _, _, err := svc.Login(ctx, "a@example.com", goodPassword, "ip"); err != nil {
			t.Fatalf("round %d: %v", round, err)
		}
	}
}

func TestUserManagementRules(t *testing.T) {
	svc, _, _ := newSvc()
	svc.Bootstrap(ctx, "root@example.com", goodPassword)
	users, _ := svc.Users(ctx)
	root := users[0]

	member, err := svc.CreateUser(ctx, "root", "m@example.com", "Mo", RoleMember, goodPassword)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CreateUser(ctx, "root", "M@example.com", "", RoleMember, ""); !errors.Is(err, ErrEmailTaken) {
		t.Fatalf("duplicate email = %v", err)
	}
	for _, bad := range []struct{ email, role, pw string }{
		{"nope", RoleMember, ""}, {"x@example.com", "owner", ""}, {"y@example.com", RoleMember, "short"},
	} {
		if _, err := svc.CreateUser(ctx, "root", bad.email, "", bad.role, bad.pw); err == nil {
			t.Errorf("%+v must be rejected", bad)
		}
	}

	member2, _ := svc.CreateUser(ctx, "root", "m2@example.com", "", RoleMember, "")
	_ = member2
	demote := RoleMember
	if _, err := svc.UpdateUser(ctx, "root", root.ID, UserPatch{Role: &demote}); !errors.Is(err, ErrLastAdmin) {
		t.Fatalf("demoting the last admin = %v", err)
	}
	off := true
	if _, err := svc.UpdateUser(ctx, "root", root.ID, UserPatch{Disabled: &off}); !errors.Is(err, ErrLastAdmin) {
		t.Fatalf("disabling the last admin = %v", err)
	}
	admin := RoleAdmin
	if _, err := svc.UpdateUser(ctx, "root", member.ID, UserPatch{Role: &admin}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.UpdateUser(ctx, "root", root.ID, UserPatch{Role: &demote}); err != nil {
		t.Fatalf("with a second admin the first can step down: %v", err)
	}
	if _, err := svc.UpdateUser(ctx, "root", "missing", UserPatch{}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing user = %v", err)
	}
	bogus := "owner"
	if _, err := svc.UpdateUser(ctx, "root", member.ID, UserPatch{Role: &bogus}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("bad role = %v", err)
	}
}

func TestDisablingOrChangingAPasswordEndsSessions(t *testing.T) {
	svc, _, _ := newSvc()
	svc.Bootstrap(ctx, "root@example.com", goodPassword)
	u, _ := svc.CreateUser(ctx, "root", "m@example.com", "", RoleMember, goodPassword)

	token, _, _, _ := svc.Login(ctx, "m@example.com", goodPassword, "ip")
	off := true
	svc.UpdateUser(ctx, "root", u.ID, UserPatch{Disabled: &off})
	if _, _, err := svc.Authenticate(ctx, token); err == nil {
		t.Fatal("a disabled account's session must end")
	}

	on := false
	svc.UpdateUser(ctx, "root", u.ID, UserPatch{Disabled: &on})
	token, _, _, _ = svc.Login(ctx, "m@example.com", goodPassword, "ip")
	pw := "a brand new password"
	svc.UpdateUser(ctx, "root", u.ID, UserPatch{Password: &pw})
	if _, _, err := svc.Authenticate(ctx, token); err == nil {
		t.Fatal("an admin password reset must end the account's sessions")
	}
	if _, _, _, err := svc.Login(ctx, "m@example.com", pw, "ip"); err != nil {
		t.Fatalf("the new password must work: %v", err)
	}
}

func TestChangePassword(t *testing.T) {
	svc, _, _ := newSvc()
	svc.Bootstrap(ctx, "root@example.com", goodPassword)
	users, _ := svc.Users(ctx)
	id := users[0].ID
	token, _, _, _ := svc.Login(ctx, "root@example.com", goodPassword, "ip")

	if err := svc.ChangePassword(ctx, id, "wrong current password", "a brand new password"); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("wrong current = %v", err)
	}
	if err := svc.ChangePassword(ctx, id, goodPassword, "short"); !errors.Is(err, ErrWeakPassword) {
		t.Fatalf("weak new = %v", err)
	}
	if err := svc.ChangePassword(ctx, id, goodPassword, "a brand new password"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.Authenticate(ctx, token); err == nil {
		t.Fatal("changing the password must end existing sessions")
	}
	if err := svc.ChangePassword(ctx, "missing", "x", "y"); err == nil {
		t.Fatal("unknown user")
	}
}

func TestFederatedLoginLinksProvisionsAndRefuses(t *testing.T) {
	svc, _, _ := newSvc()
	svc.Bootstrap(ctx, "root@corp.com", goodPassword)
	allowed := []string{"corp.com"}

	// An existing account is found by email and linked.
	_, _, u, err := svc.LoginFederated(ctx, "iss", "sub-1", "Root@Corp.com", true, "Root", nil, "ip")
	if err != nil || u.Email != "root@corp.com" || u.Role != RoleAdmin {
		t.Fatalf("link existing = %v %+v", err, u)
	}
	// After linking, the email may change at the provider: the subject still finds the account.
	if _, _, u2, err := svc.LoginFederated(ctx, "iss", "sub-1", "renamed@corp.com", true, "", nil, "ip"); err != nil || u2.ID != u.ID {
		t.Fatalf("by subject = %v", err)
	}
	// A new person is provisioned as a member only for an allowed domain.
	_, _, n, err := svc.LoginFederated(ctx, "iss", "sub-2", "new@corp.com", true, "New", allowed, "ip")
	if err != nil || n.Role != RoleMember {
		t.Fatalf("provision = %v %+v", err, n)
	}
	for _, c := range []struct {
		name, email string
		domains     []string
	}{
		{"domain not allowed", "evil@other.com", allowed}, {"empty allow-list", "new2@corp.com", nil},
		{"no email", "", allowed}, {"look-alike domain", "x@corp.com.evil.io", allowed},
	} {
		if _, _, _, err := svc.LoginFederated(ctx, "iss", "sub-"+c.name, c.email, true, "", c.domains, "ip"); !errors.Is(err, ErrNotAllowed) {
			t.Errorf("%s: err = %v", c.name, err)
		}
	}
	if _, _, _, err := svc.LoginFederated(ctx, "", "", "a@corp.com", true, "", allowed, "ip"); !errors.Is(err, ErrNotAllowed) {
		t.Fatalf("no issuer = %v", err)
	}
	off := true
	svc.UpdateUser(ctx, "root", n.ID, UserPatch{Disabled: &off})
	if _, _, _, err := svc.LoginFederated(ctx, "iss", "sub-2", "new@corp.com", true, "", allowed, "ip"); !errors.Is(err, ErrNotAllowed) {
		t.Fatalf("a disabled account must not sign in through SSO either: %v", err)
	}
}

func TestAuditRecordsActionsWithoutSecrets(t *testing.T) {
	svc, _, _ := newSvc()
	svc.Bootstrap(ctx, "root@example.com", goodPassword)
	svc.Login(ctx, "root@example.com", "wrong password here", "7.7.7.7")
	svc.Login(ctx, "root@example.com", goodPassword, "7.7.7.7")
	pw := "a brand new password"
	users, _ := svc.Users(ctx)
	svc.UpdateUser(ctx, "root", users[0].ID, UserPatch{Password: &pw})

	entries, _ := svc.Audit(ctx, 50)
	seen := map[string]bool{}
	for _, e := range entries {
		seen[e.Action] = true
		for _, secret := range []string{goodPassword, pw, "wrong password here", "argon2id"} {
			if strings.Contains(e.Detail+e.Target+e.Actor, secret) {
				t.Fatalf("audit entry leaks a secret: %+v", e)
			}
		}
	}
	for _, want := range []string{"user.created", "login.failed", "login", "user.updated"} {
		if !seen[want] {
			t.Errorf("missing audit action %q in %v", want, seen)
		}
	}
	if limited, _ := svc.Audit(ctx, 1); len(limited) != 1 {
		t.Fatal("audit limit")
	}
}

func TestValidCSRF(t *testing.T) {
	s := Session{CSRF: "abc"}
	if !ValidCSRF(s, "abc") || ValidCSRF(s, "abd") || ValidCSRF(s, "") || ValidCSRF(Session{}, "") {
		t.Fatal("csrf comparison")
	}
}

func TestLimiterBoundsMemory(t *testing.T) {
	l := NewLimiter(3, time.Minute)
	for i := 0; i < maxTracked+10; i++ {
		l.Fail("k" + string(rune(i%1000)) + strings.Repeat("x", i%7) + time.Duration(i).String())
	}
	if len(l.failures) > maxTracked {
		t.Fatalf("tracked %d keys", len(l.failures))
	}
}

func TestMemoryStoreDetails(t *testing.T) {
	st := NewMemoryStore()
	u := User{ID: "1", Email: "a@x.io", Role: RoleAdmin}
	if err := st.CreateUser(ctx, u); err != nil {
		t.Fatal(err)
	}
	if err := st.CreateUser(ctx, User{ID: "2", Email: "a@x.io"}); !errors.Is(err, ErrEmailTaken) {
		t.Fatalf("dup = %v", err)
	}
	if err := st.LinkIdentity(ctx, "nope", "i", "s"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("link unknown = %v", err)
	}
	if _, err := st.UserByIdentity(ctx, "i", "s"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("identity = %v", err)
	}
	if err := st.UpdateUser(ctx, User{ID: "zzz"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("update unknown = %v", err)
	}
	if n, _ := st.CountActiveAdmins(ctx); n != 1 {
		t.Fatalf("admins = %d", n)
	}
	for i := 0; i < maxMemoryAudit+5; i++ {
		st.AddAudit(ctx, AuditEntry{Action: "x"})
	}
	if got, _ := st.ListAudit(ctx, 0); len(got) != maxMemoryAudit {
		t.Fatalf("audit kept %d", len(got))
	}
}

func TestSignUpIsOffByDefault(t *testing.T) {
	svc, _, _ := newSvc()
	if err := svc.SignUp(ctx, "new@corp.com", "New", goodPassword, "1.2.3.4"); !errors.Is(err, ErrSignupDisabled) {
		t.Fatalf("got %v, want ErrSignupDisabled", err)
	}
	if svc.SignupEnabled() {
		t.Fatal("sign-up must be off unless switched on")
	}
}

func TestSignUpCreatesAPendingMemberWhoCannotSignInUntilApproved(t *testing.T) {
	svc, store, _ := newSvc()
	svc.WithSignup(true)
	if err := svc.SignUp(ctx, " New@Corp.com ", " Newbie ", goodPassword, "1.2.3.4"); err != nil {
		t.Fatal(err)
	}
	u, err := store.UserByEmail(ctx, "new@corp.com")
	if err != nil || u.Role != RoleMember || u.Status != StatusPending || u.Active() {
		t.Fatalf("a sign-up must be a pending member: %+v, %v", u, err)
	}
	if u.PasswordHash == "" || strings.Contains(u.PasswordHash, goodPassword) {
		t.Fatal("the password must be stored hashed")
	}
	if _, _, _, err := svc.Login(ctx, "new@corp.com", goodPassword, "1.2.3.4"); !errors.Is(err, ErrPendingApproval) {
		t.Fatalf("login before approval = %v, want ErrPendingApproval", err)
	}
	if _, _, _, err := svc.Login(ctx, "new@corp.com", "wrong password here", "1.2.3.4"); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("a wrong password must stay generic, got %v", err)
	}
	active := StatusActive
	if _, err := svc.UpdateUser(ctx, "admin@corp.com", u.ID, UserPatch{Status: &active}); err != nil {
		t.Fatal(err)
	}
	token, _, who, err := svc.Login(ctx, "new@corp.com", goodPassword, "1.2.3.4")
	if err != nil || token == "" || who.Email != "new@corp.com" {
		t.Fatalf("login after approval = %v, %v", who, err)
	}
}

func TestARejectedSignUpCannotSignIn(t *testing.T) {
	svc, store, _ := newSvc()
	svc.WithSignup(true)
	if err := svc.SignUp(ctx, "no@corp.com", "", goodPassword, "9.9.9.9"); err != nil {
		t.Fatal(err)
	}
	u, _ := store.UserByEmail(ctx, "no@corp.com")
	rejected := StatusRejected
	if _, err := svc.UpdateUser(ctx, "admin@corp.com", u.ID, UserPatch{Status: &rejected}); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := svc.Login(ctx, "no@corp.com", goodPassword, "9.9.9.9"); !errors.Is(err, ErrAccountRejected) {
		t.Fatalf("got %v, want ErrAccountRejected", err)
	}
	bad := "owner"
	if _, err := svc.UpdateUser(ctx, "admin@corp.com", u.ID, UserPatch{Status: &bad}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("a bad status must be refused, got %v", err)
	}
}

func TestSignUpDoesNotRevealExistingAccountsAndChangesNothing(t *testing.T) {
	svc, store, _ := newSvc()
	svc.WithSignup(true)
	if _, err := svc.CreateUser(ctx, "admin", "taken@corp.com", "", RoleAdmin, goodPassword); err != nil {
		t.Fatal(err)
	}
	if err := svc.SignUp(ctx, "taken@corp.com", "Intruder", "a different long password", "5.5.5.5"); err != nil {
		t.Fatalf("a repeat sign-up must look like success, got %v", err)
	}
	u, _ := store.UserByEmail(ctx, "taken@corp.com")
	if u.Role != RoleAdmin || !u.Active() || !VerifyPassword(u.PasswordHash, goodPassword) {
		t.Fatalf("an existing account must be untouched: %+v", u)
	}
}

func TestSignUpValidatesInputAndIsThrottledPerAddress(t *testing.T) {
	svc, _, _ := newSvc()
	svc.WithSignup(true)
	if err := svc.SignUp(ctx, "nope", "", goodPassword, "7.7.7.7"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("bad email: %v", err)
	}
	if err := svc.SignUp(ctx, "ok@corp.com", "", "short", "7.7.7.7"); !errors.Is(err, ErrWeakPassword) {
		t.Fatalf("weak password: %v", err)
	}
	var last error
	for i := 0; i < signupMaxPerWindow+2; i++ {
		last = svc.SignUp(ctx, fmt.Sprintf("u%d@corp.com", i), "", goodPassword, "8.8.8.8")
	}
	if !errors.Is(last, ErrTooManySignups) {
		t.Fatalf("one address must be throttled, got %v", last)
	}
	if err := svc.SignUp(ctx, "other@corp.com", "", goodPassword, "6.6.6.6"); err != nil {
		t.Fatalf("another address must not be affected: %v", err)
	}
}

func TestAPendingOrRejectedAccountNeverAuthenticatesASession(t *testing.T) {
	svc, store, _ := newSvc()
	if _, err := svc.CreateUser(ctx, "admin", "a@corp.com", "", RoleAdmin, goodPassword); err != nil {
		t.Fatal(err)
	}
	token, _, _, err := svc.Login(ctx, "a@corp.com", goodPassword, "1.1.1.1")
	if err != nil {
		t.Fatal(err)
	}
	u, _ := store.UserByEmail(ctx, "a@corp.com")
	u.Status = StatusPending
	_ = store.UpdateUser(ctx, u)
	if _, _, err := svc.Authenticate(ctx, token); !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("a session of a non-approved account must stop working, got %v", err)
	}
}

func TestAnAccountWithNoStatusCountsAsActive(t *testing.T) {
	if !(User{}).Active() || (User{Disabled: true}).Active() || (User{Status: StatusPending}).Active() || (User{Status: StatusRejected}).Active() {
		t.Fatal("empty status is active; disabled, pending and rejected are not")
	}
}

func TestAnUnverifiedEmailNeitherLinksNorCreatesAnAccount(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryStore()
	svc := NewService(store, 0)
	owner, err := svc.CreateUser(ctx, "system", "root@corp.com", "Root", RoleAdmin, "")
	if err != nil {
		t.Fatal(err)
	}
	allowed := []string{"corp.com"}

	for name, email := range map[string]string{"link": "root@corp.com", "create": "new@corp.com"} {
		if _, _, _, err := svc.LoginFederated(ctx, "iss", "sub-"+name, email, false, "", allowed, "ip"); !errors.Is(err, ErrNotAllowed) {
			t.Fatalf("%s with an unverified email = %v", name, err)
		}
		if _, err := store.UserByIdentity(ctx, "iss", "sub-"+name); !errors.Is(err, ErrNotFound) {
			t.Fatalf("%s: no identity may be linked: %v", name, err)
		}
	}
	if n, _ := store.CountUsers(ctx); n != 1 {
		t.Fatalf("users = %d, want 1", n)
	}
	entries, _ := svc.Audit(ctx, 10)
	refused := 0
	for _, e := range entries {
		if e.Action == "login.denied" && e.Detail == "email not verified by identity provider" {
			refused++
		}
	}
	if refused != 2 {
		t.Fatalf("audit = %+v", entries)
	}

	if _, _, u, err := svc.LoginFederated(ctx, "iss", "sub-root", "root@corp.com", true, "", nil, "ip"); err != nil || u.ID != owner.ID {
		t.Fatalf("a verified email must link: %v", err)
	}
	// A linked identity signs in as before, without a verified email.
	if _, _, u, err := svc.LoginFederated(ctx, "iss", "sub-root", "root@corp.com", false, "", nil, "ip"); err != nil || u.ID != owner.ID {
		t.Fatalf("a linked identity must still sign in: %v", err)
	}
}

// orderStore records the calls that change an account, in the order they happen.
type orderStore struct {
	Store
	calls []string
}

func (o *orderStore) SetPassword(ctx context.Context, userID, hash string) error {
	o.calls = append(o.calls, "SetPassword:"+hash)
	return o.Store.SetPassword(ctx, userID, hash)
}

func (o *orderStore) DeleteUserSessions(ctx context.Context, userID string) error {
	o.calls = append(o.calls, "DeleteUserSessions")
	return o.Store.DeleteUserSessions(ctx, userID)
}

func (o *orderStore) LinkIdentity(ctx context.Context, userID, issuer, subject string) error {
	o.calls = append(o.calls, "LinkIdentity")
	return o.Store.LinkIdentity(ctx, userID, issuer, subject)
}

func TestTheFirstLinkToAnAccountWithAPasswordRemovesThePasswordAndTheSessions(t *testing.T) {
	store := NewMemoryStore()
	rec := &orderStore{Store: store}
	svc := NewService(rec, time.Hour)
	victim, err := svc.CreateUser(ctx, "system", "ann@corp.com", "Ann", RoleMember, goodPassword)
	if err != nil {
		t.Fatal(err)
	}
	oldToken, _, _, err := svc.Login(ctx, "ann@corp.com", goodPassword, "ip")
	if err != nil {
		t.Fatal(err)
	}
	rec.calls = nil

	_, _, u, err := svc.LoginFederated(ctx, "iss", "sub-ann", "ann@corp.com", true, "", nil, "ip")
	if err != nil || u.ID != victim.ID {
		t.Fatalf("link = %+v, %v", u, err)
	}
	if want := []string{"SetPassword:", "DeleteUserSessions", "LinkIdentity"}; !reflect.DeepEqual(rec.calls, want) {
		t.Fatalf("order = %v, want %v", rec.calls, want)
	}
	if _, _, err := svc.Authenticate(ctx, oldToken); err == nil {
		t.Fatal("a session from before the link must end")
	}
	if _, _, _, err := svc.Login(ctx, "ann@corp.com", goodPassword, "ip"); err == nil {
		t.Fatal("the password must not sign in after the link")
	}
	stored, _ := store.UserByID(ctx, victim.ID)
	if stored.PasswordHash != "" {
		t.Fatal("the stored password hash must be empty")
	}
	entries, _ := svc.Audit(ctx, 20)
	linked := 0
	for _, e := range entries {
		if e.Action == "sso.linked" && e.Target == victim.ID {
			linked++
		}
	}
	if linked != 1 {
		t.Fatalf("sso.linked lines = %d, audit = %+v", linked, entries)
	}
	// The next sign-in is not a first link: the new session stays.
	tok, _, _, err := svc.LoginFederated(ctx, "iss", "sub-ann", "ann@corp.com", true, "", nil, "ip")
	if err != nil {
		t.Fatal(err)
	}
	rec.calls = nil
	if _, _, _, err := svc.LoginFederated(ctx, "iss", "sub-ann", "ann@corp.com", true, "", nil, "ip"); err != nil || len(rec.calls) != 0 {
		t.Fatalf("a linked identity changes no account data: %v %v", err, rec.calls)
	}
	if _, _, err := svc.Authenticate(ctx, tok); err != nil {
		t.Fatalf("a later sign-in must not end earlier SSO sessions: %v", err)
	}
}

func TestAFailedPasswordRemovalStopsTheLink(t *testing.T) {
	store := NewMemoryStore()
	svc := NewService(&failingSetPassword{Store: store}, time.Hour)
	if _, err := svc.CreateUser(ctx, "system", "cy@corp.com", "Cy", RoleMember, goodPassword); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := svc.LoginFederated(ctx, "iss", "sub-cy", "cy@corp.com", true, "", nil, "ip"); err == nil {
		t.Fatal("the link must fail when the password cannot be removed")
	}
	if _, err := store.UserByIdentity(ctx, "iss", "sub-cy"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no identity may be linked: %v", err)
	}
}

type failingSetPassword struct{ Store }

func (failingSetPassword) SetPassword(context.Context, string, string) error {
	return errors.New("store down")
}

// failingSessionEnd fails the first calls of DeleteUserSessions.
type failingSessionEnd struct {
	Store
	failures int
}

func (f *failingSessionEnd) DeleteUserSessions(ctx context.Context, userID string) error {
	if f.failures > 0 {
		f.failures--
		return errors.New("store down")
	}
	return f.Store.DeleteUserSessions(ctx, userID)
}

func TestAFailedSessionEndAfterPasswordRemovalStillEndsSessionsOnTheRetry(t *testing.T) {
	store := NewMemoryStore()
	svc := NewService(&failingSessionEnd{Store: store, failures: 1}, time.Hour)
	if _, err := svc.CreateUser(ctx, "system", "dee@corp.com", "Dee", RoleMember, goodPassword); err != nil {
		t.Fatal(err)
	}
	oldToken, _, _, err := svc.Login(ctx, "dee@corp.com", goodPassword, "ip")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := svc.LoginFederated(ctx, "iss", "sub-dee", "dee@corp.com", true, "", nil, "ip"); err == nil {
		t.Fatal("the link must fail when the sessions cannot end")
	}
	if _, err := store.UserByIdentity(ctx, "iss", "sub-dee"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no identity may be linked: %v", err)
	}
	// The password is already removed, so the retry must not skip the end of the sessions.
	if _, _, _, err := svc.LoginFederated(ctx, "iss", "sub-dee", "dee@corp.com", true, "", nil, "ip"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.Authenticate(ctx, oldToken); err == nil {
		t.Fatal("the old session must end on the retry")
	}
}

func TestTheLinkEndsSessionsEvenWhenTheAccountHasNoPassword(t *testing.T) {
	store := NewMemoryStore()
	svc := NewService(store, time.Hour)
	u, err := svc.CreateUser(ctx, "system", "eve@corp.com", "Eve", RoleMember, goodPassword)
	if err != nil {
		t.Fatal(err)
	}
	oldToken, _, _, err := svc.Login(ctx, "eve@corp.com", goodPassword, "ip")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetPassword(ctx, u.ID, ""); err != nil { // the state after a stopped link
		t.Fatal(err)
	}
	if _, _, _, err := svc.LoginFederated(ctx, "iss", "sub-eve", "eve@corp.com", true, "", nil, "ip"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.Authenticate(ctx, oldToken); err == nil {
		t.Fatal("a session from before the link must end")
	}
}

func TestALinkToADisabledAccountKeepsThePasswordAndTheSessionsAndDeniesTheLogin(t *testing.T) {
	store := NewMemoryStore()
	svc := NewService(store, time.Hour)
	u, err := svc.CreateUser(ctx, "system", "fay@corp.com", "Fay", RoleMember, goodPassword)
	if err != nil {
		t.Fatal(err)
	}
	disabled := true
	if _, err := svc.UpdateUser(ctx, "system", u.ID, UserPatch{Disabled: &disabled}); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := svc.LoginFederated(ctx, "iss", "sub-fay", "fay@corp.com", true, "", nil, "ip"); !errors.Is(err, ErrNotAllowed) {
		t.Fatalf("login = %v", err)
	}
	if stored, _ := store.UserByID(ctx, u.ID); stored.PasswordHash == "" {
		t.Fatal("a refused account must keep its password")
	}
	if _, err := store.UserByIdentity(ctx, "iss", "sub-fay"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a refused account must not be linked: %v", err)
	}
}

func TestTheAuditLineOfALinkHasNoTokenOrPassword(t *testing.T) {
	store := NewMemoryStore()
	svc := NewService(&failingSessionEnd{Store: store, failures: 1}, time.Hour)
	u, err := svc.CreateUser(ctx, "system", "gus@corp.com", "Gus", RoleMember, goodPassword)
	if err != nil {
		t.Fatal(err)
	}
	stored, _ := store.UserByID(ctx, u.ID)
	token, _, _, err := svc.Login(ctx, "gus@corp.com", goodPassword, "ip")
	if err != nil {
		t.Fatal(err)
	}
	_, _, _, _ = svc.LoginFederated(ctx, "iss", "sub-gus", "gus@corp.com", true, "", nil, "ip") // fails
	if _, _, _, err := svc.LoginFederated(ctx, "iss", "sub-gus", "gus@corp.com", true, "", nil, "ip"); err != nil {
		t.Fatal(err)
	}
	entries, _ := svc.Audit(ctx, 50)
	seen := map[string]bool{}
	for _, e := range entries {
		if e.Action != "sso.linked" && e.Action != "sso.link_failed" {
			continue
		}
		seen[e.Action] = true
		for _, secret := range []string{goodPassword, token, stored.PasswordHash, "sub-gus", "@"} {
			if strings.Contains(e.Detail, secret) || strings.Contains(e.Target, secret) {
				t.Fatalf("the audit line %q has %q", e.Action, secret)
			}
		}
	}
	if !seen["sso.linked"] || !seen["sso.link_failed"] {
		t.Fatalf("audit = %+v", entries)
	}
}
