package callbacks

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// MinSecretLen is the shortest signing secret accepted, in bytes.
const MinSecretLen = 32

// Header names of a callback.
const (
	// TimestampHeader carries the Unix seconds the attempt was signed at.
	TimestampHeader = "X-AgentPulse-Timestamp"
	// SignatureHeader carries "sha256=" and the hex HMAC-SHA256 of "<timestamp>.<body>".
	SignatureHeader = "X-AgentPulse-Signature"
	signaturePrefix = "sha256="
)

// ErrSecretTooShort is returned for a signing secret under MinSecretLen bytes.
var ErrSecretTooShort = errors.New("callback signing secret is too short")

// Signer signs callback bodies with a shared secret.
type Signer struct{ secret []byte }

// NewSigner returns a Signer for secret, which must be at least MinSecretLen bytes.
func NewSigner(secret string) (*Signer, error) {
	if len(secret) < MinSecretLen {
		return nil, fmt.Errorf("%w: need at least %d bytes", ErrSecretTooShort, MinSecretLen)
	}
	return &Signer{secret: []byte(secret)}, nil
}

// Sign returns the signature header value for body at the Unix time ts:
// "sha256=" plus the hex HMAC-SHA256 of "<ts>.<body>".
func (s *Signer) Sign(ts int64, body []byte) string {
	mac := hmac.New(sha256.New, s.secret)
	mac.Write([]byte(strconv.FormatInt(ts, 10)))
	mac.Write([]byte{'.'})
	mac.Write(body)
	return signaturePrefix + hex.EncodeToString(mac.Sum(nil))
}

// Verify reports whether signature is the signature of body at ts, in constant time. The
// receiver also decides how old a timestamp it accepts.
func (s *Signer) Verify(ts int64, body []byte, signature string) bool {
	if !strings.HasPrefix(signature, signaturePrefix) {
		return false
	}
	return hmac.Equal([]byte(signature), []byte(s.Sign(ts, body)))
}
