package actions

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/agentpulse/notification-service/pkg/tenant"
)

const (
	tokenVersion   = "v1"
	csrfHexLen     = 32
	callbackIDHex  = 32
	callbackPrefix = "cb-"
)

// ErrSecretTooShort is returned for a signing secret under MinSecretLen bytes.
var ErrSecretTooShort = errors.New("action signing secret is too short")

// Claims are what a token says. They are signed, not encrypted: whoever holds a link can read
// the tenant and user ids in it.
type Claims struct {
	TenantID       string `json:"t"`
	UserID         string `json:"u"`
	NotificationID string `json:"n"`
	Action         string `json:"a"`
	// Expiry is Unix seconds.
	Expiry int64 `json:"e"`
}

// Codec makes and checks tokens with one signing secret.
type Codec struct {
	secret []byte
	now    func() time.Time
}

// NewCodec returns a Codec for secret, which must be at least MinSecretLen bytes.
func NewCodec(secret string) (*Codec, error) {
	if len(secret) < MinSecretLen {
		return nil, fmt.Errorf("%w: need at least %d bytes", ErrSecretTooShort, MinSecretLen)
	}
	return &Codec{secret: []byte(secret), now: time.Now}, nil
}

// WithClock replaces the clock expiry is checked against; for tests.
func (c *Codec) WithClock(now func() time.Time) *Codec {
	c.now = now
	return c
}

// Mint returns the token for one action on one notification. It is the same every time it is
// made: the expiry is the notification's stored time plus TokenTTL, never the time of making.
// createdAt is truncated to microseconds first, as the event stores keep it. A "view" action has
// no token.
func (c *Codec) Mint(tenantID, userID, notificationID, actionKey string, createdAt time.Time) (string, error) {
	act, ok := Lookup(actionKey)
	if !ok || !act.Tokenized() {
		return "", errors.New("action has no token")
	}
	if err := tenant.ValidateExternal(tenantID); err != nil {
		return "", err
	}
	if err := tenant.ValidateUserID(userID); err != nil {
		return "", err
	}
	if notificationID == "" || createdAt.IsZero() {
		return "", errors.New("notification id and time are required")
	}
	exp := createdAt.UTC().Truncate(time.Microsecond).Add(TokenTTL).Unix()
	raw, err := json.Marshal(Claims{TenantID: tenantID, UserID: userID, NotificationID: notificationID, Action: actionKey, Expiry: exp})
	if err != nil {
		return "", fmt.Errorf("encode claims: %w", err)
	}
	signed := tokenVersion + "." + base64.RawURLEncoding.EncodeToString(raw)
	token := signed + "." + base64.RawURLEncoding.EncodeToString(c.mac([]byte(signed)))
	if len(token) > MaxTokenLen {
		return "", errors.New("token is too long")
	}
	return token, nil
}

// Verify checks a token in this order: length and characters; the signature, in constant time and
// before the claims are decoded; the claims and their action; the expiry. It returns ErrInvalid
// or ErrExpired, never text drawn from the token.
func (c *Codec) Verify(token string) (Claims, Action, error) {
	if len(token) == 0 || len(token) > MaxTokenLen || !tokenChars(token) {
		return Claims{}, Action{}, ErrInvalid
	}
	parts := strings.Split(token, ".")
	if len(parts) != 3 || parts[0] != tokenVersion {
		return Claims{}, Action{}, ErrInvalid
	}
	got, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil || !hmac.Equal(got, c.mac([]byte(parts[0]+"."+parts[1]))) {
		return Claims{}, Action{}, ErrInvalid
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return Claims{}, Action{}, ErrInvalid
	}
	var claims Claims
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&claims); err != nil {
		return Claims{}, Action{}, ErrInvalid
	}
	act, ok := Lookup(claims.Action)
	if !ok || !act.Tokenized() || claims.NotificationID == "" ||
		tenant.ValidateExternal(claims.TenantID) != nil || tenant.ValidateUserID(claims.UserID) != nil {
		return Claims{}, Action{}, ErrInvalid
	}
	if !c.now().Before(time.Unix(claims.Expiry, 0)) {
		return Claims{}, Action{}, ErrExpired
	}
	return claims, act, nil
}

// CSRF returns the form value bound to token: 32 hex characters of HMAC(secret, "csrf", NUL, token).
func (c *Codec) CSRF(token string) string {
	return hex.EncodeToString(c.mac([]byte("csrf\x00" + token)))[:csrfHexLen]
}

// ValidCSRF reports whether got is the form value of token, in constant time.
func (c *Codec) ValidCSRF(token, got string) bool {
	return subtle.ConstantTimeCompare([]byte(c.CSRF(token)), []byte(got)) == 1
}

func (c *Codec) mac(msg []byte) []byte {
	m := hmac.New(sha256.New, c.secret)
	m.Write(msg)
	return m.Sum(nil)
}

// tokenChars reports whether every character is one a token is made of.
func tokenChars(s string) bool {
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if !(ch >= 'a' && ch <= 'z' || ch >= 'A' && ch <= 'Z' || ch >= '0' && ch <= '9' || ch == '-' || ch == '_' || ch == '.') {
			return false
		}
	}
	return true
}

// Hash is the SHA-256 of a token in hex: what is stored to mark it used. The token is never stored.
func Hash(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// CallbackID is the id of the callback one token causes: "cb-" and the first 32 hex characters of
// SHA-256("callback", NUL, token). Every retry of one click carries the same id.
func CallbackID(token string) string {
	sum := sha256.Sum256([]byte("callback\x00" + token))
	return callbackPrefix + hex.EncodeToString(sum[:])[:callbackIDHex]
}
