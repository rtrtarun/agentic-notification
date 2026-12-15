# 0006. Delivery providers behind one interface

Status: accepted.

## Context

The platform decides. The providers send. A provider can change its price, its API or its availability. The platform must not depend on one provider, and the decision code must not change when a provider changes.

## Decision

- `delivery.Provider` has two methods: `Send` and `Name`.
- SMTP, Novu, Slack and Teams webhooks, SMS (mock, HTTP, Amazon SNS) and the Slack bot implement it.
- `MultiProvider` sends to many providers at the same time and joins their errors.
- Domain and pipeline code never import a provider. The pipeline knows only small interfaces, for example `TenantSlack`.
- Jobs hold text, never targets. The dispatcher reads addresses and URLs at send time.

## Consequences

- A new channel is one new type. Novu came in without a change to the pipeline.
- One failing channel cannot block a critical alert on a different channel.
- A contact change after a job is queued takes effect.
- Evidence: `TestMultiProviderIsConcurrent`, `TestDispatcherSendsTenantEmailToTheAddressAtSendTime`, `TestNewNovuProviderValidatesAndDefaults`.
