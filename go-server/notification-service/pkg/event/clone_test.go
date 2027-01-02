package event

import "testing"

func TestCloneSharesNoMutableState(t *testing.T) {
	orig := Event{
		ID:                "e1",
		DecisionState:     &DecisionState{Status: DecisionSending},
		Payload:           map[string]interface{}{"m": map[string]interface{}{"k": "v"}, "s": []interface{}{"a", map[string]interface{}{"x": 1}}},
		RouteChannels:     []string{"email"},
		RequestedChannels: []string{"slack"},
	}
	c := orig.Clone()

	orig.DecisionState.Status = DecisionSent
	orig.Payload["m"].(map[string]interface{})["k"] = "changed"
	orig.Payload["s"].([]interface{})[1].(map[string]interface{})["x"] = 2
	orig.RouteChannels[0], orig.RequestedChannels[0] = "sms", "sms"

	if c.DecisionState.Status != DecisionSending {
		t.Errorf("status = %q", c.DecisionState.Status)
	}
	if c.Payload["m"].(map[string]interface{})["k"] != "v" || c.Payload["s"].([]interface{})[1].(map[string]interface{})["x"] != 1 {
		t.Errorf("payload changed: %v", c.Payload)
	}
	if c.RouteChannels[0] != "email" || c.RequestedChannels[0] != "slack" {
		t.Errorf("channels changed: %v %v", c.RouteChannels, c.RequestedChannels)
	}
	if c.ID != "e1" {
		t.Errorf("id = %q", c.ID)
	}
}

func TestCloneKeepsNilsNil(t *testing.T) {
	c := Event{ID: "e1"}.Clone()
	if c.DecisionState != nil || c.Payload != nil || c.RouteChannels != nil {
		t.Errorf("clone = %+v", c)
	}
}

func TestCloneSharesNoTypedSlicesOrMaps(t *testing.T) {
	orig := Event{ID: "e1", Payload: map[string]interface{}{
		"tags":   []string{"a", "b"},
		"labels": map[string]string{"k": "v"},
		"rows":   []map[string]interface{}{{"x": 1, "deep": []string{"d"}}},
		"nil":    []string(nil),
		"mixed":  []interface{}{nil, "s"},
	}}
	c := orig.Clone()

	orig.Payload["tags"].([]string)[0] = "changed"
	orig.Payload["labels"].(map[string]string)["k"] = "changed"
	row := orig.Payload["rows"].([]map[string]interface{})[0]
	row["x"] = 2
	row["deep"].([]string)[0] = "changed"

	if c.Payload["tags"].([]string)[0] != "a" {
		t.Errorf("tags = %v", c.Payload["tags"])
	}
	if c.Payload["labels"].(map[string]string)["k"] != "v" {
		t.Errorf("labels = %v", c.Payload["labels"])
	}
	crow := c.Payload["rows"].([]map[string]interface{})[0]
	if crow["x"] != 1 || crow["deep"].([]string)[0] != "d" {
		t.Errorf("rows = %v", c.Payload["rows"])
	}
	if c.Payload["nil"].([]string) != nil {
		t.Errorf("a nil slice must stay nil")
	}
	if m := c.Payload["mixed"].([]interface{}); m[0] != nil || m[1] != "s" {
		t.Errorf("mixed = %v", m)
	}
}
