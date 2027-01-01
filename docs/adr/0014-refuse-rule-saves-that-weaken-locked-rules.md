# 0014. Refuse a rule save that drops or weakens a locked rule in force

Status: proposed.

## Context

Locked rules protect critical routing (ADR 0001). Phase 48c added a guard to the reload: a replica refuses a stored rule list that drops, unlocks, disables or changes a locked rule in force. A local save did not run the guard. A save reads the stored list, changes one rule and writes the full list back. Thus, after a direct write to `policy_rules` removed a locked rule, one console edit wrote the weakened list and gave it to the engine.

## Decision

- The guard is in `save`, the one function that writes rules. Create, update, delete, reorder and "apply suggestion" all go through it. A future write path also goes through it.
- A refused save answers `409`, writes nothing and keeps the rules in force. The message tells the reader to repair the stored rules.
- Validation runs before the guard. Thus a request that is not correct gets `400`, which the client can repair.
- A save stores and applies `lockedFirst(next)`, as the reload and the start do. The service does not sort rules in another way (owner decision H7).
- One gauge, `rules_stored_list_refused`, shows the refused state of one replica. `http_requests_total` already counts the `409` answers, so there is no second counter.
- The service writes one warning for each different refused stored list, shared by the reload and the save (owner decision H8). It writes one information line when the stored rules are accepted again.
- Go and Java have the same behaviour, the same messages and the same `/metrics` bytes.

## Consequences

- While the stored rules are refused, no person can change a rule until `policy_rules` is repaired. The runbook gives the steps.
- The "start over" step of the runbook (`DELETE FROM policy_rules;`) makes each rule edit answer `409` until all replicas restart.
- The guard does not check the order of the locked rules. That is follow-up 1 of phase 48c, still open.
- A restart still accepts a weakened locked rule, because the start does not run the guard.
