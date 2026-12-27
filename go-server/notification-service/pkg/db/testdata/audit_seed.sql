-- Seed for the milestone 46a query plan audit. Only for a throwaway database that is migrated and empty.
-- Used by audit_integration_test.go and, with psql, for the Java statements.
-- Events: 200,000 across 30 days. g % 10 < 7 is tenant 'default' (70 percent), the rest is 'acme'.

INSERT INTO events (id, source, event_type, repository, attention_class, decision_status, decision_reason,
	payload, dedup_key, thread_id, trace_id, agent_name, attention_state, tenant_id, recipient_id, in_app, title, body, created_at)
SELECT 'e' || g,
	(ARRAY['github','agent','taskify','ci'])[1 + (g / 3) % 4],
	'type_' || ((g / 7) % 10),
	'org/repo' || ((g / 13) % 50),
	CASE WHEN (g / 10) % 20 = 0 THEN 'critical' WHEN (g / 10) % 20 < 14 THEN 'standard' ELSE 'background' END,
	CASE WHEN g % 211 = 5 THEN 'delayed' WHEN g % 223 = 7 THEN 'queued'
		ELSE (ARRAY['sent','sent','sent','sent','merged','digest','budget_exceeded'])[1 + (g / 11) % 7] END,
	'audit seed',
	jsonb_build_object('taskId', 't' || (g % 3000), 'labels', jsonb_build_array('l' || (g % 5), 'l' || (g % 9)),
		'note', repeat('x', 400)),
	md5((g % 150000)::text),
	'thread' || (g % 5000),
	CASE WHEN g % 5 = 0 THEN 'trace' || (g / 50) END,
	'agent' || (g % 8),
	CASE WHEN g % 223 = 7 AND g % 211 <> 5 AND (g / 10) % 20 <> 0 THEN 'pending' ELSE 'done' END,
	CASE WHEN g % 10 < 7 THEN 'default' ELSE 'acme' END,
	CASE WHEN g % 10 >= 7 THEN 'u' || (g % 500) END,
	g % 10 >= 7 AND g % 2 = 0,
	'title', 'body',
	NOW() - (g * INTERVAL '12.96 seconds')
FROM generate_series(1, 200000) AS g;

-- One job for every second event: 100,000 jobs. About 1 percent dead, 0.2 percent pending.
INSERT INTO delivery_jobs (id, event_id, channel, class, title, status, next_attempt_at, created_at, updated_at, tenant_id, recipient_id)
SELECT 'j' || substr(id, 2), id, (ARRAY['email','slack','sms'])[1 + (n / 2) % 3], attention_class, 'title',
	CASE WHEN n % 200 = 0 THEN 'dead' WHEN n % 1000 = 2 THEN 'pending' ELSE 'sent' END,
	created_at, created_at, created_at, tenant_id, recipient_id
FROM (SELECT *, substr(id, 2)::int AS n FROM events) e WHERE n % 2 = 0;

-- Feedback for every 11th event: 18,181 rows, both tenants.
INSERT INTO feedback (id, event_id, user_id, action, source, event_type, created_at, tenant_id)
SELECT 'f' || substr(id, 2), id, COALESCE(recipient_id, 'u' || (n % 50)),
	(ARRAY['opened','dismissed','acted','muted','snoozed'])[1 + n % 5], source, event_type, created_at, tenant_id
FROM (SELECT *, substr(id, 2)::int AS n FROM events) e WHERE n % 11 = 0;

INSERT INTO notification_state (event_id, read_at, updated_at)
SELECT id, created_at, created_at FROM events WHERE tenant_id = 'default' AND substr(id, 2)::int % 3 = 0;

INSERT INTO event_trail (event_id, step, detail, at)
SELECT id, 'acknowledge', '', created_at FROM events WHERE tenant_id = 'default' AND substr(id, 2)::int % 3 = 0;

INSERT INTO digests (id, window_end, body, created_at, tenant_id)
SELECT 'd' || g, NOW() - g * INTERVAL '1 hour',
	jsonb_build_object('id', 'd' || g, 'userId', CASE WHEN g % 2 = 0 THEN 'u' || (g % 50) ELSE '' END,
		'from', NOW() - (g + 1) * INTERVAL '1 hour', 'to', NOW() - g * INTERVAL '1 hour', 'createdAt', NOW() - g * INTERVAL '1 hour'),
	NOW() - g * INTERVAL '1 hour', 'default'
FROM generate_series(1, 2000) AS g;

INSERT INTO learning_suggestions (id, status, body, updated_at)
SELECT 's' || g, (ARRAY['pending','applied','dismissed'])[1 + g % 3],
	jsonb_build_object('id', 's' || g, 'status', (ARRAY['pending','applied','dismissed'])[1 + g % 3],
		'createdAt', NOW() - g * INTERVAL '1 hour', 'updatedAt', NOW() - g * INTERVAL '1 hour'),
	NOW() - g * INTERVAL '1 hour'
FROM generate_series(1, 500) AS g;

INSERT INTO learning_adjustments (id, scope_key, source, event_type, delta, status, tenant_id, origin)
SELECT 'a' || g, 'k' || g, 'agent', 'type_' || g, 5, (ARRAY['proposed','active','rejected','retired'])[1 + g % 4],
	CASE WHEN g % 2 = 0 THEN 'default' ELSE 'acme' END, CASE WHEN g % 2 = 0 THEN 'learned' ELSE 'app' END
FROM generate_series(1, 1000) AS g;

INSERT INTO learning_runs (id, status, started_at, finished_at)
SELECT 'r' || g, 'done', NOW() - g * INTERVAL '1 hour', NOW() - g * INTERVAL '1 hour' FROM generate_series(1, 5000) AS g;

INSERT INTO audit_log (actor, action) SELECT 'a', 'login' FROM generate_series(1, 50000);

INSERT INTO users (id, email, role) SELECT 'u' || g, 'u' || g || '@example.com', CASE WHEN g = 1 THEN 'admin' ELSE 'member' END
FROM generate_series(1, 1000) AS g;

INSERT INTO sessions (hash, user_id, csrf, expires_at)
SELECT 'h' || g, 'u' || (1 + g % 1000), 'c', NOW() + (g - 100) * INTERVAL '1 minute' FROM generate_series(1, 5000) AS g;

INSERT INTO overrides (id, scope_key, mode) SELECT 'o' || g, 'k' || g, 'never' FROM generate_series(1, 200) AS g;

INSERT INTO policy_rules (position, id, body) SELECT g, 'p' || g, '{}' FROM generate_series(1, 50) AS g;

INSERT INTO tenant_rules (tenant_id, id, name, body) SELECT 'acme', 'tr' || g, 'n' || g, '{}' FROM generate_series(1, 1000) AS g;

ANALYZE;
