package db

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	"github.com/google/uuid"
)

// TestIntegrationRLSEnforcedForAPIRole pins down migration 067: the API's
// login role is not a superuser and can't do superuser things, its bare pool
// still sees every row (workers, admin, aggregates), and a ForUser
// transaction really is confined to its user's rows.
func TestIntegrationRLSEnforcedForAPIRole(t *testing.T) {
	q, api, super := integrationAPIDB(t)
	ctx := context.Background()
	// One connection, so the "role reverts after the transaction" checks
	// below run on the very connection ForUser switched.
	api.SetMaxOpenConns(1)

	alice, bob := uuid.New(), uuid.New()
	insertUser(t, super, "alice", "alice@example.com", 1<<30, 1)
	insertUser(t, super, "bob", "bob@example.com", 1<<30, 2)
	drive := insertDrive(t, super)
	var aliceFolder, aliceFile, bobFile uuid.UUID
	if err := super.QueryRow(`INSERT INTO folders (user_id, drive_id, name) VALUES ($1, $2, 'docs') RETURNING id`, alice, drive).Scan(&aliceFolder); err != nil {
		t.Fatal(err)
	}
	newFile := func(user uuid.UUID, folder *uuid.UUID, name string) uuid.UUID {
		var id uuid.UUID
		if err := super.QueryRow(`INSERT INTO files (user_id, folder_id, drive_id, name, minio_object_key, nonce)
			VALUES ($1, $2, $3, $4, gen_random_uuid()::text, '\x00') RETURNING id`, user, folder, drive, name).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	aliceFile = newFile(alice, &aliceFolder, "a.txt")
	bobFile = newFile(bob, nil, "b.txt")

	// ── The login role ───────────────────────────────────────────────────
	r, err := q.CurrentRole(ctx)
	if err != nil || r.User != DefaultAPILoginRole || r.Superuser || !r.BypassRLS {
		t.Fatalf("login role = %+v, %v; want apollo_api, non-superuser, bypassrls", r, err)
	}
	for _, stmt := range []string{
		`CREATE TABLE it_should_fail (x int)`,
		`DROP TABLE files`,
		`ALTER TABLE files DISABLE ROW LEVEL SECURITY`,
		`ALTER ROLE apollo_api SUPERUSER`,
		`COPY (SELECT 1) TO PROGRAM 'true'`,
		`SELECT pg_read_file('postgresql.conf')`,
		`SET ROLE postgres`,
		`TRUNCATE files`,
	} {
		if _, err := api.ExecContext(ctx, stmt); err == nil {
			t.Errorf("apollo_api could run %q", stmt)
		}
	}

	// ── Bare pool: bypasses RLS, sees everyone (workers/admin/aggregates) ──
	if n := count(t, api, `SELECT COUNT(*) FROM files`); n != 2 {
		t.Errorf("bare pool sees %d files, want 2", n)
	}

	// ── ForUser: confined to alice ───────────────────────────────────────
	uq, tx, err := q.ForUser(ctx, alice)
	if err != nil {
		t.Fatal(err)
	}
	var role string
	_ = tx.QueryRow(`SELECT current_user`).Scan(&role)
	if role != DefaultRLSRole {
		t.Errorf("ForUser runs as %q, want %q", role, DefaultRLSRole)
	}
	var n int
	_ = tx.QueryRow(`SELECT COUNT(*) FROM files`).Scan(&n)
	if n != 1 {
		t.Errorf("alice's transaction sees %d files, want 1", n)
	}
	if _, err := uq.GetFileByID(ctx, aliceFile); err != nil {
		t.Errorf("alice can't read her own file: %v", err)
	}
	if _, err := uq.GetFileByID(ctx, bobFile); !errors.Is(err, sql.ErrNoRows) {
		t.Errorf("alice read bob's file: %v", err)
	}
	res, err := tx.Exec(`UPDATE files SET name = 'pwned' WHERE id = $1`, bobFile)
	if err != nil {
		t.Fatal(err)
	}
	if k, _ := res.RowsAffected(); k != 0 {
		t.Errorf("alice updated %d of bob's rows", k)
	}
	_ = tx.Rollback()

	// Writing a row for someone else fails the WITH CHECK clause.
	_, tx, _ = q.ForUser(ctx, alice)
	if _, err := tx.Exec(`INSERT INTO files (user_id, name, minio_object_key, nonce) VALUES ($1, 'x', 'k-x', '\x00')`, bob); err == nil {
		t.Error("alice inserted a file owned by bob")
	}
	_ = tx.Rollback()

	// A committed ForUser transaction can write its own rows (grants are
	// complete), and the connection returns to the login role afterwards.
	uq, tx, _ = q.ForUser(ctx, alice)
	if _, err := uq.UpdateFileName(ctx, aliceFile, "renamed.txt"); err != nil {
		t.Fatalf("alice renaming her own file: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	_ = api.QueryRow(`SELECT current_user`).Scan(&role)
	if role != DefaultAPILoginRole {
		t.Errorf("after commit the pooled connection runs as %q, want %q", role, DefaultAPILoginRole)
	}
	if n := count(t, api, `SELECT COUNT(*) FROM files`); n != 2 {
		t.Errorf("bare pool after a ForUser commit sees %d files, want 2", n)
	}

	// Without a user, a ForUser transaction sees nothing.
	_, tx, _ = q.ForUser(ctx, uuid.Nil)
	_ = tx.QueryRow(`SELECT COUNT(*) FROM files`).Scan(&n)
	_ = tx.Rollback()
	if n != 0 {
		t.Errorf("unscoped RLS transaction sees %d files", n)
	}

	// ── Startup checks ───────────────────────────────────────────────────
	if err := New(api).EnableRLSRole(ctx, DefaultAPILoginRole); err == nil {
		t.Error("EnableRLSRole accepted a BYPASSRLS role")
	}
	if err := New(api).EnableRLSRole(ctx, "no_such_role"); err == nil {
		t.Error("EnableRLSRole accepted a missing role")
	}
	if err := New(super).SetupRoles(ctx, "integration", "", true); err == nil {
		t.Error("strict SetupRoles accepted a superuser login")
	}
}

// A renamed account's username is not its Keycloak id; API-key requests only
// know the username, so ResolveUserID must come from the recorded keycloak_id.
func TestIntegrationResolveUserIDForRenamedUser(t *testing.T) {
	q, _, super := integrationAPIDB(t)
	ctx := context.Background()
	sub := uuid.New()
	insertUser(t, super, "zoe", "zoe@example.com", 1<<30, 1)
	insertUser(t, super, sub.String(), "plain@example.com", 1<<30, 2)

	// Renamed account that hasn't signed in since migration 068.
	if _, err := q.ResolveUserID(ctx, "zoe"); !errors.Is(err, ErrUserIDUnknown) {
		t.Fatalf("unknown id: %v, want ErrUserIDUnknown", err)
	}
	// An account whose name is its id needs no login.
	if id, err := q.ResolveUserID(ctx, sub.String()); err != nil || id != sub {
		t.Fatalf("uuid username: %v, %v", id, err)
	}
	if _, err := q.ResolveUserID(ctx, "nobody"); !errors.Is(err, sql.ErrNoRows) {
		t.Errorf("missing user: %v", err)
	}
	// The next authenticated request records the id; after that it is stable.
	zoe := uuid.New()
	if err := q.UpdateLastSeenAt(ctx, "zoe", zoe, false, false); err != nil {
		t.Fatal(err)
	}
	if id, err := q.ResolveUserID(ctx, "zoe"); err != nil || id != zoe {
		t.Fatalf("after login: %v, %v", id, err)
	}
	// A request without a usable sub never erases it.
	if err := q.UpdateLastSeenAt(ctx, "zoe", uuid.Nil, false, false); err != nil {
		t.Fatal(err)
	}
	if id, _ := q.ResolveUserID(ctx, "zoe"); id != zoe {
		t.Errorf("nil sub overwrote the id: %v", id)
	}
	// The recorded id drives RLS: zoe's files are visible to her, via ForUser.
	var drive = insertDrive(t, super)
	mustExec(t, super, `INSERT INTO files (user_id, drive_id, name, minio_object_key, nonce) VALUES ($1, $2, 'z.txt', 'k-z', '\x00')`, zoe, drive)
	id, _ := q.ResolveUserID(ctx, "zoe")
	uq, tx, _ := q.ForUser(ctx, id)
	defer func() { _ = tx.Rollback() }()
	var n int
	_ = tx.QueryRow(`SELECT COUNT(*) FROM files`).Scan(&n)
	_ = uq
	if n != 1 {
		t.Errorf("zoe's ForUser sees %d files, want 1", n)
	}
}
