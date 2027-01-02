package recipients

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/agentpulse/notification-service/pkg/auth"
	"github.com/agentpulse/notification-service/pkg/contacts"
	"github.com/agentpulse/notification-service/pkg/delivery"
)

const (
	email   = "ann@example.test"
	slackID = "U0ANN0001"
)

type fakeSlack struct {
	ids   map[string]string
	err   error
	calls int
}

func (f *fakeSlack) ByEmail(_ context.Context, address string) (string, error) {
	f.calls++
	return f.ids[address], f.err
}

type brokenAccounts struct{}

func (brokenAccounts) UserByID(context.Context, string) (auth.User, error) {
	return auth.User{}, errors.New("database is down")
}

func accounts(t *testing.T, users ...auth.User) *auth.MemoryStore {
	t.Helper()
	store := auth.NewMemoryStore()
	for _, u := range users {
		if err := store.CreateUser(context.Background(), u); err != nil {
			t.Fatal(err)
		}
	}
	return store
}

func people(t *testing.T) *contacts.Service {
	t.Helper()
	s := contacts.NewService(contacts.NewMemoryStore())
	c := contacts.Contact{Email: "app@example.test", SlackUserID: "U0APP0001", Phone: "+919876543210"}
	if err := s.Replace(context.Background(), "acme", "u1", c); err != nil {
		t.Fatal(err)
	}
	return s
}

func TestConsoleAccountStatesDecideReachability(t *testing.T) {
	store := accounts(t,
		auth.User{ID: "active", Email: email, Status: auth.StatusActive},
		auth.User{ID: "legacy", Email: "old@example.test"},
		auth.User{ID: "disabled", Email: "d@example.test", Disabled: true},
		auth.User{ID: "pending", Email: "p@example.test", Status: auth.StatusPending},
		auth.User{ID: "rejected", Email: "r@example.test", Status: auth.StatusRejected},
	)
	r := NewResolver(store, people(t))
	for id, want := range map[string]string{
		"active": email, "legacy": "old@example.test", "disabled": "", "pending": "", "rejected": "", "nobody": "",
	} {
		got, err := r.Address(context.Background(), delivery.DefaultTenant, id, delivery.ChannelEmail)
		if err != nil || got != want {
			t.Errorf("%s: address = %q, %v; want %q", id, got, err, want)
		}
		if _, err := r.Resolve(context.Background(), delivery.DefaultTenant, id); errors.Is(err, ErrUnreachable) != (want == "") {
			t.Errorf("%s: resolve error = %v", id, err)
		}
	}
}

func TestSlackIsFoundByTheAccountEmailOnlyAndOnlyForSlack(t *testing.T) {
	store := accounts(t, auth.User{ID: "a", Email: email})
	ctx := context.Background()

	bare := NewResolver(store, people(t))
	if a, err := bare.Resolve(ctx, delivery.DefaultTenant, "a"); err != nil || a != (Address{Email: email}) {
		t.Fatalf("no bot: %+v, %v", a, err)
	}
	if id, err := bare.Address(ctx, delivery.DefaultTenant, "a", delivery.ChannelSlack); err != nil || id != "" {
		t.Fatalf("no bot slack = %q, %v", id, err)
	}

	slack := &fakeSlack{ids: map[string]string{email: slackID}}
	r := NewResolver(store, people(t)).WithSlack(slack, nil)
	if got, _ := r.Address(ctx, "", "a", delivery.ChannelEmail); got != email || slack.calls != 0 {
		t.Fatalf("an email lookup asked Slack: %q, %d calls", got, slack.calls)
	}
	if a, err := r.Resolve(ctx, delivery.DefaultTenant, "a"); err != nil || a != (Address{Email: email, SlackUserID: slackID}) {
		t.Fatalf("resolve = %+v, %v", a, err)
	}
	if sms, err := r.Address(ctx, delivery.DefaultTenant, "a", delivery.ChannelSMS); err != nil || sms != "" {
		t.Fatalf("console people have no phone: %q, %v", sms, err)
	}
}

func TestSlackAnswersAreCachedForAnHourAndFailuresAreNot(t *testing.T) {
	now := time.Date(2026, 1, 1, 9, 0, 0, 0, time.UTC)
	store := accounts(t, auth.User{ID: "a", Email: email})
	slack := &fakeSlack{err: errors.New("slack is down")}
	r := NewResolver(store, people(t)).WithSlack(slack, func() time.Time { return now })
	ask := func() (string, error) {
		return r.Address(context.Background(), delivery.DefaultTenant, "a", delivery.ChannelSlack)
	}

	for i := 0; i < 2; i++ {
		if _, err := ask(); err == nil || strings.Contains(err.Error(), email) {
			t.Fatalf("lookup failure = %v", err)
		}
	}
	if slack.calls != 2 {
		t.Fatalf("a failed lookup was cached: %d calls", slack.calls)
	}
	if a, err := r.Resolve(context.Background(), delivery.DefaultTenant, "a"); err == nil || a.Email != email {
		t.Fatalf("resolve keeps the email when Slack fails: %+v, %v", a, err)
	}

	slack.err, slack.calls = nil, 0
	for i := 0; i < 2; i++ {
		if id, err := ask(); err != nil || id != "" {
			t.Fatalf("no account = %q, %v", id, err)
		}
	}
	slack.ids = map[string]string{email: slackID}
	now = now.Add(SlackCacheTTL - time.Second)
	if id, _ := ask(); id != "" || slack.calls != 1 {
		t.Fatalf("before expiry: %q, %d calls", id, slack.calls)
	}
	now = now.Add(time.Second)
	if id, _ := ask(); id != slackID || slack.calls != 2 {
		t.Fatalf("after expiry: %q, %d calls", id, slack.calls)
	}
}

func TestAppUsersAreReadFromTheirContact(t *testing.T) {
	slack := &fakeSlack{}
	r := NewResolver(accounts(t), people(t)).WithSlack(slack, nil)
	ctx := context.Background()
	for channel, want := range map[string]string{
		delivery.ChannelEmail: "app@example.test", delivery.ChannelSlack: "U0APP0001",
		delivery.ChannelSMS: "+919876543210", delivery.ChannelTeams: "",
	} {
		if got, err := r.Address(ctx, "acme", "u1", channel); err != nil || got != want {
			t.Errorf("%s = %q, %v; want %q", channel, got, err, want)
		}
	}
	if got, err := r.Address(ctx, "other", "u1", delivery.ChannelEmail); err != nil || got != "" {
		t.Errorf("another tenant's contact = %q, %v", got, err)
	}
	if _, err := r.Resolve(ctx, "acme", "nobody"); !errors.Is(err, ErrUnreachable) {
		t.Errorf("no contact = %v", err)
	}
	if slack.calls != 0 {
		t.Error("an app user's Slack id came from a lookup")
	}
}

func TestStoreFailuresAreErrorsNotMissingAddresses(t *testing.T) {
	r := NewResolver(brokenAccounts{}, people(t))
	if _, err := r.Address(context.Background(), delivery.DefaultTenant, "a", delivery.ChannelEmail); err == nil {
		t.Fatal("a broken account store looked like a person with no address")
	}
}

func newPersonal(t *testing.T, settings Settings, slack SlackLookup) (*Personal, *delivery.MemoryStore) {
	t.Helper()
	store := accounts(t, auth.User{ID: "a", Email: email}, auth.User{ID: "b", Email: "b@example.test"})
	queue := delivery.NewMemoryStore()
	r := NewResolver(store, people(t)).WithSlack(slack, nil)
	return NewPersonal(r, queue, settings), queue
}

func queued(t *testing.T, q *delivery.MemoryStore) []delivery.Job {
	t.Helper()
	jobs, err := q.List(context.Background(), 0)
	if err != nil {
		t.Fatal(err)
	}
	return jobs
}

func TestWithTheSwitchOffNothingIsCreated(t *testing.T) {
	p, q := newPersonal(t, Settings{Email: true, Slack: true}, &fakeSlack{})
	if _, err := p.Test(context.Background(), "a", nil); !errors.Is(err, ErrOff) {
		t.Fatalf("test = %v", err)
	}
	if len(queued(t, q)) != 0 {
		t.Fatal("a job was created with personal delivery off")
	}
	st, err := p.Status(context.Background(), "a")
	if err != nil || st.Enabled || st.Channels["email"].Address != "a***@example.test" {
		t.Fatalf("status = %+v, %v", st, err)
	}
}

func TestStatusSaysWhyAChannelCannotReach(t *testing.T) {
	for name, tc := range map[string]struct {
		settings Settings
		slack    *fakeSlack
		user     string
		email    string
		slackWhy string
		lookup   bool
	}{
		"nothing set up":   {Settings{}, &fakeSlack{}, "a", reasonNoEmailProvider, reasonNoSlackBot, false},
		"no account":       {Settings{Email: true, Slack: true}, &fakeSlack{}, "gone", reasonNoAccount, reasonNoAccount, false},
		"no slack account": {Settings{Email: true, Slack: true}, &fakeSlack{}, "a", "", reasonNoSlackAccount, false},
		"slack fails":      {Settings{Email: true, Slack: true}, &fakeSlack{err: errors.New("boom")}, "a", "", reasonSlackFailed, true},
	} {
		t.Run(name, func(t *testing.T) {
			p, _ := newPersonal(t, tc.settings, tc.slack)
			st, err := p.Status(context.Background(), tc.user)
			if err != nil || st.Channels["email"].Reason != tc.email || st.Channels["slack"].Reason != tc.slackWhy || (st.LookupErr != nil) != tc.lookup {
				t.Fatalf("status = %+v, %v", st, err)
			}
		})
	}
}

func TestATestQueuesOneJobForThePersonPerReachableChannel(t *testing.T) {
	now := time.Date(2026, 1, 1, 9, 0, 0, 0, time.UTC)
	p, q := newPersonal(t, Settings{Enabled: true, Email: true, Slack: true}, &fakeSlack{ids: map[string]string{email: slackID}})
	p.WithClock(func() time.Time { return now })
	ctx := context.Background()

	got, err := p.Test(ctx, "a", []string{"slack", "email", "email"})
	if err != nil || strings.Join(got.Queued, ",") != "email,slack" || len(got.Unreachable) != 0 {
		t.Fatalf("test = %+v, %v", got, err)
	}
	for _, j := range queued(t, q) {
		if j.RecipientID != "a" || !j.IsDefaultTenant() || !j.IsPersonal() || strings.Contains(j.Title+j.Message+j.EventID, email) || strings.Contains(j.Message, slackID) {
			t.Errorf("job = %+v", j)
		}
	}

	now = now.Add(3 * time.Second)
	var tooSoon *TooSoonError
	if _, err := p.Test(ctx, "a", nil); !errors.As(err, &tooSoon) || tooSoon.RetryAfterSeconds != 7 {
		t.Fatalf("second test = %v", err)
	}
	// The limit does not apply to another person. Slack has no account for that person.
	other, err := p.Test(ctx, "b", nil)
	if err != nil || strings.Join(other.Queued, ",") != "email" || strings.Join(other.Unreachable, ",") != "slack" {
		t.Fatalf("other = %+v, %v", other, err)
	}
	now = now.Add(TestGap)
	if _, err := p.Test(ctx, "a", []string{"slack"}); err != nil {
		t.Fatalf("after the gap: %v", err)
	}
	if _, err := p.Test(ctx, "a", []string{"sms"}); !errors.Is(err, ErrUnknownChannel) {
		t.Fatalf("unknown channel = %v", err)
	}
}

func TestWithoutADispatcherNoTestIsQueued(t *testing.T) {
	p, q := newPersonal(t, Settings{Enabled: true, DispatcherOff: true, Email: true}, &fakeSlack{})
	if _, err := p.Test(context.Background(), "a", nil); !errors.Is(err, ErrNoDispatcher) {
		t.Fatalf("test = %v", err)
	}
	if len(queued(t, q)) != 0 {
		t.Fatal("a job was queued that nothing sends")
	}
}

func TestOnlyAVerifiedAddressIsUsedWhenVerificationIsRequired(t *testing.T) {
	store := accounts(t,
		auth.User{ID: "yes", Email: email, EmailVerified: true},
		auth.User{ID: "no", Email: "new@example.test"},
		auth.User{ID: "pending", Email: "p@example.test", Status: auth.StatusPending},
	)
	slack := &fakeSlack{ids: map[string]string{email: slackID, "new@example.test": "U0NEW0001"}}
	r := NewResolver(store, people(t)).WithSlack(slack, nil).RequireVerifiedEmail(true)
	ctx := context.Background()

	for channel, want := range map[string]string{delivery.ChannelEmail: email, delivery.ChannelSlack: slackID} {
		if got, err := r.Address(ctx, delivery.DefaultTenant, "yes", channel); err != nil || got != want {
			t.Errorf("verified %s = %q, %v", channel, got, err)
		}
	}
	slack.calls = 0
	for _, channel := range []string{delivery.ChannelEmail, delivery.ChannelSlack} {
		got, err := r.Address(ctx, delivery.DefaultTenant, "no", channel)
		if got != "" || !errors.Is(err, delivery.ErrEmailNotVerified) || !errors.Is(err, delivery.ErrPermanent) {
			t.Errorf("unverified %s = %q, %v", channel, got, err)
		}
	}
	if slack.calls != 0 {
		t.Error("Slack was asked about an address that is not verified")
	}
	if got, err := r.Address(ctx, delivery.DefaultTenant, "pending", delivery.ChannelEmail); got != "" || err != nil {
		t.Errorf("pending = %q, %v", got, err)
	}

	p := NewPersonal(r, delivery.NewMemoryStore(), Settings{Enabled: true, Email: true, Slack: true})
	st, err := p.Status(ctx, "no")
	if err != nil || st.Channels["email"].Reason != reasonNotVerified || st.Channels["slack"].Reason != reasonNotVerified || st.Channels["email"].Address != "" {
		t.Fatalf("status = %+v, %v", st, err)
	}
	got, err := p.Test(ctx, "no", nil)
	if err != nil || len(got.Queued) != 0 || len(got.Unreachable) != 2 {
		t.Fatalf("test = %+v, %v", got, err)
	}

	r.RequireVerifiedEmail(false)
	if got, err := r.Address(ctx, delivery.DefaultTenant, "no", delivery.ChannelEmail); err != nil || got != "new@example.test" {
		t.Fatalf("verification off = %q, %v", got, err)
	}
}

func TestSendDigestQueuesOneJobPerReachableChannelAndNoAddress(t *testing.T) {
	p, q := newPersonal(t, Settings{Enabled: true, Email: true, Slack: true}, &fakeSlack{ids: map[string]string{email: slackID}})
	ctx := context.Background()
	got, err := p.SendDigest(ctx, "a", "d1", "Your digest", "body text", []string{"slack", "email"})
	if err != nil || strings.Join(got, ",") != "email,slack" {
		t.Fatalf("send = %v, %v", got, err)
	}
	jobs := queued(t, q)
	if len(jobs) != 2 {
		t.Fatalf("jobs = %+v", jobs)
	}
	for _, j := range jobs {
		if j.RecipientID != "a" || !j.IsPersonal() || j.Class != "digest" || j.EventID != "personal-digest-d1" || strings.Contains(j.Title+j.Message+j.EventID, email) {
			t.Errorf("job = %+v", j)
		}
	}
	// The same digest again queues nothing new: the queue keeps one job for each event and channel.
	if _, err := p.SendDigest(ctx, "a", "d1", "Your digest", "body text", []string{"email"}); err != nil {
		t.Fatal(err)
	}
	if len(queued(t, q)) != 2 {
		t.Fatal("a second call for the same digest must not queue a second job")
	}
}

func TestSendDigestSkipsUnreachableChannelsAndHonoursTheSwitches(t *testing.T) {
	ctx := context.Background()
	p, q := newPersonal(t, Settings{Enabled: true, Email: true, Slack: true}, &fakeSlack{})
	got, err := p.SendDigest(ctx, "a", "d2", "t", "b", []string{"email", "slack"})
	if err != nil || strings.Join(got, ",") != "email" {
		t.Fatalf("slack has no account, so only email: %v %v", got, err)
	}
	if _, err := p.SendDigest(ctx, "a", "d2", "t", "b", []string{"sms"}); !errors.Is(err, ErrUnknownChannel) {
		t.Fatalf("unknown channel = %v", err)
	}
	off, q2 := newPersonal(t, Settings{Email: true}, &fakeSlack{})
	if _, err := off.SendDigest(ctx, "a", "d3", "t", "b", []string{"email"}); !errors.Is(err, ErrOff) || off.Available() == nil {
		t.Fatalf("switch off = %v", err)
	}
	noDispatcher, _ := newPersonal(t, Settings{Enabled: true, DispatcherOff: true, Email: true}, &fakeSlack{})
	if err := noDispatcher.Available(); !errors.Is(err, ErrNoDispatcher) {
		t.Fatalf("no dispatcher = %v", err)
	}
	if len(queued(t, q2)) != 0 || len(queued(t, q)) != 1 {
		t.Fatal("nothing may be queued with the switch off")
	}
}

func TestReserveDigestAllowsOneInAMinuteForEachPerson(t *testing.T) {
	now := time.Date(2026, 1, 1, 9, 0, 0, 0, time.UTC)
	p, _ := newPersonal(t, Settings{Enabled: true}, &fakeSlack{})
	p.WithClock(func() time.Time { return now })
	if err := p.ReserveDigest("a"); err != nil {
		t.Fatal(err)
	}
	now = now.Add(20 * time.Second)
	var tooSoon *TooSoonError
	if err := p.ReserveDigest("a"); !errors.As(err, &tooSoon) || tooSoon.RetryAfterSeconds != 40 {
		t.Fatalf("second = %v", err)
	}
	if msg := tooSoon.Error(); !strings.Contains(msg, "a message was sent") || strings.Contains(msg, "test") {
		t.Fatalf("the text must cover digests as well as tests: %q", msg)
	}
	if err := p.ReserveDigest("b"); err != nil {
		t.Fatalf("another person: %v", err)
	}
	// The limit of a test message is separate.
	if _, err := p.Test(context.Background(), "a", []string{"email"}); errors.As(err, &tooSoon) {
		t.Fatal("a digest must not use the test message limit")
	}
	now = now.Add(DigestGap)
	if err := p.ReserveDigest("a"); err != nil {
		t.Fatalf("after the gap: %v", err)
	}
}
