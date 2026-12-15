# 0009. Tenant rules in their own table, after the locked critical rules

Status: accepted (milestone 40a-2).

## Context

Apps need their own rules. The console stores its rules as one ordered list in `policy_rules`, and both services replace that list as a whole. If tenant rules were in the same list, a console save would delete them.

## Decision

- Tenant rules are in `tenant_rules`, keyed by tenant. The console cannot list, change or delete them.
- For a tenant event, the engine runs the workspace's **locked critical** rules first, then the tenant's rules. No other workspace rule applies.
- A tenant critical rule needs a real condition in each entry, so one rule cannot make all events critical.
- Tenant payload matches compare exact values. Text keeps its case, and `"3"` is not `3`.

## Consequences

- An app cannot shadow a workspace security rule.
- A console rule edit never changes app behaviour.
- Evidence: `TestATenantRuleCannotShadowALockedWorkspaceCriticalRule`, `TestOnlyLockedCriticalWorkspaceRulesApplyToTenants`, `TestConsoleRuleReplaceLeavesTenantRulesAlone`, `TestATenantCriticalRuleNeedsARealConditionSoItCannotMakeEverythingCritical`.
