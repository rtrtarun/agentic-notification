-- Plans of the heaviest Java statements (milestone 46a), with literal values in place of the JDBC
-- parameters. Run with psql against a database seeded by audit_seed.sql. Writes are rolled back.

-- PostgresEventRepository.listRecent
EXPLAIN (ANALYZE, BUFFERS) SELECT id, source, event_type, repository, attention_class, decision_status, decision_reason, decision_model_version,
	decision_confidence, decision_matched_rule, payload, dedup_key, thread_id, merged_into, created_at, trace_id, parent_event_id, agent_name FROM events
	WHERE tenant_id = 'default' ORDER BY created_at DESC, id DESC LIMIT 1000;
-- PostgresDeliveryStore.counts
EXPLAIN (ANALYZE, BUFFERS) SELECT status, COUNT(*) FROM delivery_jobs WHERE tenant_id = 'default' GROUP BY status;
-- PostgresDeliveryStore.list
EXPLAIN (ANALYZE, BUFFERS) SELECT * FROM delivery_jobs WHERE tenant_id = 'default' ORDER BY created_at DESC LIMIT 100;
-- PostgresDeliveryStore.countSent
EXPLAIN (ANALYZE, BUFFERS) SELECT COUNT(*) FROM delivery_jobs WHERE channel = 'sms' AND status = 'sent' AND updated_at >= date_trunc('day', NOW());
-- PostgresDeliveryStore.claim
BEGIN;
EXPLAIN (ANALYZE, BUFFERS) UPDATE delivery_jobs SET status = 'sending', attempts = attempts + 1, lease_until = NOW() + INTERVAL '1 minute', updated_at = NOW()
	WHERE id IN (SELECT id FROM delivery_jobs WHERE tenant_id = 'default' AND ((status = 'pending' AND next_attempt_at <= NOW())
	OR (status = 'sending' AND lease_until <= NOW())) ORDER BY next_attempt_at LIMIT 20 FOR UPDATE SKIP LOCKED) RETURNING id;
ROLLBACK;
-- FeedbackStores, the learning read
EXPLAIN (ANALYZE, BUFFERS) SELECT * FROM feedback WHERE tenant_id = 'default' AND ('' = '' OR event_id = '') AND ('' = '' OR user_id = '')
	AND created_at >= NOW() - INTERVAL '30 days' ORDER BY created_at DESC LIMIT 5000;
-- FeedbackStores.load (overrides)
EXPLAIN (ANALYZE, BUFFERS) SELECT * FROM overrides WHERE tenant_id = 'default' ORDER BY created_at DESC;
-- PostgresAccountStore.listUsers
EXPLAIN (ANALYZE, BUFFERS) SELECT * FROM users ORDER BY email;
