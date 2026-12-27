-- Least-privilege runtime role for the notification services (milestone 49h, owner decision D5).
--
-- The operator runs this file. Agents and CI never run it against a real database.
--
-- Result:
--   * The role that owns the tables today (for example `attention`) stays the migrator. Only it runs
--     `cmd/migrate`, as a one-off job before each rollout (Go first).
--   * A new role `attention_runtime` can read and write rows, but it cannot create, change or drop
--     tables. The Go service runs with it and with MIGRATE_ON_START=false. The Java service can use it
--     too: Java never migrates.
--
-- How to run it:
--   1. Connect to the service database as the role that owns the tables (the migrator). That role
--      needs CREATEROLE. Otherwise, let an administrator run the CREATE ROLE block first.
--        psql "$MIGRATOR_DATABASE_URL" -v ON_ERROR_STOP=1 -f deploy/postgres/runtime-role.sql
--   2. Set a password. Do not write it in a file or in shell history:
--        psql "$MIGRATOR_DATABASE_URL" -c '\password attention_runtime'
--   3. Run `cmd/migrate` with the migrator URL. Then give the services a DATABASE_URL with
--      `attention_runtime` and set MIGRATE_ON_START=false on the Go service.
--
-- The file is idempotent: you can run it again after an upgrade. ALTER DEFAULT PRIVILEGES gives the
-- runtime role the rights on each table and sequence that the migrator creates later, so a new
-- migration needs no new grant.
--
-- This file creates no password and contains no secret.

DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'attention_runtime') THEN
        CREATE ROLE attention_runtime LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOINHERIT NOREPLICATION;
    END IF;
END
$$;

-- Connect to this database only.
DO $$
BEGIN
    EXECUTE format('GRANT CONNECT ON DATABASE %I TO attention_runtime', current_database());
END
$$;

-- PostgreSQL 14 and earlier let every role create objects in the public schema. Remove that right.
-- PostgreSQL 15 and later do this by default; the statement is then a no-op.
REVOKE CREATE ON SCHEMA public FROM PUBLIC;

-- Rows only: no CREATE, no TRUNCATE, no REFERENCES, no TRIGGER.
GRANT USAGE ON SCHEMA public TO attention_runtime;
GRANT SELECT, INSERT, UPDATE, DELETE ON ALL TABLES IN SCHEMA public TO attention_runtime;
GRANT USAGE, SELECT ON ALL SEQUENCES IN SCHEMA public TO attention_runtime;

-- The same rights on the tables and sequences that the migrator (the current role) creates later.
ALTER DEFAULT PRIVILEGES IN SCHEMA public
    GRANT SELECT, INSERT, UPDATE, DELETE ON TABLES TO attention_runtime;
ALTER DEFAULT PRIVILEGES IN SCHEMA public
    GRANT USAGE, SELECT ON SEQUENCES TO attention_runtime;
