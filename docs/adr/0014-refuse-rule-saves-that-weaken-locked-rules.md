# 0014. Refuse a rule save that drops or weakens a locked rule in force

Status: accepted.

## Context

Locked rules protect critical routing (ADR 0001). Phase 48c added a guard to the reload: a replica refuses a stored rule list that drops, unlocks, disables or changes a locked rule in force. A local save did not run the guard. A save reads the stored list, changes one rule and writes the full list back. Thus, after a direct write to `policy_rules` removed a locked rule, one console edit wrote the weakened list and gave it to the engine.

## Decision

- The guard is in `save`, the one function that writes rules. Create, update, delete, reorder and "apply suggestion" all go through it. A future write path also goes through it.
- A refused save answers `409`, writes nothing and keeps the rules in force. The message tells the reader to repair the stored rules.
- Validation runs before the guard. Thus a request that is not correct gets `400`, which the client can repair.
- A save stores and applies `lockedFirst(next)`, as the reload and the start do. The service does not sort rules in another way (owner decision H7).
- One gauge, `rules_stored_list_refused`, shows the refused state of one replica. `http_requests_total` already counts the `409` answers, so there is no second counter.
- The service writes one warning for each different refused stored list, shared by the reload and the save (owner decision H8). It writes one information line when the stored rules are accepted again.
- At start, the rules file wins for each locked rule. `NewService` (Go) and `RulesService` (Java) replace a stored rule of the same name that is unlocked, disabled or changed in effect with the seed rule. The replaced rule keeps its ID. The service writes one warning for each replaced rule, with the key `rule` and no rule body. The locked rules follow the order of the rules file. A locked rule that the file does not name stays as stored.
- Go and Java have the same behaviour, the same messages and the same `/metrics` bytes.

## Consequences

- While the stored rules are refused, no person can change a rule until `policy_rules` is repaired. The runbook gives the steps.
- The "start over" step of the runbook (`DELETE FROM policy_rules;`) makes each rule edit answer `409` until all replicas restart.
- The guard also checks the relative order of the locked rules in force. A list with another order is refused like a weakened rule (`409`). `POST /api/rules/reorder` answers `400` for a swap of locked rules. The first matching rule decides the class of an event, so the order of the locked rules is part of the invariant. To change the order, change the rules file and restart: the file order wins at start.
- A restart repairs a weakened locked rule. A rules file that is weaker than the stored rule is also accepted, because the file is the owner of locked rules. The file is in the repository and is reviewed.
- If replicas have different rules files, one replica repairs the table to its file. A replica with another file then refuses the reload, and the gauge `rules_stored_list_refused` shows it. The alert `LockedRulesRefused` in `deploy/prometheus/alerts.yml` pages after 5 minutes.
