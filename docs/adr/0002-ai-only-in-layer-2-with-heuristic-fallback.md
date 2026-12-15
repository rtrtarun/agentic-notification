# 0002. AI only in layer 2, with a deterministic heuristic as the fallback

Status: accepted (milestones 25 and 26).

## Context

A language model can write better summaries and better scores. But a model can be slow, expensive, unavailable or wrong. A model can also receive text that it must not see. The platform must work in an environment with no network access.

## Decision

- Only layer 2 (`pkg/attention`) can use AI. Layers 1, 3 and 4 never import a model client.
- `attention.Heuristic` is the default engine. It is deterministic and offline. It gives a reason for each point of the score.
- A model (`ATTENTION_PROVIDER=ollama` or `claude`) is an optional replacement behind the same interfaces.
- `attention.Guarded` wraps each model. It refuses critical events. It refuses each class other than `standard` and `background`.
- A timeout, a rate limit or an open circuit breaker gives the heuristic's answer.
- Tenant events always use the heuristic.

## Consequences

- The service runs with no model and no cost. Its decisions are repeatable in tests.
- A model can only move a standard event to background. It cannot escalate or suppress an urgent event.
- The answer of `GET /api/explain/{id}` says if a model or the heuristic wrote it.
- Evidence: `TestGuardRejectsEscalationAndNonsense`, `TestGuardedStillRefusesCriticalAroundAModel`, `TestClassifyNeverCallsModelForCritical`, `TestCriticalEventsNeverReachTheModel`, `TestPromptContainsOnlyRedactedFacts`.
