package recipients

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"sync"
	"time"

	"github.com/agentpulse/notification-service/pkg/channels"
	"github.com/agentpulse/notification-service/pkg/delivery"
)

const (
	// TestGap is the shortest time between two test messages for one person.
	TestGap = 10 * time.Second
	// DigestGap is the shortest time between two digests that one person asks to send now.
	DigestGap = time.Minute
	// testEventPrefix is the start of the event ID of a test job. The service stores no event for it.
	testEventPrefix = "personal-test-"
	// digestEventPrefix starts the event ID of a personal digest job. The digest id follows it.
	digestEventPrefix = "personal-digest-"
	testTitle         = "[TEST] Attention personal delivery check"
	testMessage       = "[TEST] This is a test message from the Attention console. No action is needed."
)

// These are the reasons why a channel cannot reach a person. The console shows them.
const (
	reasonNoEmailProvider = "email is not set up on this service"
	reasonNoSlackBot      = "Slack direct messages are not set up on this service"
	reasonNoAccount       = "your account cannot receive personal messages"
	reasonNotVerified     = "your email address is not verified"
	reasonNoSlackAccount  = "no Slack account uses your email"
	reasonSlackFailed     = "Slack could not be asked; try again later"
)

// These are the errors of a test message. The HTTP layer converts them to status codes.
var (
	// ErrOff means that PERSONAL_DELIVERY is off. Nothing can create a personal job.
	ErrOff = errors.New("personal delivery is off")
	// ErrNoDispatcher means that DISPATCHER_ENABLED is false. No job would be sent.
	ErrNoDispatcher = errors.New("this service sends no queued messages (DISPATCHER_ENABLED=false), so it cannot send a test")
	// ErrUnknownChannel means that the request names a channel other than email or slack.
	ErrUnknownChannel = errors.New("unknown channel (use email or slack)")
)

// TooSoonError rejects a test message or a digest that comes too soon after the last one.
type TooSoonError struct {
	// RetryAfterSeconds is the time to wait in seconds, rounded up.
	RetryAfterSeconds int
}

// Error implements error.
func (e *TooSoonError) Error() string { return "a message was sent a moment ago; try again shortly" }

// Queue accepts a delivery job. delivery.Store implements it.
type Queue interface {
	Enqueue(ctx context.Context, j delivery.Job) (bool, error)
}

// Settings tells what personal delivery can use.
type Settings struct {
	// Enabled is true when PERSONAL_DELIVERY is on.
	Enabled bool
	// DispatcherOff is true when DISPATCHER_ENABLED is false.
	DispatcherOff bool
	// Email is true when an email provider is set up.
	Email bool
	// Slack is true when the Slack bot is set up.
	Slack bool
}

// ChannelStatus tells if one channel reaches the person. Address is masked.
type ChannelStatus struct {
	Reachable bool   `json:"reachable"`
	Address   string `json:"address,omitempty"`
	Reason    string `json:"reason,omitempty"`
}

// Status tells where the personal messages of a person go.
type Status struct {
	Enabled  bool                     `json:"enabled"`
	Channels map[string]ChannelStatus `json:"channels"`
	// LookupErr is a failed Slack lookup. The caller logs it. It holds no address.
	LookupErr error `json:"-"`
}

// TestResult lists the channels with a queued test and the channels that cannot reach the person.
type TestResult struct {
	Queued      []string `json:"queued"`
	Unreachable []string `json:"unreachable"`
	// LookupErr is a failed Slack lookup. The caller logs it. It holds no address.
	LookupErr error `json:"-"`
}

// Personal tells a console person about their delivery and sends them a test message. It writes no
// event and uses no attention budget.
type Personal struct {
	resolver *Resolver
	queue    Queue
	settings Settings
	now      func() time.Time
	mu       sync.Mutex
	last     map[string]time.Time
	// lastDigest is the same as last, for the digests that a person asks to send now.
	lastDigest map[string]time.Time
}

// NewPersonal builds the service.
func NewPersonal(resolver *Resolver, queue Queue, settings Settings) *Personal {
	return &Personal{resolver: resolver, queue: queue, settings: settings, now: time.Now, last: map[string]time.Time{}, lastDigest: map[string]time.Time{}}
}

// WithClock replaces the clock; for tests.
func (p *Personal) WithClock(now func() time.Time) *Personal {
	p.now = now
	return p
}

// Status tells, for email and for slack, if the service can reach the person.
func (p *Personal) Status(ctx context.Context, userID string) (Status, error) {
	out := Status{Enabled: p.settings.Enabled, Channels: map[string]ChannelStatus{}}
	for _, channel := range []string{delivery.ChannelEmail, delivery.ChannelSlack} {
		st, lookupErr, err := p.channel(ctx, userID, channel)
		if err != nil {
			return Status{}, err
		}
		out.Channels[channel] = st
		out.LookupErr = errors.Join(out.LookupErr, lookupErr)
	}
	return out, nil
}

// channel returns the status of one channel. lookupErr is a Slack failure that only makes the
// channel unreachable. err is a failure to read the account.
func (p *Personal) channel(ctx context.Context, userID, channel string) (st ChannelStatus, lookupErr, err error) {
	if channel == delivery.ChannelEmail && !p.settings.Email {
		return ChannelStatus{Reason: reasonNoEmailProvider}, nil, nil
	}
	if channel == delivery.ChannelSlack && !p.settings.Slack {
		return ChannelStatus{Reason: reasonNoSlackBot}, nil, nil
	}
	email, err := p.resolver.Address(ctx, delivery.DefaultTenant, userID, delivery.ChannelEmail)
	if errors.Is(err, delivery.ErrEmailNotVerified) {
		return ChannelStatus{Reason: reasonNotVerified}, nil, nil
	}
	if err != nil {
		return ChannelStatus{}, nil, err
	}
	if email == "" {
		return ChannelStatus{Reason: reasonNoAccount}, nil, nil
	}
	if channel == delivery.ChannelEmail {
		return ChannelStatus{Reachable: true, Address: channels.MaskEmail(email)}, nil, nil
	}
	id, lookupErr := p.resolver.Address(ctx, delivery.DefaultTenant, userID, channel)
	if lookupErr != nil {
		return ChannelStatus{Reason: reasonSlackFailed}, lookupErr, nil
	}
	if id == "" {
		return ChannelStatus{Reason: reasonNoSlackAccount}, nil, nil
	}
	return ChannelStatus{Reachable: true}, nil, nil
}

// Test queues one message with a test label for each named channel that reaches the person. If the
// request names no channel, Test uses email and slack. It returns ErrOff, ErrNoDispatcher,
// ErrUnknownChannel or *TooSoonError.
func (p *Personal) Test(ctx context.Context, userID string, wanted []string) (TestResult, error) {
	names, err := testChannels(wanted)
	if err != nil {
		return TestResult{}, err
	}
	if !p.settings.Enabled {
		return TestResult{}, ErrOff
	}
	if p.settings.DispatcherOff {
		return TestResult{}, ErrNoDispatcher
	}
	if err := p.reserve(userID); err != nil {
		return TestResult{}, err
	}
	out := TestResult{Queued: []string{}, Unreachable: []string{}}
	for _, channel := range names {
		st, lookupErr, err := p.channel(ctx, userID, channel)
		if err != nil {
			return TestResult{}, err
		}
		out.LookupErr = errors.Join(out.LookupErr, lookupErr)
		if !st.Reachable {
			out.Unreachable = append(out.Unreachable, channel)
			continue
		}
		if err := p.enqueue(ctx, userID, channel); err != nil {
			return TestResult{}, err
		}
		out.Queued = append(out.Queued, channel)
	}
	return out, nil
}

func (p *Personal) enqueue(ctx context.Context, userID, channel string) error {
	now := p.now()
	id := delivery.NewJobID()
	_, err := p.queue.Enqueue(ctx, delivery.Job{
		ID: id, EventID: testEventPrefix + id, Channel: channel, Class: "standard",
		Title: testTitle, Message: testMessage, Group: "personal-test",
		Status: delivery.StatusPending, NextAttemptAt: now, CreatedAt: now, UpdatedAt: now,
		TenantID: delivery.DefaultTenant, RecipientID: userID,
	})
	if err != nil {
		return fmt.Errorf("enqueue %s test delivery: %w", channel, err)
	}
	return nil
}

// reserve permits one test for each person in each TestGap.
func (p *Personal) reserve(userID string) error { return p.reserveIn(p.last, TestGap, userID) }

// ReserveDigest permits one digest that a person asks to send now, for each person in each
// DigestGap. It returns *TooSoonError when the person asks too soon.
func (p *Personal) ReserveDigest(userID string) error {
	return p.reserveIn(p.lastDigest, DigestGap, userID)
}

// reserveIn permits one use for each person in each gap. It removes old entries. Thus the map
// holds only the people of the last gap.
func (p *Personal) reserveIn(last map[string]time.Time, gap time.Duration, userID string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := p.now()
	if prev, ok := last[userID]; ok {
		if wait := gap - now.Sub(prev); wait > 0 {
			return &TooSoonError{RetryAfterSeconds: int(math.Ceil(wait.Seconds()))}
		}
	}
	for id, at := range last {
		if now.Sub(at) >= gap {
			delete(last, id)
		}
	}
	last[userID] = now
	return nil
}

// testChannels returns the channels to test. Each channel occurs one time, in a fixed order.
func testChannels(wanted []string) ([]string, error) {
	all := []string{delivery.ChannelEmail, delivery.ChannelSlack}
	if len(wanted) == 0 {
		return all, nil
	}
	for _, c := range wanted {
		if !slices.Contains(all, c) {
			return nil, ErrUnknownChannel
		}
	}
	return slices.DeleteFunc(all, func(c string) bool { return !slices.Contains(wanted, c) }), nil
}

// digestGroup is the group name of a personal digest job.
const digestGroup = "personal-digest"

// Available returns ErrOff when PERSONAL_DELIVERY is off, and ErrNoDispatcher when this service
// sends no queued messages. Otherwise it returns nil.
func (p *Personal) Available() error {
	if !p.settings.Enabled {
		return ErrOff
	}
	if p.settings.DispatcherOff {
		return ErrNoDispatcher
	}
	return nil
}

// SendDigest queues a stored personal digest for each wanted channel that reaches the person. The
// job names the digest as its event, so a second call for the same digest and channel queues
// nothing. It returns the channels that received a job. It never holds an address: the dispatcher
// reads it at the time of sending.
func (p *Personal) SendDigest(ctx context.Context, userID, digestID, title, body string, wanted []string) ([]string, error) {
	if err := p.Available(); err != nil {
		return nil, err
	}
	names, err := testChannels(wanted)
	if err != nil {
		return nil, err
	}
	queued := []string{}
	for _, channel := range names {
		st, _, err := p.channel(ctx, userID, channel)
		if err != nil {
			return queued, err
		}
		if !st.Reachable {
			continue
		}
		now := p.now()
		_, err = p.queue.Enqueue(ctx, delivery.Job{
			ID: delivery.NewJobID(), EventID: digestEventPrefix + digestID, Channel: channel, Class: "digest",
			Title: title, Message: body, Group: digestGroup,
			Status: delivery.StatusPending, NextAttemptAt: now, CreatedAt: now, UpdatedAt: now,
			TenantID: delivery.DefaultTenant, RecipientID: userID,
		})
		if err != nil {
			return queued, fmt.Errorf("enqueue %s digest delivery: %w", channel, err)
		}
		queued = append(queued, channel)
	}
	return queued, nil
}
