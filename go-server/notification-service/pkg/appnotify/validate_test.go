package appnotify

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestSubmitRefusesBadFieldsAndNamesThem(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*Request)
		field  string
	}{
		{"no tenant", func(r *Request) { r.TenantID = "" }, "tenantId"},
		{"default tenant", func(r *Request) { r.TenantID = "DeFaUlT" }, "tenantId"},
		{"padded tenant", func(r *Request) { r.TenantID = " acme" }, "tenantId"},
		{"no user", func(r *Request) { r.UserID = "" }, "userId"},
		{"user with slash", func(r *Request) { r.UserID = "a/b" }, "userId"},
		{"no key", func(r *Request) { r.IdempotencyKey = "" }, "idempotencyKey"},
		{"long key", func(r *Request) { r.IdempotencyKey = strings.Repeat("k", 321) }, "idempotencyKey"},
		{"key with newline", func(r *Request) { r.IdempotencyKey = "a\nb" }, "idempotencyKey"},
		{"key not ascii", func(r *Request) { r.IdempotencyKey = "café" }, "idempotencyKey"},
		{"upper source", func(r *Request) { r.Source = "Taskify" }, "source"},
		{"long source", func(r *Request) { r.Source = strings.Repeat("a", 51) }, "source"},
		{"no event type", func(r *Request) { r.EventType = "" }, "eventType"},
		{"event type with space", func(r *Request) { r.EventType = "task assigned" }, "eventType"},
		{"event type too long", func(r *Request) { r.EventType = strings.Repeat("a", 101) }, "eventType"},
		{"no title", func(r *Request) { r.Title = "" }, "title"},
		{"title with newline", func(r *Request) { r.Title = "line one\nline two" }, "title"},
		{"title with carriage return", func(r *Request) { r.Title = "one\rtwo" }, "title"},
		{"title with tab", func(r *Request) { r.Title = "one\ttwo" }, "title"},
		{"title with line separator", func(r *Request) { r.Title = "one two" }, "title"},
		{"title too long", func(r *Request) { r.Title = strings.Repeat("a", 501) }, "title"},
		{"no body", func(r *Request) { r.Body = "" }, "body"},
		{"body too long", func(r *Request) { r.Body = strings.Repeat("a", 20001) }, "body"},
		{"empty channels", func(r *Request) { r.Channels = []string{} }, "channels"},
		{"unknown channel", func(r *Request) { r.Channels = []string{"sms"} }, "channels"},
		{"repeated channel", func(r *Request) { r.Channels = []string{"email", "email"} }, "channels"},
		{"unknown hint", func(r *Request) { r.PriorityHint = "urgent" }, "priorityHint"},
		{"bypassDigest string", func(r *Request) { r.Payload["bypassDigest"] = "true" }, "payload.bypassDigest"},
		{"unknown action key", func(r *Request) { r.Payload["actionUrls"] = map[string]any{"acknowledge": "x"} }, "actionUrls.acknowledge"},
		{"actionUrls not an object", func(r *Request) { r.Payload["actionUrls"] = []any{"x"} }, "payload.actionUrls"},
		{"approve without a job id", func(r *Request) { r.Payload["actionUrls"] = map[string]any{"approve": "x"} }, "payload.jobId"},
		{"task id is a number", func(r *Request) { r.Payload["taskId"] = 7.0 }, "payload.taskId"},
		{"view with a line break", func(r *Request) {
			r.Payload["actionUrls"] = map[string]any{"view": "https://taskify.example/t/1\nBcc: evil@example.test"}
		}, "actionUrls.view"},
		{"label with a line break", func(r *Request) { r.Payload["actionLabels"] = map[string]any{"complete": "Done\nBcc: x"} }, "actionLabels.complete"},
		{"label for an unknown action", func(r *Request) { r.Payload["actionLabels"] = map[string]any{"nope": "Done"} }, "actionLabels.nope"},
		{"bypassDigest null", func(r *Request) { r.Payload["bypassDigest"] = nil }, "payload.bypassDigest"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			fp := &fakePipeline{}
			req := taskifyRequest()
			c.mutate(&req)
			_, err := NewService(fp, nil).Submit(context.Background(), req)
			if err == nil || !IsInvalid(err) {
				t.Fatalf("err = %v, want a validation error", err)
			}
			if !strings.Contains(err.Error(), c.field) {
				t.Errorf("error %q does not name %q", err, c.field)
			}
			if len(fp.events) != 0 {
				t.Error("an invalid request reached the pipeline")
			}
		})
	}
}

func TestValidationErrorsNeverEchoTheValue(t *testing.T) {
	secrets := map[string]func(*Request){
		"Leaky title\nsecond":      func(r *Request) { r.Title = "Leaky title\nsecond" },
		"Leaky Source":             func(r *Request) { r.Source = "Leaky Source" },
		"leaky channel":            func(r *Request) { r.Channels = []string{"leaky channel"} },
		"leaky-hint":               func(r *Request) { r.PriorityHint = "leaky-hint" },
		"bad event type leaked":    func(r *Request) { r.EventType = "bad event type leaked" },
		"padded tenant leaked ":    func(r *Request) { r.TenantID = "padded tenant leaked " },
		"user leaked/with/slashes": func(r *Request) { r.UserID = "user leaked/with/slashes" },
	}
	for secret, mutate := range secrets {
		req := taskifyRequest()
		mutate(&req)
		_, err := NewService(&fakePipeline{}, nil).Submit(context.Background(), req)
		if err == nil || strings.Contains(err.Error(), secret) {
			t.Errorf("error %v echoes %q", err, secret)
		}
	}
}

func TestSubmitAcceptsBoundaryValues(t *testing.T) {
	for name, mutate := range map[string]func(*Request){
		"500 character title":    func(r *Request) { r.Title = strings.Repeat("é", 500) },
		"20000 character body":   func(r *Request) { r.Body = strings.Repeat("a", 20000) },
		"all five channels":      func(r *Request) { r.Channels = []string{"slack", "email", "in_app", "webhook", "digest"} },
		"bypassDigest false":     func(r *Request) { r.Payload["bypassDigest"] = false },
		"every hint low":         func(r *Request) { r.PriorityHint = "low" },
		"email-shaped user":      func(r *Request) { r.UserID = "ann@example.test" },
		"multi-line body":        func(r *Request) { r.Body = "a\nb\r\nc\td" },
		"title with punctuation": func(r *Request) { r.Title = `Fix "the" build: <now> & later` },
	} {
		req := taskifyRequest()
		mutate(&req)
		if _, err := NewService(&fakePipeline{}, nil).Submit(context.Background(), req); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestIsInvalid(t *testing.T) {
	if IsInvalid(errors.New("x")) || IsInvalid(nil) {
		t.Error("a plain error is not invalid")
	}
	if !IsInvalid(invalid("title", "bad")) {
		t.Error("ValidationError must be invalid")
	}
}
