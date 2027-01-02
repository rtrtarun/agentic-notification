package delivery

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"time"

	"github.com/agentpulse/notification-service/pkg/notification"
)

// Dispatcher defaults.
const (
	DefaultMaxAttempts = 5
	DefaultBackoffBase = 30 * time.Second
	maxBackoff         = time.Hour
	sendTimeout        = 30 * time.Second
	leaseDuration      = 2 * time.Minute
	pollInterval       = 2 * time.Second
	batchSize          = 20
	// tenantBatchSize is smaller than batchSize so a slow mail server cannot hold the tenant
	// batch past the lease or delay the next workspace poll for long (the lease and batch
	// sizing as a whole are finding F16, milestone 48b).
	tenantBatchSize = 5
	maxErrorChars   = 300
)

// Recorder is told how dispatcher attempts ended, for metrics. Its methods must not block or
// do I/O. *metrics.Registry implements it.
type Recorder interface {
	// DeliveryAttempted reports a finished attempt: sent, retry or dead.
	DeliveryAttempted(channel, result string)
	// DeliveryCapped reports a job dead-lettered by the channel's daily cap.
	DeliveryCapped(channel string)
}

// Results of an attempt, as given to Recorder.DeliveryAttempted.
const (
	resultSent  = "sent"
	resultRetry = "retry"
	resultDead  = "dead"
)

// Timer is an optional part of a Recorder. If the recorder has it, the dispatcher reports the
// timing of each claim and each send. *metrics.Registry implements it. Its methods must not block.
type Timer interface {
	// DeliveryClaimed reports one claim statement: its duration and the number of jobs.
	DeliveryClaimed(took time.Duration, jobs int)
	// DeliveryTimed reports the queue wait (due to claimed) and the send time of one job.
	// firstAttempt is false for a retry, whose wait includes the back-off.
	DeliveryTimed(channel string, queueWait, send time.Duration, firstAttempt bool)
}

type noRecorder struct{}

func (noRecorder) DeliveryAttempted(string, string) {}
func (noRecorder) DeliveryCapped(string)            {}

// Dispatcher sends queued jobs. A failed job is retried with exponential
// backoff; after MaxAttempts, or on a permanent error, it is dead-lettered and
// stays visible until a person retries it.
type Dispatcher struct {
	store       Store
	targets     Targets
	providers   map[string]Provider
	dailyCaps   map[string]int
	maxAttempts int
	backoffBase time.Duration
	interval    time.Duration
	now         func() time.Time
	logger      *slog.Logger
	recipients  Recipients
	// jobSenders send a whole job themselves, by channel; channelAttempts overrides maxAttempts.
	jobSenders      map[string]JobSender
	channelAttempts map[string]int
	onDead          func(Job, error)
	decorator       MessageDecorator
	// tenantSlack sends the Slack direct messages of tenant jobs; links builds their buttons.
	tenantSlack Provider
	links       ActionLinker
	recorder    Recorder
	timer       Timer // nil unless the recorder also times
}

// ActionLinker builds the link buttons of a queued tenant Slack message when it is sent (milestone
// 40d-2). Like MessageDecorator it runs at send time only, so a job never holds a link, and an
// error it returns must never carry one (a link's token is a secret).
type ActionLinker interface {
	ActionLinks(ctx context.Context, j Job) ([]notification.ActionLink, error)
}

// MessageDecorator adds to the text of a queued tenant email when it is sent, for example the
// action links of a notification (milestone 40b-4). It runs at send time only, so the stored job
// never holds what it adds. An error is retried like any send error; it must never carry what
// the decorator added (a link's token is a secret).
type MessageDecorator interface {
	Decorate(ctx context.Context, j Job, body string) (string, error)
}

// JobSender sends one queued job itself, instead of the targets and provider path. It reads
// everything it needs from the job and never returns a secret in an error. An error wrapping
// ErrPermanent dead-letters the job; any other error is retried until the attempt limit.
type JobSender interface {
	Send(ctx context.Context, j Job) error
}

// ErrEmailNotVerified means that verification is required and the person did not verify the
// email address. Recipients returns it, and the job becomes a dead letter.
var ErrEmailNotVerified = fmt.Errorf("%w: person email is not verified", ErrPermanent)

// Recipients finds how to reach one person of a tenant. This includes the console workspace
// ("default"). The dispatcher reads it when it sends a job. Thus it uses a contact that changed
// after the job entered the queue. Address returns "" if the person has no address for the
// channel. An error from Address never holds an address.
type Recipients interface {
	Address(ctx context.Context, tenantID, userID, channel string) (string, error)
}

// NewDispatcher builds a dispatcher. providers maps a channel ID to the provider that sends it.
func NewDispatcher(store Store, targets Targets, providers map[string]Provider, logger *slog.Logger) *Dispatcher {
	if logger == nil {
		logger = slog.Default()
	}
	return &Dispatcher{
		store: store, targets: targets, providers: providers, logger: logger,
		maxAttempts: DefaultMaxAttempts, backoffBase: DefaultBackoffBase, interval: pollInterval, now: time.Now,
		recorder: noRecorder{},
	}
}

// WithRecorder counts how attempts end. A nil recorder is ignored.
func (d *Dispatcher) WithRecorder(r Recorder) *Dispatcher {
	if r != nil {
		d.recorder = r
		d.timer, _ = r.(Timer)
	}
	return d
}

// WithRetryPolicy overrides the attempt limit and the first backoff step.
func (d *Dispatcher) WithRetryPolicy(maxAttempts int, base time.Duration) *Dispatcher {
	if maxAttempts > 0 {
		d.maxAttempts = maxAttempts
	}
	if base > 0 {
		d.backoffBase = base
	}
	return d
}

// WithDailyCap limits how many queued messages a channel sends per UTC day.
// It caps spend on SMS. It applies to queued (standard and background) jobs
// only; critical events are delivered inline and are never capped.
func (d *Dispatcher) WithDailyCap(channel string, max int) *Dispatcher {
	if max > 0 {
		if d.dailyCaps == nil {
			d.dailyCaps = map[string]int{}
		}
		d.dailyCaps[channel] = max
	}
	return d
}

// WithRecipients lets the dispatcher claim and send tenant jobs. The dispatcher reads the address
// of each person from r at the time of sending. Without r, it does not claim tenant jobs. A console
// job that names a person then becomes a dead letter.
func (d *Dispatcher) WithRecipients(r Recipients) *Dispatcher {
	d.recipients = r
	return d
}

// WithJobSender makes s send the jobs of channel. It runs before the targets, the provider and
// the tenant contact lookup, so the channel needs none of them. It never sees a critical event:
// those are delivered inline and never queued.
func (d *Dispatcher) WithJobSender(channel string, s JobSender) *Dispatcher {
	if s != nil {
		if d.jobSenders == nil {
			d.jobSenders = map[string]JobSender{}
		}
		d.jobSenders[channel] = s
	}
	return d
}

// WithDecorator makes dec adjust the text of every queued tenant email as it is sent. Critical
// events are never queued, so it never touches one.
func (d *Dispatcher) WithDecorator(dec MessageDecorator) *Dispatcher {
	d.decorator = dec
	return d
}

// WithTenantSlack makes p send the slack jobs for one person as direct messages. Without p, those
// jobs become dead letters. A personal job never uses the Slack webhook of the workspace. A
// workspace job never uses p.
func (d *Dispatcher) WithTenantSlack(p Provider, links ActionLinker) *Dispatcher {
	d.tenantSlack, d.links = p, links
	return d
}

// WithMaxAttempts sets the attempt limit of one channel; other channels keep the global limit.
func (d *Dispatcher) WithMaxAttempts(channel string, n int) *Dispatcher {
	if n > 0 {
		if d.channelAttempts == nil {
			d.channelAttempts = map[string]int{}
		}
		d.channelAttempts[channel] = n
	}
	return d
}

// WithDeadLetterHook calls fn after a job is dead-lettered, with the error that killed it;
// the hook must not log more than RedactError(err) of it.
func (d *Dispatcher) WithDeadLetterHook(fn func(Job, error)) *Dispatcher {
	d.onDead = fn
	return d
}

func (d *Dispatcher) attemptLimit(channel string) int {
	if n, ok := d.channelAttempts[channel]; ok {
		return n
	}
	return d.maxAttempts
}

// WithClock replaces the clock; for tests.
func (d *Dispatcher) WithClock(now func() time.Time) *Dispatcher {
	d.now = now
	return d
}

// Run processes the queue until ctx is cancelled.
func (d *Dispatcher) Run(ctx context.Context) {
	t := time.NewTicker(d.interval)
	defer t.Stop()
	for {
		if _, err := d.RunOnce(ctx); err != nil && ctx.Err() == nil {
			d.logger.Warn("delivery dispatcher pass failed", "error", RedactError(err))
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// RunOnce claims and sends the jobs that are due, and returns how many it handled.
func (d *Dispatcher) RunOnce(ctx context.Context) (int, error) {
	claimedAt := d.now()
	jobs, err := d.store.Claim(ctx, claimedAt, leaseDuration, batchSize)
	if d.timer != nil {
		d.timer.DeliveryClaimed(d.now().Sub(claimedAt), len(jobs))
	}
	if err != nil {
		return 0, fmt.Errorf("claim deliveries: %w", err)
	}
	handled := len(jobs)
	for _, j := range jobs {
		d.process(ctx, j, claimedAt)
	}
	if d.recipients == nil {
		return handled, nil
	}
	tenantClaimedAt := d.now()
	tenantJobs, err := d.store.ClaimTenant(ctx, tenantClaimedAt, leaseDuration, tenantBatchSize)
	if err != nil {
		return handled, fmt.Errorf("claim tenant deliveries: %w", err)
	}
	for _, j := range tenantJobs {
		d.process(ctx, j, tenantClaimedAt)
	}
	return handled + len(tenantJobs), nil
}

func (d *Dispatcher) process(ctx context.Context, j Job, claimedAt time.Time) {
	sendStart := d.now()
	err := d.send(ctx, j)
	now := d.now()
	if d.timer != nil {
		d.timer.DeliveryTimed(j.Channel, claimedAt.Sub(j.NextAttemptAt), now.Sub(sendStart), j.Attempts <= 1)
	}
	switch {
	case err == nil:
		d.recorder.DeliveryAttempted(j.Channel, resultSent)
		if e := d.store.Complete(ctx, j.ID, now); e != nil {
			d.logger.Error("mark delivery sent failed", "id", j.ID, "error", e)
		}
		return
	case errors.Is(err, ErrPermanent) || j.Attempts >= d.attemptLimit(j.Channel):
		d.recorder.DeliveryAttempted(j.Channel, resultDead)
		d.fail(ctx, j, err, nil, now)
		d.logger.Warn("delivery dead-lettered", "id", j.ID, "channel", j.Channel, "attempts", j.Attempts, "error", RedactError(err))
		if d.onDead != nil {
			d.onDead(j, err)
		}
	default:
		wait := d.backoff(j.Attempts)
		var ra *RetryAfterError
		if errors.As(err, &ra) && ra.After > wait {
			wait = ra.After
		}
		retryAt := now.Add(wait)
		d.recorder.DeliveryAttempted(j.Channel, resultRetry)
		d.fail(ctx, j, err, &retryAt, now)
		d.logger.Warn("delivery failed; will retry", "id", j.ID, "channel", j.Channel, "attempts", j.Attempts, "error", RedactError(err))
	}
}

func (d *Dispatcher) fail(ctx context.Context, j Job, cause error, retryAt *time.Time, now time.Time) {
	if e := d.store.Fail(ctx, j.ID, RedactError(cause), retryAt, now); e != nil {
		d.logger.Error("record delivery failure failed", "id", j.ID, "error", e)
	}
}

func (d *Dispatcher) send(ctx context.Context, j Job) error {
	if js, ok := d.jobSenders[j.Channel]; ok {
		ctx, cancel := context.WithTimeout(ctx, sendTimeout)
		defer cancel()
		return js.Send(ctx, j)
	}
	provider, ok := d.providers[j.Channel]
	if j.IsPersonal() && j.Channel == ChannelSlack {
		// The bot sends the Slack message of a person. The workspace webhook never sends it.
		provider, ok = d.tenantSlack, d.tenantSlack != nil
		if !ok {
			return fmt.Errorf("%w: slack direct messages are not configured", ErrPermanent)
		}
	}
	if !ok {
		return fmt.Errorf("%w: no provider for channel %q", ErrPermanent, j.Channel)
	}
	var req notification.NotificationRequest
	if !j.IsPersonal() {
		req, ok = d.targets.Request(j.Channel, j.Title, j.Message, j.Group)
		if !ok {
			return fmt.Errorf("%w: channel %q is not configured", ErrPermanent, j.Channel)
		}
	} else {
		var err error
		if req, err = d.tenantRequest(ctx, j); err != nil {
			return err
		}
	}
	if limit := d.dailyCaps[j.Channel]; limit > 0 {
		n, err := d.store.CountSent(ctx, j.Channel, startOfDay(d.now()))
		if err != nil {
			return err
		}
		if n >= limit {
			d.recorder.DeliveryCapped(j.Channel)
			return fmt.Errorf("%w: daily limit of %d %s messages reached", ErrPermanent, limit, j.Channel)
		}
	}
	ctx, cancel := context.WithTimeout(ctx, sendTimeout)
	defer cancel()
	return provider.Send(ctx, req)
}

// tenantRequest builds the request of a personal job. The request is an email or a Slack direct
// message to the current address of the person. It never uses the workspace targets. An error
// never holds the address. Only notifications of app users get action links.
func (d *Dispatcher) tenantRequest(ctx context.Context, j Job) (notification.NotificationRequest, error) {
	if j.Channel == ChannelSlack {
		return d.tenantSlackRequest(ctx, j)
	}
	if j.Channel != ChannelEmail {
		return notification.NotificationRequest{}, fmt.Errorf("%w: personal deliveries are email and slack only", ErrPermanent)
	}
	if d.recipients == nil {
		return notification.NotificationRequest{}, fmt.Errorf("%w: no recipient directory is configured", ErrPermanent)
	}
	addr, err := d.recipients.Address(ctx, j.TenantID, j.RecipientID, j.Channel)
	if err != nil {
		return notification.NotificationRequest{}, lookupError(err)
	}
	if addr == "" {
		return notification.NotificationRequest{}, fmt.Errorf("%w: person has no email address", ErrPermanent)
	}
	message := j.Message
	if d.decorator != nil && !j.IsDefaultTenant() {
		if message, err = d.decorator.Decorate(ctx, j, message); err != nil {
			return notification.NotificationRequest{}, fmt.Errorf("decorate message: %w", err)
		}
	}
	return notification.NotificationRequest{
		Agent: notification.AgentInfo{Name: "attention-orchestration", Group: j.Group},
		Title: j.Title, Message: message, EmailRecipients: []string{addr},
	}, nil
}

// tenantSlackRequest builds the direct message of a personal job. It uses the current Slack user
// ID of the person. For an app user, it adds the link buttons of the notification. It omits a
// button that it cannot make. If it cannot read the notification, the dispatcher tries again.
func (d *Dispatcher) tenantSlackRequest(ctx context.Context, j Job) (notification.NotificationRequest, error) {
	if d.recipients == nil {
		return notification.NotificationRequest{}, fmt.Errorf("%w: no recipient directory is configured", ErrPermanent)
	}
	id, err := d.recipients.Address(ctx, j.TenantID, j.RecipientID, j.Channel)
	if err != nil {
		return notification.NotificationRequest{}, lookupError(err)
	}
	if id == "" {
		return notification.NotificationRequest{}, fmt.Errorf("%w: person has no slack address", ErrPermanent)
	}
	req := notification.NotificationRequest{
		Agent: notification.AgentInfo{Name: "attention-orchestration", Group: j.Group},
		Title: j.Title, Message: j.Message, SlackUserIDs: []string{id},
	}
	if d.links != nil && !j.IsDefaultTenant() {
		if req.Actions, err = d.links.ActionLinks(ctx, j); err != nil {
			return notification.NotificationRequest{}, fmt.Errorf("build action links: %w", err)
		}
	}
	return req, nil
}

// lookupError keeps the text of ErrEmailNotVerified and adds context to each other error.
func lookupError(err error) error {
	if errors.Is(err, ErrEmailNotVerified) {
		return err
	}
	return fmt.Errorf("look up recipient: %w", err)
}

// backoff doubles from the base each attempt, up to an hour.
func (d *Dispatcher) backoff(attempt int) time.Duration {
	wait := d.backoffBase
	for i := 1; i < attempt && wait < maxBackoff; i++ {
		wait *= 2
	}
	if wait > maxBackoff {
		wait = maxBackoff
	}
	return wait
}

func startOfDay(t time.Time) time.Time {
	t = t.UTC()
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
}

var urlPattern = regexp.MustCompile(`https?://[^\s"']+`)

// emailPattern matches an address well enough to mask one quoted in a provider error.
var emailPattern = regexp.MustCompile(`[A-Za-z0-9._%+'-]+@[A-Za-z0-9-]+(\.[A-Za-z0-9-]+)*`)

// RedactError returns the error text with every URL reduced to its scheme and
// host (a webhook's path is its credential), every email address replaced by
// <email> (SMTP errors quote the recipient) and a bounded length.
func RedactError(err error) string {
	if err == nil {
		return ""
	}
	text := urlPattern.ReplaceAllStringFunc(err.Error(), func(u string) string {
		if i := indexAfterHost(u); i > 0 {
			return u[:i] + "/…"
		}
		return u
	})
	text = emailPattern.ReplaceAllString(text, "<email>")
	if r := []rune(text); len(r) > maxErrorChars {
		text = string(r[:maxErrorChars]) + "…"
	}
	return text
}

// indexAfterHost returns the index of the first "/", "?" or "#" after the host.
func indexAfterHost(u string) int {
	start := 0
	for i := 0; i+2 < len(u); i++ {
		if u[i] == ':' && u[i+1] == '/' && u[i+2] == '/' {
			start = i + 3
			break
		}
	}
	for i := start; i < len(u); i++ {
		if u[i] == '/' || u[i] == '?' || u[i] == '#' {
			return i
		}
	}
	return len(u)
}
