-- Load-test data. Run against a SCRATCH database, never a real one:
--   psql "$LOAD_DATABASE_URL" -v ON_ERROR_STOP=1 -v big_calls=100000 -f loadtest/seed.sql
-- Creates one large tenant (agents, departments, a widget, a long call history with recordings)
-- and 20 small ones, so list pages, the board and usage sums are measured at realistic volume.
-- Test sessions use known tokens: lt-agent-1 … lt-agent-100, lt-admin (hashed like the real ones).
\if :{?big_calls}
\else
\set big_calls 100000
\endif

BEGIN;
SELECT set_config('app.platform', 'on', true);

INSERT INTO tenants (id, name, slug, status)
VALUES ('00000000-0000-7000-8000-000000000001', 'Load Big', 'load-big', 'active');
INSERT INTO tenant_settings (tenant_id) VALUES ('00000000-0000-7000-8000-000000000001');

-- Departments
INSERT INTO departments (id, tenant_id, name)
SELECT ('00000000-0000-7000-8000-0000000001' || lpad(d::text, 2, '0'))::uuid, '00000000-0000-7000-8000-000000000001', 'Dept ' || d
FROM generate_series(1, 5) d;

-- Open all day, every day, so calls are never refused as "closed".
INSERT INTO department_business_hours (tenant_id, department_id, weekday, opens_at, closes_at)
SELECT d.tenant_id, d.id, w, '00:00', '23:59:59' FROM departments d, generate_series(0, 6) w
WHERE d.tenant_id = '00000000-0000-7000-8000-000000000001';

-- Users: one admin and 100 agents, each in one department.
INSERT INTO users (id, tenant_id, email, password_hash, full_name, role, status, email_verified_at)
VALUES ('00000000-0000-7000-8000-000000000a00', '00000000-0000-7000-8000-000000000001', 'lt-admin@load.test', 'x', 'LT Admin', 'tenant_admin', 'active', now());
INSERT INTO users (id, tenant_id, email, password_hash, full_name, role, status, email_verified_at)
SELECT ('00000000-0000-7000-8000-00000000b' || lpad(a::text, 3, '0'))::uuid, '00000000-0000-7000-8000-000000000001',
       'lt-agent-' || a || '@load.test', 'x', 'LT Agent ' || a, 'agent', 'active', now()
FROM generate_series(1, 100) a;
INSERT INTO department_members (department_id, user_id, tenant_id)
SELECT ('00000000-0000-7000-8000-0000000001' || lpad((1 + (a % 5))::text, 2, '0'))::uuid,
       ('00000000-0000-7000-8000-00000000b' || lpad(a::text, 3, '0'))::uuid, '00000000-0000-7000-8000-000000000001'
FROM generate_series(1, 100) a;
INSERT INTO agent_presence (user_id, tenant_id, status)
SELECT ('00000000-0000-7000-8000-00000000b' || lpad(a::text, 3, '0'))::uuid, '00000000-0000-7000-8000-000000000001', 'available'
FROM generate_series(1, 100) a;

-- Sessions with known tokens.
INSERT INTO sessions (user_id, token_hash, expires_at)
SELECT ('00000000-0000-7000-8000-00000000b' || lpad(a::text, 3, '0'))::uuid, sha256(convert_to('lt-agent-' || a, 'UTF8')), now() + interval '30 days'
FROM generate_series(1, 100) a;
INSERT INTO sessions (user_id, token_hash, expires_at)
VALUES ('00000000-0000-7000-8000-000000000a00', sha256(convert_to('lt-admin', 'UTF8')), now() + interval '30 days');

-- Widget (public key wk_LoadTestKey00000000001).
INSERT INTO widgets (id, tenant_id, department_id, name, public_key, allowed_origins)
VALUES ('00000000-0000-7000-8000-000000000f01', '00000000-0000-7000-8000-000000000001', '00000000-0000-7000-8000-000000000101',
        'Load widget', 'wk_LoadTestKey00000000001', ARRAY['http://localhost:5500']);

-- History: big_calls calls over 90 days, 85% completed, the rest missed/abandoned; most recorded.
INSERT INTO calls (tenant_id, widget_id, department_id, room_name, status, caller_name, caller_phone, consent_text, consent_given_at,
                   caller_token_hash, caller_token_expires_at, queued_at, answered_at, ended_at, end_reason, assigned_agent_id)
SELECT '00000000-0000-7000-8000-000000000001', '00000000-0000-7000-8000-000000000f01',
       ('00000000-0000-7000-8000-0000000001' || lpad((1 + (n % 5))::text, 2, '0'))::uuid,
       'seed-' || n, s.status, 'Caller ' || n, '+1555' || lpad((n % 10000000)::text, 7, '0'), 'I agree', t.ts,
       sha256(convert_to(gen_random_uuid()::text, 'UTF8')), t.ts + interval '1 day', t.ts,
       CASE WHEN s.status = 'completed' THEN t.ts + interval '20 seconds' END,
       t.ts + interval '5 minutes', CASE s.status WHEN 'completed' THEN 'completed' WHEN 'missed' THEN 'max_wait' ELSE 'caller_hangup' END,
       CASE WHEN s.status = 'completed' THEN ('00000000-0000-7000-8000-00000000b' || lpad((1 + (n % 100))::text, 3, '0'))::uuid END
FROM generate_series(1, :big_calls) n,
     LATERAL (SELECT now() - (n::double precision / :big_calls) * interval '90 days' AS ts) t,
     LATERAL (SELECT CASE WHEN n % 20 < 17 THEN 'completed' WHEN n % 20 < 19 THEN 'missed' ELSE 'abandoned' END AS status) s;

INSERT INTO recordings (tenant_id, call_id, status, storage_key, content_type, size_bytes, duration_seconds, started_at, ended_at)
SELECT c.tenant_id, c.id, 'ready', 'tenants/' || c.tenant_id || '/recordings/' || c.id || '.ogg', 'audio/ogg', 400000, 280, c.answered_at, c.ended_at
FROM calls c WHERE c.status = 'completed' AND c.tenant_id = '00000000-0000-7000-8000-000000000001';

-- 20 small tenants with 200 calls each.
INSERT INTO tenants (id, name, slug, status)
SELECT ('00000000-0000-7000-8000-0000000020' || lpad(t::text, 2, '0'))::uuid, 'Load Small ' || t, 'load-small-' || t, 'active' FROM generate_series(1, 20) t;
INSERT INTO tenant_settings (tenant_id) SELECT id FROM tenants WHERE slug LIKE 'load-small-%';
INSERT INTO departments (tenant_id, name) SELECT id, 'Main' FROM tenants WHERE slug LIKE 'load-small-%';
INSERT INTO calls (tenant_id, department_id, room_name, status, consent_text, consent_given_at, caller_token_hash, caller_token_expires_at,
                   queued_at, ended_at, end_reason)
SELECT d.tenant_id, d.id, 'small-' || d.tenant_id || '-' || n, 'abandoned', 'I agree', now(), sha256(convert_to(gen_random_uuid()::text, 'UTF8')), now() + interval '1 day',
       now() - n * interval '1 hour', now() - n * interval '1 hour' + interval '1 minute', 'caller_hangup'
FROM departments d JOIN tenants t ON t.id = d.tenant_id, generate_series(1, 200) n WHERE t.slug LIKE 'load-small-%';

-- An unlimited plan, so plan caps never interfere with what is being measured.
INSERT INTO plans (id, code, name, is_public) VALUES ('00000000-0000-7000-8000-00000000fa01', 'load-unlimited', 'Load unlimited', false);
INSERT INTO subscriptions (tenant_id, plan_id, status, current_period_start, current_period_end)
SELECT id, '00000000-0000-7000-8000-00000000fa01', 'active', date_trunc('month', now()), date_trunc('month', now()) + interval '1 month'
FROM tenants WHERE slug LIKE 'load-%';

COMMIT;
ANALYZE;
SELECT 'calls' AS table, count(*) FROM calls UNION ALL SELECT 'recordings', count(*) FROM recordings UNION ALL SELECT 'users', count(*) FROM users;
