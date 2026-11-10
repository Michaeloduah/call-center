-- Creates the runtime role for production. Run once as a database administrator:
--
--   psql "$ADMIN_URL" -v app_password="$(openssl rand -hex 24)" -f deploy/postgres/roles.sql
--
-- The migrations (run by the owner role) grant this role exactly the table privileges the API
-- needs. It must NOT own tables and must NOT have BYPASSRLS, or row-level security would not bind it.
CREATE ROLE callcenter_app LOGIN PASSWORD :'app_password' NOBYPASSRLS NOSUPERUSER NOCREATEDB NOCREATEROLE;
GRANT CONNECT ON DATABASE callcenter TO callcenter_app;
