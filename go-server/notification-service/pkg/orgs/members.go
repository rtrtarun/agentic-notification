package orgs

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// RoleOwner is the role of the person who signed up and made the organisation. It is the only
// role in the MVP.
const RoleOwner = "owner"

// signupLock is the PostgreSQL advisory lock that puts sign-ups in one line, so that the limit
// is exact when replicas sign people up at the same time.
const signupLock = 5000001

var (
	// ErrSignupFull means that the deployment has the maximum number of hosted people
	// (HOSTED_SIGNUP_LIMIT), or that sign-up is closed (a limit of 0).
	ErrSignupFull = errors.New("hosted sign-up is full")
	// ErrSuspended means that the organisation of a person is suspended.
	ErrSuspended = errors.New("workspace is suspended")
)

// Membership joins a person to the hosted organisation that the person uses. In the MVP a person
// is in one organisation only, and the person who signed up is its owner.
//
// The store keeps a membership before the account of the person exists, so it has no foreign key
// to users. A membership with no account gives access to nothing.
type Membership struct {
	UserID    string    `json:"userId"`
	OrgID     string    `json:"orgId"`
	Role      string    `json:"role"`
	CreatedAt time.Time `json:"createdAt"`
}

// Workspace is the hosted workspace of a signed-in person.
type Workspace struct {
	OrgID    string
	OrgName  string
	TenantID string
	Role     string
}

// SignUp makes an organisation and its console tenant for a new person, and makes the person its
// owner, in one step. It refuses with ErrSignupFull when limit people or more are members of
// hosted organisations. A limit of 0 or less closes sign-up.
func (s *Service) SignUp(ctx context.Context, userID, name string, limit int) (Org, error) {
	if !s.hosted {
		return Org{}, ErrHostedModeOff
	}
	if limit <= 0 {
		return Org{}, ErrSignupFull
	}
	if userID == "" {
		return Org{}, fmt.Errorf("%w: user id is empty", ErrInvalid)
	}
	name, err := validName(name)
	if err != nil {
		return Org{}, err
	}
	org, console, err := s.newOrg(name)
	if err != nil {
		return Org{}, err
	}
	m := Membership{UserID: userID, OrgID: org.ID, Role: RoleOwner, CreatedAt: org.CreatedAt}
	if err := s.store.CreateOrgForMember(ctx, org, console, m, limit); err != nil {
		if errors.Is(err, ErrSignupFull) {
			return Org{}, ErrSignupFull
		}
		return Org{}, fmt.Errorf("sign up: %w", err)
	}
	return org, nil
}

// WorkspaceOf returns the hosted workspace of a person. ErrNotFound means that the person is not
// in a hosted organisation: the person belongs to the deployment's own workspace. ErrSuspended
// means that the organisation is not active. The answer does not depend on HOSTED_MODE: a person
// who signed up while it was on stays a hosted person after it goes off.
func (s *Service) WorkspaceOf(ctx context.Context, userID string) (Workspace, error) {
	m, err := s.store.MembershipOf(ctx, userID)
	if err != nil {
		return Workspace{}, err
	}
	org, err := s.store.GetOrg(ctx, m.OrgID)
	if err != nil {
		return Workspace{}, fmt.Errorf("find organisation of member: %w", err)
	}
	if org.Status != StatusActive {
		return Workspace{}, ErrSuspended
	}
	console, err := s.store.ConsoleTenant(ctx, org.ID)
	if err != nil {
		return Workspace{}, fmt.Errorf("find console tenant of member: %w", err)
	}
	return Workspace{OrgID: org.ID, OrgName: org.Name, TenantID: console.ID, Role: m.Role}, nil
}

// CountMembers returns the number of people in hosted organisations.
func (s *Service) CountMembers(ctx context.Context) (int, error) { return s.store.CountMembers(ctx) }
