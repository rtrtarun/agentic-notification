// Package pagination holds the cursor used to page through newest-first lists.
//
// A cursor names the last item a client received by its creation time and ID. The next
// page is everything strictly older, so pages do not shift when new items arrive, which
// numbered pages cannot promise. Clients treat a cursor as opaque.
package pagination

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

// ErrInvalid is returned for a cursor that is malformed or was not made by this service.
var ErrInvalid = errors.New("invalid cursor")

const maxEncoded = 400

// Cursor is a position in a list ordered by creation time then ID, newest first.
type Cursor struct {
	At time.Time
	ID string
}

type wire struct {
	T int64  `json:"t"`
	I string `json:"i"`
}

// Encode returns the opaque string form of a cursor.
func Encode(c Cursor) string {
	raw, _ := json.Marshal(wire{T: c.At.UnixNano(), I: c.ID})
	return base64.RawURLEncoding.EncodeToString(raw)
}

// Decode reads a cursor made by Encode.
func Decode(s string) (Cursor, error) {
	if s == "" || len(s) > maxEncoded {
		return Cursor{}, ErrInvalid
	}
	raw, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		return Cursor{}, ErrInvalid
	}
	var w wire
	if err := json.Unmarshal(raw, &w); err != nil || w.I == "" {
		return Cursor{}, ErrInvalid
	}
	return Cursor{At: time.Unix(0, w.T).UTC(), ID: w.I}, nil
}

// Before reports whether an item comes after the cursor in newest-first order, that is
// whether it is strictly older, with the ID breaking ties between equal times.
func (c Cursor) Before(at time.Time, id string) bool {
	if !at.Equal(c.At) {
		return at.Before(c.At)
	}
	return id < c.ID
}

// Bound turns a cursor into the bound of a PostgreSQL keyset query over
// (created_at, id COLLATE "C"): the rows wanted are those that compare op (at, id). It selects
// the same rows as Before does on stored items. A cursor this service made is used as it is.
// A hand-made one can carry what PostgreSQL would round (a fraction of a microsecond) or refuse
// (U+0000), so both are rewritten into an equal bound.
func (c Cursor) Bound() (at time.Time, id, op string) {
	if whole := c.At.Truncate(time.Microsecond); !whole.Equal(c.At) {
		// Every item stored at whole is older than the cursor, and no id is below "".
		return whole.Add(time.Microsecond), "", "<"
	}
	if prefix, _, cut := strings.Cut(c.ID, "\x00"); cut {
		// No stored id has U+0000, so those below the cursor id are those up to its prefix.
		return c.At, prefix, "<="
	}
	return c.At, c.ID, "<"
}

// Newer reports whether a is listed before b in newest-first order.
func Newer(aAt time.Time, aID string, bAt time.Time, bID string) bool {
	if !aAt.Equal(bAt) {
		return aAt.After(bAt)
	}
	return aID > bID
}
