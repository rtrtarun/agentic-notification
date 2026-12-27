# 0001. Critical events bypass every layer that can hold or change them

Status: accepted. This is the main invariant of the platform (`agents.md` section 3).

## Context

The platform holds, groups and delays events, so that people get fewer interruptions. Each of these features can also hide an urgent event. A security alert in a digest, or a P1 incident after quiet hours, is a failure of the product.

A model can make an error. A preference can be too wide. A dedup key can match the wrong event. The design must stop all of these errors from affecting an urgent event.

## Decision

The rules give the class `critical` to security alerts, P1 incidents, payment failures and outages. For a critical event, the pipeline obeys these rules:

- The pipeline does not call layer 2. No classifier, model, explanation model or learning adjustment applies.
- Dedup tags a thread, but the pipeline does not merge the event.
- Overrides, preferences, quiet hours, mutes, the budget, digests and the async worker do not apply.
- The pipeline sends the event inline, in the request, through all configured channels at the same time.
- The service never queues a critical event. The worker refuses one.
- A critical rule cannot have channels. A tenant critical event goes by email to that one person.
- If all channels fail, the pipeline releases the dedup key and returns an error, so the retry is not merged.

The pipeline has one function for this branch. A new route cannot skip it.

## Consequences

- A slow provider holds the request for a maximum of 60 seconds. The send continues when the caller disconnects. GitHub stops after 10 seconds. The id check absorbs a redelivery.
- A critical event can arrive more than one time (at-least-once), if the save fails after the send.
- Each change to the pipeline needs the `critical-invariant-guard` review and a test.
- Evidence: `TestPipelineNeverMergesCriticalEvents`, `TestACriticalEventNeverReachesTheClassifier`, `TestACriticalEventIsNeverDelayedByQuietHours`, `TestACriticalEventNeverTouchesTheBudget`, `TestACriticalEventIsNeverDeferredToTheWorker`, `TestOverridesNeverTouchACriticalEvent`, `TestCriticalIsDeliveredInlineLoggedAndNeverQueued`, `TestPipelineForgetsDedupEntryWhenCriticalDeliveryFails`.
