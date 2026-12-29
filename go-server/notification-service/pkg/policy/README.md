# policy

Layer 1 rule engine. `Engine.Evaluate` returns the first rule matching source, event type and repository. Rules load from YAML (`LoadRulesFromFile`); `ParseRules` rejects unknown attention classes so a typo cannot silently demote a critical rule.

Since milestone 18: the engine can be reloaded at run time (`SetRules`, safe for concurrent use), rules may be `disabled` or `locked`, condition fields accept `*` wildcards (`acme/*`; `*` does not cross `/`), and `Describe` builds the read-only summary shown on the Policies screen. Editing lives in `pkg/rules`.

Rules can match on event contents (`when.payloadMatch`) and route to dedicated channels (`then.channels`); a misspelt key in a rules file is now a load error. See [docs/milestones/milestone-30.md](../../../../docs/archived/milestones/milestone-30.md). Critical rules cannot carry channels.

## Tenant rules (milestone 40a-2)

`TenantRule` applies when any entry of `matchAny` matches: the event type matches one of `eventTypes` (wildcards allowed) and every `payloadMatch` field equals its value exactly (text keeps its case, `"3"` is not `3`). This is deliberately stricter than the console's `payloadMatch` predicates.

`Engine.EvaluateTenant` runs the workspace's **locked critical** rules first, then the tenant's rules in order; no other workspace rule applies to a tenant event. A rule without `attentionClass` only chooses channels (class `standard`, adaptive). A critical decision carries no channels, and `bypassDigest` never makes an event critical. A stored critical entry with no condition never matches.

`Engine.EvaluateHosted` decides for a hosted workspace (MVP step 4): the locked critical rules first, then the deployment's other rules. It removes the channels of the decision, because a hosted event goes only to the in-app inbox.
