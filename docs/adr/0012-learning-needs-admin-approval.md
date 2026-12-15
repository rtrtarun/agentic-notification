# 0012. Learning proposes; only an admin approves

Status: accepted (milestones 28, 38b and 40c-2).

## Context

Automatic learning can change who gets interrupted without anyone knowing why. Feedback can be wrong or small. A bad change can also hide important events.

## Decision

- A learning run, a rule suggestion and an app suggestion only make a proposal.
- An admin approves, rejects or retires each proposal. The service checks the guardrail again at approval.
- The guardrail ignores feedback about critical events. It refuses each scope that a critical or locked rule covers.
- An adjustment is a bounded offset (`LEARNING_MAX_ADJUSTMENT`, hard limit 50). It can never make an event critical.
- The heuristic reads an in-memory snapshot. A stale snapshot (older than 5 minutes) is ignored.
- App evidence is stored as a claim. The service counts its own evidence.

## Consequences

- Each change in behaviour has a person who approved it, with evidence and an impact estimate.
- Learning is slower than automatic tuning. This is intentional.
- Evidence: `TestAScopeCoveredByALockedOrCriticalRuleIsNeverProposed`, `TestApprovingIsRefusedForACriticalOrLockedScopeAndForAnOutOfBoundsOffset`, `TestFeedbackAboutCriticalEventsIsNeverLearnedFrom`, `TestATenantAdjustmentIsClampedAndNeverMakesAnEventCritical`.
