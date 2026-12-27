package event

import (
	"reflect"
	"testing"
	"time"
)

func TestStripNULMapCleansKeysAndValuesAtAnyDepth(t *testing.T) {
	in := map[string]any{
		"ti\x00tle": "da\x00ta\x00",
		"nested":    map[string]any{"a\x00": []any{"x\x00y", 1.5, true, nil, map[string]any{"\x00k": "\x00"}}},
		"number":    float64(7),
		"literal":   `\u0000 stays: it is six characters, not U+0000`,
	}
	want := map[string]any{
		"title":   "data",
		"nested":  map[string]any{"a": []any{"xy", 1.5, true, nil, map[string]any{"k": ""}}},
		"number":  float64(7),
		"literal": `\u0000 stays: it is six characters, not U+0000`,
	}
	if got := StripNULMap(in); !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v", got)
	}
	// The caller's maps and slices are not modified.
	inner := in["nested"].(map[string]any)["a\x00"].([]any)
	if in["ti\x00tle"] != "da\x00ta\x00" || inner[0] != "x\x00y" {
		t.Fatalf("the input was modified: %#v", in)
	}
}

func TestStripNULMapReturnsACleanMapUnchanged(t *testing.T) {
	in := map[string]any{"a": []any{"b", map[string]any{"c": 1.0}}}
	got := StripNULMap(in)
	if reflect.ValueOf(got).Pointer() != reflect.ValueOf(in).Pointer() {
		t.Fatal("a map with nothing to remove must be returned as it is")
	}
	if StripNULMap(nil) != nil {
		t.Fatal("nil stays nil")
	}
}

func TestStripNULMapKeyCollisionsAreDeterministic(t *testing.T) {
	for i := 0; i < 20; i++ {
		got := StripNULMap(map[string]any{
			"a": "clean", "a\x00": "dirty",
			"b\x00": "second", "\x00b": "first",
		})
		if want := (map[string]any{"a": "clean", "b": "first"}); !reflect.DeepEqual(got, want) {
			t.Fatalf("got %#v", got)
		}
	}
}

func TestStripNULCleansTextAndKeepsIdentifiers(t *testing.T) {
	got := StripNUL(Event{
		ID: "i\x00", TraceID: "t\x00", ParentEventID: "p\x00", TenantID: "n\x00", RecipientID: "r\x00", IdempotencyKey: "k\x00",
		Title: "a\x00", Body: "b\x00", Source: "c\x00", EventType: "d\x00", Repository: "e\x00", AgentName: "f\x00",
		Payload: map[string]any{"g\x00": "h\x00"},
	})
	want := Event{
		ID: "i\x00", TraceID: "t\x00", ParentEventID: "p\x00", TenantID: "n\x00", RecipientID: "r\x00", IdempotencyKey: "k\x00",
		Title: "a", Body: "b", Source: "c", EventType: "d", Repository: "e", AgentName: "f",
		Payload: map[string]any{"g": "h"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v", got)
	}
}

func TestStripNULStringsCopiesOnlyWhenItChanges(t *testing.T) {
	clean := []string{"a", "b"}
	if got := StripNULStrings(clean); &got[0] != &clean[0] {
		t.Fatal("a clean list must be returned as it is")
	}
	dirty := []string{"a\x00", "b"}
	if got := StripNULStrings(dirty); !reflect.DeepEqual(got, []string{"a", "b"}) || dirty[0] != "a\x00" {
		t.Fatalf("got %q from %q", got, dirty)
	}
}

// nestedDirty returns depth objects, each inside the one before under a key that is only U+0000.
func nestedDirty(depth int) map[string]any {
	m := map[string]any{"leaf": "v\x00"}
	for i := 0; i < depth; i++ {
		m = map[string]any{"\x00": m}
	}
	return m
}

// A request of a few hundred bytes must not be able to hang ingest: the walk once cleaned the value
// under a dirty key twice, which is 2^depth work.
func TestStripNULMapIsLinearInNestedDirtyKeys(t *testing.T) {
	const depth = 1000
	in := nestedDirty(depth)
	done := make(chan map[string]any, 1)
	go func() { done <- StripNULMap(in) }()
	var got map[string]any
	select {
	case got = <-done:
	case <-time.After(time.Second):
		t.Fatal("StripNULMap did not finish within a second")
	}
	for i := 0; i < depth; i++ {
		next, ok := got[""].(map[string]any)
		if !ok || len(got) != 1 {
			t.Fatalf("level %d: %#v", i, got)
		}
		got = next
	}
	if got["leaf"] != "v" {
		t.Fatalf("leaf %#v", got)
	}
}

func BenchmarkStripNULMapNestedDirtyKeys(b *testing.B) {
	in := nestedDirty(1000)
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		StripNULMap(in)
	}
}
