package delivery

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSlackLookupByEmail(t *testing.T) {
	const address = "ann@example.test"
	for name, tc := range map[string]struct {
		status    int
		reply     string
		want      string
		wantErr   bool
		permanent bool
	}{
		"found":         {200, `{"ok":true,"user":{"id":"U0ANN0001"}}`, "U0ANN0001", false, false},
		"no account":    {200, `{"ok":false,"error":"users_not_found"}`, "", false, false},
		"deactivated":   {200, `{"ok":true,"user":{"id":"U0ANN0001","deleted":true}}`, "", false, false},
		"not a user id": {200, `{"ok":true,"user":{"id":"C123"}}`, "", true, true},
		"missing scope": {200, `{"ok":false,"error":"missing_scope"}`, "", true, true},
		"rate limited":  {429, ``, "", true, false},
		"server error":  {502, ``, "", true, false},
		"odd status":    {201, `{"ok":true,"user":{"id":"U0ANN0001"}}`, "", true, false},
	} {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/users.lookupByEmail" || r.URL.RawQuery != "" || r.PostFormValue("email") != address {
					t.Errorf("request = %s %s", r.Method, r.URL)
				}
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.reply))
			}))
			defer srv.Close()
			p, err := NewSlackBotProvider("xoxb-test", srv.URL)
			if err != nil {
				t.Fatal(err)
			}
			got, err := p.ByEmail(context.Background(), address)
			if got != tc.want || (err != nil) != tc.wantErr || errors.Is(err, ErrPermanent) != tc.permanent {
				t.Fatalf("ByEmail = %q, %v", got, err)
			}
			if err != nil && (strings.Contains(err.Error(), address) || strings.Contains(err.Error(), "xoxb-")) {
				t.Fatalf("the error leaks: %v", err)
			}
		})
	}
}

func TestSlackLookupNetworkFailureNamesNothingSecret(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	p, err := NewSlackBotProvider("xoxb-test", srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	srv.Close()
	if _, err := p.ByEmail(context.Background(), "ann@example.test"); err == nil || strings.Contains(err.Error(), "ann@") {
		t.Fatalf("err = %v", err)
	}
}
