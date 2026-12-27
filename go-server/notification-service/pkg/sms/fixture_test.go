package sms

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
)

// fixturePath is the provider fixture shared with the Java service (docs/contract/providers).
const fixturePath = "../../../../docs/contract/providers/sms-http.json"

type smsFixture struct {
	BodyTemplate []struct {
		Name, Template, To, Text, Body string
	} `json:"bodyTemplate"`
	Mask []struct{ Number, Masked string } `json:"mask"`
}

func loadFixture(t *testing.T) smsFixture {
	t.Helper()
	raw, err := os.ReadFile(fixturePath)
	if err != nil {
		t.Fatal(err)
	}
	var f smsFixture
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatal(err)
	}
	return f
}

// TestHTTPBodyMatchesSharedFixture proves the exact bytes posted, which the Java gateway must reproduce.
func TestHTTPBodyMatchesSharedFixture(t *testing.T) {
	for _, c := range loadFixture(t).BodyTemplate {
		t.Run(c.Name, func(t *testing.T) {
			var got string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				b, _ := io.ReadAll(r.Body)
				got = string(b)
			}))
			defer srv.Close()
			g, err := NewHTTP(srv.URL, nil, c.Template)
			if err != nil {
				t.Fatal(err)
			}
			if err := g.Send(context.Background(), c.To, c.Text); err != nil {
				t.Fatal(err)
			}
			if got != c.Body {
				t.Fatalf("body = %q, want %q", got, c.Body)
			}
		})
	}
}

func TestMaskMatchesSharedFixture(t *testing.T) {
	for _, c := range loadFixture(t).Mask {
		if got := MaskNumber(c.Number); got != c.Masked {
			t.Errorf("MaskNumber(%q) = %q, want %q", c.Number, got, c.Masked)
		}
	}
}
