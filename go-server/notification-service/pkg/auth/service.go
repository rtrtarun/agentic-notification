package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net/mail"
	"strings"
	"time"

	"github.com/agentpulse/notification-service/pkg/event"
)

// DefaultSessionTTL is how long a browser stays signed in.
const DefaultSessionTTL = 12 * time.Hour

// Errors the HTTP layer maps to status codes.
var (
	// ErrInvalidCredentials is deliberately the same for an unknown email, a wrong
	// password, a disabled account and an account with no password, so the
	// response never says which accounts exist.
	ErrInvalidCredentials = errors.New("incorrect email or password")
	ErrLocked             = errors.New("too many failed sign-ins; try again later")
	ErrInvalidInput       = errors.New("invalid input")
	ErrLastAdmin          = errors.New("there must be at least one enabled admin")
	ErrNotAllowed         = errors.New("this account is not allowed to sign in")
	// ErrSignupClosed means that open sign-up refused a new person: the deployment is full or
	// sign-up is closed.
	ErrSignupClosed    = errors.New("sign-up is closed")
	ErrUnauthenticated = errors.New("not signed in")
	// ErrPendingApproval is returned after a correct password for an account an
	// admin has not approved yet. It is only reachable with the right password, so
	// it does not reveal which emails exist.
	ErrPendingApproval = errors.New("your account is waiting for approval")
	// ErrAccountRejected is returned after a correct password for a rejected sign-up.
	ErrAccountRejected = errors.New("your sign-up was not approved")
	// ErrSignupDisabled is returned when self sign-up is switched off.
	ErrSignupDisabled = errors.New("sign-up is not available")
	// ErrTooManySignups is returned when one address asks for too many accounts.
	ErrTooManySignups = errors.New("too many sign-up requests; try again later")
)

// Sign-up throttle: one address may ask for this many accounts per window.
const (
	signupMaxPerWindow = 20
	signupWindow       = time.Hour
)

// Service is the use-case layer: sign-in, sessions and user management.
type Service struct {
	store   Store
	ttl     time.Duration
	now     func() time.Time
	limiter *Limiter
	// signup is true when people may ask for an account (approved by an admin).
	signup        bool
	signupLimiter *Limiter
	// mail holds the parts for account email links. The zero value turns the links off.
	mail AccountMail
	// linkRequests and linkUses limit link requests and link uses for each client address.
	linkRequests *Limiter
	linkUses     *Limiter
	// openSignup, when set, gives a new person from the identity provider a hosted workspace
	// (milestone 50, MVP path). See WithOpenSignup.
	openSignup OpenSignup
}

// OpenSignup prepares the hosted workspace of a new person before the account exists. It gets the
// account that will be saved. An error stops the sign-up, and no account is saved. Return
// ErrSignupClosed when the deployment cannot take more people.
type OpenSignup func(ctx context.Context, u User) error

// NewService builds a service. A zero ttl uses DefaultSessionTTL.
func NewService(store Store, ttl time.Duration) *Service {
	if ttl <= 0 {
		ttl = DefaultSessionTTL
	}
	return &Service{
		store: store, ttl: ttl, now: time.Now,
		limiter:       NewLimiter(DefaultMaxFailures, DefaultLockout),
		signupLimiter: NewLimiter(signupMaxPerWindow, signupWindow),
		linkRequests:  NewLimiter(linkRequestsPerWindow, linkWindow),
		linkUses:      NewLimiter(linkUsesPerWindow, linkWindow),
	}
}

// WithClock replaces the clock; for tests.
func (s *Service) WithClock(now func() time.Time) *Service {
	s.now = now
	s.limiter.now = now
	s.signupLimiter.now = now
	s.linkRequests.now = now
	s.linkUses.now = now
	return s
}

// WithSignup switches self sign-up on or off. When on, a new account is created
// pending and an admin must approve it before it can sign in or see anything.
func (s *Service) WithSignup(enabled bool) *Service {
	s.signup = enabled
	return s
}

// WithOpenSignup turns on open sign-up through the identity provider. A person whose verified
// email has no account, and whose domain is not in the allowed domains, gets a new account and a
// hosted workspace from prepare. Without it, such a person cannot sign in.
func (s *Service) WithOpenSignup(prepare OpenSignup) *Service {
	s.openSignup = prepare
	return s
}

// OpenSignupEnabled reports whether open sign-up through the identity provider is on.
func (s *Service) OpenSignupEnabled() bool { return s.openSignup != nil }

// SignupEnabled reports whether people may ask for an account.
func (s *Service) SignupEnabled() bool { return s.signup }

// WithLimiter replaces the login throttle.
func (s *Service) WithLimiter(l *Limiter) *Service {
	l.now = s.now
	s.limiter = l
	return s
}

// SessionTTL is the lifetime of a new session.
func (s *Service) SessionTTL() time.Duration { return s.ttl }

// HasUsers reports whether any account exists, so the console knows whether to offer sign-in.
func (s *Service) HasUsers(ctx context.Context) (bool, error) {
	n, err := s.store.CountUsers(ctx)
	return n > 0, err
}

// Bootstrap creates the first admin when there are no users. It does nothing
// otherwise, so a restart with the same settings cannot reset a password.
func (s *Service) Bootstrap(ctx context.Context, email, password string) (bool, error) {
	n, err := s.store.CountUsers(ctx)
	if err != nil || n > 0 {
		return false, err
	}
	if _, err := s.createUser(ctx, "system", email, "", RoleAdmin, password); err != nil {
		return false, fmt.Errorf("create first admin: %w", err)
	}
	return true, nil
}

// Login checks a password and starts a session. It returns the cookie token,
// which is shown once and never stored, only its hash.
func (s *Service) Login(ctx context.Context, email, password, ip string) (string, Session, User, error) {
	email = NormalizeEmail(email)
	if locked := s.limiter.Locked("email:"+email, "ip:"+ip); locked {
		s.audit(ctx, email, "login.locked", "", ip, "")
		return "", Session{}, User{}, ErrLocked
	}
	u, err := s.store.UserByEmail(ctx, email)
	hash := dummyHash
	if err == nil && u.PasswordHash != "" {
		hash = u.PasswordHash
	}
	ok := VerifyPassword(hash, password) && err == nil && u.PasswordHash != "" && !u.Disabled
	if !ok {
		s.limiter.Fail("email:"+email, "ip:"+ip)
		s.audit(ctx, email, "login.failed", "", ip, "")
		return "", Session{}, User{}, ErrInvalidCredentials
	}
	s.limiter.Reset("email:" + email)
	// This check comes after the password check. A person without the password learns nothing.
	if s.VerificationRequired() && !u.EmailVerified && u.Status != StatusRejected {
		s.audit(ctx, u.Email, "login.denied", "", ip, "email not verified")
		return "", Session{}, User{}, ErrEmailNotVerified
	}
	switch u.Status {
	case StatusPending:
		s.audit(ctx, u.Email, "login.denied", "", ip, "pending approval")
		return "", Session{}, User{}, ErrPendingApproval
	case StatusRejected:
		s.audit(ctx, u.Email, "login.denied", "", ip, "sign-up rejected")
		return "", Session{}, User{}, ErrAccountRejected
	}
	token, sess, err := s.startSession(ctx, u)
	if err != nil {
		return "", Session{}, User{}, err
	}
	s.audit(ctx, u.Email, "login", "", ip, "password")
	return token, sess, u, nil
}

// LoginFederated starts a session for a person an identity provider has
// already verified. The account is found by (issuer, subject). Without such a
// link, emailVerified must be true. The account is then found by email (and
// linked), or created as a member when the email's domain is on the allow-list.
// An empty allow-list never creates accounts.
func (s *Service) LoginFederated(ctx context.Context, issuer, subject, email string, emailVerified bool, name string, allowedDomains []string, ip string) (string, Session, User, error) {
	email = NormalizeEmail(email)
	if issuer == "" || subject == "" {
		return "", Session{}, User{}, ErrNotAllowed
	}
	u, err := s.store.UserByIdentity(ctx, issuer, subject)
	if errors.Is(err, ErrNotFound) {
		if _, perr := mail.ParseAddress(email); perr != nil {
			s.audit(ctx, email, "login.denied", "", ip, "no usable email from identity provider")
			return "", Session{}, User{}, ErrNotAllowed
		}
		// An unverified email must not give access to the account that has it, nor make a new one.
		if !emailVerified {
			s.audit(ctx, email, "login.denied", "", ip, "email not verified by identity provider")
			return "", Session{}, User{}, ErrNotAllowed
		}
		u, err = s.store.UserByEmail(ctx, email)
		if errors.Is(err, ErrNotFound) {
			switch {
			case domainAllowed(email, allowedDomains):
				u = User{ID: newID(), Email: email, Name: cleanName(name), Role: RoleMember, EmailVerified: true, CreatedAt: s.now()}
				if err = s.store.CreateUser(ctx, u); err != nil {
					return "", Session{}, User{}, err
				}
				s.audit(ctx, email, "user.provisioned", u.ID, ip, "from identity provider")
			case s.openSignup != nil:
				if u, err = s.signUpOpen(ctx, email, name, ip); err != nil {
					return "", Session{}, User{}, err
				}
			default:
				s.audit(ctx, email, "login.denied", "", ip, "domain not allowed")
				return "", Session{}, User{}, ErrNotAllowed
			}
		} else if err != nil {
			return "", Session{}, User{}, err
		}
		// A disabled, pending or rejected account is refused before any change: no link, no password removal.
		if !u.Active() {
			s.audit(ctx, u.Email, "login.denied", "", ip, "disabled or not approved")
			return "", Session{}, User{}, ErrNotAllowed
		}
		// A password on the account can belong to a different person who used this address.
		// The order is fixed: remove the password, end the sessions, then link. The sessions always end, also
		// without a password: a stopped earlier link can have removed the password and not ended the sessions.
		hadPassword := u.PasswordHash != ""
		if hadPassword {
			if err = s.store.SetPassword(ctx, u.ID, ""); err != nil {
				s.audit(ctx, u.Email, "sso.link_failed", u.ID, ip, "password removal failed")
				return "", Session{}, User{}, fmt.Errorf("remove password before link: %w", err)
			}
			u.PasswordHash = ""
		}
		if err = s.store.DeleteUserSessions(ctx, u.ID); err != nil {
			s.audit(ctx, u.Email, "sso.link_failed", u.ID, ip, "session end failed")
			return "", Session{}, User{}, fmt.Errorf("end sessions before link: %w", err)
		}
		if err = s.store.LinkIdentity(ctx, u.ID, issuer, subject); err != nil {
			s.audit(ctx, u.Email, "sso.link_failed", u.ID, ip, "link failed")
			return "", Session{}, User{}, err
		}
		detail := "identity provider linked; sessions ended"
		if hadPassword {
			detail = "identity provider linked; password removed and sessions ended"
		}
		s.audit(ctx, u.Email, "sso.linked", u.ID, ip, detail)
		// The provider verified the address. The account has no password after a link, so it is verified.
		if !u.EmailVerified && u.PasswordHash == "" {
			if err = s.store.SetEmailVerified(ctx, u.ID); err != nil {
				return "", Session{}, User{}, err
			}
			u.EmailVerified = true
		}
	} else if err != nil {
		return "", Session{}, User{}, err
	}
	if !u.Active() {
		s.audit(ctx, u.Email, "login.denied", "", ip, "disabled or not approved")
		return "", Session{}, User{}, ErrNotAllowed
	}
	token, sess, err := s.startSession(ctx, u)
	if err != nil {
		return "", Session{}, User{}, err
	}
	s.audit(ctx, u.Email, "login", "", ip, "sso")
	return token, sess, u, nil
}

// signUpOpen makes the account of a new person through open sign-up. The hosted workspace is
// prepared first, so a refused or failed sign-up never leaves an account that belongs to the
// deployment's own workspace.
func (s *Service) signUpOpen(ctx context.Context, email, name, ip string) (User, error) {
	key := "signup:" + ip
	if s.signupLimiter.Locked(key) {
		s.audit(ctx, email, "signup.throttled", "", ip, "")
		return User{}, ErrTooManySignups
	}
	s.signupLimiter.Fail(key) // every attempt counts, successful or not
	u := User{ID: newID(), Email: email, Name: cleanName(name), Role: RoleMember, EmailVerified: true, CreatedAt: s.now()}
	if err := s.openSignup(ctx, u); err != nil {
		if errors.Is(err, ErrSignupClosed) {
			s.audit(ctx, email, "signup.refused", "", ip, "hosted sign-up is full or closed")
			return User{}, ErrSignupClosed
		}
		return User{}, fmt.Errorf("prepare hosted workspace: %w", err)
	}
	if err := s.store.CreateUser(ctx, u); err != nil {
		return User{}, err
	}
	s.audit(ctx, email, "user.signup", u.ID, ip, "hosted workspace from identity provider")
	return u, nil
}

func domainAllowed(email string, allowed []string) bool {
	at := strings.LastIndex(email, "@")
	if at < 0 {
		return false
	}
	domain := email[at+1:]
	for _, d := range allowed {
		if strings.EqualFold(strings.TrimSpace(d), domain) {
			return true
		}
	}
	return false
}

func (s *Service) startSession(ctx context.Context, u User) (string, Session, error) {
	token, err := randomToken()
	if err != nil {
		return "", Session{}, err
	}
	csrf, err := randomToken()
	if err != nil {
		return "", Session{}, err
	}
	now := s.now()
	sess := Session{Hash: hashToken(token), UserID: u.ID, CSRF: csrf, CreatedAt: now, ExpiresAt: now.Add(s.ttl)}
	if err := s.store.CreateSession(ctx, sess); err != nil {
		return "", Session{}, err
	}
	// Opportunistic cleanup keeps the table small without a background job.
	_ = s.store.DeleteExpiredSessions(ctx, now)
	return token, sess, nil
}

// Authenticate resolves a cookie token to a signed-in, enabled user.
func (s *Service) Authenticate(ctx context.Context, token string) (User, Session, error) {
	if token == "" {
		return User{}, Session{}, ErrUnauthenticated
	}
	sess, err := s.store.SessionByHash(ctx, hashToken(token))
	if err != nil || !sess.ExpiresAt.After(s.now()) {
		return User{}, Session{}, ErrUnauthenticated
	}
	u, err := s.store.UserByID(ctx, sess.UserID)
	if err != nil || !u.Active() {
		return User{}, Session{}, ErrUnauthenticated
	}
	return u, sess, nil
}

// Logout ends one session.
func (s *Service) Logout(ctx context.Context, token string) error {
	if token == "" {
		return nil
	}
	return s.store.DeleteSession(ctx, hashToken(token))
}

// ValidCSRF compares a request's CSRF token with the session's, in constant time.
func ValidCSRF(sess Session, got string) bool {
	return sess.CSRF != "" && subtle.ConstantTimeCompare([]byte(sess.CSRF), []byte(got)) == 1
}

// CreateUser adds an account. actor is the email of the admin doing it.
func (s *Service) CreateUser(ctx context.Context, actor, email, name, role, password string) (User, error) {
	return s.createUser(ctx, actor, email, name, role, password)
}

func (s *Service) createUser(ctx context.Context, actor, email, name, role, password string) (User, error) {
	email = NormalizeEmail(email)
	if addr, err := mail.ParseAddress(email); err != nil || addr.Address != email {
		return User{}, fmt.Errorf("%w: a valid email is required", ErrInvalidInput)
	}
	if role != RoleAdmin && role != RoleMember {
		return User{}, fmt.Errorf("%w: role must be admin or member", ErrInvalidInput)
	}
	u := User{ID: newID(), Email: email, Name: cleanName(name), Role: role, Status: StatusActive, EmailVerified: true, CreatedAt: s.now()}
	if password != "" {
		if err := CheckPassword(password); err != nil {
			return User{}, err
		}
		hash, err := HashPassword(password)
		if err != nil {
			return User{}, err
		}
		u.PasswordHash = hash
	}
	if err := s.store.CreateUser(ctx, u); err != nil {
		return User{}, err
	}
	s.audit(ctx, actor, "user.created", u.ID, "", "role "+role)
	return u, nil
}

// SignUp records a request for an account. The account is created as a pending
// member with its password already hashed; it cannot sign in or see anything
// until an admin approves it. The caller learns nothing about whether the email
// already had an account: a repeat request succeeds silently and changes nothing.
// A bad email or password is reported, because that leaks nothing about others.
func (s *Service) SignUp(ctx context.Context, email, name, password, ip string) error {
	if !s.signup {
		return ErrSignupDisabled
	}
	key := "signup:" + ip
	if s.signupLimiter.Locked(key) {
		s.audit(ctx, NormalizeEmail(email), "signup.throttled", "", ip, "")
		return ErrTooManySignups
	}
	s.signupLimiter.Fail(key) // every attempt counts, successful or not
	email = NormalizeEmail(email)
	if addr, err := mail.ParseAddress(email); err != nil || addr.Address != email {
		return fmt.Errorf("%w: a valid email is required", ErrInvalidInput)
	}
	if err := CheckPassword(password); err != nil {
		return err
	}
	hash, err := HashPassword(password)
	if err != nil {
		return err
	}
	u := User{ID: newID(), Email: email, Name: cleanName(name), Role: RoleMember, PasswordHash: hash, Status: StatusPending,
		EmailVerified: !s.VerificationRequired(), CreatedAt: s.now()}
	if err := s.store.CreateUser(ctx, u); err != nil {
		if errors.Is(err, ErrEmailTaken) {
			s.audit(ctx, email, "signup.duplicate", "", ip, "")
			return nil
		}
		return err
	}
	s.audit(ctx, email, "signup.requested", u.ID, ip, "pending approval")
	// Save the account before the request for the mail.
	if s.VerificationRequired() {
		s.queueVerification(email)
	}
	return nil
}

// cleanName tidies a person's display name. U+0000 is removed because it cannot be stored.
func cleanName(name string) string {
	return strings.TrimSpace(event.StripNULString(name))
}

// UserPatch is a partial update; nil fields are left alone.
type UserPatch struct {
	Name     *string
	Role     *string
	Disabled *bool
	Password *string
	// Status approves (active) or rejects (rejected) an account. Changing it ends the person's sessions.
	Status *string
}

// UpdateUser changes an account. Demoting or disabling the last enabled admin
// is refused, and disabling an account or changing its password ends its sessions.
func (s *Service) UpdateUser(ctx context.Context, actor, id string, p UserPatch) (User, error) {
	u, err := s.store.UserByID(ctx, id)
	if err != nil {
		return User{}, err
	}
	wasActiveAdmin := u.Role == RoleAdmin && u.Active()
	endSessions := false
	if p.Name != nil {
		u.Name = cleanName(*p.Name)
	}
	if p.Role != nil {
		if *p.Role != RoleAdmin && *p.Role != RoleMember {
			return User{}, fmt.Errorf("%w: role must be admin or member", ErrInvalidInput)
		}
		u.Role = *p.Role
	}
	if p.Disabled != nil {
		endSessions = endSessions || (*p.Disabled && !u.Disabled)
		u.Disabled = *p.Disabled
	}
	if p.Status != nil {
		if *p.Status != StatusActive && *p.Status != StatusRejected {
			return User{}, fmt.Errorf("%w: status must be active or rejected", ErrInvalidInput)
		}
		if *p.Status != u.Status && (u.Status != "" || *p.Status != StatusActive) {
			endSessions = true
		}
		u.Status = *p.Status
	}
	if p.Password != nil {
		if err := CheckPassword(*p.Password); err != nil {
			return User{}, err
		}
		if u.PasswordHash, err = HashPassword(*p.Password); err != nil {
			return User{}, err
		}
		endSessions = true
	}
	if wasActiveAdmin && (u.Role != RoleAdmin || !u.Active()) {
		if n, err := s.store.CountActiveAdmins(ctx); err != nil {
			return User{}, err
		} else if n <= 1 {
			return User{}, ErrLastAdmin
		}
	}
	if err := s.store.UpdateUser(ctx, u); err != nil {
		return User{}, err
	}
	if endSessions {
		if err := s.store.DeleteUserSessions(ctx, u.ID); err != nil {
			return User{}, err
		}
	}
	s.audit(ctx, actor, "user.updated", u.ID, "", describePatch(p))
	return u, nil
}

func describePatch(p UserPatch) string {
	var parts []string
	if p.Name != nil {
		parts = append(parts, "name")
	}
	if p.Role != nil {
		parts = append(parts, "role "+*p.Role)
	}
	if p.Disabled != nil {
		parts = append(parts, fmt.Sprintf("disabled=%t", *p.Disabled))
	}
	if p.Status != nil {
		parts = append(parts, "status "+*p.Status)
	}
	if p.Password != nil {
		parts = append(parts, "password") // never the value
	}
	return strings.Join(parts, ", ")
}

// ChangePassword lets a person change their own password. Their other sessions end.
func (s *Service) ChangePassword(ctx context.Context, userID, current, next string) error {
	u, err := s.store.UserByID(ctx, userID)
	if err != nil {
		return err
	}
	if u.PasswordHash == "" || !VerifyPassword(u.PasswordHash, current) {
		s.audit(ctx, u.Email, "password.change.failed", "", "", "")
		return ErrInvalidCredentials
	}
	if err := CheckPassword(next); err != nil {
		return err
	}
	if u.PasswordHash, err = HashPassword(next); err != nil {
		return err
	}
	if err := s.store.UpdateUser(ctx, u); err != nil {
		return err
	}
	if err := s.store.DeleteUserSessions(ctx, u.ID); err != nil {
		return err
	}
	s.audit(ctx, u.Email, "password.changed", u.ID, "", "")
	return nil
}

// Users lists accounts.
func (s *Service) Users(ctx context.Context) ([]User, error) { return s.store.ListUsers(ctx) }

// Audit returns recent audit entries, newest first.
func (s *Service) Audit(ctx context.Context, limit int) ([]AuditEntry, error) {
	return s.store.ListAudit(ctx, limit)
}

// AuditEvent records an entry for an action taken elsewhere (for example an
// override), so the security log has one place. It never fails the caller.
func (s *Service) AuditEvent(ctx context.Context, actor, action, target, ip, detail string) {
	s.audit(ctx, actor, action, target, ip, detail)
}

// audit records an entry. A failure to write it must never block the action it describes.
func (s *Service) audit(ctx context.Context, actor, action, target, ip, detail string) {
	_ = s.store.AddAudit(ctx, AuditEntry{At: s.now(), Actor: actor, Action: action, Target: target, IP: ip, Detail: detail})
}

func newID() string {
	var b [12]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func randomToken() (string, error) {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b[:]), nil
}

func hashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}
