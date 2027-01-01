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
