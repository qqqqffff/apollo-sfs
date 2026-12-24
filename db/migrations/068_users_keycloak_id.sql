-- 068_users_keycloak_id.sql — remember each user's Keycloak subject id.
--
-- users.username is the account name (preferred_username), which an admin or a
-- premium subscriber's rename can change; files.user_id / folders.user_id and
-- every RLS policy use the Keycloak `sub` UUID, which never changes. Requests
-- authenticated by a bearer token or session carry both, but requests
-- authenticated by an API key (SFS API, WebDAV) only know the username, and
-- used to assume username == sub — wrong for any renamed user.
--
-- keycloak_id is refreshed from the token on every authenticated request
-- (db.Queries.UpdateLastSeenAt). Idempotent.

ALTER TABLE users ADD COLUMN IF NOT EXISTS keycloak_id UUID;

-- Accounts whose name still is their sub (never renamed) need no login to know it.
UPDATE users
   SET keycloak_id = username::uuid
 WHERE keycloak_id IS NULL
   AND username ~* '^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$';

CREATE INDEX IF NOT EXISTS users_keycloak_id_idx ON users (keycloak_id) WHERE keycloak_id IS NOT NULL;
