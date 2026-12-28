package delivery

import (
	"context"
	"testing"
	"time"

	"github.com/agentpulse/notification-service/pkg/notification"
)

type keptProvider struct {
	sent []notification.NotificationRequest
}

func (k *keptProvider) Name() string { return "kept" }

func (k *keptProvider) Send(_ context.Context, req notification.NotificationRequest) error {
	k.sent = append(k.sent, req)
	return nil
}

type consolePeople map[string]string

func (c consolePeople) Address(_ context.Context, _, userID, channel string) (string, error) {
	return c[userID+"/"+channel], nil
}

func personalJob(id, user, channel string) Job {
	now := time.Now().Add(-time.Minute)
	return Job{
		ID: id, EventID: "personal-test-" + id, Channel: channel, Class: "standard", Title: "t", Message: "m",
		Status: StatusPending, NextAttemptAt: now, CreatedAt: now, UpdatedAt: now,
		TenantID: DefaultTenant, RecipientID: user,
	}
}

// A console job that names a person goes only to that person. It never uses the workspace targets
// or the workspace Slack webhook. It gets no app decoration.
func TestAConsolePersonsJobNeverGoesToWorkspaceTargets(t *testing.T) {
	ctx := context.Background()
	targets := Targets{Email: []string{"ops@workspace.example"}, Slack: []string{"https://hooks.example/x"}, SMS: []string{"+15550000000"}}
	people := consolePeople{"ann/email": "ann@example.test", "ann/slack": "U0ANN0001"}
	email, webhook, bot := &keptProvider{}, &keptProvider{}, &keptProvider{}
	store := NewMemoryStore()
	for _, j := range []Job{
		personalJob("e", "ann", ChannelEmail), personalJob("s", "ann", ChannelSlack),
		personalJob("gone", "bob", ChannelEmail), personalJob("gone-slack", "bob", ChannelSlack),
		personalJob("sms", "ann", ChannelSMS),
	} {
		if _, err := store.Enqueue(ctx, j); err != nil {
			t.Fatal(err)
		}
	}
	d := NewDispatcher(store, targets, map[string]Provider{ChannelEmail: email, ChannelSlack: webhook, ChannelSMS: webhook}, nil).
		WithRecipients(people).WithTenantSlack(bot, nil)
	if n, err := d.RunOnce(ctx); err != nil || n != 5 {
		t.Fatalf("RunOnce = %d, %v", n, err)
	}
	if len(email.sent) != 1 || len(email.sent[0].EmailRecipients) != 1 || email.sent[0].EmailRecipients[0] != "ann@example.test" {
		t.Fatalf("email = %+v", email.sent)
	}
	if len(bot.sent) != 1 || len(bot.sent[0].SlackUserIDs) != 1 || len(bot.sent[0].SlackWebhookURLs) != 0 {
		t.Fatalf("bot = %+v", bot.sent)
	}
	if len(webhook.sent) != 0 {
		t.Fatalf("a personal job reached a workspace provider: %+v", webhook.sent)
	}
	want := map[string]string{
		"gone":       "permanent delivery failure: person has no email address",
		"gone-slack": "permanent delivery failure: person has no slack address",
		"sms":        "permanent delivery failure: personal deliveries are email and slack only",
	}
	jobs, err := store.List(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, j := range jobs {
		if msg, dead := want[j.ID]; dead && (j.Status != StatusDead || j.LastError != msg) {
			t.Errorf("%s = %s %q", j.ID, j.Status, j.LastError)
		}
	}
}

func TestWithoutADirectoryAConsolePersonsJobIsDead(t *testing.T) {
	ctx := context.Background()
	email := &keptProvider{}
	store := NewMemoryStore()
	if _, err := store.Enqueue(ctx, personalJob("e", "ann", ChannelEmail)); err != nil {
		t.Fatal(err)
	}
	d := NewDispatcher(store, Targets{Email: []string{"ops@workspace.example"}}, map[string]Provider{ChannelEmail: email}, nil)
	if _, err := d.RunOnce(ctx); err != nil {
		t.Fatal(err)
	}
	jobs, _ := store.List(ctx, 0)
	if len(email.sent) != 0 || jobs[0].Status != StatusDead {
		t.Fatalf("sent %d, job %+v", len(email.sent), jobs[0])
	}
}
