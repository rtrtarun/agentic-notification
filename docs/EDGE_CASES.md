# Edge cases

This catalogue lists the difficult cases that the platform must handle correctly. Each row gives the case, the expected behaviour and the test that proves it. It uses ASD-STE100 Simplified Technical English.

The Go test `TestDocumentsNameRealTests` (`pkg/config/docs_test.go`) reads this page. It fails if a test that a row names does not exist. It also fails if a row has no test. Keep each row and its test together.

## Events in

| ID | Case | Expected behaviour | Test |
|---|---|---|---|
| EC-01 | GitHub sends the same delivery again. | `200 duplicate`. Nothing is sent again. | `TestPipelineIgnoresRedeliveredEvent` |
| EC-02 | Two pushes to one branch have different head commits. | Two events. They are not merged. | `TestPushEventsWithDifferentCommitsAreNotDuplicates` |
| EC-03 | A standard event repeats inside `DEDUP_WINDOW`. | The second one is `merged`. | `TestPipelineMergesDuplicateStandardEvents` |
| EC-04 | A standard event repeats after the window. | It is a new event. | `TestDuplicateOutsideWindowIsNotMerged` |
| EC-05 | An agent sends the same step two times. | One event is stored, and the repeat merges. | `TestTheSameAgentStepSentTwiceStillMerges` |
| EC-06 | No rule matches an event. | The class is `standard`, and the event is adaptive. | `TestPipelineDefaultsToStandardWhenNoRuleMatches` |
| EC-07 | A rules file has a wrong attention class. | The load fails. A critical rule cannot become standard by a typo. | `TestParseRulesRejectsUnknownAttentionClass` |
| EC-08 | The webhook body is larger than `MAX_BODY_BYTES`. | `413`. The signature is not checked. | `TestWebhookAuthRejectsOversizedBody` |
| EC-09 | A critical event has U+0000 in its text or payload. PostgreSQL cannot store it. | The service removes it before the rules. The service sends and stores the event. | `TestACriticalEventWithNULCharactersIsDeliveredAndStored` |
| EC-90 | An event has an unpaired surrogate escape, such as `\ud800`. | The service stores U+FFFD in its place. | `TestALoneSurrogateEscapeIsStoredAsTheReplacementCharacter` |
| EC-91 | A rule, override, reply, preference or name has U+0000. | The service removes it, then checks and stores the value. | `TestStoredFreeTextLosesNULCharacters` |
| EC-92 | An app sends U+0000 in an identifier, such as `userId`. | The service refuses the request. It does not change the identifier. | `TestSubmitStripsNULCharactersBeforeValidating` |
| EC-93 | A payload has deeply nested keys with U+0000. | The service removes U+0000 quickly, in one pass. | `TestStripNULMapIsLinearInNestedDirtyKeys` |
| EC-94 | A rule condition has only U+0000, so removal makes it match everything. | The service refuses the rule with `400`. It names the field. | `TestARuleConditionEmptiedByTheNULStripIsRefused` |
| EC-96 | An override has `source`, `eventType` or `repository` with only U+0000. | The service refuses the override with `400`. It names the field. | `TestAnOverrideFieldEmptiedByTheNULStripIsRefused` |
| EC-95 | `payload.taskId` or `payload.jobId` has U+0000. | The service removes it, as for all payload text. This is accepted behaviour. | `TestStripNULMapCleansKeysAndValuesAtAnyDepth` |
| EC-97 | Two critical events differ only by U+0000, so they have the same dedup key after removal. | The service sends both events inline. It does not merge, mute, hold or count them. | `TestCriticalEventsThatDifferOnlyByNULAreBothDelivered` |

## Critical events

| ID | Case | Expected behaviour | Test |
|---|---|---|---|
| EC-10 | A critical event repeats inside the window. | It is sent again. It is never merged. | `TestPipelineNeverMergesCriticalEvents` |
| EC-11 | All channels fail for a critical event. | The dedup key is released. The caller gets an error and retries. | `TestPipelineForgetsDedupEntryWhenCriticalDeliveryFails` |
| EC-12 | The save fails after a critical send. | The dedup key is released, so the retry is not merged. | `TestPipelineForgetsDedupEntryWhenSaveFails` |
| EC-13 | A critical event arrives in quiet hours. | It is sent now. | `TestACriticalEventIsNeverDelayedByQuietHours` |
| EC-14 | A person muted `*`, and a critical event arrives. | It is sent. | `TestMutedNeverAppliesToACriticalEvent` |
| EC-15 | The budget is full, and a critical event arrives. | It is sent. The budget is not used. | `TestCriticalEventsIgnoreAnExhaustedBudgetOverHTTP` |
| EC-16 | A person selects "never notify" on a critical event. | The service refuses it. | `TestNeverOnACriticalEventIsRefused` |
| EC-17 | `ATTENTION_ASYNC=true`, and a critical event arrives. | It is sent inline. It does not wait for the worker. | `TestACriticalEventIsNeverDeferredToTheWorker` |
| EC-18 | An agent sends `severity: critical`. | The class comes from the rules only. | `TestAnAgentCannotMakeItsOwnEventCritical` |
| EC-19 | An app sends `priorityHint: critical` with no critical rule. | The event stays standard. | `TestPriorityHintCriticalAloneStaysStandard` |
| EC-20 | An app sends `bypassDigest: true`. | The event can skip the digest. It never becomes critical. | `TestBypassDigestNeverMakesAnEventCritical` |
| EC-21 | A collector for spans hangs. | The critical event is not delayed. | `TestACollectorThatHangsNeverDelaysACriticalEvent` |
| EC-22 | Every channel fails for a critical event that is being reserved. | The service releases the reservation, so the sender's retry sends the event as a new event. | `TestCriticalFailedSendReleasesForRetry` |
| EC-23 | The request is cancelled during a critical send. | The send continues on its own context, with a 60-second deadline. The service then completes the reservation, or releases it, with a fresh context. | `TestCriticalCancelledRequestStillReleases`, `TestCriticalCancelledAfterSendStillCompletes` |
| EC-24 | A process stops during a critical send, and its reservation expires. | The first retry after the 2-minute lease takes it over and sends the alert. | `TestCriticalStaleReservationIsTakenOver` |
| EC-25 | The database refuses the reservation of a critical event. | The service sends the alert anyway. It then stores the outcome if it can. If it cannot, a retry sends the alert again. | `TestCriticalReserveFailureStillSends`, `TestTenantCriticalReserveFailureStillSends` |
| EC-85 | The caller disconnects while a provider is slow on a critical event. | The send continues, with the SMTP fallback. It has its own 60-second deadline. | `TestCriticalEmailFallsBackWhenTheCallerHangsUp`, `TestTenantCriticalEmailFallsBackWhenTheCallerHangsUp`, `TestCriticalWebhookIsDeliveredWhenTheClientDisconnects`, `TestCriticalDeliveryDeadlineBoundsAHangingProvider` |

## Failure of a dependency

| ID | Case | Expected behaviour | Test |
|---|---|---|---|
| EC-30 | Redis is down at run time. | Dedup lets the event through ("fail open"). | `TestPipelineFailsOpenWhenDedupStoreIsDown` |
| EC-31 | The Redis budget store fails. | The event goes through. | `TestRedisBudgetOverTheRealAdapterFailsOpenOnAnError` |
| EC-32 | The memory deduper is full. | It stops recording. It never suppresses. | `TestMemoryStopsRecordingWhenFullButNeverSuppresses` |
| EC-33 | The model rate limit is reached. | The heuristic decides. The model is not called. | `TestReplayRateCapFallsBackWithoutCallingTheModel` |
| EC-34 | The tuning snapshot is never loaded, or it is old. | Scores are the same as with no learning. | `TestASnapshotThatIsNeverLoadedOrHasGoneStaleIsNotUsed` |
| EC-35 | The dedup store fails on a critical tenant event. | The event is still sent. | `TestTenantCriticalDedupStoreFailureFailsOpenAndStillDelivers` |
| EC-36 | The span buffer is full. | New spans are dropped and counted. Requests do not wait. | `TestExportNeverBlocksAndAFullBufferDropsAndCounts` |
| EC-37 | Redis accepts a connection but does not answer, and a `critical` event arrives. | The Go dedup check stops after 250 ms, with `redis://` and with `rediss://`. The event is sent. | `TestCriticalEventIsNotDelayedByAHangingDeduper`, `TestRedisOptionsBoundAHangingTLSServer` |

## Concurrency

| ID | Case | Expected behaviour | Test |
|---|---|---|---|
| EC-40 | Two replicas start at the same time. | They migrate one after the other. | `TestMigrateLockedIsSafeUnderConcurrentStartup` |
| EC-40a | An index build runs on a large table. | Writes continue. A second replica waits before it migrates. | `TestCriticalWritesContinueDuringAnIndexBuild` |
| EC-40b | A concurrent index build stops part way. | The next build removes the invalid index and builds it again. | `TestBuildIndexesRebuildsAnInvalidIndex` |
| EC-41 | Two workers poll the same queue. | Each event is claimed one time. | `TestPostgresCompetingWorkersNeverClaimTheSameEvent` |
| EC-42 | A worker stops during a job. | The lease ends. A different worker retries the job. | `TestAnEventTheWorkerFailedOnIsRetriedAfterItsLeaseExpires` |
| EC-43 | Two `/v1/notify` requests with the same key arrive together. | One event. The second waits and gets the first answer. | `TestSubmitSerialisesTheSameKeyAndRunsDifferentKeysTogether` |
| EC-44 | Two admins decide one app suggestion at the same time. | One decision wins. The other gets `409`. | `TestPostgresConcurrentDecisionsOnOneSuggestionHaveOneWinner` |
| EC-45 | Twenty clicks on one action link at the same time. | One callback job and one signal. | `TestMemoryStoreContract` (`pkg/actions`) |
| EC-46 | The console pages the events while new events arrive. | No repeats and no gaps. | `TestEventsPageByCursorWithoutRepeatsOrGapsEvenWhenNewEventsArrive` |
| EC-47 | Two deliveries of one critical event arrive together (webhook, `/api/events`, MCP). | One send. The other request gets `200 duplicate` or `503 Retry-After: 5`. | `TestCriticalConcurrentRedeliverySendsOnce` |
| EC-48 | Two `/v1/notify` requests with one key and a critical event arrive together. | One send. | `TestTenantCriticalConcurrentRedeliverySendsOnce` |
| EC-49 | A repeat arrives while the first send of a critical event is in flight. | `503` with `Retry-After: 5` on every entry point, nothing sent or stored. | `TestCriticalInFlightAnswersInProgressWithoutSending` |

## App integrations (`/v1/`)

| ID | Case | Expected behaviour | Test |
|---|---|---|---|
| EC-50 | The tenant id is `Default` or `DEFAULT`. | `400` on each verb. | `TestTenantPreferencesRefuseTenantDefaultOnEveryVerb` |
| EC-51 | A signed-in session calls `/v1/`. | `401`. Only the API key works. | `TestV1RefusesASignedInSession` |
| EC-52 | The same key arrives again with a different body. | The first request wins. The answer is the stored decision. | `TestSubmitRepeatIsADuplicateWithTheStoredDecision` |
| EC-53 | A tenant rule tries to make a security event standard. | The locked workspace critical rule wins. | `TestATenantRuleCannotShadowALockedWorkspaceCriticalRule` |
| EC-54 | A tenant critical rule has no condition. | The service refuses it. | `TestATenantCriticalRuleNeedsARealConditionSoItCannotMakeEverythingCritical` |
| EC-55 | The Slack API hangs during a critical tenant event. | The email and the answer are not delayed. | `TestCriticalTenantEventIsNotDelayedByASlackApiThatHangs` |
| EC-56 | Many critical events need Slack at the same time. | A maximum of 16 Slack sends. All emails still go. | `TestCriticalSlackBurstIsCappedAndEmailsStillGoOut` |
| EC-57 | The service stops with Slack sends in progress. | It waits a maximum of 10 seconds. The log rows are written. | `TestCriticalSlackIsDrainedOnShutdown` |
| EC-58 | Action links fail, or are not configured, for a critical email. | The email goes with the app's own text. | `TestCriticalTenantEmailGoesOutWhenLinksFailOrAreUnset` |
| EC-59 | A person changes their email after a job is queued. | The new address gets the message. | `TestDispatcherSendsTenantEmailToTheAddressAtSendTime` |
| EC-60 | A person clicks an action link, and no callback is configured. | `503`. The link stays usable. | `TestActIsNotReadyWithoutCallbacksAndLeavesTheTokenUsable` |
| EC-61 | An action token is used on a different tenant's event. | Invalid. Nothing is written. | `TestActionTokenForAnotherTenantsEventIsInvalidAndWritesNothing` |
| EC-62 | A callback is retried. | The same body and `callbackId`, with a new timestamp and signature. | `TestDispatcherRetriesWithTheSameBodyAndAFreshSignature` |
| EC-63 | Slack answers with a permanent error. | The job is dead. | `TestPostgresPermanentSlackErrorMakesTheTenantJobDead` |
| EC-64 | Feedback names a notification of a different person. | `404`. Attribution never crosses people or tenants. | `TestTenantRecordAttributionNeverCrossesUsersOrTenants` |
| EC-65 | `EVENT_RETENTION` is shorter than the link life. | The service writes a warning at start. | `TestInitActionsWarnsWhenRetentionIsShorterThanTheLinkLife` |

## Time

| ID | Case | Expected behaviour | Test |
|---|---|---|---|
| EC-70 | Quiet hours cross midnight (22:00 to 07:00). | The window is correct on both days. | `TestWindowCrossingMidnight` |
| EC-71 | Quiet hours use a time zone that is not UTC. | The window uses that zone. | `TestWindowUsesTheConfiguredZone` |
| EC-72 | A learning run never finishes. | After the time limit, it is abandoned and a new run can start. | `TestARunThatNeverFinishedIsAbandonedAfterTheStaleLimit` |

## Accounts and access

| ID | Case | Expected behaviour | Test |
|---|---|---|---|
| EC-80 | An admin tries to remove the last enabled admin. | The service refuses. | `TestTheLastAdminCannotBeRemoved` |
| EC-81 | A pending account has an old session. | It sees nothing. | `TestAPendingAccountSeesNothingEvenWithAStaleSession` |
| EC-82 | A request tries to make a locked rule through the API. | The service refuses. | `TestCreateCannotForgeALockedRule` |
| EC-83 | The API reference is off. | `/docs` and `/openapi.json` answer `404`. | `TestAPIDocsAreOffByDefault` |
| EC-84 | A route exists but is not in the API description. | CI fails. | `TestEveryRouteIsDocumented` |
| EC-85 | The identity provider does not say that the email is verified. | No account is linked or made. A linked identity signs in. | `TestSingleSignOnNeedsAVerifiedEmail` |
| EC-98 | A person signs in with single sign-on for the first time, and the account with that email has a password. | The service removes the password, ends all sessions of the account, links the identity and writes `sso.linked`. A password reset does not restore the password. An admin can set a new one. | `TestTheFirstLinkToAnAccountWithAPasswordRemovesThePasswordAndTheSessions` |
| EC-99 | A person signs in with single sign-on for the first time, and the account is disabled, pending or rejected. | The service refuses the sign-in before any change. It keeps the password and the sessions and it does not link the identity (security fix S-1). | `TestALinkToADisabledAccountKeepsThePasswordAndTheSessionsAndDeniesTheLogin` |
| EC-86 | Four callbacks wait for a slow identity provider, and one more callback arrives. | It gets `503` at once. A start with a cached discovery document still works. | `TestTheFifthWaitingCallbackGets503AtOnce` |
| EC-87 | The discovery document gives an `http` token address. | The sign-in fails. | `TestTokenAndKeyAddressesMustBeHTTPS` |

**Accepted risk S-2 (no test).** The three steps of the first single sign-on link are not one transaction: remove the password, end the sessions, link. A password sign-in that passed the hash check before the removal can create one session after the sessions end. The window is some milliseconds, and the holder of the old password must sign in at the same moment. The owner accepted this risk. The session ends at the next link or password change.

## How to add a case

1. Write a test that shows the case.
2. Add a row to the correct table, with the next free id in that group.
3. Write the exact test function name in the **Test** column, in `code` text.
4. Run `go test ./pkg/config/`.
