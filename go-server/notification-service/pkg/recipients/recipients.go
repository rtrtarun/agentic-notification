// Package recipients finds the addresses of one person at the time of sending. It serves
// console people (tenant "default", from their account) and app users (from their contact).
// It does not store an address. No error holds an address.
package recipients

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/agentpulse/notification-service/pkg/auth"
	"github.com/agentpulse/notification-service/pkg/contacts"
	"github.com/agentpulse/notification-service/pkg/delivery"
)

// ErrUnreachable means that no person can receive the message. There is no contact, or no
// account that can sign in.
var ErrUnreachable = errors.New("person cannot be reached")

// Address holds the addresses of one person, in memory only. An empty field means that there is
// no address for that channel.
type Address struct {
	Email       string
	SlackUserID string
}

// Accounts reads one console account. auth.Store implements it.
type Accounts interface {
	UserByID(ctx context.Context, id string) (auth.User, error)
}

// Contacts reads the contact of one app user. *contacts.Service implements it.
type Contacts interface {
	Get(ctx context.Context, tenantID, userID string) (contacts.Contact, error)
}

// SlackLookup finds the Slack user ID for an email address. If no Slack account uses the
// address, it returns "" and no error. An error never holds the address.
type SlackLookup interface {
	ByEmail(ctx context.Context, email string) (string, error)
}

// Resolver finds the address of a person at the time of sending. It implements delivery.Recipients.
type Resolver struct {
	accounts Accounts
	contacts Contacts
	slack    SlackLookup
	// verifiedOnly is true when AUTH_EMAIL_VERIFICATION is required.
	verifiedOnly bool
}

// NewResolver builds a resolver without a Slack lookup. Console people then have no Slack address.
func NewResolver(accounts Accounts, people Contacts) *Resolver {
	return &Resolver{accounts: accounts, contacts: people}
}

// RequireVerifiedEmail sends to a console person only if the person verified the email address.
// It applies to email and to Slack, because the Slack lookup uses the email address.
func (r *Resolver) RequireVerifiedEmail(required bool) *Resolver {
	r.verifiedOnly = required
	return r
}

// WithSlack finds the Slack user IDs of console people through lookup. The process keeps each
// answer for SlackCacheTTL. now is the clock of the cache. If now is nil, the clock is time.Now.
func (r *Resolver) WithSlack(lookup SlackLookup, now func() time.Time) *Resolver {
	if lookup != nil {
		r.slack = newCachedLookup(lookup, now)
	}
	return r
}

// Resolve returns all the addresses of a person. It returns ErrUnreachable if no person can
// receive the message. If only the Slack lookup fails, it returns the email address and the error.
func (r *Resolver) Resolve(ctx context.Context, tenantID, userID string) (Address, error) {
	if !isConsole(tenantID) {
		c, err := r.contacts.Get(ctx, tenantID, userID)
		if errors.Is(err, contacts.ErrNotFound) {
			return Address{}, ErrUnreachable
		}
		if err != nil {
			return Address{}, fmt.Errorf("read contact: %w", err)
		}
		return Address{Email: c.Email, SlackUserID: c.SlackUserID}, nil
	}
	email, err := r.accountEmail(ctx, userID)
	if err != nil {
		return Address{}, err
	}
	a := Address{Email: email}
	if r.slack == nil {
		return a, nil
	}
	if a.SlackUserID, err = r.slack.ByEmail(ctx, email); err != nil {
		return a, fmt.Errorf("look up slack account: %w", err)
	}
	return a, nil
}

// Address returns the address for one channel, or "" if the person has none. Only the slack
// channel calls Slack. Thus a Slack failure does not stop an email.
func (r *Resolver) Address(ctx context.Context, tenantID, userID, channel string) (string, error) {
	var a Address
	var err error
	switch {
	case isConsole(tenantID) && channel == delivery.ChannelEmail:
		a.Email, err = r.accountEmail(ctx, userID)
	case isConsole(tenantID) && channel != delivery.ChannelSlack:
		return "", nil // console people have no phone
	case !isConsole(tenantID) && channel == delivery.ChannelSMS:
		c, cerr := r.contacts.Get(ctx, tenantID, userID)
		if errors.Is(cerr, contacts.ErrNotFound) {
			return "", nil
		}
		if cerr != nil {
			return "", fmt.Errorf("read contact: %w", cerr)
		}
		return c.Phone, nil
	default:
		a, err = r.Resolve(ctx, tenantID, userID)
	}
	if errors.Is(err, ErrUnreachable) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	switch channel {
	case delivery.ChannelEmail:
		return a.Email, nil
	case delivery.ChannelSlack:
		return a.SlackUserID, nil
	}
	return "", nil
}

// accountEmail returns the email of an account that can receive personal messages. The account
// must be active and approved. When verification is required, the address must also be verified
// (owner decision D1). If it is not, accountEmail returns delivery.ErrEmailNotVerified.
func (r *Resolver) accountEmail(ctx context.Context, userID string) (string, error) {
	u, err := r.accounts.UserByID(ctx, userID)
	if errors.Is(err, auth.ErrNotFound) {
		return "", ErrUnreachable
	}
	if err != nil {
		return "", fmt.Errorf("read account: %w", err)
	}
	if !u.Active() || u.Email == "" {
		return "", ErrUnreachable
	}
	if r.verifiedOnly && !u.EmailVerified {
		return "", delivery.ErrEmailNotVerified
	}
	return u.Email, nil
}

func isConsole(tenantID string) bool { return tenantID == "" || tenantID == delivery.DefaultTenant }
