-- 067_api_db_roles.sql — stop running the API as a Postgres superuser, and make
-- row-level security actually enforce.
--
-- WHY
--   The API used to log in as the bootstrap POSTGRES_USER (${POSTGRES_APP_USER}),
--   which the postgres image creates as a SUPERUSER. Superusers skip every RLS
--   policy (FORCE ROW LEVEL SECURITY only covers table owners), so ForUser's
--   app.current_user_id isolated nothing, and any SQL bug or injection had full
--   superuser reach (DROP, COPY ... TO PROGRAM, ALTER ROLE, ...).
--
-- ROLES
--   apollo_api      LOGIN, NOSUPERUSER, BYPASSRLS. The API and node-metrics-ingest
--                   connect as this (POSTGRES_API_PASSWORD; the password is set by
--                   db/apply-migrations.sh, never stored in this file). BYPASSRLS
--                   keeps the bare pool working for workers, admin pages and
--                   cross-user aggregates — exactly as before, minus superuser.
--   apollo_api_rls  NOLOGIN, NOBYPASSRLS, owns nothing. db.Queries.ForUser runs
--                   SET LOCAL ROLE apollo_api_rls, so inside a ForUser transaction
--                   the policies below are enforced against the scoped user.
--
--   The bootstrap ${POSTGRES_APP_USER} stays the superuser and table owner; it is
--   what this script, backups and future migrations run as.
--
-- Idempotent: safe to re-run. Role attributes are re-asserted every run.

DO $$
DECLARE
    bad text;
BEGIN
    -- Refuse to "create" a role that is really the bootstrap superuser
    -- (POSTGRES_APP_USER=apollo_api) — that would silently keep the API a superuser.
    SELECT rolname INTO bad FROM pg_roles
     WHERE rolname IN ('apollo_api', 'apollo_api_rls')
       AND (rolsuper OR rolname = current_user);
    IF bad IS NOT NULL THEN
        RAISE EXCEPTION 'role % already exists as a superuser / the migration user — rename POSTGRES_APP_USER or drop that role first', bad;
    END IF;

    IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'apollo_api_rls') THEN
        CREATE ROLE apollo_api_rls;
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'apollo_api') THEN
        CREATE ROLE apollo_api;
    END IF;
END
$$;

ALTER ROLE apollo_api_rls NOLOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS NOINHERIT;
ALTER ROLE apollo_api     LOGIN   NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION BYPASSRLS   INHERIT;

-- apollo_api inherits apollo_api_rls's table privileges and may SET ROLE to it.
GRANT apollo_api_rls TO apollo_api WITH INHERIT TRUE, SET TRUE;

DO $$
BEGIN
    EXECUTE format('GRANT CONNECT, TEMPORARY ON DATABASE %I TO apollo_api', current_database());
END
$$;

-- Data privileges only: no CREATE on the schema, no ownership, no TRUNCATE.
GRANT USAGE ON SCHEMA public TO apollo_api_rls;
GRANT SELECT, INSERT, UPDATE, DELETE ON ALL TABLES    IN SCHEMA public TO apollo_api_rls;
GRANT USAGE, SELECT, UPDATE          ON ALL SEQUENCES IN SCHEMA public TO apollo_api_rls;
GRANT EXECUTE                        ON ALL FUNCTIONS IN SCHEMA public TO apollo_api_rls;

-- Tables, sequences and functions later migrations create (they run as this
-- same bootstrap role) get the same grants automatically.
ALTER DEFAULT PRIVILEGES IN SCHEMA public GRANT SELECT, INSERT, UPDATE, DELETE ON TABLES    TO apollo_api_rls;
ALTER DEFAULT PRIVILEGES IN SCHEMA public GRANT USAGE, SELECT, UPDATE          ON SEQUENCES TO apollo_api_rls;
ALTER DEFAULT PRIVILEGES IN SCHEMA public GRANT EXECUTE                        ON FUNCTIONS TO apollo_api_rls;

-- ── API key policies: match the account name, not the Keycloak id ───────────
-- api_keys.username is users.username (the account name — e.g. "zoe" once a
-- user has been renamed), but the old policies compared it with
-- app.current_user_id, the Keycloak sub UUID. Superuser masked the mismatch;
-- with RLS enforced it would hide every key. db.Queries.ForOwner sets
-- app.current_username for these tables.

DROP POLICY IF EXISTS api_keys_owned_by_current_user ON api_keys;
CREATE POLICY api_keys_owned_by_current_user ON api_keys
    USING      (lower(username) = lower(NULLIF(current_setting('app.current_username', true), '')))
    WITH CHECK (lower(username) = lower(NULLIF(current_setting('app.current_username', true), '')));

DROP POLICY IF EXISTS api_key_scopes_owned_by_current_user ON api_key_scopes;
CREATE POLICY api_key_scopes_owned_by_current_user ON api_key_scopes
    USING      (EXISTS (SELECT 1 FROM api_keys k
                         WHERE k.id = api_key_scopes.api_key_id
                           AND lower(k.username) = lower(NULLIF(current_setting('app.current_username', true), ''))))
    WITH CHECK (EXISTS (SELECT 1 FROM api_keys k
                         WHERE k.id = api_key_scopes.api_key_id
                           AND lower(k.username) = lower(NULLIF(current_setting('app.current_username', true), ''))));

DROP POLICY IF EXISTS api_key_retired_secrets_owned_by_current_user ON api_key_retired_secrets;
CREATE POLICY api_key_retired_secrets_owned_by_current_user ON api_key_retired_secrets
    USING      (EXISTS (SELECT 1 FROM api_keys k
                         WHERE k.id = api_key_retired_secrets.api_key_id
                           AND lower(k.username) = lower(NULLIF(current_setting('app.current_username', true), ''))))
    WITH CHECK (EXISTS (SELECT 1 FROM api_keys k
                         WHERE k.id = api_key_retired_secrets.api_key_id
                           AND lower(k.username) = lower(NULLIF(current_setting('app.current_username', true), ''))));

DROP POLICY IF EXISTS api_key_usage_owned_by_current_user ON api_key_usage;
CREATE POLICY api_key_usage_owned_by_current_user ON api_key_usage
    USING      (EXISTS (SELECT 1 FROM api_keys k
                         WHERE k.id = api_key_usage.api_key_id
                           AND lower(k.username) = lower(NULLIF(current_setting('app.current_username', true), ''))))
    WITH CHECK (EXISTS (SELECT 1 FROM api_keys k
                         WHERE k.id = api_key_usage.api_key_id
                           AND lower(k.username) = lower(NULLIF(current_setting('app.current_username', true), ''))));
