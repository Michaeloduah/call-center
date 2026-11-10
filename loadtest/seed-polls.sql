-- 2,000 queued calls for the status_polling scenario, in a tenant with no agents so routing leaves
-- them queued. Call n has id 00000000-0000-7000-8000-<12 digits of 100000000000+n> and caller
-- token lt-call-<n>. Run right before the scenario: calls that wait past the tenant's maximum
-- queue time are marked missed. Re-running replaces the previous batch.
--   psql "$LOAD_DATABASE_URL" -v ON_ERROR_STOP=1 -f loadtest/seed-polls.sql
BEGIN;
SELECT set_config('app.platform', 'on', true);
DELETE FROM calls WHERE room_name LIKE 'poll-%';
INSERT INTO calls (id, tenant_id, department_id, room_name, status, consent_text, consent_given_at, caller_token_hash, caller_token_expires_at, queued_at)
SELECT ('00000000-0000-7000-8000-' || right((100000000000 + n)::text, 12))::uuid, d.tenant_id, d.id, 'poll-' || n, 'queued',
       'I agree', now(), sha256(convert_to('lt-call-' || n, 'UTF8')), now() + interval '1 day', now()
FROM generate_series(1, 2000) n,
     LATERAL (SELECT d.id, d.tenant_id FROM departments d JOIN tenants t ON t.id = d.tenant_id WHERE t.slug = 'load-small-1' LIMIT 1) d;
COMMIT;
