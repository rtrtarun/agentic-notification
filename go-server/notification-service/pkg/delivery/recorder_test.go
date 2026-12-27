package delivery

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"
)

type attemptLog struct{ calls []string }

func (l *attemptLog) DeliveryAttempted(channel, result string) {
	l.calls = append(l.calls, channel+" "+result)
}
func (l *attemptLog) DeliveryCapped(channel string) { l.calls = append(l.calls, channel+" capped") }

func TestDispatcherRecordsSentRetryAndDead(t *testing.T) {
	ctx := context.Background()
	p := &scriptedProvider{errs: []error{errors.New("down"), errors.New("down"), errors.New("down")}}
	d, out, _, clk := setup(p)
	log := &attemptLog{}
	d.WithRecorder(log).WithRecorder(nil) // nil is ignored
	out.routes["standard"] = []string{ChannelSlack}
	if _, err := out.Enqueue(ctx, msg("e1", "standard")); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		if _, err := d.RunOnce(ctx); err != nil {
			t.Fatal(err)
		}
		clk.t = clk.t.Add(time.Hour)
	}
	if _, err := out.Enqueue(ctx, msg("e2", "standard")); err != nil {
		t.Fatal(err)
	}
	if _, err := d.RunOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if want := []string{"slack retry", "slack retry", "slack dead", "slack sent"}; !slices.Equal(log.calls, want) {
		t.Fatalf("calls = %q, want %q", log.calls, want)
	}
}

func TestDispatcherRecordsACappedJob(t *testing.T) {
	ctx := context.Background()
	d, out, _, _ := setup(&scriptedProvider{})
	log := &attemptLog{}
	d.WithRecorder(log).WithDailyCap(ChannelSMS, 1)
	out.routes["standard"] = []string{ChannelSMS}
	for _, id := range []string{"e1", "e2"} {
		if _, err := out.Enqueue(ctx, msg(id, "standard")); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := d.RunOnce(ctx); err != nil {
		t.Fatal(err)
	}
	slices.Sort(log.calls)
	if want := []string{"sms capped", "sms dead", "sms sent"}; !slices.Equal(log.calls, want) {
		t.Fatalf("calls = %q, want %q", log.calls, want)
	}
}
