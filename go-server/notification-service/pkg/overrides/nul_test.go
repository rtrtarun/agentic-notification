package overrides

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// An override field that is only U+0000 must not become empty, which would widen the override.
func TestAnOverrideFieldEmptiedByTheNULStripIsRefused(t *testing.T) {
	ctx := context.Background()
	svc, err := NewService(ctx, NewMemoryStore())
	if err != nil {
		t.Fatal(err)
	}
	for field, o := range map[string]Override{
		"source":     {Mode: ModeNever, Source: "\x00", EventType: "push"},
		"eventType":  {Mode: ModeNever, Source: "github", EventType: " \x00\x00 "},
		"repository": {Mode: ModeNever, Source: "github", Repository: "\x00"},
	} {
		_, err := svc.Upsert(ctx, o)
		if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), ": "+field+" must") || strings.ContainsRune(err.Error(), 0) {
			t.Errorf("%s: err = %q", field, err)
		}
	}
	if list := svc.List(); len(list) != 0 {
		t.Fatalf("a refused override was stored: %+v", list)
	}
}
