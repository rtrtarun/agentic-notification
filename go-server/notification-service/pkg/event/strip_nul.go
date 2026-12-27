package event

import (
	"slices"
	"strings"
)

// PostgreSQL cannot store U+0000 in TEXT or JSONB, so an event carrying one could never be saved and
// every retry would fail the same way, critical ones included. The character is therefore removed from
// event text at ingest (owner decision, 2026-12-27), and from the other free text callers have stored
// (feedback reasons, override notes, rules, preferences, names). The functions below are the only place
// that does it.
//
// Unpaired surrogate escapes such as \ud800, which PostgreSQL also refuses, need nothing here:
// encoding/json already decodes each one to U+FFFD.
//
// Identifiers (ID, TraceID, ParentEventID, TenantID, RecipientID, IdempotencyKey) are never changed:
// removing a character could make one id equal another and turn a new event into a "duplicate". The
// endpoints that accept identifiers refuse U+0000 in them.
//
// This protection does not reach inside a payload. The payload is stripped as a whole, so a value such
// as payload.taskId or payload.jobId loses U+0000 too. This is accepted behaviour.

const nul = "\x00"

// StripNULString returns s without U+0000 characters.
func StripNULString(s string) string {
	return strings.ReplaceAll(s, nul, "")
}

// StripNULStrings returns list without U+0000 in any entry. A list with nothing to remove is
// returned as it is; otherwise it is copied and list itself is never modified.
func StripNULStrings(list []string) []string {
	var out []string
	for i, v := range list {
		if !strings.Contains(v, nul) {
			continue
		}
		if out == nil {
			out = slices.Clone(list)
		}
		out[i] = StripNULString(v)
	}
	if out == nil {
		return list
	}
	return out
}

// StripNULMap returns m without U+0000 in any key or string value, at any depth. Numbers, booleans and
// nulls are untouched. A map with nothing to remove is returned as it is; otherwise the parts that
// change are copied and m itself is never modified.
//
// When two keys of one object become equal, the key that was already clean wins; among keys that all
// carried U+0000, the first in code point order wins.
func StripNULMap(m map[string]any) map[string]any {
	out, _ := stripMap(m)
	return out
}

// StripNUL returns evt without U+0000 in its title, body, source, event type, repository, agent name
// and payload. Identifiers are left alone.
func StripNUL(evt Event) Event {
	evt.Title = StripNULString(evt.Title)
	evt.Body = StripNULString(evt.Body)
	evt.Source = StripNULString(evt.Source)
	evt.EventType = StripNULString(evt.EventType)
	evt.Repository = StripNULString(evt.Repository)
	evt.AgentName = StripNULString(evt.AgentName)
	evt.Payload = StripNULMap(evt.Payload)
	return evt
}

// stripValue cleans one decoded JSON value and reports whether it changed.
func stripValue(v any) (any, bool) {
	switch t := v.(type) {
	case string:
		s := StripNULString(t)
		return s, len(s) != len(t)
	case map[string]any:
		return stripMap(t)
	case []any:
		return stripSlice(t)
	}
	return v, false
}

// stripMap cleans m in one pass over it, so the whole walk is linear in the size of the value. Each
// nested value must be cleaned exactly once: a second call per level doubles the work at every level,
// and a small request with nested dirty keys would then never finish.
func stripMap(m map[string]any) (map[string]any, bool) {
	var replaced map[string]any // clean keys whose value changed
	var dirty map[string]any    // keys that carry U+0000, with their cleaned values
	for k, v := range m {
		cv, changed := stripValue(v)
		switch {
		case strings.Contains(k, nul):
			if dirty == nil {
				dirty = map[string]any{}
			}
			dirty[k] = cv
		case changed:
			if replaced == nil {
				replaced = map[string]any{}
			}
			replaced[k] = cv
		}
	}
	if replaced == nil && dirty == nil {
		return m, false // nothing to change, and nothing was copied
	}
	out := make(map[string]any, len(m))
	keys := make([]string, 0, len(dirty))
	for k, v := range m {
		if _, ok := dirty[k]; ok {
			keys = append(keys, k)
			continue
		}
		out[k] = v
	}
	for k, v := range replaced {
		out[k] = v
	}
	slices.Sort(keys)
	for _, k := range keys {
		clean := StripNULString(k)
		if _, taken := out[clean]; !taken {
			out[clean] = dirty[k]
		}
	}
	return out, true
}

func stripSlice(s []any) ([]any, bool) {
	var out []any
	for i, v := range s {
		cv, changed := stripValue(v)
		if !changed {
			continue
		}
		if out == nil {
			out = slices.Clone(s)
		}
		out[i] = cv
	}
	if out == nil {
		return s, false
	}
	return out, true
}
