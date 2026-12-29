package server

import (
	"context"
	"errors"
	"fmt"
	"net/url"

	"github.com/agentpulse/notification-service/pkg/auth"
	"github.com/agentpulse/notification-service/pkg/delivery"
	"github.com/agentpulse/notification-service/pkg/notification"
	"github.com/agentpulse/notification-service/pkg/orgs"
)

// crossSiteCookieWarning is logged at start-up when AUTH_COOKIE_SAMESITE=none
// (milestone 45h, finding F12). The text is a constant: it never holds a
// setting's value, a secret or a cookie.
const crossSiteCookieWarning = "AUTH_COOKIE_SAMESITE=none: Safari and strict privacy settings block this cross-site session cookie, " +
	"so people cannot stay signed in. Put the console and the API on one site (for example console.<domain> and api.<domain>) " +
	"and set AUTH_COOKIE_SAMESITE=lax"

// oneSiteGuide is where the deployment guide explains the one-site set-up.
const oneSiteGuide = "docs/deployment.md#console-and-api-on-one-site"

// emailVerificationRequired is the AUTH_EMAIL_VERIFICATION value that turns on verification.
const emailVerificationRequired = "required"

// initAuth builds the account service, creates the first admin when asked to,
// and sets up single sign-on when it is configured.
func (s *Server) initAuth(ctx context.Context) error {
	if s.cfg.AuthCookieSameSite == "none" {
		s.logger.Warn(crossSiteCookieWarning, "guide", oneSiteGuide)
	}

	var store auth.Store = auth.NewMemoryStore()
	if s.sqlDB != nil {
		store = auth.NewPostgresStore(s.sqlDB)
	}
	s.accounts = store
	s.auth = auth.NewService(store, s.cfg.AuthSessionTTL).WithSignup(s.cfg.AuthSignup == "approval")

	s.initAccountMail()

	if s.cfg.AuthBootstrapEmail != "" {
		made, err := s.auth.Bootstrap(ctx, s.cfg.AuthBootstrapEmail, s.cfg.AuthBootstrapPassword)
		if err != nil {
			return fmt.Errorf("AUTH_BOOTSTRAP: %w", err)
		}
		if made {
			s.logger.Info("created the first admin account from AUTH_BOOTSTRAP_EMAIL")
		}
	}

	s.authSecret = []byte(s.cfg.AuthSecret)
	if len(s.authSecret) == 0 {
		s.authSecret = randomBytes(32)
		if s.cfg.OIDCClientID != "" {
			s.logger.Warn("AUTH_SECRET is not set; single sign-on in progress will fail if the service restarts or several replicas run")
		}
	}

	oidc, err := s.buildOIDC()
	if err != nil {
		return err
	}
	s.oidc = oidc
	return nil
}

// accountMailer sends account mail through the configured email provider.
type accountMailer struct{ provider delivery.Provider }

// Send implements auth.Mailer.
func (m accountMailer) Send(ctx context.Context, to, subject, text string) error {
	return m.provider.Send(ctx, notification.NotificationRequest{Title: subject, Message: text, EmailRecipients: []string{to}})
}

// initAccountMail turns on password reset and email verification.
// This needs an email provider and a console address.
func (s *Server) initAccountMail() {
	provider := emailProvider(s.cfg)
	console, err := url.Parse(s.cfg.ConsoleURL)
	usable := err == nil && (console.Scheme == "https" || console.Scheme == "http") && console.Host != ""
	if provider == nil || !usable {
		if s.cfg.AuthEmailVerification == emailVerificationRequired {
			s.logger.Warn("AUTH_EMAIL_VERIFICATION=required is ignored: it needs an email provider and an http or https CONSOLE_URL; " +
				"sign-ups are NOT asked to verify their address")
		}
		return
	}
	s.mailSender = auth.NewMailSender(accountMailer{provider}, s.logger)
	s.auth.WithAccountMail(auth.AccountMail{
		Sender: s.mailSender, ConsoleURL: s.cfg.ConsoleURL,
		RequireVerification: s.cfg.AuthEmailVerification == emailVerificationRequired,
	})
}

// drainMail waits for the account mail in the buffer, for a maximum of backgroundDrainTimeout.
func (s *Server) drainMail() {
	if s.mailSender == nil {
		return
	}
	if left := s.mailSender.Close(backgroundDrainTimeout); left > 0 {
		s.logger.Warn("shutdown did not send every account mail", "unsent", left)
	}
}

// buildOIDC returns nil when single sign-on is off. Microsoft Entra ID is a
// shortcut (ENTRA_TENANT_ID); any other OpenID Connect provider uses OIDC_ISSUER.
func (s *Server) buildOIDC() (*auth.OIDC, error) {
	cfg := s.cfg
	issuer, name := cfg.OIDCIssuer, cfg.OIDCName
	if issuer == "" && cfg.EntraTenantID != "" {
		issuer = auth.EntraIssuer(cfg.EntraTenantID)
		if name == "" {
			name = "Microsoft"
		}
	}
	if issuer == "" && cfg.OIDCClientID == "" {
		return nil, nil
	}
	if cfg.PublicURL == "" {
		return nil, errors.New("single sign-on needs PUBLIC_URL, the service's public address, to build the callback")
	}
	o, err := auth.NewOIDC(auth.OIDCConfig{
		Name: name, Issuer: issuer, ClientID: cfg.OIDCClientID, ClientSecret: cfg.OIDCClientSecret,
		RedirectURL: cfg.PublicURL + authPrefix + "/oidc/callback",
	})
	if err != nil {
		return nil, fmt.Errorf("single sign-on: %w", err)
	}
	s.logger.Info("single sign-on enabled", "provider", o.Name(), "callback", cfg.PublicURL+authPrefix+"/oidc/callback")
	return o, nil
}

// initOpenSignup turns on open sign-up for hosted workspaces (milestone 50, MVP path step 3). It
// needs HOSTED_MODE=on and single sign-on. A new person whose verified email has no account gets
// a hosted workspace of their own, until HOSTED_SIGNUP_LIMIT people have signed up.
func (s *Server) initOpenSignup() {
	if !s.cfg.HostedMode || s.oidc == nil || s.auth == nil || s.orgs == nil {
		return
	}
	limit := s.cfg.HostedSignupLimit
	s.auth.WithOpenSignup(func(ctx context.Context, u auth.User) error {
		_, err := s.orgs.SignUp(ctx, u.ID, u.Email, limit)
		if errors.Is(err, orgs.ErrSignupFull) {
			return auth.ErrSignupClosed
		}
		return err
	})
	s.logger.Info("open sign-up for hosted workspaces is on", "limit", limit)
}
