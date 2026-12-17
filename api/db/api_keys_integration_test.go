package db

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"apollo-sfs.com/api/models"
)

// Exercises the rotation / pause / usage / notification SQL from migration
// 066 against a real Postgres (see integrationDB for how to run it).
func TestIntegrationAPIKeyLifecycle(t *testing.T) {
	// Connected as the API is in production: apollo_api, RLS enforced inside
	// ForOwner. The owner has a human username (a renamed account), distinct
	// from their Keycloak sub — the case the pre-067 policies got wrong.
	q, _, pool := integrationAPIDB(t)
	ctx := context.Background()
	owner := uuid.New()
	const ownerName = "zoe"
	insertUser(t, pool, ownerName, "owner@example.com", 1<<30, 1)
	drive := insertDrive(t, pool)

	rq, tx, err := q.ForOwner(ctx, owner, ownerName)
	if err != nil {
		t.Fatal(err)
	}
	next := time.Now().Add(-2 * 24 * time.Hour) // already due
	key, err := rq.CreateAPIKey(ctx, CreateAPIKeyInput{
		Username: ownerName, Name: "k", KeyPrefix: "P1", KeyHash: "H1",
		Scopes: []models.APIKeyScope{
			{Operation: "read", PathPrefix: "photos"},
			{Operation: "write", PathPrefix: "photos", DriveID: &drive},
		},
		RateLimitPerMin: 300, RotationIntervalDays: 30, NextRotationAt: &next,
		NotifyOnRotation: true, WeeklyUsageEmail: true, RateLimitAlert: true,
	})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if !key.RotatedAt.After(time.Now().Add(-time.Minute)) || key.RotationIntervalDays != 30 {
		t.Errorf("created key rotation fields: %+v", key)
	}

	// Current secret lookup carries the default grace window.
	m, err := q.LookupAPIKeySecret(ctx, "P1")
	if err != nil || m.Retired || m.Hash != "H1" || m.GraceDays != DefaultAPIKeyGraceDays {
		t.Fatalf("lookup current: %+v, %v", m, err)
	}
	if _, err := q.SetAPIKeyGraceDays(ctx, ownerName, 3); err != nil {
		t.Fatal(err)
	}
	if m, _ = q.LookupAPIKeySecret(ctx, "P1"); m.GraceDays != 3 {
		t.Errorf("grace preference not joined: %d", m.GraceDays)
	}

	// The rotation-due notice picks the key up once, then not again.
	due, err := q.ListAPIKeysRotationDueSoon(ctx, 7*24*time.Hour)
	if err != nil || len(due) != 1 || due[0].Email != "owner@example.com" || due[0].GraceDays != 3 {
		t.Fatalf("rotation due: %+v, %v", due, err)
	}
	if err := q.MarkAPIKeyRotationDueNotified(ctx, key.ID); err != nil {
		t.Fatal(err)
	}
	if due, _ = q.ListAPIKeysRotationDueSoon(ctx, 7*24*time.Hour); len(due) != 0 {
		t.Errorf("notified key listed again")
	}

	// Rotate inside the owner's RLS transaction, keeping the old secret 3 days.
	until := time.Now().Add(3 * 24 * time.Hour)
	rq, tx, _ = q.ForOwner(ctx, owner, ownerName)
	rotated, oldPrefix, err := rq.RotateAPIKeySecret(ctx, key.ID, "P2", "H2", &until)
	if err != nil {
		t.Fatalf("rotate: %v", err)
	}
	_ = tx.Commit()
	if oldPrefix != "P1" || rotated.KeyPrefix != "P2" || rotated.NextRotationAt == nil ||
		rotated.NextRotationAt.Sub(time.Now()) < 29*24*time.Hour {
		t.Errorf("rotated: old=%s key=%+v", oldPrefix, rotated)
	}
	if due, _ = q.ListAPIKeysRotationDueSoon(ctx, 31*24*time.Hour); len(due) != 1 {
		t.Errorf("rotation should re-arm the due notice (got %d)", len(due))
	}
	m, err = q.LookupAPIKeySecret(ctx, "P1")
	if err != nil || !m.Retired || m.Hash != "H1" || m.RetiredExpiresAt == nil || m.Key.KeyPrefix != "P2" {
		t.Fatalf("lookup retired: %+v, %v", m, err)
	}
	if _, err := q.LookupAPIKeySecret(ctx, "nope"); !errors.Is(err, sql.ErrNoRows) {
		t.Errorf("unknown prefix: %v", err)
	}
	// Rotating with no grace drops the outgoing secret at once.
	if _, _, err := q.RotateAPIKeySecret(ctx, key.ID, "P3", "H3", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := q.LookupAPIKeySecret(ctx, "P2"); !errors.Is(err, sql.ErrNoRows) {
		t.Errorf("P2 should be gone after a no-grace rotation: %v", err)
	}

	// Update: same interval keeps the date; a new one moves it; scopes keep drives.
	cur, err := q.GetAPIKeyByID(ctx, key.ID)
	if err != nil {
		t.Fatal(err)
	}
	pinned := 0
	for _, s := range cur.Scopes {
		if s.DriveID != nil && *s.DriveID == drive {
			pinned++
		}
	}
	if pinned != 1 {
		t.Errorf("scope drive not persisted: %+v", cur.Scopes)
	}
	mustExec(t, pool, `UPDATE api_keys SET weekly_usage_email = FALSE WHERE id = $1`, key.ID)
	upd, err := q.UpdateAPIKey(ctx, UpdateAPIKeyInput{
		ID: key.ID, Name: "k2", Scopes: cur.Scopes, RateLimitPerMin: 10,
		RotationIntervalDays: 0, NextRotationAt: nil, WeeklyUsageEmail: true, RateLimitAlert: true,
	})
	if err != nil || upd.Name != "k2" || upd.NextRotationAt != nil || upd.NotifyOnRotation {
		t.Fatalf("update: %+v, %v", upd, err)
	}
	if n := count(t, pool, `SELECT COUNT(*) FROM api_keys WHERE id = $1 AND weekly_usage_sent_at > NOW() - INTERVAL '1 minute'`, key.ID); n != 1 {
		t.Error("enabling the weekly email should start its week now")
	}

	// Pause / resume.
	k, err := q.SetAPIKeyDisabled(ctx, key.ID, true, "web")
	if err != nil || k.DisabledAt == nil || k.DisabledVia == nil || *k.DisabledVia != "web" {
		t.Fatalf("disable: %+v, %v", k, err)
	}
	if k, _ = q.SetAPIKeyDisabled(ctx, key.ID, true, "api"); *k.DisabledVia != "web" {
		t.Error("re-pausing must keep the original disabled_via")
	}
	if k, err = q.SetAPIKeyDisabled(ctx, key.ID, false, "web"); err != nil || k.DisabledAt != nil || k.DisabledVia != nil {
		t.Errorf("enable: %+v, %v", k, err)
	}

	// Usage: deltas accumulate per minute bucket; series zero-fills.
	minute := time.Now().Truncate(time.Minute)
	deltas := []APIKeyUsageDelta{
		{APIKeyID: key.ID, BucketStart: minute, Reads: 2, Writes: 1},
		{APIKeyID: uuid.New(), BucketStart: minute, Reads: 9}, // deleted key: dropped
	}
	if err := q.AddAPIKeyUsage(ctx, deltas); err != nil {
		t.Fatal(err)
	}
	if err := q.AddAPIKeyUsage(ctx, []APIKeyUsageDelta{{APIKeyID: key.ID, BucketStart: minute, Reads: 1, Deletes: 4, Throttled: 5}}); err != nil {
		t.Fatal(err)
	}
	rq, tx, _ = q.ForOwner(ctx, owner, ownerName)
	pts, err := rq.APIKeyUsageSeries(ctx, key.ID, minute.Add(-14*time.Minute), time.Minute, 15)
	_ = tx.Rollback()
	if err != nil || len(pts) != 15 {
		t.Fatalf("series: %d points, %v", len(pts), err)
	}
	last := pts[14]
	if last.Reads != 3 || last.Writes != 1 || last.Deletes != 4 || last.Throttled != 5 || pts[0].Reads != 0 {
		t.Errorf("series values: first=%+v last=%+v", pts[0], last)
	}
	tot, err := q.APIKeyUsageTotals(ctx, key.ID, time.Now().Add(-time.Hour))
	if err != nil || tot.Reads != 3 || tot.Deletes != 4 {
		t.Errorf("totals: %+v, %v", tot, err)
	}
	// Listing is filtered by owner in SQL too: the bare pool (apollo_api) has
	// BYPASSRLS, so only ForUser/ForOwner transactions are policy-checked.
	other := uuid.New()
	insertUser(t, pool, other.String(), "other@example.com", 1<<30, 2)
	// RLS: another owner's transaction sees none of zoe's key rows, and
	// ForUser (no username) sees no API keys at all.
	for _, scope := range []struct {
		id   uuid.UUID
		name string
	}{{other, other.String()}, {owner, ""}} {
		rq, tx, err := q.ForOwner(ctx, scope.id, scope.name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := rq.GetAPIKeyByID(ctx, key.ID); !errors.Is(err, sql.ErrNoRows) {
			t.Errorf("ForOwner(%q) read zoe's key: %v", scope.name, err)
		}
		if pts, _ := rq.APIKeyUsageSeries(ctx, key.ID, minute.Add(-time.Minute), time.Minute, 2); len(pts) == 2 && pts[1].Reads != 0 {
			t.Errorf("ForOwner(%q) read zoe's usage", scope.name)
		}
		_ = tx.Rollback()
	}
	// …and can't create a key on zoe's behalf (WITH CHECK).
	if rq, tx, err := q.ForOwner(ctx, other, other.String()); err == nil {
		if _, err := rq.CreateAPIKey(ctx, CreateAPIKeyInput{Username: ownerName, Name: "x", KeyPrefix: "PX", KeyHash: "HX", RateLimitPerMin: 60}); err == nil {
			t.Error("created a key for another user inside an RLS transaction")
		}
		_ = tx.Rollback()
	}
	if keys, err := q.ListAPIKeys(ctx, other.String()); err != nil || len(keys) != 0 {
		t.Errorf("another user's list: %d keys, %v", len(keys), err)
	}
	if keys, _ := q.ListAPIKeys(ctx, ownerName); len(keys) != 1 {
		t.Errorf("owner's list: %d keys", len(keys))
	}

	// Rate-limit alarm: claimed once per cooldown.
	if ok, err := q.ClaimAPIKeyRateLimitAlert(ctx, key.ID, time.Hour); err != nil || !ok {
		t.Fatalf("first claim: %v %v", ok, err)
	}
	if ok, _ := q.ClaimAPIKeyRateLimitAlert(ctx, key.ID, time.Hour); ok {
		t.Error("second claim inside cooldown should fail")
	}

	// Weekly usage: due once the last report is a week old.
	if due, _ := q.ListAPIKeysWeeklyUsageDue(ctx); len(due) != 0 {
		t.Error("weekly report listed before its week is up")
	}
	mustExec(t, pool, `UPDATE api_keys SET weekly_usage_sent_at = NOW() - INTERVAL '8 days' WHERE id = $1`, key.ID)
	if due, _ := q.ListAPIKeysWeeklyUsageDue(ctx); len(due) != 1 {
		t.Error("weekly report not listed after a week")
	}
	if err := q.MarkAPIKeysWeeklyUsageSent(ctx, []uuid.UUID{key.ID}); err != nil {
		t.Fatal(err)
	}
	if due, _ := q.ListAPIKeysWeeklyUsageDue(ctx); len(due) != 0 {
		t.Error("weekly report listed again after marking sent")
	}

	// Housekeeping and revoke clear retired secrets and old usage.
	mustExec(t, pool, `INSERT INTO api_key_retired_secrets (api_key_id, key_prefix, key_hash, expires_at) VALUES ($1, 'OLD', 'x', NOW() - INTERVAL '1 second')`, key.ID)
	if err := q.PruneAPIKeyHousekeeping(ctx, time.Now().Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if n := count(t, pool, `SELECT COUNT(*) FROM api_key_retired_secrets WHERE key_prefix = 'OLD'`); n != 0 {
		t.Error("expired retired secret not pruned")
	}
	if n := count(t, pool, `SELECT COUNT(*) FROM api_key_usage WHERE api_key_id = $1`, key.ID); n != 0 {
		t.Error("old usage not pruned")
	}
	if _, _, err := q.RotateAPIKeySecret(ctx, key.ID, "P4", "H4", &until); err != nil {
		t.Fatal(err)
	}
	rq, tx, _ = q.ForOwner(ctx, owner, ownerName)
	if err := rq.RevokeAPIKey(ctx, key.ID); err != nil {
		t.Fatal(err)
	}
	_ = tx.Commit()
	if n := count(t, pool, `SELECT COUNT(*) FROM api_key_retired_secrets WHERE api_key_id = $1`, key.ID); n != 0 {
		t.Error("revoke should drop retired secrets")
	}
	if _, _, err := q.RotateAPIKeySecret(ctx, key.ID, "P5", "H5", nil); !errors.Is(err, sql.ErrNoRows) {
		t.Errorf("rotating a revoked key: %v, want ErrNoRows", err)
	}
}
