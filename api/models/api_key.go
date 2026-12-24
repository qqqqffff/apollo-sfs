package models

import (
	"time"

	"github.com/google/uuid"
)

// APIKey mirrors the api_keys table. Used by the SFS S3-like API for
// programmatic access by premium users. The raw secret is shown only once
// at issuance (and again once per rotation); KeyHash stores the argon2id
// digest of the current secret half. Superseded secrets live in
// api_key_retired_secrets until their grace window ends.
type APIKey struct {
	ID        uuid.UUID `json:"id"           db:"id"`
	Username  string    `json:"username"     db:"username"`
	Name      string    `json:"name"         db:"name"`
	KeyPrefix string    `json:"key_prefix"   db:"key_prefix"`
	KeyHash   string    `json:"-"            db:"key_hash"`
	// RateLimitPerMin caps requests/minute this key may make against the SFS
	// API (1-1000, enforced by routes/middleware/apikey.go).
	RateLimitPerMin int        `json:"rate_limit_per_min" db:"rate_limit_per_min"`
	CreatedAt       time.Time  `json:"created_at"   db:"created_at"`
	LastUsedAt      *time.Time `json:"last_used_at" db:"last_used_at"`
	// ExpiresAt is a legacy hard stop from before rotation existed; new code
	// never sets it (migration 066 turned unexpired expiries into rotation dates).
	ExpiresAt *time.Time `json:"expires_at"   db:"expires_at"`
	RevokedAt *time.Time `json:"revoked_at"   db:"revoked_at"`

	// RotationIntervalDays is the "rotates in N days" setting (0 = never).
	RotationIntervalDays int `json:"rotation_interval_days" db:"rotation_interval_days"`
	// RotatedAt is when the current secret was minted (created_at for a key
	// that was never rotated).
	RotatedAt time.Time `json:"rotated_at" db:"rotated_at"`
	// NextRotationAt is when the current secret is due for rotation. Past it,
	// the secret works for the owner's grace window, then stops. Nil = never.
	NextRotationAt *time.Time `json:"next_rotation_at" db:"next_rotation_at"`
	// DisabledAt/DisabledVia: a paused key. DisabledVia is "web" or "api"; a key
	// paused from the website can only be resumed from the website.
	DisabledAt  *time.Time `json:"disabled_at"  db:"disabled_at"`
	DisabledVia *string    `json:"disabled_via" db:"disabled_via"`

	// Owner opt-ins.
	NotifyOnRotation bool `json:"notify_on_rotation" db:"notify_on_rotation"`
	WeeklyUsageEmail bool `json:"weekly_usage_email" db:"weekly_usage_email"`
	RateLimitAlert   bool `json:"rate_limit_alert"   db:"rate_limit_alert"`

	// Scopes is populated by ListAPIKeys / GetAPIKey when requested.
	Scopes []APIKeyScope `json:"scopes,omitempty"`
}

// APIKeyScope is a single (operation, path_prefix) tuple granting permission
// for one CRUD-style operation against a path prefix in the user's namespace.
// Operation is one of "read", "write", "delete", "list". DriveID optionally
// pins the storage node + speed tier that new folders and root-level uploads
// made through this scope land on (nil = the folder's own drive, else the
// owner's primary drive).
type APIKeyScope struct {
	ID         uuid.UUID  `json:"id,omitempty" db:"id"`
	APIKeyID   uuid.UUID  `json:"-"             db:"api_key_id"`
	Operation  string     `json:"operation"     db:"operation"`
	PathPrefix string     `json:"path_prefix"   db:"path_prefix"`
	DriveID    *uuid.UUID `json:"drive_id"      db:"drive_id"`
}

// APIKeyUsagePoint is one bucket of the per-key invocation graph.
type APIKeyUsagePoint struct {
	BucketStart time.Time `json:"t"`
	Reads       int       `json:"reads"`
	Writes      int       `json:"writes"`
	Deletes     int       `json:"deletes"`
	Throttled   int       `json:"throttled"`
}
