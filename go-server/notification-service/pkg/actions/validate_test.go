package actions

import (
	"strings"
	"testing"
)

func TestValidatePayload(t *testing.T) {
	long := strings.Repeat("x", 129)
	cases := []struct {
		name    string
		payload map[string]any
		want    string // "" means accepted; else the exact "field: message"
	}{
		{"nothing", nil, ""},
		{"null actionUrls", map[string]any{"actionUrls": nil}, ""},
		{"empty actionUrls", map[string]any{"actionUrls": map[string]any{}}, ""},
		{"complete", map[string]any{"taskId": "T-1", "actionUrls": map[string]any{"complete": "x"}}, ""},
		{"every key", map[string]any{"taskId": "T", "jobId": "J", "actionUrls": map[string]any{
			"complete": "", "snooze_2h": "", "approve": "", "reject": "", "unblock": "", "view": "https://t.example/1"}}, ""},
		{"unknown key", map[string]any{"taskId": "T", "actionUrls": map[string]any{"acknowledge": "x"}}, "actionUrls.acknowledge: is not a known action"},
		{"unknown key with odd text", map[string]any{"actionUrls": map[string]any{"a b\nc": "x"}}, "actionUrls.(key): is not a known action"},
		{"keys are checked in order", map[string]any{"actionUrls": map[string]any{"zzz": "x", "aaa": "x"}}, "actionUrls.aaa: is not a known action"},
		{"not an object", map[string]any{"actionUrls": "https://x"}, "payload.actionUrls: must be a JSON object"},
		{"value not a string", map[string]any{"taskId": "T", "actionUrls": map[string]any{"complete": 5.0}}, "actionUrls.complete: must be a string"},
		{"missing taskId", map[string]any{"actionUrls": map[string]any{"complete": "x"}}, "payload.taskId: is required for actionUrls.complete"},
		{"missing taskId for snooze", map[string]any{"actionUrls": map[string]any{"snooze_2h": "x"}}, "payload.taskId: is required for actionUrls.snooze_2h"},
		{"missing taskId for unblock", map[string]any{"actionUrls": map[string]any{"unblock": "x"}}, "payload.taskId: is required for actionUrls.unblock"},
		{"missing jobId for approve", map[string]any{"taskId": "T", "actionUrls": map[string]any{"approve": "x"}}, "payload.jobId: is required for actionUrls.approve"},
		{"missing jobId for reject", map[string]any{"actionUrls": map[string]any{"reject": "x"}}, "payload.jobId: is required for actionUrls.reject"},
		{"null taskId", map[string]any{"taskId": nil, "actionUrls": map[string]any{"complete": "x"}}, "payload.taskId: is required for actionUrls.complete"},
		{"number taskId", map[string]any{"taskId": 42.0, "actionUrls": map[string]any{"complete": "x"}}, "payload.taskId: must be a string of 1 to 128 characters (needed by actionUrls.complete)"},
		{"empty taskId", map[string]any{"taskId": "", "actionUrls": map[string]any{"complete": "x"}}, "payload.taskId: must be a string of 1 to 128 characters (needed by actionUrls.complete)"},
		{"long taskId", map[string]any{"taskId": long, "actionUrls": map[string]any{"complete": "x"}}, "payload.taskId: must be a string of 1 to 128 characters (needed by actionUrls.complete)"},
		{"taskId at the limit", map[string]any{"taskId": long[:128], "actionUrls": map[string]any{"complete": "x"}}, ""},
		{"view http", map[string]any{"actionUrls": map[string]any{"view": "http://t.example/1"}}, "actionUrls.view: must be an https URL of at most 2048 characters without spaces or line breaks"},
		{"view empty", map[string]any{"actionUrls": map[string]any{"view": ""}}, "actionUrls.view: must be an https URL of at most 2048 characters without spaces or line breaks"},
		{"view no host", map[string]any{"actionUrls": map[string]any{"view": "https:///x"}}, "actionUrls.view: must be an https URL of at most 2048 characters without spaces or line breaks"},
		{"view user info", map[string]any{"actionUrls": map[string]any{"view": "https://u:p@t.example/"}}, "actionUrls.view: must be an https URL of at most 2048 characters without spaces or line breaks"},
		{"view too long", map[string]any{"actionUrls": map[string]any{"view": "https://t.example/" + strings.Repeat("a", 2040)}}, "actionUrls.view: must be an https URL of at most 2048 characters without spaces or line breaks"},
		{"view with LF", map[string]any{"actionUrls": map[string]any{"view": "https://t.example/\nX-Injected: 1"}}, "actionUrls.view: must be an https URL of at most 2048 characters without spaces or line breaks"},
		{"view with CR", map[string]any{"actionUrls": map[string]any{"view": "https://t.example/\rx"}}, "actionUrls.view: must be an https URL of at most 2048 characters without spaces or line breaks"},
		{"view with line separator", map[string]any{"actionUrls": map[string]any{"view": "https://t.example/ x"}}, "actionUrls.view: must be an https URL of at most 2048 characters without spaces or line breaks"},
		{"view with space", map[string]any{"actionUrls": map[string]any{"view": "https://t.example/a b"}}, "actionUrls.view: must be an https URL of at most 2048 characters without spaces or line breaks"},
		{"view with tab", map[string]any{"actionUrls": map[string]any{"view": "https://t.example/\t"}}, "actionUrls.view: must be an https URL of at most 2048 characters without spaces or line breaks"},
		{"labels ok", map[string]any{"actionLabels": map[string]any{"complete": "Finish it", "view": "Open"}}, ""},
		{"labels null", map[string]any{"actionLabels": nil}, ""},
		{"labels not an object", map[string]any{"actionLabels": []any{"x"}}, "payload.actionLabels: must be a JSON object"},
		{"label unknown key", map[string]any{"actionLabels": map[string]any{"acknowledge": "Ok"}}, "actionLabels.acknowledge: is not a known action"},
		{"label not a string", map[string]any{"actionLabels": map[string]any{"complete": 1.0}}, "actionLabels.complete: must be 1 to 40 printable characters on one line"},
		{"label empty", map[string]any{"actionLabels": map[string]any{"complete": ""}}, "actionLabels.complete: must be 1 to 40 printable characters on one line"},
		{"label too long", map[string]any{"actionLabels": map[string]any{"complete": strings.Repeat("a", 41)}}, "actionLabels.complete: must be 1 to 40 printable characters on one line"},
		{"label at the limit", map[string]any{"actionLabels": map[string]any{"complete": strings.Repeat("é", 40)}}, ""},
		{"label with LF", map[string]any{"actionLabels": map[string]any{"complete": "a\nb"}}, "actionLabels.complete: must be 1 to 40 printable characters on one line"},
		{"label with CR", map[string]any{"actionLabels": map[string]any{"complete": "a\rb"}}, "actionLabels.complete: must be 1 to 40 printable characters on one line"},
		{"label with tab", map[string]any{"actionLabels": map[string]any{"complete": "a\tb"}}, "actionLabels.complete: must be 1 to 40 printable characters on one line"},
		{"label with line separator", map[string]any{"actionLabels": map[string]any{"complete": "a b"}}, "actionLabels.complete: must be 1 to 40 printable characters on one line"},
		{"label with invalid utf-8", map[string]any{"actionLabels": map[string]any{"complete": "a\xffb"}}, "actionLabels.complete: must be 1 to 40 printable characters on one line"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := ValidatePayload(c.payload)
			got := ""
			if err != nil {
				got = err.Error()
			}
			if got != c.want {
				t.Fatalf("got %q, want %q", got, c.want)
			}
		})
	}
}

// An error never repeats a value the sender gave.
func TestValidatePayloadErrorsDoNotEchoValues(t *testing.T) {
	err := ValidatePayload(map[string]any{"actionUrls": map[string]any{"view": "http://secret.example/token-123"}})
	if err == nil || strings.Contains(err.Error(), "secret") || strings.Contains(err.Error(), "token-123") {
		t.Fatalf("err = %v", err)
	}
}
