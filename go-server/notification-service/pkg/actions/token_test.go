package actions

import (
	"encoding/base64"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"
)

const (
	testSecret  = "0123456789abcdef0123456789abcdef-signing"
	otherSecret = "ffffffffffffffffffffffffffffffff-other"
)

var testCreated = time.Date(2026, 12, 5, 10, 0, 0, 123456789, time.UTC)

func newTestCodec(t *testing.T, secret string) *Codec {
	t.Helper()
	c, err := NewCodec(secret)
	if err != nil {
		t.Fatal(err)
	}
	return c.WithClock(func() time.Time { return testCreated.Add(time.Hour) })
}

func mint(t *testing.T, c *Codec, action string) string {
	t.Helper()
	tok, err := c.Mint("tenant_dev", "u-1", "n-abc", action, testCreated)
	if err != nil {
		t.Fatalf("mint: %v", err)
	}
	return tok
}

func TestNewCodecRefusesAShortSecret(t *testing.T) {
	if _, err := NewCodec("short"); !errors.Is(err, ErrSecretTooShort) {
		t.Fatalf("NewCodec = %v, want ErrSecretTooShort", err)
	}
}

func TestMintAndVerifyRoundTrip(t *testing.T) {
	c := newTestCodec(t, testSecret)
	tok := mint(t, c, "snooze_2h")
	claims, act, err := c.Verify(tok)
	if err != nil {
		t.Fatalf("verify: %v", err)
	}
	wantExp := testCreated.Truncate(time.Microsecond).Add(TokenTTL).Unix()
	if claims.TenantID != "tenant_dev" || claims.UserID != "u-1" || claims.NotificationID != "n-abc" || claims.Action != "snooze_2h" || claims.Expiry != wantExp {
		t.Fatalf("claims = %+v", claims)
	}
	if act.Callback != "snooze" || act.Duration != "2h" {
		t.Fatalf("action = %+v: the duration comes from the action key", act)
	}
	if len(tok) > MaxTokenLen || !strings.HasPrefix(tok, "v1.") || strings.Count(tok, ".") != 2 {
		t.Fatalf("token shape: %q", tok)
	}
}

func TestMintIsTheSameEveryTimeAndDiffersPerAction(t *testing.T) {
	c := newTestCodec(t, testSecret)
	a, b := mint(t, c, "complete"), mint(t, c, "complete")
	if a != b {
		t.Fatal("one action on one notification must always give the same token")
	}
	if a == mint(t, c, "unblock") {
		t.Fatal("two actions must not share a token")
	}
	// The expiry is made from the stored time, not from the clock.
	later := newTestCodec(t, testSecret).WithClock(func() time.Time { return testCreated.Add(48 * time.Hour) })
	if mint(t, later, "complete") != a {
		t.Fatal("the token must not depend on when it is made")
	}
}

func TestMintRefusals(t *testing.T) {
	c := newTestCodec(t, testSecret)
	cases := map[string]func() error{
		"view has no token": func() error { _, e := c.Mint("t1", "u1", "n1", "view", testCreated); return e },
		"unknown action":    func() error { _, e := c.Mint("t1", "u1", "n1", "acknowledge", testCreated); return e },
		"default tenant":    func() error { _, e := c.Mint("DeFault", "u1", "n1", "complete", testCreated); return e },
		"bad user":          func() error { _, e := c.Mint("t1", "a b", "n1", "complete", testCreated); return e },
		"no notification":   func() error { _, e := c.Mint("t1", "u1", "", "complete", testCreated); return e },
		"no time":           func() error { _, e := c.Mint("t1", "u1", "n1", "complete", time.Time{}); return e },
		"token too long":    func() error { _, e := c.Mint("t1", "u1", strings.Repeat("n", 900), "complete", testCreated); return e },
	}
	for name, f := range cases {
		if f() == nil {
			t.Errorf("%s: want an error", name)
		}
	}
}

func TestVerifyRefusesForgeries(t *testing.T) {
	c := newTestCodec(t, testSecret)
	tok := mint(t, c, "complete")
	parts := strings.Split(tok, ".")
	other := mint(t, newTestCodec(t, otherSecret), "complete")
	otherParts := strings.Split(other, ".")

	forgedClaims := base64.RawURLEncoding.EncodeToString([]byte(`{"t":"tenant_dev","u":"u-2","n":"n-abc","a":"complete","e":99999999999}`))
	cases := map[string]string{
		"empty":                "",
		"garbage":              "not-a-token",
		"no dots":              strings.ReplaceAll(tok, ".", ""),
		"extra part":           tok + ".x",
		"two parts":            parts[0] + "." + parts[1],
		"wrong version":        "v2." + parts[1] + "." + parts[2],
		"altered claims":       parts[0] + "." + forgedClaims + "." + parts[2],
		"swapped signature":    parts[0] + "." + parts[1] + "." + otherParts[2],
		"another secret":       other,
		"truncated":            tok[:len(tok)-3],
		"signature not base64": parts[0] + "." + parts[1] + ".!!!!",
		"bad characters":       tok + "%2e",
		"space":                tok + " ",
		"too long":             tok + strings.Repeat("a", MaxTokenLen),
		"empty signature":      parts[0] + "." + parts[1] + ".",
	}
	for name, token := range cases {
		if _, _, err := c.Verify(token); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: Verify = %v, want ErrInvalid", name, err)
		}
	}
}

func TestVerifyRefusesSignedButUnacceptableClaims(t *testing.T) {
	c := newTestCodec(t, testSecret)
	sign := func(claims string) string {
		signed := "v1." + base64.RawURLEncoding.EncodeToString([]byte(claims))
		return signed + "." + base64.RawURLEncoding.EncodeToString(c.mac([]byte(signed)))
	}
	exp := testCreated.Add(TokenTTL).Unix()
	bad := map[string]string{
		"not json":        `nope`,
		"unknown field":   `{"t":"tenant_dev","u":"u-1","n":"n-1","a":"complete","e":` + itoa(exp) + `,"x":1}`,
		"unknown action":  `{"t":"tenant_dev","u":"u-1","n":"n-1","a":"acknowledge","e":` + itoa(exp) + `}`,
		"view action":     `{"t":"tenant_dev","u":"u-1","n":"n-1","a":"view","e":` + itoa(exp) + `}`,
		"default tenant":  `{"t":"default","u":"u-1","n":"n-1","a":"complete","e":` + itoa(exp) + `}`,
		"no user":         `{"t":"tenant_dev","u":"","n":"n-1","a":"complete","e":` + itoa(exp) + `}`,
		"no notification": `{"t":"tenant_dev","u":"u-1","n":"","a":"complete","e":` + itoa(exp) + `}`,
	}
	for name, claims := range bad {
		if _, _, err := c.Verify(sign(claims)); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: Verify = %v, want ErrInvalid", name, err)
		}
	}
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

func TestVerifyExpiry(t *testing.T) {
	now := testCreated
	c := newTestCodec(t, testSecret).WithClock(func() time.Time { return now })
	tok := mint(t, c, "complete")
	expiry := testCreated.Truncate(time.Microsecond).Add(TokenTTL)

	now = expiry.Add(-time.Second)
	if _, _, err := c.Verify(tok); err != nil {
		t.Fatalf("one second before expiry: %v", err)
	}
	now = time.Unix(expiry.Unix(), 0)
	if _, _, err := c.Verify(tok); !errors.Is(err, ErrExpired) {
		t.Fatalf("at the expiry second: %v, want ErrExpired", err)
	}
	now = expiry.Add(24 * time.Hour)
	if _, _, err := c.Verify(tok); !errors.Is(err, ErrExpired) {
		t.Fatalf("after expiry: %v, want ErrExpired", err)
	}
}

func TestCSRFIsBoundToTheToken(t *testing.T) {
	c := newTestCodec(t, testSecret)
	a, b := mint(t, c, "complete"), mint(t, c, "approve")
	va := c.CSRF(a)
	if len(va) != 32 || va != c.CSRF(a) || va == c.CSRF(b) {
		t.Fatalf("csrf = %q: want 32 stable characters that differ per token", va)
	}
	if !c.ValidCSRF(a, va) || c.ValidCSRF(a, c.CSRF(b)) || c.ValidCSRF(a, "") || c.ValidCSRF(a, va+"0") {
		t.Fatal("ValidCSRF accepted a value that is not this token's")
	}
	if newTestCodec(t, otherSecret).CSRF(a) == va {
		t.Fatal("the csrf value must depend on the secret")
	}
}

func TestHashAndCallbackIDAreStableAndDistinct(t *testing.T) {
	c := newTestCodec(t, testSecret)
	tok := mint(t, c, "complete")
	h, id := Hash(tok), CallbackID(tok)
	if len(h) != 64 || h != Hash(tok) || strings.Contains(h, tok) {
		t.Fatalf("hash = %q", h)
	}
	if !strings.HasPrefix(id, "cb-") || len(id) != 3+32 || id != CallbackID(tok) || id == CallbackID(mint(t, c, "approve")) {
		t.Fatalf("callback id = %q", id)
	}
	if strings.Contains(id, h[:32]) {
		t.Fatal("the callback id must not be a slice of the stored hash")
	}
}
