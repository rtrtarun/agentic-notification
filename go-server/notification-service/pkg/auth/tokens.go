package auth

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"
)

// The purposes of an account email token. The database also allows "invite".
// Milestone 50 will use it for organisation invites.
const (
	PurposeVerifyEmail   = "verify_email"
	PurposeResetPassword = "reset_password"
)

// Lifetimes and limits of account email links.
const (
	// ResetTokenTTL is how long a password reset link works.
	ResetTokenTTL = 30 * time.Minute
	// VerifyTokenTTL is how long an email verification link works.
	VerifyTokenTTL = 48 * time.Hour
	// MailsPerHour is the maximum number of mails of one purpose that one account gets in one hour.
	// Thus requests for verification links cannot stop a password reset.
	// The service ignores more requests and tells nobody.
	MailsPerHour = 3
	// TokenRetention is the time that the store keeps a used or expired token.
	TokenRetention = 7 * 24 * time.Hour

	mailWindow = time.Hour
	// The limits for one client address in one hour: link requests and link uses.
	linkRequestsPerWindow = 20
	linkUsesPerWindow     = 20
	linkWindow            = time.Hour
	// maxEmailLength is the longest address that a mail server accepts. A longer address gets no mail.
	maxEmailLength = 320
)

// The errors of the account email links. The HTTP layer changes them to status codes.
var (
	ErrResetUnavailable = errors.New("password reset is not configured")
	ErrVerificationOff  = errors.New("email verification is off")
	ErrInvalidLink      = errors.New("this link is invalid or has expired")
	ErrTooManyRequests  = errors.New("too many requests; try again later")
	ErrEmailNotVerified = errors.New("verify your email address before you sign in")
)

// Token is one account email link. Hash is the SHA-256 of the token in the link.
// A person who reads the database cannot use the links.
type Token struct {
	Hash      string
	UserID    string
	Purpose   string
	ExpiresAt time.Time
	CreatedAt time.Time
}

// TokenIssue tells the store to save a token, if the account is below its mail limit.
type TokenIssue struct {
	Token Token
	// Since and Max are the limit. The store saves no token if the account has Max tokens after Since.
	Since time.Time
	Max   int
	// VoidEarlier cancels the older unused tokens of the same account and purpose.
	VoidEarlier bool
}

// AccountMail holds the parts that password reset and email verification use.
// Both features are off without a sender and a console address.
type AccountMail struct {
	Sender *MailSender
	// ConsoleURL is the address of the console. The links open it.
	ConsoleURL string
	// RequireVerification makes a self sign-up verify its address before it can sign in.
	RequireVerification bool
}

func (a AccountMail) enabled() bool { return a.Sender != nil && a.ConsoleURL != "" }

// WithAccountMail turns on password reset. It turns on email verification if the setting is "required".
// The console address must be absolute. The function removes a last slash and a fragment.
func (s *Service) WithAccountMail(a AccountMail) *Service {
	base, _, _ := strings.Cut(a.ConsoleURL, "#")
	a.ConsoleURL = strings.TrimRight(base, "/")
	s.mail = a
	return s
}

// PasswordResetEnabled tells if a person can ask for a password reset link.
func (s *Service) PasswordResetEnabled() bool { return s.mail.enabled() }

// VerificationRequired tells if a self sign-up must verify its email address.
func (s *Service) VerificationRequired() bool { return s.mail.enabled() && s.mail.RequireVerification }

// link makes the console address of a token. The token is in the fragment.
// Thus the host of the console and the Referer header never get it.
func (s *Service) link(route, token string) string {
	return s.mail.ConsoleURL + "/#/" + route + "?token=" + url.QueryEscape(token)
}

// RequestReset asks for a password reset link. The answer and its time are the same for each email.
// The service finds the account and sends the mail after the answer.
func (s *Service) RequestReset(_ context.Context, email, ip string) error {
	if !s.PasswordResetEnabled() {
		return ErrResetUnavailable
	}
	if err := s.countRequest(s.linkRequests, ip); err != nil {
		return err
	}
	email = NormalizeEmail(email)
	if len(email) > maxEmailLength {
		return nil
	}
	s.mail.Sender.enqueue(PurposeResetPassword, func(ctx context.Context) error { return s.mailReset(ctx, email) })
	return nil
}

// RequestVerification asks for a new verification link. It never tells if the email has an account.
func (s *Service) RequestVerification(_ context.Context, email, ip string) error {
	if !s.VerificationRequired() {
		return ErrVerificationOff
	}
	if err := s.countRequest(s.linkRequests, ip); err != nil {
		return err
	}
	s.queueVerification(NormalizeEmail(email))
	return nil
}

func (s *Service) queueVerification(email string) {
	if len(email) > maxEmailLength {
		return
	}
	s.mail.Sender.enqueue(PurposeVerifyEmail, func(ctx context.Context) error { return s.mailVerification(ctx, email) })
}

func (s *Service) countRequest(l *Limiter, ip string) error {
	key := "link:" + ip
	if l.Locked(key) {
		return ErrTooManyRequests
	}
	l.Fail(key) // the limit counts each request
	return nil
}

// canReset tells if a password reset can change the account. A pending account can reset.
// Thus the owner of a mailbox can take back an account that a different person made with that address.
// A disabled or rejected account and an account without a password (single sign-on only) cannot reset.
func canReset(u User) bool {
	return !u.Disabled && u.Status != StatusRejected && u.PasswordHash != ""
}

// mailReset sends a reset link. It sends nothing to an unknown address.
// It also sends nothing to an account that canReset refuses.
func (s *Service) mailReset(ctx context.Context, email string) error {
	u, err := s.store.UserByEmail(ctx, email)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if !canReset(u) {
		return nil
	}
	token, err := s.issueToken(ctx, u.ID, PurposeResetPassword, ResetTokenTTL, true)
	if err != nil || token == "" {
		return err
	}
	return s.mail.Sender.send(ctx, u.Email, "Reset your password",
		"Someone asked to reset the password of your account. To set a new password, open this link:\n\n"+
			s.link("reset-password", token)+
			"\n\nThe link works once, for 30 minutes. If you did not ask for it, do nothing. Your password does not change.")
}

// mailVerification sends a verification link to an account that is not verified.
// A new sign-up is pending. Thus pending accounts also get the link.
func (s *Service) mailVerification(ctx context.Context, email string) error {
	u, err := s.store.UserByEmail(ctx, email)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if u.EmailVerified || u.Disabled || u.Status == StatusRejected || u.PasswordHash == "" {
		return nil
	}
	token, err := s.issueToken(ctx, u.ID, PurposeVerifyEmail, VerifyTokenTTL, false)
	if err != nil || token == "" {
		return err
	}
	return s.mail.Sender.send(ctx, u.Email, "Verify your email address",
		"Someone asked for an account with this email address. To verify the address, open this link:\n\n"+
			s.link("verify-email", token)+
			"\n\nThe link works once, for 48 hours. If you did not ask for an account, do nothing.")
}

// issueToken saves a new token and returns it. It returns "" if the account is at its mail limit.
func (s *Service) issueToken(ctx context.Context, userID, purpose string, ttl time.Duration, voidEarlier bool) (string, error) {
	token, err := randomToken()
	if err != nil {
		return "", err
	}
	now := s.now()
	saved, err := s.store.IssueToken(ctx, TokenIssue{
		Token: Token{Hash: hashToken(token), UserID: userID, Purpose: purpose, CreatedAt: now, ExpiresAt: now.Add(ttl)},
		Since: now.Add(-mailWindow), Max: MailsPerHour, VoidEarlier: voidEarlier,
	})
	if err != nil || !saved {
		return "", err
	}
	return token, nil
}

// ConfirmReset sets a new password with a reset token and ends all sessions of the person.
// The link proves the address, so the account becomes verified. An admin approval stays necessary.
// If the password does not obey the rules, the token stays usable.
func (s *Service) ConfirmReset(ctx context.Context, token, password, ip string) error {
	if !s.PasswordResetEnabled() {
		return ErrResetUnavailable
	}
	if err := s.countRequest(s.linkUses, ip); err != nil {
		return err
	}
	if err := CheckPassword(password); err != nil {
		return err
	}
	u, err := s.consume(ctx, token, PurposeResetPassword)
	if err != nil {
		return err
	}
	if !canReset(u) {
		return ErrInvalidLink
	}
	hash, err := HashPassword(password)
	if err != nil {
		return err
	}
	if err := s.store.SetPassword(ctx, u.ID, hash); err != nil {
		return fmt.Errorf("set the new password: %w", err)
	}
	if err := s.store.DeleteUserSessions(ctx, u.ID); err != nil {
		return fmt.Errorf("end sessions after a password reset: %w", err)
	}
	// The password and the sessions change first. A failure here leaves no access for an old password.
	if err := s.store.SetEmailVerified(ctx, u.ID); err != nil {
		return fmt.Errorf("mark the email verified after a password reset: %w", err)
	}
	s.audit(ctx, u.Email, "password_reset", u.ID, ip, "")
	return nil
}

// Verify uses a verification token to mark the email address of an account as verified.
func (s *Service) Verify(ctx context.Context, token, ip string) error {
	if !s.VerificationRequired() {
		return ErrVerificationOff
	}
	if err := s.countRequest(s.linkUses, ip); err != nil {
		return err
	}
	u, err := s.consume(ctx, token, PurposeVerifyEmail)
	if err != nil {
		return err
	}
	if err := s.store.SetEmailVerified(ctx, u.ID); err != nil {
		return fmt.Errorf("mark the email verified: %w", err)
	}
	s.audit(ctx, u.Email, "email_verified", u.ID, ip, "")
	return nil
}

// consume uses a token one time and returns its account.
// An unknown, used or expired token gives ErrInvalidLink.
func (s *Service) consume(ctx context.Context, token, purpose string) (User, error) {
	if token == "" {
		return User{}, ErrInvalidLink
	}
	userID, err := s.store.ConsumeToken(ctx, hashToken(token), purpose, s.now())
	if errors.Is(err, ErrNotFound) {
		return User{}, ErrInvalidLink
	}
	if err != nil {
		return User{}, fmt.Errorf("use the link: %w", err)
	}
	u, err := s.store.UserByID(ctx, userID)
	if errors.Is(err, ErrNotFound) {
		return User{}, ErrInvalidLink
	}
	return u, err
}

// PurgeTokens deletes each token that was used or expired more than TokenRetention ago.
func (s *Service) PurgeTokens(ctx context.Context) error {
	return s.store.DeleteStaleTokens(ctx, s.now().Add(-TokenRetention))
}
