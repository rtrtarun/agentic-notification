package delivery

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/agentpulse/notification-service/pkg/notification"
)

const (
	testSlackToken = "xoxb-unit-test-secret-token"
	testSlackUser  = "U0ANN0001"
)

// fakeSlackAPI is a Slack Web API that records chat.postMessage calls and answers as told.
type fakeSlackAPI struct {
	mu      sync.Mutex
	srv     *httptest.Server
	calls   []slackCall
	respond func(w http.ResponseWriter, r *http.Request)
}

type slackCall struct {
	Path   string
	Auth   string
	Header http.Header
	Body   map[string]any
}

func newFakeSlackAPI(t *testing.T) *fakeSlackAPI {
	t.Helper()
	f := &fakeSlackAPI{}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.mu.Lock()
		f.calls = append(f.calls, slackCall{Path: r.URL.Path, Auth: r.Header.Get("Authorization"), Header: r.Header.Clone(), Body: body})
		respond := f.respond
		f.mu.Unlock()
		if respond != nil {
			respond(w, r)
			return
		}
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeSlackAPI) answer(status int, body string, header ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.respond = func(w http.ResponseWriter, _ *http.Request) {
		for i := 0; i+1 < len(header); i += 2 {
			w.Header().Set(header[i], header[i+1])
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}
}

func (f *fakeSlackAPI) recorded() []slackCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]slackCall(nil), f.calls...)
}

func newTestBot(t *testing.T, api *fakeSlackAPI) *SlackBotProvider {
	t.Helper()
	p, err := NewSlackBotProvider(testSlackToken, api.srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func dmRequest() notification.NotificationRequest {
	return notification.NotificationRequest{
		Title: "Task <1> & more", Message: "Review <https://evil.example|click> & done",
		SlackUserIDs: []string{testSlackUser},
		Actions: []notification.ActionLink{
			{Key: "complete", Label: "Mark done", URL: "https://app.example/v1/actions/TOKENA"},
			{Key: "view", Label: "Open", URL: "https://app.example/tasks/1"},
		},
	}
}

func TestSlackBotSendsTheDirectMessage(t *testing.T) {
	api := newFakeSlackAPI(t)
	if err := newTestBot(t, api).Send(context.Background(), dmRequest()); err != nil {
		t.Fatalf("Send: %v", err)
	}
	calls := api.recorded()
	if len(calls) != 1 {
		t.Fatalf("calls = %d", len(calls))
	}
	c := calls[0]
	if c.Path != "/chat.postMessage" || c.Auth != "Bearer "+testSlackToken {
		t.Fatalf("path %q auth %q", c.Path, c.Auth)
	}
	if !strings.HasPrefix(c.Header.Get("Content-Type"), "application/json") {
		t.Errorf("content type %q", c.Header.Get("Content-Type"))
	}
	if c.Body["channel"] != testSlackUser || c.Body["unfurl_links"] != false || c.Body["unfurl_media"] != false {
		t.Fatalf("body = %+v", c.Body)
	}
	blocks := c.Body["blocks"].([]any)
	if len(blocks) != 2 {
		t.Fatalf("blocks = %+v", blocks)
	}
	section := blocks[0].(map[string]any)
	text := section["text"].(map[string]any)["text"].(string)
	want := "*Task &lt;1&gt; &amp; more*\nReview &lt;https://evil.example|click&gt; &amp; done"
	if section["type"] != "section" || text != want || c.Body["text"] != want {
		t.Fatalf("section text %q, fallback %q", text, c.Body["text"])
	}
	actionsBlock := blocks[1].(map[string]any)
	elements := actionsBlock["elements"].([]any)
	if actionsBlock["type"] != "actions" || len(elements) != 2 {
		t.Fatalf("actions = %+v", actionsBlock)
	}
	for i, wantKey := range []string{"complete", "view"} {
		b := elements[i].(map[string]any)
		// Slack rejects a button without an action_id (invalid_blocks), even with a url.
		if b["type"] != "button" || b["action_id"] != "ap_action_"+wantKey || b["url"] == "" {
			t.Fatalf("button %d = %+v", i, b)
		}
		if b["text"].(map[string]any)["type"] != "plain_text" {
			t.Fatalf("button %d text = %+v", i, b["text"])
		}
	}
	if elements[0].(map[string]any)["url"] != "https://app.example/v1/actions/TOKENA" {
		t.Errorf("button url = %v", elements[0].(map[string]any)["url"])
	}
}

func TestSlackBotMessageWithoutLinksHasNoActionsBlockAndLongTextIsCut(t *testing.T) {
	api := newFakeSlackAPI(t)
	req := notification.NotificationRequest{Title: "T", Message: strings.Repeat("x", 5000), SlackUserIDs: []string{testSlackUser}}
	req.Actions = []notification.ActionLink{{Key: "view", Label: "Open", URL: "https://a.example/" + strings.Repeat("p", 3100)}}
	if err := newTestBot(t, api).Send(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	blocks := api.recorded()[0].Body["blocks"].([]any)
	if len(blocks) != 1 {
		t.Fatalf("blocks = %d, want only the section (the over-long url button is dropped)", len(blocks))
	}
	if n := len([]rune(blocks[0].(map[string]any)["text"].(map[string]any)["text"].(string))); n > 3000 {
		t.Fatalf("section text is %d characters", n)
	}
}

func TestSlackBotDoesNothingWithoutUserIDsAndRefusesNonUserIDs(t *testing.T) {
	api := newFakeSlackAPI(t)
	p := newTestBot(t, api)
	if err := p.Send(context.Background(), notification.NotificationRequest{Title: "x"}); err != nil {
		t.Fatalf("no ids: %v", err)
	}
	for _, id := range []string{"C0123456", "#general", "@ann", "u0abc", ""} {
		err := p.Send(context.Background(), notification.NotificationRequest{Title: "x", SlackUserIDs: []string{id}})
		if !errors.Is(err, ErrPermanent) || (id != "" && strings.Contains(err.Error(), id)) {
			t.Errorf("id %q: err = %v", id, err)
		}
	}
	if len(api.recorded()) != 0 {
		t.Fatal("the bot called Slack for a value that is not a user id")
	}
}

func TestSlackBotOutcomes(t *testing.T) {
	cases := []struct {
		name      string
		status    int
		body      string
		header    []string
		permanent bool
		retry     bool
		wantAfter time.Duration
		wantText  string
	}{
		{name: "ok", status: 200, body: `{"ok":true}`},
		{name: "rate limited 429", status: 429, body: `{"ok":false,"error":"ratelimited"}`, header: []string{"Retry-After", "7"}, retry: true, wantAfter: 7 * time.Second, wantText: "rate limited"},
		{name: "429 without a header", status: 429, body: ``, retry: true},
		{name: "429 with a huge header", status: 429, body: ``, header: []string{"Retry-After", "999999"}, retry: true, wantAfter: maxBackoff},
		{name: "ratelimited code", status: 200, body: `{"ok":false,"error":"ratelimited"}`, retry: true, wantText: "ratelimited"},
		{name: "internal error code", status: 200, body: `{"ok":false,"error":"internal_error"}`, retry: true},
		{name: "500", status: 500, body: `oops`, retry: true, wantText: "status 500"},
		{name: "502", status: 502, body: ``, retry: true},
		{name: "invalid_auth", status: 200, body: `{"ok":false,"error":"invalid_auth"}`, permanent: true, wantText: "invalid_auth"},
		{name: "not_authed", status: 200, body: `{"ok":false,"error":"not_authed"}`, permanent: true},
		{name: "account_inactive", status: 200, body: `{"ok":false,"error":"account_inactive"}`, permanent: true},
		{name: "token_revoked", status: 200, body: `{"ok":false,"error":"token_revoked"}`, permanent: true},
		{name: "channel_not_found", status: 200, body: `{"ok":false,"error":"channel_not_found"}`, permanent: true, wantText: "channel_not_found"},
		{name: "user_not_found", status: 200, body: `{"ok":false,"error":"user_not_found"}`, permanent: true},
		{name: "msg_too_long", status: 200, body: `{"ok":false,"error":"msg_too_long"}`, permanent: true},
		{name: "invalid_blocks", status: 200, body: `{"ok":false,"error":"invalid_blocks"}`, permanent: true},
		{name: "unknown code", status: 200, body: `{"ok":false,"error":"brand_new_code"}`, permanent: true, wantText: "brand_new_code"},
		{name: "hostile code is not echoed", status: 200, body: `{"ok":false,"error":"<script>U0ANN0001 xoxb-unit-test-secret-token"}`, permanent: true, wantText: "unknown_error"},
		{name: "400 with a body that is not json", status: 400, body: `bad`, permanent: true},
		{name: "401 with a body that is not json", status: 401, body: ``, permanent: true},
		{name: "200 with a body that is not json", status: 200, body: `<html>`, retry: true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			api := newFakeSlackAPI(t)
			api.answer(c.status, c.body, c.header...)
			err := newTestBot(t, api).Send(context.Background(), dmRequest())
			if c.status == 200 && !c.permanent && !c.retry {
				if err != nil {
					t.Fatalf("err = %v", err)
				}
				return
			}
			if err == nil {
				t.Fatal("expected an error")
			}
			if errors.Is(err, ErrPermanent) != c.permanent {
				t.Fatalf("permanent = %v, want %v (%v)", errors.Is(err, ErrPermanent), c.permanent, err)
			}
			var ra *RetryAfterError
			if got := errors.As(err, &ra); got != (c.retry && (c.status == 429 || strings.Contains(c.body, "ratelimited") || strings.Contains(c.body, "internal_error"))) {
				t.Fatalf("RetryAfterError = %v for %v", got, err)
			}
			if ra != nil && ra.After != c.wantAfter {
				t.Errorf("retry after %v, want %v", ra.After, c.wantAfter)
			}
			if c.wantText != "" && !strings.Contains(err.Error(), c.wantText) {
				t.Errorf("error %q lacks %q", err, c.wantText)
			}
			for _, secret := range []string{testSlackToken, testSlackUser, "TOKENA", "Task", "<script>"} {
				if strings.Contains(err.Error(), secret) || strings.Contains(RedactError(err), secret) {
					t.Errorf("error leaks %q: %v", secret, err)
				}
			}
		})
	}
}

func TestSlackBotNetworkAndTimeoutErrorsAreRetryableAndRedacted(t *testing.T) {
	api := newFakeSlackAPI(t)
	p := newTestBot(t, api)
	api.srv.Close() // connection refused
	err := p.Send(context.Background(), dmRequest())
	if err == nil || errors.Is(err, ErrPermanent) {
		t.Fatalf("err = %v, want a retryable error", err)
	}
	for _, secret := range []string{testSlackToken, testSlackUser, "TOKENA"} {
		if strings.Contains(err.Error(), secret) {
			t.Errorf("error leaks %q: %v", secret, err)
		}
	}

	slow := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { time.Sleep(2 * time.Second) }))
	defer slow.Close()
	p, _ = NewSlackBotProvider(testSlackToken, slow.URL)
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if err := p.Send(ctx, dmRequest()); err == nil || errors.Is(err, ErrPermanent) {
		t.Fatalf("timeout err = %v", err)
	}
}

func TestSlackBotFollowsNoRedirects(t *testing.T) {
	target := newFakeSlackAPI(t)
	redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.srv.URL+"/chat.postMessage", http.StatusTemporaryRedirect)
	}))
	defer redirector.Close()
	p, _ := NewSlackBotProvider(testSlackToken, redirector.URL)
	if err := p.Send(context.Background(), dmRequest()); err == nil {
		t.Fatal("a redirect was treated as success")
	}
	if len(target.recorded()) != 0 {
		t.Fatal("the bot (and its token) followed a redirect")
	}
}

func TestNewSlackBotProviderRefusesBadInput(t *testing.T) {
	for name, args := range map[string][2]string{
		"empty token":   {"", "https://slack.com/api"},
		"relative url":  {testSlackToken, "/api"},
		"ftp url":       {testSlackToken, "ftp://slack.com/api"},
		"unparseable":   {testSlackToken, "://x"},
		"no host":       {testSlackToken, "https:///api"},
		"empty api url": {testSlackToken, ""},
	} {
		if _, err := NewSlackBotProvider(args[0], args[1]); err == nil {
			t.Errorf("%s: expected an error", name)
		} else if strings.Contains(err.Error(), testSlackToken) {
			t.Errorf("%s: the error repeats the token", name)
		}
	}
	p, err := NewSlackBotProvider(testSlackToken, "https://slack.com/api/")
	if err != nil || p.baseURL != "https://slack.com/api" || p.Name() != "slack-bot" {
		t.Fatalf("provider = %+v, %v", p, err)
	}
}

func TestNewSlackBotProviderRefusesForeignHost(t *testing.T) {
	for _, raw := range []string{
		"https://evil.example", "https://evil.example/api", "https://evilslack.com/api",
		"https://slack.com.evil.example/api", "http://slack.com/api",
		"https://user:pass@slack.com/api", "https://slack.com@evil.example/api",
		"https://slack.com/api?x=1", "https://slack.com/api#frag",
	} {
		if _, err := NewSlackBotProvider(testSlackToken, raw); err == nil {
			t.Errorf("%s: expected the constructor to refuse it", raw)
		} else if strings.Contains(err.Error(), testSlackToken) {
			t.Errorf("%s: the error repeats the token", raw)
		}
	}
	for _, raw := range []string{"https://slack.com/api", "https://api.slack.com/api", "http://localhost:9/api", "http://127.0.0.1:9"} {
		if _, err := NewSlackBotProvider(testSlackToken, raw); err != nil {
			t.Errorf("%s: %v", raw, err)
		}
	}
}

func TestSlackBodyNeutralisesMentionsAndLinks(t *testing.T) {
	api := newFakeSlackAPI(t)
	req := notification.NotificationRequest{
		Title:        "<!channel> & <!here>",
		Message:      "ping <@U999> see <http://x|y> & <!subteam^S1>",
		SlackUserIDs: []string{testSlackUser},
	}
	if err := newTestBot(t, api).Send(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	calls := api.recorded()
	if len(calls) != 1 {
		t.Fatalf("calls = %d", len(calls))
	}
	body := calls[0].Body
	if body["channel"] != testSlackUser || body["unfurl_links"] != false || body["unfurl_media"] != false {
		t.Fatalf("channel/unfurl = %v %v %v", body["channel"], body["unfurl_links"], body["unfurl_media"])
	}
	section := body["blocks"].([]any)[0].(map[string]any)["text"].(map[string]any)["text"].(string)
	for _, text := range []string{body["text"].(string), section} {
		for _, want := range []string{"&lt;!channel&gt;", "&lt;!here&gt;", "&lt;@U999&gt;", "&lt;http://x|y&gt;", "&amp;"} {
			if !strings.Contains(text, want) {
				t.Errorf("text %q lacks the escaped form %q", text, want)
			}
		}
		if strings.ContainsAny(text, "<>") {
			t.Errorf("text %q still holds a raw angle bracket", text)
		}
		rest := strings.NewReplacer("&amp;", "", "&lt;", "", "&gt;", "").Replace(text)
		if strings.Contains(rest, "&") {
			t.Errorf("text %q holds an unescaped ampersand", text)
		}
	}
}
