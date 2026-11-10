-- The history queries state tenant_id explicitly, as the application does: the row-level security
-- policy alone cannot use an index (it has an OR branch for platform scope).
-- Query-plan review on the seeded load database, as the runtime role (row-level security applies):
--   psql "$LOAD_APP_DATABASE_URL" -f loadtest/explain.sql
\set tenant '00000000-0000-7000-8000-000000000001'
\set dept '00000000-0000-7000-8000-000000000103'
SELECT set_config('app.tenant_id', :'tenant', false);
\timing on

\echo === history list, page 1, no filters
EXPLAIN (ANALYZE, BUFFERS, COSTS OFF, SUMMARY ON)
SELECT c.id, c.status, c.end_reason, c.department_id, d.name, c.caller_name, c.caller_phone, au.full_name,
       c.queued_at, c.answered_at, c.ended_at, r.status, (SELECT count(*) FROM call_messages m WHERE m.call_id = c.id)::int
FROM calls c JOIN departments d ON d.id = c.department_id
LEFT JOIN users au ON au.id = c.assigned_agent_id
LEFT JOIN recordings r ON r.call_id = c.id AND r.deleted_at IS NULL
WHERE c.tenant_id = :'tenant'
ORDER BY c.queued_at DESC, c.id DESC LIMIT 25 OFFSET 0;

\echo === history list, deep page
EXPLAIN (ANALYZE, BUFFERS, COSTS OFF, SUMMARY ON)
SELECT c.id FROM calls c WHERE c.tenant_id = :'tenant' ORDER BY c.queued_at DESC, c.id DESC LIMIT 25 OFFSET 50000;

\echo === history count
EXPLAIN (ANALYZE, BUFFERS, COSTS OFF, SUMMARY ON) SELECT count(*) FROM calls c WHERE c.tenant_id = :'tenant';

\echo === history filtered by status and department
EXPLAIN (ANALYZE, BUFFERS, COSTS OFF, SUMMARY ON)
SELECT c.id FROM calls c WHERE c.tenant_id = :'tenant' AND c.status = 'missed' AND c.department_id = :'dept' ORDER BY c.queued_at DESC, c.id DESC LIMIT 25;

\echo === usage: call seconds this month
EXPLAIN (ANALYZE, BUFFERS, COSTS OFF, SUMMARY ON)
SELECT coalesce(sum(extract(epoch FROM ended_at - answered_at)), 0)::bigint FROM calls
WHERE tenant_id = :'tenant' AND answered_at >= now() - interval '30 days' AND answered_at < now() AND ended_at IS NOT NULL;

\echo === usage: storage bytes
EXPLAIN (ANALYZE, BUFFERS, COSTS OFF, SUMMARY ON) SELECT coalesce(sum(size_bytes), 0)::bigint FROM recordings WHERE tenant_id = :'tenant';

\echo === routing: pick agent
EXPLAIN (ANALYZE, BUFFERS, COSTS OFF, SUMMARY ON)
SELECT p.user_id FROM agent_presence p
JOIN users u ON u.id = p.user_id AND u.status = 'active'
JOIN department_members m ON m.user_id = p.user_id AND m.department_id = :'dept'
WHERE p.tenant_id = :'tenant' AND p.status = 'available' AND p.last_heartbeat_at > now() - make_interval(secs => 30)
  AND NOT EXISTS (SELECT 1 FROM call_offers o WHERE o.agent_id = p.user_id AND o.outcome = 'pending')
  AND NOT EXISTS (SELECT 1 FROM calls c WHERE c.assigned_agent_id = p.user_id AND c.status = 'active')
ORDER BY p.idle_since, p.user_id LIMIT 1;

\echo === routing: queued calls
EXPLAIN (ANALYZE, BUFFERS, COSTS OFF, SUMMARY ON)
SELECT id, department_id FROM calls WHERE tenant_id = :'tenant' AND status = 'queued' ORDER BY queued_at, id;

\echo === live calls count (cap check)
EXPLAIN (ANALYZE, BUFFERS, COSTS OFF, SUMMARY ON)
SELECT count(*) FROM calls WHERE tenant_id = :'tenant' AND status IN ('queued', 'ringing', 'active');

\echo === live calls by status (metrics gauge, platform scope)
EXPLAIN (ANALYZE, BUFFERS, COSTS OFF, SUMMARY ON)
SELECT status, count(*) FROM calls WHERE status IN ('queued', 'ringing', 'active') GROUP BY status;
