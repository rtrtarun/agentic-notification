package delivery

import (
	"context"
	"errors"
	"strings"
	"testing"
)

type fakeDecorator struct {
	add  string
	err  error
	seen []Job
}

func (f *fakeDecorator) Decorate(_ context.Context, j Job, body string) (string, error) {
	f.seen = append(f.seen, j)
	if f.err != nil {
		return "", f.err
	}
	return body + f.add, nil
}

func TestDispatcherDecoratesTheTenantEmailAtSendTimeOnly(t *testing.T) {
	p := &scriptedProvider{}
	dir := &fakeDirectory{addr: map[string]string{"acme|u1|email": "u1@person.example"}}
	d, out, store, _ := tenantSetup(p, dir)
	dec := &fakeDecorator{add: "\n\nActions\nMark done: https://x.example/v1/actions/SECRET"}
	d.WithDecorator(dec)
	if _, err := out.Enqueue(context.Background(), tenantMsg("n-1", ChannelEmail)); err != nil {
		t.Fatal(err)
	}
	if got := onlyTenantJob(t, store).Message; strings.Contains(got, "SECRET") {
		t.Fatalf("the queued job holds the addition: %q", got)
	}
	if n, err := d.RunOnce(context.Background()); err != nil || n != 1 {
		t.Fatalf("RunOnce = %d, %v", n, err)
	}
	if len(p.reqs) != 1 || p.reqs[0].Message != "You have a task\n\nActions\nMark done: https://x.example/v1/actions/SECRET" {
		t.Fatalf("sent %+v", p.reqs)
	}
	if len(dec.seen) != 1 || dec.seen[0].EventID != "n-1" || dec.seen[0].TenantID != "acme" || dec.seen[0].RecipientID != "u1" {
		t.Fatalf("decorator saw %+v", dec.seen)
	}
	// The job as stored after sending still has the plain message.
	if got := onlyTenantJob(t, store).Message; strings.Contains(got, "SECRET") {
		t.Fatalf("the sent job holds the addition: %q", got)
	}
}

func TestDispatcherRetriesWhenTheDecoratorFailsAndNeverStoresItsError(t *testing.T) {
	p := &scriptedProvider{}
	dir := &fakeDirectory{addr: map[string]string{"acme|u1|email": "u1@person.example"}}
	d, out, store, _ := tenantSetup(p, dir)
	d.WithDecorator(&fakeDecorator{err: errors.New("look up notification for its links: db down")})
	if _, err := out.Enqueue(context.Background(), tenantMsg("n-1", ChannelEmail)); err != nil {
		t.Fatal(err)
	}
	if n, err := d.RunOnce(context.Background()); err != nil || n != 1 {
		t.Fatalf("RunOnce = %d, %v", n, err)
	}
	if len(p.reqs) != 0 {
		t.Fatal("the email was sent without its links")
	}
	j := onlyTenantJob(t, store)
	if j.Status != StatusPending || j.Attempts != 1 || !strings.Contains(j.LastError, "decorate message") {
		t.Fatalf("job = %+v", j)
	}
}

func TestDispatcherWithoutADecoratorSendsTheStoredMessage(t *testing.T) {
	p := &scriptedProvider{}
	dir := &fakeDirectory{addr: map[string]string{"acme|u1|email": "u1@person.example"}}
	d, out, _, _ := tenantSetup(p, dir)
	if _, err := out.Enqueue(context.Background(), tenantMsg("n-1", ChannelEmail)); err != nil {
		t.Fatal(err)
	}
	if _, err := d.RunOnce(context.Background()); err != nil || len(p.reqs) != 1 || p.reqs[0].Message != "You have a task" {
		t.Fatalf("sent %+v %v", p.reqs, err)
	}
}
