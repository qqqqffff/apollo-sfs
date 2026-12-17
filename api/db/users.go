package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/lib/pq"

	"apollo-sfs.com/api/models"
	"apollo-sfs.com/api/sanitize"
)

const userColumns = `
	username, email, encrypted_key, key_nonce, master_key_version,
	storage_used_bytes, storage_quota_bytes, last_seen_at, created_at, is_admin,
	is_premium, premium_granted_at, feedback_access_enabled,
	premium_expires_at, premium_purchase_blocked`

func scanUser(row *sql.Row) (*models.User, error) {
	var u models.User
	var lastSeenAt, premiumGrantedAt, premiumExpiresAt sql.NullTime
	err := row.Scan(
		&u.Username, &u.Email, &u.EncryptedKey, &u.KeyNonce, &u.MasterKeyVersion,
		&u.StorageUsedBytes, &u.StorageQuotaBytes, &lastSeenAt, &u.CreatedAt, &u.IsAdmin,
		&u.IsPremium, &premiumGrantedAt, &u.FeedbackAccessEnabled,
		&premiumExpiresAt, &u.PremiumPurchaseBlocked,
	)
	if err != nil {
		return nil, err
	}
	if lastSeenAt.Valid {
		u.LastSeenAt = &lastSeenAt.Time
	}
	if premiumGrantedAt.Valid {
		u.PremiumGrantedAt = &premiumGrantedAt.Time
	}
	if premiumExpiresAt.Valid {
		u.PremiumExpiresAt = &premiumExpiresAt.Time
	}
	return &u, nil
}

func scanUserRow(rows *sql.Rows) (*models.User, error) {
	var u models.User
	var lastSeenAt, premiumGrantedAt, premiumExpiresAt sql.NullTime
	err := rows.Scan(
		&u.Username, &u.Email, &u.EncryptedKey, &u.KeyNonce, &u.MasterKeyVersion,
		&u.StorageUsedBytes, &u.StorageQuotaBytes, &lastSeenAt, &u.CreatedAt, &u.IsAdmin,
		&u.IsPremium, &premiumGrantedAt, &u.FeedbackAccessEnabled,
		&premiumExpiresAt, &u.PremiumPurchaseBlocked,
	)
	if err != nil {
		return nil, err
	}
	if lastSeenAt.Valid {
		u.LastSeenAt = &lastSeenAt.Time
	}
	if premiumGrantedAt.Valid {
		u.PremiumGrantedAt = &premiumGrantedAt.Time
	}
	if premiumExpiresAt.Valid {
		u.PremiumExpiresAt = &premiumExpiresAt.Time
	}
	return &u, nil
}

// GetUserByUsername returns a user by their unique username.
// Returns sql.ErrNoRows if the user does not exist.
func (q *Queries) GetUserByUsername(ctx context.Context, username string) (*models.User, error) {
	row := q.db.QueryRowContext(ctx, `
		SELECT`+userColumns+`
		FROM users WHERE username = $1
	`, username)
	u, err := scanUser(row)
	if err != nil {
		return nil, fmt.Errorf("GetUserByUsername %q: %w", username, err)
	}
	return u, nil
}

// GetUserByEmail returns a user by their email address, ignoring case (Keycloak
// treats addresses that way too). An exact match wins if a not-yet-reconciled
// duplicate means there is more than one.
// Returns sql.ErrNoRows if no user has that email.
func (q *Queries) GetUserByEmail(ctx context.Context, email string) (*models.User, error) {
	row := q.db.QueryRowContext(ctx, `
		SELECT`+userColumns+`
		FROM users WHERE LOWER(email) = LOWER($1)
		ORDER BY (email = $1) DESC, last_seen_at DESC NULLS LAST
		LIMIT 1
	`, email)
	u, err := scanUser(row)
	if err != nil {
		return nil, fmt.Errorf("GetUserByEmail %q: %w", email, err)
	}
	return u, nil
}

// CreateUser inserts a new user row. The caller is responsible for generating
// the encrypted_key and key_nonce before calling this, and for passing the
// username in the canonical form (sanitize.Username) it will use afterwards —
// it is normalized here as well so no caller can store a spelling that the
// token's preferred_username will never match.
func (q *Queries) CreateUser(ctx context.Context, u *models.User) error {
	_, err := q.db.ExecContext(ctx, `
		INSERT INTO users (
			username, email, encrypted_key, key_nonce, master_key_version,
			storage_used_bytes, storage_quota_bytes, created_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7, NOW())
	`, sanitize.Username(u.Username), sanitize.Email(u.Email), u.EncryptedKey, u.KeyNonce, u.MasterKeyVersion,
		u.StorageUsedBytes, u.StorageQuotaBytes,
	)
	if err != nil {
		return fmt.Errorf("CreateUser %q: %w", u.Username, err)
	}
	return nil
}

// ListUsers returns a page of registered users ordered by creation time descending.
func (q *Queries) ListUsers(ctx context.Context, in PageInput) (*PageResult[models.User], error) {
	limit := clampLimit(in.Limit)
	offset, err := decodeOffsetCursor(in.Cursor)
	if err != nil {
		return nil, fmt.Errorf("ListUsers: %w", err)
	}

	// Include each user's active ban (if any) via a lateral join, plus whether
	// they have an active premium subscription of their own (see
	// models.User.PremiumSubscribed) so the frontend can tell an admin who
	// actually subscribed apart from one who only has premium implicitly.
	// Columns are fully qualified with u. to avoid ambiguity with user_bans.username.
	rows, err := q.db.QueryContext(ctx, `
		SELECT u.username, u.email, u.encrypted_key, u.key_nonce, u.master_key_version,
		       u.storage_used_bytes, u.storage_quota_bytes, u.last_seen_at, u.created_at, u.is_admin,
		       u.is_premium, u.premium_granted_at, u.feedback_access_enabled,
		       u.premium_expires_at, u.premium_purchase_blocked,
		       b.id, b.ban_type, b.violation_code, b.comments, b.banned_by,
		       b.banned_at, b.expires_at, b.pardoned_at, b.pardoned_by,
		       EXISTS (
		         SELECT 1 FROM premium_subscriptions ps
		         WHERE ps.username = u.username AND ps.status IN ('active', 'suspended')
		       ) AS premium_subscribed
		FROM   users u
		LEFT JOIN LATERAL (
		  SELECT * FROM user_bans
		  WHERE  username   = u.username
		    AND  pardoned_at IS NULL
		  ORDER  BY banned_at DESC
		  LIMIT  1
		) b ON TRUE
		ORDER BY u.created_at DESC
		LIMIT $1 OFFSET $2
	`, limit, offset)
	if err != nil {
		return nil, fmt.Errorf("ListUsers: %w", err)
	}
	defer rows.Close()

	var users []models.User
	for rows.Next() {
		u, err := scanUserWithBanRow(rows)
		if err != nil {
			return nil, fmt.Errorf("ListUsers scan: %w", err)
		}
		users = append(users, *u)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("ListUsers: %w", err)
	}
	return &PageResult[models.User]{
		Items:     users,
		NextToken: offsetNextToken(len(users), limit, offset),
	}, nil
}

// ListUsersFilter narrows and orders the admin Users table (search box, role
// filter, column sort). Kept separate from the plain cursor-paginated
// ListUsers above, which other callers (e.g. the alarm-subscription user
// picker) use to page through every user with no search/sort/filter needs.
type ListUsersFilter struct {
	Search   string   // matches username/email, case-insensitive substring
	Role     string   // "" (all) | "admin" | "premium" | "user" (neither)
	Sort     string   // "username" | "email" | "role" | "created_at" (default) | "last_seen_at"
	Dir      string   // "asc" | "desc" — default depends on Sort, see sortColumn
	ServerID string   // "" (all) | a servers.id — restricts to users with a drive_allocations row on that server
	Tiers    []string // subset of "nvme"/"hdd"; empty = all tiers — restricts to users with an allocation of that tier (on ServerID, if also set)
}

// sortColumn maps a whitelisted Sort key to its ORDER BY expression and the
// direction to default to when Dir isn't given. Whitelisting (rather than
// interpolating the query param directly) keeps the sort key out of the SQL
// string as anything but one of these fixed expressions.
func sortColumn(sort string) (expr, defaultDir string) {
	switch sort {
	case "username":
		return "u.username", "asc"
	case "email":
		return "u.email", "asc"
	case "role":
		return "(CASE WHEN u.is_admin THEN 2 WHEN u.is_premium THEN 1 ELSE 0 END)", "desc"
	case "last_seen_at":
		return "u.last_seen_at", "desc"
	default:
		return "u.created_at", "desc"
	}
}

// ListAdminUsers returns a searched, filtered, sorted, offset-paginated page
// of users for the admin Users table, plus the total matching row count.
func (q *Queries) ListAdminUsers(ctx context.Context, f ListUsersFilter, limit, offset int) ([]models.User, int, error) {
	limit = clampLimit(limit)
	if offset < 0 {
		offset = 0
	}

	args := []any{}
	where := "WHERE 1=1"
	add := func(cond string, v any) {
		args = append(args, v)
		where += fmt.Sprintf(" AND %s $%d", cond, len(args))
	}

	if f.Search != "" {
		args = append(args, "%"+f.Search+"%")
		n := len(args)
		where += fmt.Sprintf(" AND (u.username ILIKE $%d OR u.email ILIKE $%d)", n, n)
	}
	switch f.Role {
	case "admin":
		add("u.is_admin =", true)
	case "premium":
		add("u.is_premium =", true)
	case "user":
		add("u.is_admin =", false)
		add("u.is_premium =", false)
	}

	// Server/tier filter: restricts to users who have a user_drive_allocations
	// row on the given server and/or of the given tier(s). The two combine
	// (server dropdown + tier checkboxes both set) to mean "that tier on that
	// server"; either alone means "any allocation on that server" / "that tier
	// on any server". Existence-only — a 0-quota_bytes allocation still counts,
	// since the admin is filtering by "has an allocation", not "has capacity".
	if f.ServerID != "" || len(f.Tiers) > 0 {
		exists := "EXISTS (SELECT 1 FROM user_drive_allocations uda" +
			" JOIN drives d ON d.id = uda.drive_id" +
			" WHERE uda.user_id = u.username"
		if f.ServerID != "" {
			args = append(args, f.ServerID)
			exists += fmt.Sprintf(" AND d.server_id = $%d", len(args))
		}
		if len(f.Tiers) > 0 {
			args = append(args, pq.Array(f.Tiers))
			exists += fmt.Sprintf(" AND d.drive_type = ANY($%d)", len(args))
		}
		exists += ")"
		where += " AND " + exists
	}

	var total int
	countQuery := fmt.Sprintf(`SELECT COUNT(*) FROM users u %s`, where)
	if err := q.db.QueryRowContext(ctx, countQuery, args...).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("ListAdminUsers count: %w", err)
	}

	expr, defaultDir := sortColumn(f.Sort)
	dir := f.Dir
	if dir != "asc" && dir != "desc" {
		dir = defaultDir
	}

	args = append(args, limit, offset)
	query := fmt.Sprintf(`
		SELECT u.username, u.email, u.encrypted_key, u.key_nonce, u.master_key_version,
		       u.storage_used_bytes, u.storage_quota_bytes, u.last_seen_at, u.created_at, u.is_admin,
		       u.is_premium, u.premium_granted_at, u.feedback_access_enabled,
		       u.premium_expires_at, u.premium_purchase_blocked,
		       b.id, b.ban_type, b.violation_code, b.comments, b.banned_by,
		       b.banned_at, b.expires_at, b.pardoned_at, b.pardoned_by,
		       EXISTS (
		         SELECT 1 FROM premium_subscriptions ps
		         WHERE ps.username = u.username AND ps.status IN ('active', 'suspended')
		       ) AS premium_subscribed
		FROM   users u
		LEFT JOIN LATERAL (
		  SELECT * FROM user_bans
		  WHERE  username   = u.username
		    AND  pardoned_at IS NULL
		  ORDER  BY banned_at DESC
		  LIMIT  1
		) b ON TRUE
		%s
		ORDER BY %s %s
		LIMIT $%d OFFSET $%d
	`, where, expr, dir, len(args)-1, len(args))

	rows, err := q.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, 0, fmt.Errorf("ListAdminUsers: %w", err)
	}
	defer rows.Close()

	var out []models.User
	for rows.Next() {
		u, err := scanUserWithBanRow(rows)
		if err != nil {
			return nil, 0, fmt.Errorf("ListAdminUsers scan: %w", err)
		}
		out = append(out, *u)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, fmt.Errorf("ListAdminUsers: %w", err)
	}
	return out, total, nil
}

func scanUserWithBanRow(rows *sql.Rows) (*models.User, error) {
	var u models.User
	var lastSeenAt, premiumGrantedAt, premiumExpiresAt sql.NullTime
	// Ban columns — all nullable because of the LEFT JOIN.
	var (
		banID         sql.NullInt64
		banType       sql.NullString
		violationCode sql.NullString
		comments      sql.NullString
		bannedBy      sql.NullString
		bannedAt      sql.NullTime
		expiresAt     sql.NullTime
		pardonedAt    sql.NullTime
		pardonedBy    sql.NullString
	)
	err := rows.Scan(
		&u.Username, &u.Email, &u.EncryptedKey, &u.KeyNonce, &u.MasterKeyVersion,
		&u.StorageUsedBytes, &u.StorageQuotaBytes, &lastSeenAt, &u.CreatedAt, &u.IsAdmin,
		&u.IsPremium, &premiumGrantedAt, &u.FeedbackAccessEnabled,
		&premiumExpiresAt, &u.PremiumPurchaseBlocked,
		&banID, &banType, &violationCode, &comments, &bannedBy,
		&bannedAt, &expiresAt, &pardonedAt, &pardonedBy,
		&u.PremiumSubscribed,
	)
	if err != nil {
		return nil, err
	}
	if lastSeenAt.Valid {
		u.LastSeenAt = &lastSeenAt.Time
	}
	if premiumGrantedAt.Valid {
		u.PremiumGrantedAt = &premiumGrantedAt.Time
	}
	if premiumExpiresAt.Valid {
		u.PremiumExpiresAt = &premiumExpiresAt.Time
	}
	if banID.Valid {
		b := &models.UserBan{
			ID:            banID.Int64,
			Username:      u.Username,
			BanType:       banType.String,
			ViolationCode: violationCode.String,
			Comments:      comments.String,
			BannedBy:      bannedBy.String,
			BannedAt:      bannedAt.Time,
		}
		if expiresAt.Valid {
			b.ExpiresAt = &expiresAt.Time
		}
		if pardonedAt.Valid {
			b.PardonedAt = &pardonedAt.Time
		}
		if pardonedBy.Valid {
			b.PardonedBy = &pardonedBy.String
		}
		u.ActiveBan = b
	}
	return &u, nil
}

// UpdateLastSeenAt stamps the current time and syncs is_admin and is_premium
// from the JWT realm roles. Called by the auth middleware on every
// authenticated request. premium_granted_at is set the first time the flag
// flips true and never cleared here (the payment refund path clears it).
//
// When the sync leaves the user non-premium, any file-server mount links they
// own are destroyed in the same statement, so a cancelled membership loses
// DAV upload/download access on their next authenticated request.
func (q *Queries) UpdateLastSeenAt(ctx context.Context, username string, keycloakID uuid.UUID, isAdmin, isPremium bool) error {
	_, err := q.db.ExecContext(ctx, `
		WITH updated AS (
			UPDATE users
			SET last_seen_at       = NOW(),
			    is_admin           = $2,
			    is_premium         = $3,
			    keycloak_id        = COALESCE($4, keycloak_id),
			    premium_granted_at = CASE
			                            WHEN $3 AND premium_granted_at IS NULL THEN NOW()
			                            ELSE premium_granted_at
			                         END
			WHERE username = $1
			RETURNING username
		)
		DELETE FROM file_server_links fsl
		USING updated u
		WHERE fsl.username = u.username AND NOT $3
	`, username, isAdmin, isPremium, nilIfZeroUUID(keycloakID))
	if err != nil {
		return fmt.Errorf("UpdateLastSeenAt %q: %w", username, err)
	}
	return nil
}

// SetUserPremium toggles the is_premium flag. Used by payments/ApplyCapture
// and the refund/dispute handler. Sets premium_granted_at when granting,
// leaves the historical timestamp alone when revoking. Revoking also
// destroys the user's file-server mount links in the same statement.
func (q *Queries) SetUserPremium(ctx context.Context, username string, isPremium bool) error {
	_, err := q.db.ExecContext(ctx, `
		WITH updated AS (
			UPDATE users
			SET is_premium         = $2,
			    premium_granted_at = CASE
			                            WHEN $2 AND premium_granted_at IS NULL THEN NOW()
			                            ELSE premium_granted_at
			                         END
			WHERE username = $1
			RETURNING username
		)
		DELETE FROM file_server_links fsl
		USING updated u
		WHERE fsl.username = u.username AND NOT $2
	`, username, isPremium)
	if err != nil {
		return fmt.Errorf("SetUserPremium %q: %w", username, err)
	}
	return nil
}

// SetUserFeedbackAccess toggles whether a user may submit the profile-page
// feedback form. Disabled by default for every user; admins grant it
// per-user from the admin Feedback → Access tab.
func (q *Queries) SetUserFeedbackAccess(ctx context.Context, username string, enabled bool) error {
	_, err := q.db.ExecContext(ctx,
		`UPDATE users SET feedback_access_enabled = $2 WHERE username = $1`,
		username, enabled,
	)
	if err != nil {
		return fmt.Errorf("SetUserFeedbackAccess %q: %w", username, err)
	}
	return nil
}

// UpdateUsername renames a user in the app DB, carrying along the columns that
// hold a username without a foreign key (audit history, preferences, …). The
// caller must also rename the user in Keycloak so the preferred_username claim
// stays in sync.
func (q *Queries) UpdateUsername(ctx context.Context, oldUsername, newUsername string) error {
	tx, err := q.pool.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("UpdateUsername: begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := (&Queries{db: tx, pool: q.pool, rlsRole: q.rlsRole}).renameUser(ctx, oldUsername, newUsername); err != nil {
		return err
	}
	return tx.Commit()
}

// AddStorageUsed atomically adjusts storage_used_bytes by delta (negative to subtract).
// Used after a file upload (+size) or deletion (-size).
func (q *Queries) AddStorageUsed(ctx context.Context, username string, delta int64) error {
	_, err := q.db.ExecContext(ctx,
		`UPDATE users SET storage_used_bytes = storage_used_bytes + $2 WHERE username = $1`,
		username, delta,
	)
	if err != nil {
		return fmt.Errorf("AddStorageUsed %q: %w", username, err)
	}
	return nil
}

// ListUsersOnKeyVersion returns a page of users whose encryption key is still
// wrapped under the given master key version. Used during key rotation to
// identify users that have not yet been re-wrapped.
func (q *Queries) ListUsersOnKeyVersion(ctx context.Context, version string, p PageInput) (*PageResult[models.User], error) {
	limit := clampLimit(p.Limit)
	offset, err := decodeOffsetCursor(p.Cursor)
	if err != nil {
		return nil, fmt.Errorf("ListUsersOnKeyVersion: %w", err)
	}

	rows, err := q.db.QueryContext(ctx, `
		SELECT`+userColumns+`
		FROM users
		WHERE master_key_version = $1
		ORDER BY created_at ASC
		LIMIT $2 OFFSET $3
	`, version, limit, offset)
	if err != nil {
		return nil, fmt.Errorf("ListUsersOnKeyVersion: %w", err)
	}
	defer rows.Close()

	var users []models.User
	for rows.Next() {
		u, err := scanUserRow(rows)
		if err != nil {
			return nil, fmt.Errorf("ListUsersOnKeyVersion scan: %w", err)
		}
		users = append(users, *u)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("ListUsersOnKeyVersion: %w", err)
	}
	return &PageResult[models.User]{
		Items:     users,
		NextToken: offsetNextToken(len(users), limit, offset),
	}, nil
}

// UpdateUserEncryptionKey replaces a user's wrapped encryption key, nonce, and
// master key version in a single update. Called during key rotation re-wrap.
func (q *Queries) UpdateUserEncryptionKey(ctx context.Context, username string, encKey, nonce []byte, masterKeyVersion string) error {
	_, err := q.db.ExecContext(ctx, `
		UPDATE users
		SET encrypted_key = $2, key_nonce = $3, master_key_version = $4
		WHERE username = $1
	`, username, encKey, nonce, masterKeyVersion)
	if err != nil {
		return fmt.Errorf("UpdateUserEncryptionKey %q: %w", username, err)
	}
	return nil
}

// CountUsersByKeyVersion returns the number of users still on the given master
// key version. Used to verify that re-wrapping is complete before purging the
// old key.
func (q *Queries) CountUsersByKeyVersion(ctx context.Context, version string) (int, error) {
	var n int
	err := q.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM users WHERE master_key_version = $1`,
		version,
	).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("CountUsersByKeyVersion: %w", err)
	}
	return n, nil
}

// UserStats holds aggregated values sampled once per metrics snapshot.
type UserStats struct {
	TotalUsers        int
	ActiveUsersLast5m int
	StorageUsedBytes  int64
	StorageQuotaBytes int64
}

// GetUserStats returns aggregate storage totals and user counts in a single
// query. Called every 5 seconds by the metrics sampler; uses COALESCE so it
// returns zeros on an empty users table.
func (q *Queries) GetUserStats(ctx context.Context) (*UserStats, error) {
	var s UserStats
	err := q.db.QueryRowContext(ctx, `
		SELECT
			COUNT(*)                                                          AS total_users,
			COUNT(*) FILTER (WHERE last_seen_at > NOW() - INTERVAL '5 minutes') AS active_users,
			COALESCE(SUM(storage_used_bytes),  0)                            AS storage_used,
			COALESCE(SUM(storage_quota_bytes), 0)                            AS storage_quota
		FROM users
	`).Scan(&s.TotalUsers, &s.ActiveUsersLast5m, &s.StorageUsedBytes, &s.StorageQuotaBytes)
	if err != nil {
		return nil, fmt.Errorf("GetUserStats: %w", err)
	}
	return &s, nil
}

// UpdateUserQuota sets a new storage_quota_bytes for the given user.
// Admin-only operation.
func (q *Queries) UpdateUserQuota(ctx context.Context, username string, quotaBytes int64) error {
	_, err := q.db.ExecContext(ctx,
		`UPDATE users SET storage_quota_bytes = $2 WHERE username = $1`,
		username, quotaBytes,
	)
	if err != nil {
		return fmt.Errorf("UpdateUserQuota %q: %w", username, err)
	}
	return nil
}

// ResetUserStorage sets storage_used_bytes = 0 and storage_quota_bytes = 0.
// Used after all user files are deleted on a permanent ban.
func (q *Queries) ResetUserStorage(ctx context.Context, username string) error {
	_, err := q.db.ExecContext(ctx,
		`UPDATE users SET storage_used_bytes = 0, storage_quota_bytes = 0 WHERE username = $1`,
		username,
	)
	if err != nil {
		return fmt.Errorf("ResetUserStorage %q: %w", username, err)
	}
	return nil
}

// ── Admin role editor + account deletion ──────────────────────────────────────

// SetUserAdmin toggles the is_admin flag. Used by the admin Users page's role
// editor (routes/admin.UpdateUserRole). Like SetUserPremium, this is an
// immediate-read convenience only — the auth middleware resyncs is_admin from
// the JWT's realm roles on every request, so the corresponding Keycloak realm
// role change (AuthService.SetAdminRealmRole) is what actually sticks.
func (q *Queries) SetUserAdmin(ctx context.Context, username string, isAdmin bool) error {
	_, err := q.db.ExecContext(ctx,
		`UPDATE users SET is_admin = $2 WHERE username = $1`,
		username, isAdmin,
	)
	if err != nil {
		return fmt.Errorf("SetUserAdmin %q: %w", username, err)
	}
	return nil
}

// SetPremiumExpiry sets or clears (nil) a user's admin-granted Premium trial
// expiry. This column is independent of real PayPal billing — it only
// governs the background sweep (PaymentService.ExpireAdminGrantedPremium)
// that later revokes an admin-granted trial once it lapses.
func (q *Queries) SetPremiumExpiry(ctx context.Context, username string, expiresAt *time.Time) error {
	_, err := q.db.ExecContext(ctx,
		`UPDATE users SET premium_expires_at = $2 WHERE username = $1`,
		username, expiresAt,
	)
	if err != nil {
		return fmt.Errorf("SetPremiumExpiry %q: %w", username, err)
	}
	return nil
}

// SetPremiumPurchaseBlocked toggles whether a user may start a new Premium
// subscription (checked by payments.Handler.CreateSubscription). Set by the
// admin Users page's role editor when demoting an active Premium user to a
// regular user.
func (q *Queries) SetPremiumPurchaseBlocked(ctx context.Context, username string, blocked bool) error {
	_, err := q.db.ExecContext(ctx,
		`UPDATE users SET premium_purchase_blocked = $2 WHERE username = $1`,
		username, blocked,
	)
	if err != nil {
		return fmt.Errorf("SetPremiumPurchaseBlocked %q: %w", username, err)
	}
	return nil
}

// ListExpiredPremiumGrants returns usernames whose admin-granted Premium
// trial has lapsed as of now. Excludes anyone with an active/suspended real
// PayPal subscription of their own — that field only governs admin-granted
// trials and must never auto-revoke a paying subscriber's access.
func (q *Queries) ListExpiredPremiumGrants(ctx context.Context, now time.Time) ([]string, error) {
	rows, err := q.db.QueryContext(ctx, `
		SELECT username FROM users u
		WHERE is_premium AND NOT is_admin
		  AND premium_expires_at IS NOT NULL
		  AND premium_expires_at <= $1
		  AND NOT EXISTS (
		    SELECT 1 FROM premium_subscriptions ps
		    WHERE ps.username = u.username AND ps.status IN ('active', 'suspended')
		  )
	`, now)
	if err != nil {
		return nil, fmt.Errorf("ListExpiredPremiumGrants: %w", err)
	}
	defer rows.Close()

	var usernames []string
	for rows.Next() {
		var username string
		if err := rows.Scan(&username); err != nil {
			return nil, fmt.Errorf("ListExpiredPremiumGrants scan: %w", err)
		}
		usernames = append(usernames, username)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("ListExpiredPremiumGrants: %w", err)
	}
	return usernames, nil
}

// DeleteUserRecord permanently deletes a user's row. Every other per-user
// table cascades off users.username (ON DELETE CASCADE) except folders,
// favorites, and user_preferences, which reference the user by a plain
// column with no formal FK — the caller (routes/admin.DeleteUser) is
// responsible for cleaning those up (DeleteAllUserFolders below; favorites
// then cascade off folders/files, which cascade off each other).
func (q *Queries) DeleteUserRecord(ctx context.Context, username string) error {
	res, err := q.db.ExecContext(ctx, `DELETE FROM users WHERE username = $1`, username)
	if err != nil {
		return fmt.Errorf("DeleteUserRecord %q: %w", username, err)
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return fmt.Errorf("DeleteUserRecord: user %q not found", username)
	}
	return nil
}

// DeleteAllUserFolders bulk-deletes every folder the user owns. Files under
// them must already be gone (FileService.AdminDeleteAllFiles) — folders.id
// ON DELETE CASCADE handles nested subfolders and any remaining
// files/favorites rows in one statement regardless of nesting depth.
func (q *Queries) DeleteAllUserFolders(ctx context.Context, username string) error {
	_, err := q.db.ExecContext(ctx, `DELETE FROM folders WHERE user_id = $1`, username)
	if err != nil {
		return fmt.Errorf("DeleteAllUserFolders %q: %w", username, err)
	}
	return nil
}

// nilIfZeroUUID maps uuid.Nil to SQL NULL.
func nilIfZeroUUID(id uuid.UUID) any {
	if id == uuid.Nil {
		return nil
	}
	return id
}

// ErrUserIDUnknown means the account's Keycloak id isn't recorded yet and its
// username isn't one: a renamed user who hasn't signed in since migration 068.
var ErrUserIDUnknown = errors.New("user's Keycloak id is not recorded yet")

// ResolveUserID returns the Keycloak subject UUID that owns username's files
// and folders — what ForUser and every user_id column expect. It prefers the
// recorded keycloak_id; failing that, a username that is itself a UUID (never
// renamed) is its own id. Requests authenticated only by an API key have just
// the username, so they must come through here, never uuid.Parse(username).
func (q *Queries) ResolveUserID(ctx context.Context, username string) (uuid.UUID, error) {
	var id uuid.NullUUID
	err := q.db.QueryRowContext(ctx, `SELECT keycloak_id FROM users WHERE username = $1`, username).Scan(&id)
	if err != nil {
		return uuid.Nil, fmt.Errorf("ResolveUserID %q: %w", username, err)
	}
	if id.Valid {
		return id.UUID, nil
	}
	if parsed, perr := uuid.Parse(username); perr == nil {
		return parsed, nil
	}
	return uuid.Nil, ErrUserIDUnknown
}
