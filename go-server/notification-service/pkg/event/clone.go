package event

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

// cloneValue copies the JSON shapes that a payload holds. Any other value is a scalar.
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
	return v
}
