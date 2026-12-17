-- SFS API key rotation, pause/resume, notifications, and usage metrics.
--
--   1. api_keys gains:
--        rotation_interval_days  — "rotates in N days" (0 = never, max 365).
--        rotated_at              — when the current secret was minted.
--        next_rotation_at        — when the current secret is due for rotation.
--                                  Past it the secret keeps working for the
--                                  owner's grace window (with an
--                                  X-API-Key-Warning header), then is rejected
--                                  until the key is rotated.
--        disabled_at/disabled_via — pause/resume. A key paused from the website
--                                  ('web') can only be resumed from the website;
--                                  one paused through the API ('api') can also be
--                                  resumed through the API.
--        notify_on_rotation, weekly_usage_email, rate_limit_alert — owner opt-ins,
--                                  plus the *_at bookkeeping columns that keep
--                                  each email from being sent more than once.
--      expires_at stays as a hard stop for keys that expired before this change;
--      new code never writes it. Unexpired legacy expiries become rotation dates.
--   2. api_key_retired_secrets holds superseded secrets during the rotation grace
--      window (14 days by default, 0–30 per user).
--   3. api_key_usage holds per-minute invocation counts per key (reads, writes,
--      deletes, throttled) for the metrics graph and weekly usage email.
--   4. user_preferences.api_key_grace_days — the grace window itself.
--
-- Idempotent: apply-migrations.sh re-runs every file on every invocation.

-- ── 1. api_keys ───────────────────────────────────────────────────────────────
ALTER TABLE api_keys
    ADD COLUMN IF NOT EXISTS rotation_interval_days   INTEGER     NOT NULL DEFAULT 0
        CHECK (rotation_interval_days BETWEEN 0 AND 365),
    ADD COLUMN IF NOT EXISTS rotated_at               TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS next_rotation_at         TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS disabled_at              TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS disabled_via             TEXT
        CHECK (disabled_via IN ('web', 'api')),
    ADD COLUMN IF NOT EXISTS notify_on_rotation       BOOLEAN     NOT NULL DEFAULT FALSE,
    ADD COLUMN IF NOT EXISTS weekly_usage_email       BOOLEAN     NOT NULL DEFAULT FALSE,
    ADD COLUMN IF NOT EXISTS rate_limit_alert         BOOLEAN     NOT NULL DEFAULT FALSE,
    ADD COLUMN IF NOT EXISTS rate_limit_alerted_at    TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS rotation_due_notified_at TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS weekly_usage_sent_at     TIMESTAMPTZ;

UPDATE api_keys SET rotated_at = created_at WHERE rotated_at IS NULL;
ALTER TABLE api_keys ALTER COLUMN rotated_at SET DEFAULT NOW();
ALTER TABLE api_keys ALTER COLUMN rotated_at SET NOT NULL;

-- Unexpired legacy expiries become the first rotation date. Clearing
-- expires_at makes this a no-op on every later run.
UPDATE api_keys
SET next_rotation_at       = expires_at,
    rotation_interval_days = LEAST(365, GREATEST(1,
        CEIL(EXTRACT(EPOCH FROM (expires_at - created_at)) / 86400)::int)),
    expires_at             = NULL
WHERE expires_at IS NOT NULL AND expires_at > NOW() AND revoked_at IS NULL;

CREATE INDEX IF NOT EXISTS api_keys_next_rotation_idx
    ON api_keys (next_rotation_at) WHERE next_rotation_at IS NOT NULL AND revoked_at IS NULL;

-- ── 2. Retired secrets ────────────────────────────────────────────────────────
CREATE TABLE IF NOT EXISTS api_key_retired_secrets (
    id          UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
    api_key_id  UUID        NOT NULL REFERENCES api_keys (id) ON DELETE CASCADE,
    key_prefix  TEXT        NOT NULL UNIQUE,
    key_hash    TEXT        NOT NULL,
    retired_at  TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    expires_at  TIMESTAMPTZ NOT NULL
);
CREATE INDEX IF NOT EXISTS api_key_retired_secrets_key_idx ON api_key_retired_secrets (api_key_id);

ALTER TABLE api_key_retired_secrets ENABLE ROW LEVEL SECURITY;
ALTER TABLE api_key_retired_secrets FORCE  ROW LEVEL SECURITY;
DROP POLICY IF EXISTS api_key_retired_secrets_owned_by_current_user ON api_key_retired_secrets;
CREATE POLICY api_key_retired_secrets_owned_by_current_user ON api_key_retired_secrets
    USING      (EXISTS (SELECT 1 FROM api_keys k
                         WHERE k.id = api_key_retired_secrets.api_key_id
                           AND k.username = NULLIF(current_setting('app.current_user_id', true), '')))
    WITH CHECK (EXISTS (SELECT 1 FROM api_keys k
                         WHERE k.id = api_key_retired_secrets.api_key_id
                           AND k.username = NULLIF(current_setting('app.current_user_id', true), '')));

-- ── 3. Usage ──────────────────────────────────────────────────────────────────
-- One row per key per minute that saw traffic. Written in batches by
-- services.APIKeyService's usage recorder (bypasses RLS like the verify path);
-- read by the owner's metrics graph inside a ForUser tx. Rows older than 14
-- days are pruned by the same background loop that sends the weekly email.
CREATE TABLE IF NOT EXISTS api_key_usage (
    api_key_id   UUID        NOT NULL REFERENCES api_keys (id) ON DELETE CASCADE,
    bucket_start TIMESTAMPTZ NOT NULL,
    reads        INTEGER     NOT NULL DEFAULT 0,
    writes       INTEGER     NOT NULL DEFAULT 0,
    deletes      INTEGER     NOT NULL DEFAULT 0,
    throttled    INTEGER     NOT NULL DEFAULT 0,
    PRIMARY KEY (api_key_id, bucket_start)
);
CREATE INDEX IF NOT EXISTS api_key_usage_bucket_idx ON api_key_usage (bucket_start);

ALTER TABLE api_key_usage ENABLE ROW LEVEL SECURITY;
ALTER TABLE api_key_usage FORCE  ROW LEVEL SECURITY;
DROP POLICY IF EXISTS api_key_usage_owned_by_current_user ON api_key_usage;
CREATE POLICY api_key_usage_owned_by_current_user ON api_key_usage
    USING      (EXISTS (SELECT 1 FROM api_keys k
                         WHERE k.id = api_key_usage.api_key_id
                           AND k.username = NULLIF(current_setting('app.current_user_id', true), '')))
    WITH CHECK (EXISTS (SELECT 1 FROM api_keys k
                         WHERE k.id = api_key_usage.api_key_id
                           AND k.username = NULLIF(current_setting('app.current_user_id', true), '')));

-- ── 4. Scope storage pinning ──────────────────────────────────────────────────
-- Optional drive (storage node + speed tier) a scope's new folders/uploads land
-- on. NULL keeps today's behaviour: the folder's own drive, else the primary.
ALTER TABLE api_key_scopes
    ADD COLUMN IF NOT EXISTS drive_id UUID REFERENCES drives (id) ON DELETE SET NULL;

-- ── 5. Grace window preference ────────────────────────────────────────────────
ALTER TABLE user_preferences
    ADD COLUMN IF NOT EXISTS api_key_grace_days INTEGER NOT NULL DEFAULT 14
        CHECK (api_key_grace_days BETWEEN 0 AND 30);
