// Package tenant validates the identifiers an app integration sends: tenant ids, user ids
// and idempotency keys, and maps a (tenant, key) pair to an event id.
//
// Nothing here trims, folds case or rewrites: an id is accepted exactly as sent or refused,
// so one id can never become two tenants.
package tenant

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"strings"
)

// Default is the workspace the console and the existing endpoints use. App integrations
// may never act for it.
const Default = "default"

const (
	maxIDLen             = 64
	maxUserIDLen         = 128
	maxIdempotencyKeyLen = 320
	eventIDPrefix        = "n-"
	eventIDHexLen        = 32
)

var (
	tenantPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
	userPattern   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:@-]{0,127}$`)
)

// ErrInvalid is wrapped by every validation error in this package.
var ErrInvalid = errors.New("invalid identifier")

// ValidateID checks a tenant id: 1 to 64 characters from letters, digits, dot, underscore
// and hyphen, starting with a letter or digit, compared case-sensitively. It does not
// refuse "default"; use ValidateExternal for ids that come from an app.
func ValidateID(id string) error {
	if !tenantPattern.MatchString(id) {
		return fmt.Errorf("%w: tenantId must be 1 to %d characters of letters, digits, '.', '_' or '-', starting with a letter or digit", ErrInvalid, maxIDLen)
	}
	return nil
}

// ValidateExternal is ValidateID, and also refuses "default" in any letter case, so an app
// can never read or write the console's workspace.
func ValidateExternal(id string) error {
	if err := ValidateID(id); err != nil {
		return err
	}
	if strings.EqualFold(id, Default) {
		return fmt.Errorf("%w: tenantId %q is reserved", ErrInvalid, Default)
	}
	return nil
}

// ValidateUserID checks a person's id inside a tenant: 1 to 128 characters from letters,
// digits and . _ : @ -, starting with a letter or digit. Slashes and spaces are refused so
// the id is safe in a URL path and in stored keys.
func ValidateUserID(id string) error {
	if !userPattern.MatchString(id) {
		return fmt.Errorf("%w: userId must be 1 to %d characters of letters, digits, '.', '_', ':', '@' or '-', starting with a letter or digit", ErrInvalid, maxUserIDLen)
	}
	return nil
}

// ValidateIdempotencyKey checks a caller's idempotency key: 1 to 320 printable ASCII
// characters. That excludes the NUL byte EventID relies on.
func ValidateIdempotencyKey(key string) error {
	if key == "" || len(key) > maxIdempotencyKeyLen {
		return fmt.Errorf("%w: idempotencyKey must be 1 to %d printable ASCII characters", ErrInvalid, maxIdempotencyKeyLen)
	}
	for i := 0; i < len(key); i++ {
		if key[i] < 0x20 || key[i] > 0x7e {
			return fmt.Errorf("%w: idempotencyKey must be printable ASCII", ErrInvalid)
		}
	}
	return nil
}

// EventID maps a tenant and idempotency key to the id of the event made for them: "n-" and
// the first 32 hex characters of SHA-256(tenantID + NUL + key). A tenant id and a valid key
// can never contain NUL, so two different pairs never hash the same input. Ids made here
// never collide with GitHub or agent event ids, which do not start with "n-".
func EventID(tenantID, idempotencyKey string) string {
	sum := sha256.Sum256([]byte(tenantID + "\x00" + idempotencyKey))
	return eventIDPrefix + hex.EncodeToString(sum[:])[:eventIDHexLen]
}
