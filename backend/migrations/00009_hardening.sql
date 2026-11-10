-- +goose Up
-- Hardening (M6). See docs/M6-DESIGN.md.

-- The readiness probe checks that the database has the schema this binary expects.
GRANT SELECT ON goose_db_version TO callcenter_app;

-- The query review (docs/OPERATIONS.md, section 10) found no missing indexes once list queries
-- state tenant_id explicitly, so this migration adds none.

-- +goose Down
REVOKE SELECT ON goose_db_version FROM callcenter_app;
