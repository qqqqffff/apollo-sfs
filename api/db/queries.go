package db

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"time"

	"github.com/google/uuid"
)

const (
	DefaultPageLimit = 50
	MaxPageLimit     = 128
)

// PageInput is passed to every paginated list query.
// Cursor is the opaque token returned by the previous call; leave empty for the first page.
// Limit is capped at MaxPageLimit (128); zero falls back to DefaultPageLimit (50).
// Skip = true means "return an empty page without hitting the database" (used when
// the caller knows this list is exhausted and only the other list needs advancing).
type PageInput struct {
	Cursor string
	Limit  int
	Skip   bool
}

// PageResult is returned by every paginated list query.
// NextToken is empty when the current page is the last one.
type PageResult[T any] struct {
	Items     []T    `json:"items"`
	NextToken string `json:"next_token,omitempty"`
}

// cursorPayload is the decoded body of an opaque pagination cursor.
// Offset-based cursors set O; time-based cursors set B (Unix nanoseconds).
type cursorPayload struct {
	O int   `json:"o,omitempty"`
	B int64 `json:"b,omitempty"`
}

func decodeOffsetCursor(token string) (int, error) {
	if token == "" {
		return 0, nil
	}
	raw, err := base64.StdEncoding.DecodeString(token)
	if err != nil {
		return 0, fmt.Errorf("invalid cursor: %w", err)
	}
	var p cursorPayload
	if err := json.Unmarshal(raw, &p); err != nil {
		return 0, fmt.Errorf("invalid cursor: %w", err)
	}
	return p.O, nil
}

func encodeOffsetCursor(offset int) string {
	raw, _ := json.Marshal(cursorPayload{O: offset})
	return base64.StdEncoding.EncodeToString(raw)
}

func decodeTimeCursor(token string) (time.Time, error) {
	if token == "" {
		return time.Time{}, nil
	}
	raw, err := base64.StdEncoding.DecodeString(token)
	if err != nil {
		return time.Time{}, fmt.Errorf("invalid cursor: %w", err)
	}
	var p cursorPayload
	if err := json.Unmarshal(raw, &p); err != nil {
		return time.Time{}, fmt.Errorf("invalid cursor: %w", err)
	}
	if p.B == 0 {
		return time.Time{}, nil
	}
	return time.Unix(0, p.B).UTC(), nil
}

func encodeTimeCursor(t time.Time) string {
	raw, _ := json.Marshal(cursorPayload{B: t.UnixNano()})
	return base64.StdEncoding.EncodeToString(raw)
}

// clampLimit normalises a requested limit to the range [1, MaxPageLimit].
func clampLimit(limit int) int {
	if limit <= 0 {
		return DefaultPageLimit
	}
	if limit > MaxPageLimit {
		return MaxPageLimit
	}
	return limit
}

// offsetNextToken returns the next-page cursor when more rows may exist,
// or "" when the result set is shorter than limit (last page).
func offsetNextToken(resultsLen, limit, currentOffset int) string {
	if resultsLen < limit {
		return ""
	}
	return encodeOffsetCursor(currentOffset + limit)
}

// DBTX is satisfied by both *sql.DB and *sql.Tx, allowing Queries to be
// backed by either a connection pool or an open transaction.
type DBTX interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

// Queries wraps a DBTX and exposes all application query methods.
// Create one at startup via New and inject it into services that need it.
// To execute queries under RLS call ForUser, which opens a transaction with
// app.current_user_id set for the duration of that transaction.
//
// Two database roles are in play (db/migrations/067_api_db_roles.sql):
//   - the API's login role (apollo_api) is not a superuser but has BYPASSRLS,
//     so queries on the bare pool see every row. That is what workers, admin
//     pages and cross-user aggregates (drive usage, reconciliation, API key
//     verification) need.
//   - ForUser additionally switches the transaction to rlsRole
//     (apollo_api_rls: NOBYPASSRLS, not a table owner), so inside a ForUser
//     transaction the row-level security policies are actually enforced and a
//     query can only see or write the scoped user's rows.
//
// rlsRole is empty until EnableRLSRole succeeds (tests, or a database the
// migration hasn't reached yet); ForUser then only sets the GUCs, as before.
type Queries struct {
	db      DBTX
	pool    *sql.DB
	rlsRole string
}

func New(db *sql.DB) *Queries {
	return &Queries{db: db, pool: db}
}

// ConnectionRole describes who the pool is logged in as.
type ConnectionRole struct {
	User      string
	Superuser bool
	BypassRLS bool
}

// CurrentRole reports the pool's login role and its RLS-relevant attributes.
func (q *Queries) CurrentRole(ctx context.Context) (ConnectionRole, error) {
	var r ConnectionRole
	err := q.pool.QueryRowContext(ctx,
		`SELECT rolname, rolsuper, rolbypassrls FROM pg_roles WHERE rolname = current_user`,
	).Scan(&r.User, &r.Superuser, &r.BypassRLS)
	if err != nil {
		return r, fmt.Errorf("current role: %w", err)
	}
	return r, nil
}

// EnableRLSRole makes every later ForUser transaction run as role, so the
// row-level security policies apply to it. It refuses a role that would not
// enforce them (superuser, BYPASSRLS) and one the login role can't switch to,
// so a misconfiguration fails here at startup rather than per request.
func (q *Queries) EnableRLSRole(ctx context.Context, role string) error {
	var super, bypass, canSet bool
	err := q.pool.QueryRowContext(ctx, `
		SELECT r.rolsuper, r.rolbypassrls, pg_has_role(current_user, r.oid, 'SET')
		FROM pg_roles r WHERE r.rolname = $1`, role).Scan(&super, &bypass, &canSet)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("role %q does not exist (apply db/migrations/067_api_db_roles.sql)", role)
	}
	if err != nil {
		return fmt.Errorf("inspect role %q: %w", role, err)
	}
	if super || bypass {
		return fmt.Errorf("role %q bypasses row-level security (superuser=%v bypassrls=%v)", role, super, bypass)
	}
	if !canSet {
		return fmt.Errorf("the login role cannot SET ROLE %q (GRANT %s TO <login role>)", role, role)
	}
	q.rlsRole = role
	return nil
}

// RLSRole is the role ForUser transactions run as, or "" when not enforced.
func (q *Queries) RLSRole() string { return q.rlsRole }

// ForUser begins a transaction scoped to userID and returns a Queries backed
// by that transaction together with the underlying *sql.Tx. The caller must
// always defer tx.Rollback() (it is a no-op after a successful Commit) and
// call tx.Commit() for write operations.
//
//	q, tx, err := queries.ForUser(ctx, userID)
//	if err != nil { return err }
//	defer func() { _ = tx.Rollback() }()
//	// ... use q for queries ...
//	return tx.Commit() // omit for read-only operations
//
// Inside the transaction only userID's rows of the RLS tables (files,
// folders, recognition_*, …) are visible or writable. Tables keyed by
// username (api_keys and its children) need ForOwner instead.
func (q *Queries) ForUser(ctx context.Context, userID uuid.UUID) (*Queries, *sql.Tx, error) {
	return q.ForOwner(ctx, userID, "")
}

// ForOwner is ForUser that also scopes the username-keyed RLS tables
// (api_keys, api_key_scopes, api_key_retired_secrets, api_key_usage) to
// username. userID may be uuid.Nil when only those tables are touched.
func (q *Queries) ForOwner(ctx context.Context, userID uuid.UUID, username string) (*Queries, *sql.Tx, error) {
	tx, err := q.pool.BeginTx(ctx, nil)
	if err != nil {
		log.Printf("ForUser: begin tx failed: %v", err)
		return nil, nil, fmt.Errorf("ForUser: begin tx: %w", err)
	}
	id := ""
	if userID != uuid.Nil {
		id = userID.String()
	}
	// set_config(param, value, is_local=true) is transaction-scoped and works
	// correctly with lib/pq's parameterized query handling, unlike SET LOCAL x = $1
	// which lib/pq may send as a literal rather than a bound parameter. The
	// 'role' setting is SET LOCAL ROLE: it reverts at commit/rollback, so the
	// pooled connection goes back to the login role afterwards.
	stmt := `SELECT set_config('app.current_user_id', $1, true), set_config('app.current_username', $2, true)`
	args := []any{id, username}
	if q.rlsRole != "" {
		stmt += `, set_config('role', $3, true)`
		args = append(args, q.rlsRole)
	}
	if _, err := tx.ExecContext(ctx, stmt, args...); err != nil {
		log.Printf("ForUser: set_config failed for user %s: %v", userID, err)
		_ = tx.Rollback()
		return nil, nil, fmt.Errorf("ForUser: set user: %w", err)
	}
	return &Queries{db: tx, pool: q.pool, rlsRole: q.rlsRole}, tx, nil
}
