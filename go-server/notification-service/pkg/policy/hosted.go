package policy

import "github.com/agentpulse/notification-service/pkg/event"

// EvaluateHosted decides an event of a hosted workspace (milestone 50, MVP step 4). The locked
// critical rules of the deployment come first. Then the deployment's rules apply in their
// order, as for an event of the deployment. A hosted workspace cannot change a rule.
//
// The channels of a rule are not used: a hosted workspace gets alerts in its inbox only.
func (e *Engine) EvaluateHosted(evt event.Event) (PolicyDecision, bool) {
	if d, ok := e.EvaluateTenant(nil, evt); ok {
		return d, true
	}
	d, ok := e.Evaluate(evt)
	d.Channels = nil
	return d, ok
}
