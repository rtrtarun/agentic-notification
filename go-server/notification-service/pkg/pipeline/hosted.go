package pipeline

import (
	"context"
	"fmt"

	"github.com/agentpulse/notification-service/pkg/attention"
	"github.com/agentpulse/notification-service/pkg/event"
)

// hostedClassifier is the layer 2 step of hosted events: the built-in heuristic only. A model
// configured with WithClassifier is never given a hosted event, because the deployment pays
// for each model call.
var hostedClassifier = attention.Guarded(attention.NewHeuristic())

// handleHosted runs one event of a hosted workspace (event.IsHostedTenant) through the
// deployment's rules, dedup and the heuristic. It is Handle for such an event (milestone 50, MVP
// step 4).
//
// The only channel of a hosted workspace is its in-app inbox. Thus:
//
//   - A critical event is always sent to the inbox. Dedup never merges it and nothing holds it.
//   - A standard event is sent to the inbox, or merged into a recent event that it repeats.
//   - A background event is held for the inbox's Low level. It is never sent.
//
// Nothing here sends an email, a Slack message, a webhook or an SMS, and nothing goes to the
// outbox, the budget, the preferences, the live stream or the attention worker of the
// deployment. The event is stored with its tenant, so only that workspace reads it.
func (p *Pipeline) handleHosted(ctx context.Context, evt event.Event) (event.Event, error) {
	if _, err := p.checkRedelivery(ctx, evt.ID); err != nil {
		return evt, err
	}
	_, policySpan := p.tracer.Start(ctx, "policy.Evaluate")
	adaptive := applyHostedPolicy(p, &evt)
	policySpan.End(nil)

	dedupCtx, dedupSpan := p.tracer.Start(ctx, "dedup.Check")
	duplicate := p.applyDedup(dedupCtx, &evt)
	dedupSpan.End(nil)

	if adaptive && !duplicate && evt.AttentionClass == event.AttentionStandard {
		p.classifyHosted(ctx, &evt)
	}
	state := evt.DecisionState
	evt.RouteChannels = nil
	switch {
	case evt.AttentionClass == event.AttentionCritical:
		evt.InApp = true
		state.Status = event.DecisionSent
		state.Reason += "; in-app inbox of the workspace"
	case duplicate:
		state.Status = event.DecisionMerged
	case evt.AttentionClass == event.AttentionBackground:
		state.Status = event.DecisionDigest
		state.Reason += "; background, held in the inbox"
	default:
		evt.InApp = true
		state.Status = event.DecisionSent
		state.Reason += "; in-app inbox of the workspace"
	}
	if err := p.eventRepo.Save(ctx, evt); err != nil {
		// Without this a retry of the same event would be merged as a duplicate and lost.
		p.forgetDedup(evt)
		return evt, fmt.Errorf("persist event: %w", err)
	}
	// Ids, titles, bodies and payloads never go in this line.
	p.logger.Debug("hosted event decided", "event_id", evt.ID, "attention_class", evt.AttentionClass, "decision_status", state.Status)
	return evt, nil
}

// applyHostedPolicy sets the class and the reason from the deployment's rules (locked critical
// rules first). It reports whether the heuristic may refine a standard result.
func applyHostedPolicy(p *Pipeline, evt *event.Event) bool {
	decision, matched := p.policyEngine.EvaluateHosted(*evt)
	if !matched {
		evt.AttentionClass = event.AttentionStandard
		evt.DecisionState = &event.DecisionState{Reason: "no matching rule, default standard"}
		return true
	}
	evt.AttentionClass = decision.AttentionClass
	evt.DecisionState = &event.DecisionState{Reason: decision.Reason, MatchedRule: decision.MatchedRule}
	return decision.Adaptive
}

// classifyHosted lets the heuristic lower a standard hosted event to background. It never makes
// an event critical, and a failure keeps the rule's decision.
func (p *Pipeline) classifyHosted(ctx context.Context, evt *event.Event) {
	cctx, span := p.tracer.Start(ctx, "attention.Classify")
	c, err := hostedClassifier.Classify(cctx, *evt)
	span.End(err)
	if err != nil {
		p.logger.Warn("classification failed; keeping the rule's decision", "event_id", evt.ID, "error", err)
		return
	}
	evt.DecisionState.ModelVersion, evt.DecisionState.Confidence = c.Model, c.Confidence
	evt.DecisionState.Reason += "; attention " + c.Reason()
	if c.Class == event.AttentionBackground {
		evt.AttentionClass = event.AttentionBackground
	}
}
