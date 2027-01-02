package auth

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/textproto"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	goodPass = "a perfectly long password"
	newPass  = "another perfectly long password"
)

type sentMail struct{ to, subject, text string }

// fakeMailer records mail. If block is set, Send waits until block closes.
type fakeMailer struct {
	mu    sync.Mutex
	mails []sentMail
	block chan struct{}
	err   error
}

func (f *fakeMailer) Send(ctx context.Context, to, subject, text string) error {
	if f.block != nil {
		select {
		case <-f.block:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.mails = append(f.mails, sentMail{to, subject, text})
	return f.err
}

type mailFixture struct {
	s      *Service
	mailer *fakeMailer
	sender *MailSender
	store  *MemoryStore
	now    time.Time
}

func newMailFixture(t *testing.T, required bool) *mailFixture {
	t.Helper()
	f := &mailFixture{mailer: &fakeMailer{}, store: NewMemoryStore(), now: contractNow}
	f.sender = NewMailSender(f.mailer, slog.New(slog.NewTextHandler(io.Discard, nil)))
	f.s = NewService(f.store, time.Hour).WithClock(func() time.Time { return f.now }).WithSignup(true).
		WithAccountMail(AccountMail{Sender: f.sender, ConsoleURL: "https://console.example/app/#/inbox", RequireVerification: required})
	t.Cleanup(func() { f.sender.Close(time.Second) })
	return f
}

// flush waits for all mail in the buffer. The fixture cannot send after this.
func (f *mailFixture) flush(t *testing.T) []sentMail {
	t.Helper()
	if left := f.sender.Close(5 * time.Second); left != 0 {
		t.Fatalf("%d mails were not sent", left)
	}
	f.mailer.mu.Lock()
	defer f.mailer.mu.Unlock()
	return f.mailer.mails
}

// wait returns after the sender sent n mails. It does not close the sender.
func (f *mailFixture) wait(t *testing.T, n int) sentMail {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		f.mailer.mu.Lock()
		if len(f.mailer.mails) >= n {
			m := f.mailer.mails[n-1]
			f.mailer.mu.Unlock()
			return m
		}
		f.mailer.mu.Unlock()
		if time.Now().After(deadline) {
			t.Fatalf("mail %d never came", n)
		}
		time.Sleep(time.Millisecond)
	}
}

var linkPattern = regexp.MustCompile(`https://console\.example/app/#/([a-z-]+)\?token=([A-Za-z0-9_-]+)`)

func tokenIn(t *testing.T, m sentMail, route string) string {
	t.Helper()
	found := linkPattern.FindStringSubmatch(m.text)
	if found == nil || found[1] != route {
		t.Fatalf("no %s link in %q", route, m.text)
	}
	return found[2]
}

func (f *mailFixture) user(t *testing.T, email, role string) User {
	t.Helper()
	u, err := f.s.CreateUser(context.Background(), "test", email, "", role, goodPass)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func TestResetMailGoesOnlyToAccountsThatCanUseIt(t *testing.T) {
	f := newMailFixture(t, false)
	ctx := context.Background()
	f.user(t, "active@corp.com", RoleMember)
	disabled := f.user(t, "disabled@corp.com", RoleMember)
	yes := true
	if _, err := f.s.UpdateUser(ctx, "test", disabled.ID, UserPatch{Disabled: &yes}); err != nil {
		t.Fatal(err)
	}
	rejected := f.user(t, "rejected@corp.com", RoleMember)
	no := StatusRejected
	if _, err := f.s.UpdateUser(ctx, "test", rejected.ID, UserPatch{Status: &no}); err != nil {
		t.Fatal(err)
	}
	if err := f.s.SignUp(ctx, "pending@corp.com", "", goodPass, "ip"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.CreateUser(ctx, "test", "sso@corp.com", "", RoleMember, ""); err != nil {
		t.Fatal(err)
	}

	for _, email := range []string{"unknown@corp.com", " Active@Corp.com ", "disabled@corp.com", "rejected@corp.com", "sso@corp.com", strings.Repeat("a", 400)} {
		if err := f.s.RequestReset(ctx, email, "ip"); err != nil {
			t.Fatalf("%s: %v", email, err)
		}
	}
	mails := f.flush(t)
	if len(mails) != 1 || mails[0].to != "active@corp.com" {
		t.Fatalf("mails = %+v, want one to the active account", mails)
	}
	tokenIn(t, mails[0], "reset-password")
}

// Person A signs up with the address of person B and does not verify it. B takes the account back.
func TestResetGivesASquattedAccountBackToTheMailboxOwner(t *testing.T) {
	const squatterPass, ownerPass = "the password of person A", "the password of person B"
	for name, required := range map[string]bool{"verification required": true, "verification off": false} {
		required := required
		t.Run(name, func(t *testing.T) {
			f := newMailFixture(t, required)
			ctx := context.Background()
			if err := f.s.SignUp(ctx, "b@corp.com", "A", squatterPass, "ip-a"); err != nil {
				t.Fatal(err)
			}
			sent := 0
			if required {
				sent = 1
				f.wait(t, sent)
				// A cannot use the limit of verification mails to stop the reset mail of B.
				for i := 0; i < MailsPerHour+1; i++ {
					if err := f.s.RequestVerification(ctx, "b@corp.com", "ip-a"); err != nil {
						t.Fatal(err)
					}
				}
				sent = MailsPerHour
				f.wait(t, sent)
			}
			if err := f.s.RequestReset(ctx, "b@corp.com", "ip-b"); err != nil {
				t.Fatal(err)
			}
			token := tokenIn(t, f.wait(t, sent+1), "reset-password")
			if err := f.s.ConfirmReset(ctx, token, ownerPass, "ip-b"); err != nil {
				t.Fatal(err)
			}
			u, err := f.store.UserByEmail(ctx, "b@corp.com")
			if err != nil || !u.EmailVerified || u.Status != StatusPending {
				t.Fatalf("after the reset: %+v %v, want verified and pending", u, err)
			}
			if _, _, _, err := f.s.Login(ctx, "b@corp.com", squatterPass, "ip-a"); !errors.Is(err, ErrInvalidCredentials) {
				t.Fatalf("the password of A: %v", err)
			}
			if _, _, _, err := f.s.Login(ctx, "b@corp.com", ownerPass, "ip-b"); !errors.Is(err, ErrPendingApproval) {
				t.Fatalf("the password of B: %v, want pending", err)
			}
		})
	}
}

// An admin approved the account of A, and A has a session. The reset of B ends it.
func TestResetEndsTheSessionOfASquatter(t *testing.T) {
	f := newMailFixture(t, true)
	ctx := context.Background()
	if err := f.s.SignUp(ctx, "b@corp.com", "A", goodPass, "ip-a"); err != nil {
		t.Fatal(err)
	}
	f.wait(t, 1)
	u, err := f.store.UserByEmail(ctx, "b@corp.com")
	if err != nil {
		t.Fatal(err)
	}
	active := StatusActive
	if _, err := f.s.UpdateUser(ctx, "admin", u.ID, UserPatch{Status: &active}); err != nil {
		t.Fatal(err)
	}
	// A can sign in to an unverified account only while verification is off.
	f.s.mail.RequireVerification = false
	session, _, _, err := f.s.Login(ctx, "b@corp.com", goodPass, "ip-a")
	if err != nil {
		t.Fatal(err)
	}
	f.s.mail.RequireVerification = true

	if err := f.s.RequestReset(ctx, "b@corp.com", "ip-b"); err != nil {
		t.Fatal(err)
	}
	if err := f.s.ConfirmReset(ctx, tokenIn(t, f.wait(t, 2), "reset-password"), newPass, "ip-b"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.s.Authenticate(ctx, session); !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("the session of A: %v", err)
	}
	if _, _, _, err := f.s.Login(ctx, "b@corp.com", goodPass, "ip-a"); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("the password of A: %v", err)
	}
	if _, _, got, err := f.s.Login(ctx, "b@corp.com", newPass, "ip-b"); err != nil || !got.EmailVerified {
		t.Fatalf("B signs in: %+v %v", got, err)
	}
}

func TestPasswordReset(t *testing.T) {
	f := newMailFixture(t, false)
	ctx := context.Background()
	f.user(t, "a@corp.com", RoleMember)
	session, _, _, err := f.s.Login(ctx, "a@corp.com", goodPass, "ip")
	if err != nil {
		t.Fatal(err)
	}
	ask := func(n int) string {
		t.Helper()
		if err := f.s.RequestReset(ctx, "a@corp.com", "ip"); err != nil {
			t.Fatal(err)
		}
		return tokenIn(t, f.wait(t, n), "reset-password")
	}

	first := ask(1)
	second := ask(2)
	if err := f.s.ConfirmReset(ctx, first, newPass, "ip"); !errors.Is(err, ErrInvalidLink) {
		t.Fatalf("a new link must void the earlier one: %v", err)
	}
	if err := f.s.ConfirmReset(ctx, second, "short", "ip"); !errors.Is(err, ErrWeakPassword) {
		t.Fatalf("weak password: %v", err)
	}
	if err := f.s.ConfirmReset(ctx, second, newPass, "ip"); err != nil {
		t.Fatalf("a refused password must not use up the link: %v", err)
	}
	if err := f.s.ConfirmReset(ctx, second, newPass, "ip"); !errors.Is(err, ErrInvalidLink) {
		t.Fatalf("second use: %v", err)
	}
	if _, _, err := f.s.Authenticate(ctx, session); !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("a reset must end sessions: %v", err)
	}
	if _, _, _, err := f.s.Login(ctx, "a@corp.com", newPass, "ip"); err != nil {
		t.Fatalf("the new password must work: %v", err)
	}
	if _, _, _, err := f.s.Login(ctx, "a@corp.com", goodPass, "ip"); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("the old password must not: %v", err)
	}
	entries, _ := f.s.Audit(ctx, 50)
	found := false
	for _, e := range entries {
		if e.Action == "password_reset" {
			found = true
			if e.Detail != "" {
				t.Fatalf("detail = %q, want empty", e.Detail)
			}
		}
	}
	if !found {
		t.Fatal("password_reset is not in the audit log")
	}

	third := ask(3)
	f.now = f.now.Add(ResetTokenTTL)
	if err := f.s.ConfirmReset(ctx, third, newPass, "ip"); !errors.Is(err, ErrInvalidLink) {
		t.Fatalf("an expired link: %v", err)
	}
	if err := f.s.ConfirmReset(ctx, "", newPass, "ip"); !errors.Is(err, ErrInvalidLink) {
		t.Fatalf("no token: %v", err)
	}
}

func TestResetRefusedWhenTheAccountWasDisabledAfterTheMail(t *testing.T) {
	f := newMailFixture(t, false)
	ctx := context.Background()
	u := f.user(t, "a@corp.com", RoleMember)
	if err := f.s.RequestReset(ctx, "a@corp.com", "ip"); err != nil {
		t.Fatal(err)
	}
	token := tokenIn(t, f.wait(t, 1), "reset-password")
	yes := true
	if _, err := f.s.UpdateUser(ctx, "test", u.ID, UserPatch{Disabled: &yes}); err != nil {
		t.Fatal(err)
	}
	if err := f.s.ConfirmReset(ctx, token, newPass, "ip"); !errors.Is(err, ErrInvalidLink) {
		t.Fatalf("got %v", err)
	}
}

func TestOnlyThreeMailsPerAccountPerHour(t *testing.T) {
	f := newMailFixture(t, false)
	ctx := context.Background()
	f.user(t, "a@corp.com", RoleMember)
	for i := 0; i < 5; i++ {
		if err := f.s.RequestReset(ctx, "a@corp.com", "ip"); err != nil {
			t.Fatalf("the limit must be silent: %v", err)
		}
	}
	if mails := f.flush(t); len(mails) != MailsPerHour {
		t.Fatalf("sent %d mails, want %d", len(mails), MailsPerHour)
	}
}

func TestLinkRequestsAreThrottledByAddress(t *testing.T) {
	f := newMailFixture(t, true)
	ctx := context.Background()
	for i := 0; i < linkRequestsPerWindow; i++ {
		if err := f.s.RequestReset(ctx, "x@corp.com", "10.0.0.1"); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.s.RequestVerification(ctx, "y@corp.com", "10.0.0.1"); !errors.Is(err, ErrTooManyRequests) {
		t.Fatalf("got %v", err)
	}
	if err := f.s.RequestReset(ctx, "x@corp.com", "10.0.0.2"); err != nil {
		t.Fatalf("another address: %v", err)
	}
	for i := 0; i < linkUsesPerWindow; i++ {
		_ = f.s.ConfirmReset(ctx, "nope", newPass, "10.0.0.1")
	}
	if err := f.s.Verify(ctx, "nope", "10.0.0.1"); !errors.Is(err, ErrTooManyRequests) {
		t.Fatalf("uses: %v", err)
	}
}

func TestEmailVerification(t *testing.T) {
	f := newMailFixture(t, true)
	ctx := context.Background()
	if err := f.s.SignUp(ctx, "new@corp.com", "New", goodPass, "ip"); err != nil {
		t.Fatal(err)
	}
	token := tokenIn(t, f.wait(t, 1), "verify-email")

	if _, _, _, err := f.s.Login(ctx, "new@corp.com", "a wrong but long password", "ip"); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("a wrong password must stay generic: %v", err)
	}
	if _, _, _, err := f.s.Login(ctx, "new@corp.com", goodPass, "ip"); !errors.Is(err, ErrEmailNotVerified) {
		t.Fatalf("got %v, want unverified", err)
	}
	// A new sign-up is pending. It can ask for a new link.
	if err := f.s.RequestVerification(ctx, "new@corp.com", "ip"); err != nil {
		t.Fatal(err)
	}
	f.wait(t, 2)
	if err := f.s.ConfirmReset(ctx, token, newPass, "ip"); !errors.Is(err, ErrInvalidLink) {
		t.Fatalf("a verification link must not reset a password: %v", err)
	}
	if err := f.s.Verify(ctx, token, "ip"); err != nil {
		t.Fatal(err)
	}
	if err := f.s.Verify(ctx, token, "ip"); !errors.Is(err, ErrInvalidLink) {
		t.Fatalf("second use: %v", err)
	}
	// The account is verified. Now it waits for an admin.
	if _, _, _, err := f.s.Login(ctx, "new@corp.com", goodPass, "ip"); !errors.Is(err, ErrPendingApproval) {
		t.Fatalf("got %v, want pending", err)
	}
	if err := f.s.RequestVerification(ctx, "new@corp.com", "ip"); err != nil {
		t.Fatal(err)
	}
	if mails := f.flush(t); len(mails) != 2 {
		t.Fatalf("a verified account gets no more links: %d mails", len(mails))
	}
}

func TestAdminCreatedBootstrapAndSSOAccountsAreVerified(t *testing.T) {
	f := newMailFixture(t, true)
	ctx := context.Background()
	if _, err := f.s.Bootstrap(ctx, "boot@corp.com", goodPass); err != nil {
		t.Fatal(err)
	}
	f.user(t, "made@corp.com", RoleMember)
	_, _, sso, err := f.s.LoginFederated(ctx, "https://idp", "sub", "sso@corp.com", true, "S", []string{"corp.com"}, "ip")
	if err != nil {
		t.Fatal(err)
	}
	for _, email := range []string{"boot@corp.com", "made@corp.com", sso.Email} {
		u, err := f.store.UserByEmail(ctx, email)
		if err != nil || !u.EmailVerified {
			t.Fatalf("%s: %+v %v", email, u, err)
		}
	}
}

func TestFeaturesAreOffWithoutMail(t *testing.T) {
	s := NewService(NewMemoryStore(), time.Hour).WithSignup(true)
	ctx := context.Background()
	for name, err := range map[string]error{
		"reset": s.RequestReset(ctx, "a@corp.com", "ip"), "confirm": s.ConfirmReset(ctx, "t", newPass, "ip"),
	} {
		if !errors.Is(err, ErrResetUnavailable) {
			t.Fatalf("%s: %v", name, err)
		}
	}
	for name, err := range map[string]error{
		"resend": s.RequestVerification(ctx, "a@corp.com", "ip"), "verify": s.Verify(ctx, "t", "ip"),
	} {
		if !errors.Is(err, ErrVerificationOff) {
			t.Fatalf("%s: %v", name, err)
		}
	}
	if err := s.SignUp(ctx, "a@corp.com", "", goodPass, "ip"); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := s.Login(ctx, "a@corp.com", goodPass, "ip"); !errors.Is(err, ErrPendingApproval) {
		t.Fatalf("got %v", err)
	}
}

type safeBuffer struct {
	mu sync.Mutex
	b  strings.Builder
}

func (s *safeBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func TestMailFailureIsLoggedWithoutAddressOrLink(t *testing.T) {
	logs := &safeBuffer{}
	mailer := &fakeMailer{err: &textproto.Error{Code: 550, Msg: "user secret@corp.com unknown"}}
	sender := NewMailSender(mailer, slog.New(slog.NewTextHandler(logs, nil)))
	s := NewService(NewMemoryStore(), time.Hour).WithAccountMail(AccountMail{Sender: sender, ConsoleURL: "https://console.example"})
	ctx := context.Background()
	if _, err := s.CreateUser(ctx, "test", "secret@corp.com", "", RoleMember, goodPass); err != nil {
		t.Fatal(err)
	}
	if err := s.RequestReset(ctx, "secret@corp.com", "ip"); err != nil {
		t.Fatal(err)
	}
	sender.Close(5 * time.Second)
	out := logs.b.String()
	if !strings.Contains(out, "account mail failed") || !strings.Contains(out, "smtp_code=550") {
		t.Fatalf("log = %q", out)
	}
	for _, never := range []string{"secret@corp.com", "token=", "console.example"} {
		if strings.Contains(out, never) {
			t.Fatalf("%q is in the log: %q", never, out)
		}
	}
}

func TestSenderIsBoundedAndCloseGivesUp(t *testing.T) {
	mailer := &fakeMailer{block: make(chan struct{})}
	sender := NewMailSender(mailer, slog.New(slog.NewTextHandler(io.Discard, nil)))
	for i := 0; i < mailQueueSize*2; i++ {
		sender.enqueue(PurposeResetPassword, func(ctx context.Context) error { return sender.send(ctx, "a", "s", "t") })
	}
	if left := sender.Close(10 * time.Millisecond); left == 0 || left > mailQueueSize {
		t.Fatalf("left = %d", left)
	}
	sender.enqueue(PurposeResetPassword, func(context.Context) error { return nil }) // has no effect after Close
	sender.Close(time.Second)
}

func TestAnSSOLinkVerifiesTheAccountAndRemovesAnyPassword(t *testing.T) {
	f := newMailFixture(t, true)
	ctx := context.Background()
	if err := f.store.CreateUser(ctx, User{ID: "u1", Email: "plain@corp.com", Role: RoleMember, Status: StatusActive}); err != nil {
		t.Fatal(err)
	}
	// Another person signed up with this address and chose the password. An admin approved it.
	if err := f.store.CreateUser(ctx, User{ID: "u2", Email: "taken@corp.com", Role: RoleMember, Status: StatusActive, PasswordHash: mustHash(t, goodPass)}); err != nil {
		t.Fatal(err)
	}

	for email, want := range map[string]bool{"plain@corp.com": true, "taken@corp.com": true} {
		_, _, got, err := f.s.LoginFederated(ctx, "https://idp", "sub-"+email, email, true, "", nil, "ip")
		if err != nil || got.EmailVerified != want {
			t.Fatalf("%s: verified = %t, %v", email, got.EmailVerified, err)
		}
		if u, err := f.store.UserByEmail(ctx, email); err != nil || u.EmailVerified != want {
			t.Fatalf("%s: stored %+v, %v", email, u, err)
		}
	}
	if u, _ := f.store.UserByEmail(ctx, "taken@corp.com"); u.PasswordHash != "" {
		t.Fatal("the link must remove the password")
	}
	if _, _, _, err := f.s.Login(ctx, "taken@corp.com", goodPass, "ip"); err == nil {
		t.Fatal("the removed password must not sign in")
	}
}

func mustHash(t *testing.T, password string) string {
	t.Helper()
	hash, err := HashPassword(password)
	if err != nil {
		t.Fatal(err)
	}
	return hash
}

func TestAResetAfterTheLinkDoesNotRestorePasswordSignIn(t *testing.T) {
	f := newMailFixture(t, false)
	ctx := context.Background()
	if err := f.store.CreateUser(ctx, User{ID: "u1", Email: "back@corp.com", Role: RoleMember, Status: StatusActive, PasswordHash: mustHash(t, goodPass)}); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := f.s.LoginFederated(ctx, "https://idp", "sub-back", "back@corp.com", true, "", nil, "ip"); err != nil {
		t.Fatal(err)
	}
	if err := f.s.RequestReset(ctx, "back@corp.com", "ip"); err != nil {
		t.Fatal(err)
	}
	// An account without a password cannot reset (canReset), so no mail goes out.
	if mails := f.flush(t); len(mails) != 0 {
		t.Fatalf("mails = %d, want 0", len(mails))
	}
	// An admin can set a password again.
	newPass := "a new password after the link"
	if _, err := f.s.UpdateUser(ctx, "admin", "u1", UserPatch{Password: &newPass}); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := f.s.Login(ctx, "back@corp.com", newPass, "ip"); err != nil {
		t.Fatalf("password sign-in must work after an admin sets a password: %v", err)
	}
}
