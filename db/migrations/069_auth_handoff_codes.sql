-- One-time codes for the "sign in on Apollo, then return" handoff used by
-- sub-applications (Budj.It) that have their own sessions and Keycloak client.
--
-- Flow: POST /api/v1/auth/handoff (browser, signed in to Apollo) stores the
-- SHA-256 of a random 32-byte code here with a snapshot of who is signed in;
-- the sub-application's backend then redeems it server-to-server via
-- POST /api/v1/auth/handoff/redeem, which consumes the row. See
-- docs/auth_handoff.md.
--
-- * Only the hash is stored (the code is 32 random bytes, so an unsalted
--   SHA-256 cannot be brute-forced — same reasoning as password_reset_tokens).
-- * Rows live 60 seconds and are single-use: consumed_at is set in the same
--   statement that reads the row, which is what makes redemption atomic.
-- * `identity` is a JSONB snapshot {user_id, username, roles}. It is
--   deliberately one opaque column instead of user_id/username columns: these
--   rows are ephemeral credentials, not references to a user, so they must not
--   join the account-merge / rename lists in db/user_merge.go (a rename inside
--   the 60 s window just means the code carries the old name and the next
--   sign-in picks up the new one).
-- * Not user data: RLS is enabled with no policy, so the apollo_api_rls role
--   used inside ForUser()/ForOwner() transactions can neither read nor write
--   it. The API's bare pool (apollo_api, BYPASSRLS) is the only user.
CREATE TABLE IF NOT EXISTS auth_handoff_codes (
    id          UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
    code_hash   BYTEA       NOT NULL,
    audience    TEXT        NOT NULL,
    identity    JSONB       NOT NULL,
    expires_at  TIMESTAMPTZ NOT NULL,
    consumed_at TIMESTAMPTZ,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE UNIQUE INDEX IF NOT EXISTS auth_handoff_codes_code_hash_idx
    ON auth_handoff_codes (code_hash);

-- Backs the periodic purge of expired rows.
CREATE INDEX IF NOT EXISTS auth_handoff_codes_expires_idx
    ON auth_handoff_codes (expires_at);

ALTER TABLE auth_handoff_codes ENABLE ROW LEVEL SECURITY;
