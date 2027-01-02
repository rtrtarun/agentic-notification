package event

import "reflect"

// Clone returns a deep copy of the event: no pointer, map or slice is shared with the original.
// A call that the caller abandons, such as a reservation that timed out, reads its own copy while
// the send goes on to change the original.
func (e Event) Clone() Event {
	c := e
	if e.DecisionState != nil {
		state := *e.DecisionState
		c.DecisionState = &state
	}
	c.Payload = cloneMap(e.Payload)
	c.RouteChannels = cloneStrings(e.RouteChannels)
	c.RequestedChannels = cloneStrings(e.RequestedChannels)
	return c
}

func cloneStrings(in []string) []string {
	if in == nil {
		return nil
	}
	return append([]string{}, in...)
}

func cloneMap(in map[string]interface{}) map[string]interface{} {
	if in == nil {
		return nil
	}
	out := make(map[string]interface{}, len(in))
	for k, v := range in {
		out[k] = cloneValue(v)
	}
	return out
}

// cloneValue copies the shapes that a payload holds: maps and slices of any element type, at any
// depth. Any other value is a scalar, or a pointer that a payload does not hold.
func cloneValue(v interface{}) interface{} {
	switch x := v.(type) {
	case map[string]interface{}:
		return cloneMap(x)
	case []interface{}:
		out := make([]interface{}, len(x))
		for i, item := range x {
			out[i] = cloneValue(item)
		}
		return out
	}
	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.Slice:
		if rv.IsNil() {
			return v
		}
		out := reflect.MakeSlice(rv.Type(), rv.Len(), rv.Len())
		for i := 0; i < rv.Len(); i++ {
			out.Index(i).Set(cloneElem(rv.Index(i), rv.Type().Elem()))
		}
		return out.Interface()
	case reflect.Map:
		if rv.IsNil() {
			return v
		}
		out := reflect.MakeMapWithSize(rv.Type(), rv.Len())
		for it := rv.MapRange(); it.Next(); {
			out.SetMapIndex(it.Key(), cloneElem(it.Value(), rv.Type().Elem()))
		}
		return out.Interface()
	}
	return v
}

// cloneElem copies one element of a slice or map. A nil interface stays nil.
func cloneElem(elem reflect.Value, typ reflect.Type) reflect.Value {
	if !elem.IsValid() || (elem.Kind() == reflect.Interface && elem.IsNil()) {
		return reflect.Zero(typ)
	}
	return reflect.ValueOf(cloneValue(elem.Interface()))
}
