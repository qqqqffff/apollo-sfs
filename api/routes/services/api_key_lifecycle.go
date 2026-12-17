package services

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"net/url"
	"sort"
	"time"

	"github.com/google/uuid"

	"apollo-sfs.com/api/db"
	"apollo-sfs.com/api/models"
)

// ── Owner notifications ───────────────────────────────────────────────────────

// APIKeyNotifier sends the owner-facing API key emails. *EmailService
// implements it; nil disables every email (keys still work).
type APIKeyNotifier interface {
	SendAPIKeyRotated(ctx context.Context, to string, d APIKeyRotatedEmail) error
	SendAPIKeyRotationDue(ctx context.Context, to string, d APIKeyRotationDueEmail) error
	SendAPIKeyRateLimited(ctx context.Context, to string, d APIKeyRateLimitedEmail) error
	SendAPIKeyWeeklyUsage(ctx context.Context, to string, d APIKeyWeeklyUsageEmail) error
}

var _ APIKeyNotifier = (*EmailService)(nil)

// APIKeyRotatedEmail is the data for the "your key was rotated" email.
type APIKeyRotatedEmail struct {
	KeyName        string
	NewPrefix      string
	OldPrefix      string
	RotatedAt      time.Time
	Via            string     // "the website" | "the API"
	OldValidUntil  *time.Time // nil: the old secret stopped working immediately
	DisableURL     string     // page that pauses this key in one click
	NextRotationAt *time.Time
}

// APIKeyRotationDueEmail is the data for the "rotation coming due" email.
type APIKeyRotationDueEmail struct {
	KeyName   string
	KeyPrefix string
	DueAt     time.Time
	StopsAt   time.Time // due + grace: when requests start being rejected
	Overdue   bool
	ManageURL string
}

// APIKeyRateLimitedEmail is the data for the rate-limit alarm.
type APIKeyRateLimitedEmail struct {
	KeyName     string
	KeyPrefix   string
	LimitPerMin int
	At          time.Time
	ManageURL   string
}

// APIKeyWeeklyUsageEmail is one owner's weekly report across their opted-in keys.
type APIKeyWeeklyUsageEmail struct {
	From      time.Time
	To        time.Time
	Keys      []APIKeyWeeklyUsageRow
	ManageURL string
}

// APIKeyWeeklyUsageRow is one key's line in the weekly report.
type APIKeyWeeklyUsageRow struct {
	Name           string
	Prefix         string
	Reads          int
	Writes         int
	Deletes        int
	Throttled      int
	LastUsedAt     *time.Time
	NextRotationAt *time.Time
	Disabled       bool
}

// SetNotifier wires the email sender and the public base URL used for links
// in those emails (e.g. https://apollo-sfs.com).
func (s *APIKeyService) SetNotifier(n APIKeyNotifier, appURL string) {
	s.notifier = n
	s.appURL = appURL
}

func (s *APIKeyService) manageURL(extra url.Values) string {
	u := s.appURL + "/settings/api-keys"
	if len(extra) > 0 {
		u += "?" + extra.Encode()
	}
	return u
}

// ── Rotation ──────────────────────────────────────────────────────────────────

// RotatedKey is the result of a rotation. RawKey is shown once, like issuance.
type RotatedKey struct {
	RawKey         string
	Key            *models.APIKey
	PreviousPrefix string
	// PreviousValidUntil is when the outgoing secret stops working; nil means
	// it stopped immediately (grace window 0, or the key was paused).
	PreviousValidUntil *time.Time
	GraceDays          int
}

// Rotate mints a new secret for one of userID's keys from the website. The
// outgoing secret keeps working for the owner's grace window — unless the key
// is paused, in which case it is retired immediately (pausing usually means
// the key is suspected exposed).
func (s *APIKeyService) Rotate(ctx context.Context, userID, keyID uuid.UUID, username string) (*RotatedKey, error) {
	prefs, err := s.queries.GetUserPreferences(ctx, username)
	if err != nil {
		return nil, fmt.Errorf("api key: load preferences: %w", err)
	}
	q, tx, err := s.queries.ForOwner(ctx, userID, username)
	if err != nil {
		return nil, fmt.Errorf("api key: tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	key, err := ownedKey(ctx, q, keyID, username)
	if err != nil {
		return nil, err
	}
	grace := prefs.APIKeyGraceDays
	if key.DisabledAt != nil {
		grace = 0
	}
	out, err := s.rotate(ctx, q, key, grace)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("api key: commit: %w", err)
	}
	s.notifyRotated(out, "the website")
	return out, nil
}

// RotateSelf rotates the key that authenticated the request (POST
// /sfs/api-key/rotate). Only the current secret of an enabled key may do
// this: a rotated-out secret minting fresh ones would defeat rotation.
func (s *APIKeyService) RotateSelf(ctx context.Context, v *VerifyResult) (*RotatedKey, error) {
	if v.Retired {
		return nil, ErrAPIKeyRetiredSecret
	}
	if v.Disabled {
		return nil, ErrAPIKeyDisabled
	}
	q, tx, err := s.queries.ForOwner(ctx, uuid.Nil, v.Key.Username)
	if err != nil {
		return nil, fmt.Errorf("api key: tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	out, err := s.rotate(ctx, q, v.Key, v.GraceDays)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("api key: commit: %w", err)
	}
	s.notifyRotated(out, "the API")
	return out, nil
}

func (s *APIKeyService) rotate(ctx context.Context, q *db.Queries, key *models.APIKey, graceDays int) (*RotatedKey, error) {
	if key.RevokedAt != nil {
		return nil, ErrAPIKeyRevoked
	}
	prefix, secret, err := generateKeyHalves()
	if err != nil {
		return nil, fmt.Errorf("api key: generate: %w", err)
	}
	var retiredUntil *time.Time
	if graceDays > 0 {
		t := time.Now().Add(time.Duration(graceDays) * 24 * time.Hour).UTC()
		retiredUntil = &t
	}
	updated, oldPrefix, err := q.RotateAPIKeySecret(ctx, key.ID, prefix, s.hash(secret), retiredUntil)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrAPIKeyNotFound
		}
		return nil, fmt.Errorf("api key: rotate: %w", err)
	}
	updated.Scopes = key.Scopes
	return &RotatedKey{
		RawKey:             "sfs_" + prefix + "_" + secret,
		Key:                updated,
		PreviousPrefix:     oldPrefix,
		PreviousValidUntil: retiredUntil,
		GraceDays:          graceDays,
	}, nil
}

// RotationResponse is the JSON body of both rotate endpoints (website and
// POST /sfs/api-key/rotate).
type RotationResponse struct {
	RawKey      string         `json:"raw_key"`
	Key         *models.APIKey `json:"key"`
	PreviousKey PreviousSecret `json:"previous_key"`
}

// PreviousSecret is the rotated-out secret's expiry window.
type PreviousSecret struct {
	KeyPrefix string `json:"key_prefix"`
	// ValidUntil is when the old secret stops working — equal to the new
	// key's rotated_at when it stopped immediately.
	ValidUntil   time.Time `json:"valid_until"`
	GraceDays    int       `json:"grace_days"`
	GraceSeconds int64     `json:"grace_seconds"`
}

// NewRotationResponse renders r for the wire.
func NewRotationResponse(r *RotatedKey) RotationResponse {
	until := r.Key.RotatedAt
	if r.PreviousValidUntil != nil {
		until = *r.PreviousValidUntil
	}
	return RotationResponse{
		RawKey: r.RawKey,
		Key:    r.Key,
		PreviousKey: PreviousSecret{
			KeyPrefix:    r.PreviousPrefix,
			ValidUntil:   until.UTC(),
			GraceDays:    r.GraceDays,
			GraceSeconds: int64(until.Sub(r.Key.RotatedAt).Seconds()),
		},
	}
}

func (s *APIKeyService) notifyRotated(r *RotatedKey, via string) {
	if s.notifier == nil || !r.Key.NotifyOnRotation {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		owner, err := s.queries.GetAPIKeyOwner(ctx, r.Key.ID)
		if err != nil {
			log.Printf("api key %s: rotation email: load owner: %v", r.Key.ID, err)
			return
		}
		err = s.notifier.SendAPIKeyRotated(ctx, owner.Email, APIKeyRotatedEmail{
			KeyName:        r.Key.Name,
			NewPrefix:      r.Key.KeyPrefix,
			OldPrefix:      r.PreviousPrefix,
			RotatedAt:      r.Key.RotatedAt,
			Via:            via,
			OldValidUntil:  r.PreviousValidUntil,
			DisableURL:     s.manageURL(url.Values{"disable": {r.Key.ID.String()}}),
			NextRotationAt: r.Key.NextRotationAt,
		})
		if err != nil {
			log.Printf("api key %s: rotation email: %v", r.Key.ID, err)
		}
	}()
}

// ── Pause / resume ────────────────────────────────────────────────────────────

// SetDisabled pauses or resumes one of the caller's keys from the website.
func (s *APIKeyService) SetDisabled(ctx context.Context, userID, keyID uuid.UUID, username string, disabled bool) (*models.APIKey, error) {
	q, tx, err := s.queries.ForOwner(ctx, userID, username)
	if err != nil {
		return nil, fmt.Errorf("api key: tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := ownedKey(ctx, q, keyID, username); err != nil {
		return nil, err
	}
	k, err := q.SetAPIKeyDisabled(ctx, keyID, disabled, "web")
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrAPIKeyNotFound
		}
		return nil, fmt.Errorf("api key: set disabled: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("api key: commit: %w", err)
	}
	return k, nil
}

// SetDisabledSelf pauses or resumes the key that authenticated the request.
// Requires the current secret. A key paused from the website stays paused
// until it is resumed there: that pause is the owner's "this wasn't me"
// switch, and a leaked key must not be able to undo it.
func (s *APIKeyService) SetDisabledSelf(ctx context.Context, v *VerifyResult, disabled bool) (*models.APIKey, error) {
	if v.Retired {
		return nil, ErrAPIKeyRetiredSecret
	}
	if !disabled && v.Key.DisabledVia != nil && *v.Key.DisabledVia == "web" {
		return nil, ErrAPIKeyWebDisabled
	}
	q, tx, err := s.queries.ForOwner(ctx, uuid.Nil, v.Key.Username)
	if err != nil {
		return nil, fmt.Errorf("api key: tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	k, err := q.SetAPIKeyDisabled(ctx, v.Key.ID, disabled, "api")
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrAPIKeyNotFound
		}
		return nil, fmt.Errorf("api key: set disabled: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("api key: commit: %w", err)
	}
	return k, nil
}

// ── Usage metrics ─────────────────────────────────────────────────────────────

// Usage kinds recorded per request.
const (
	UsageRead      = "read"
	UsageWrite     = "write"
	UsageDelete    = "delete"
	UsageThrottled = "throttled"
)

type usageBucketKey struct {
	id     uuid.UUID
	minute int64 // unix seconds, truncated to the minute
}

type usageCounts struct{ reads, writes, deletes, throttled int }

const usageFlushInterval = 15 * time.Second

// RecordUsage counts one invocation of keyID. Buffered in memory and flushed
// to api_key_usage every usageFlushInterval (single api replica — see the
// limiter note on APIKeyService).
func (s *APIKeyService) RecordUsage(keyID uuid.UUID, kind string) {
	k := usageBucketKey{id: keyID, minute: time.Now().Truncate(time.Minute).Unix()}
	s.usageMu.Lock()
	c := s.usage[k]
	if c == nil {
		c = &usageCounts{}
		s.usage[k] = c
	}
	switch kind {
	case UsageRead:
		c.reads++
	case UsageWrite:
		c.writes++
	case UsageDelete:
		c.deletes++
	case UsageThrottled:
		c.throttled++
	}
	s.usageMu.Unlock()
}

func (s *APIKeyService) flushUsageLoop() {
	t := time.NewTicker(usageFlushInterval)
	defer t.Stop()
	for range t.C {
		s.FlushUsage(context.Background())
	}
}

// FlushUsage writes buffered counts. On failure they are merged back so the
// next flush retries them.
func (s *APIKeyService) FlushUsage(ctx context.Context) {
	s.usageMu.Lock()
	pending := s.usage
	s.usage = make(map[usageBucketKey]*usageCounts)
	s.usageMu.Unlock()
	if len(pending) == 0 {
		return
	}
	deltas := make([]db.APIKeyUsageDelta, 0, len(pending))
	for k, c := range pending {
		deltas = append(deltas, db.APIKeyUsageDelta{
			APIKeyID: k.id, BucketStart: time.Unix(k.minute, 0),
			Reads: c.reads, Writes: c.writes, Deletes: c.deletes, Throttled: c.throttled,
		})
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := s.queries.AddAPIKeyUsage(ctx, deltas); err != nil {
		log.Printf("api key usage flush (%d buckets): %v", len(deltas), err)
		s.usageMu.Lock()
		for k, c := range pending {
			if cur := s.usage[k]; cur != nil {
				cur.reads += c.reads
				cur.writes += c.writes
				cur.deletes += c.deletes
				cur.throttled += c.throttled
			} else {
				s.usage[k] = c
			}
		}
		s.usageMu.Unlock()
	}
}

// UsageWindow is one of the graph's selectable ranges.
type UsageWindow struct {
	Span time.Duration
	Step time.Duration
}

// UsageWindows maps the graph's range names to span and bucket width. Short
// ranges plot every minute; long ones aggregate so every range draws 60–96 points.
var UsageWindows = map[string]UsageWindow{
	"15m": {15 * time.Minute, time.Minute},
	"30m": {30 * time.Minute, time.Minute},
	"1h":  {time.Hour, time.Minute},
	"12h": {12 * time.Hour, 10 * time.Minute},
	"24h": {24 * time.Hour, 15 * time.Minute},
	"48h": {48 * time.Hour, 30 * time.Minute},
}

// UsageSeries returns the zero-filled invocation series for one of userID's
// keys over the named window, ending with the bucket that contains now.
func (s *APIKeyService) UsageSeries(ctx context.Context, userID, keyID uuid.UUID, username, window string) ([]models.APIKeyUsagePoint, UsageWindow, error) {
	w, ok := UsageWindows[window]
	if !ok {
		return nil, w, invalidf("window must be one of 15m, 30m, 1h, 12h, 24h, 48h")
	}
	// Include what's still buffered so the graph is live, not 15s behind.
	s.FlushUsage(ctx)
	n := int(w.Span / w.Step)
	from := time.Now().Truncate(w.Step).Add(-time.Duration(n-1) * w.Step)
	q, tx, err := s.queries.ForOwner(ctx, userID, username)
	if err != nil {
		return nil, w, err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := ownedKey(ctx, q, keyID, username); err != nil {
		return nil, w, err
	}
	pts, err := q.APIKeyUsageSeries(ctx, keyID, from, w.Step, n)
	return pts, w, err
}

// ── Rate-limit alarm ──────────────────────────────────────────────────────────

const rateLimitAlertCooldown = time.Hour

// OnThrottled records a 429 for key and, if the owner opted in, emails them —
// at most once per rateLimitAlertCooldown per key.
func (s *APIKeyService) OnThrottled(key *models.APIKey) {
	s.RecordUsage(key.ID, UsageThrottled)
	if !key.RateLimitAlert || s.notifier == nil {
		return
	}
	now := time.Now()
	s.usageMu.Lock()
	last, seen := s.alertChecked[key.ID]
	if seen && now.Sub(last) < time.Minute {
		s.usageMu.Unlock()
		return
	}
	s.alertChecked[key.ID] = now
	s.usageMu.Unlock()

	go func(k models.APIKey) {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		claimed, err := s.queries.ClaimAPIKeyRateLimitAlert(ctx, k.ID, rateLimitAlertCooldown)
		if err != nil || !claimed {
			if err != nil {
				log.Printf("api key %s: rate limit alert: %v", k.ID, err)
			}
			return
		}
		owner, err := s.queries.GetAPIKeyOwner(ctx, k.ID)
		if err != nil {
			log.Printf("api key %s: rate limit alert: load owner: %v", k.ID, err)
			return
		}
		err = s.notifier.SendAPIKeyRateLimited(ctx, owner.Email, APIKeyRateLimitedEmail{
			KeyName: k.Name, KeyPrefix: k.KeyPrefix, LimitPerMin: k.RateLimitPerMin,
			At: now, ManageURL: s.manageURL(nil),
		})
		if err != nil {
			log.Printf("api key %s: rate limit alert email: %v", k.ID, err)
		}
	}(*key)
}

// ── Background loop ───────────────────────────────────────────────────────────

const (
	rotationDueLead = 7 * 24 * time.Hour
	usageRetention  = 14 * 24 * time.Hour
)

// NotificationLoop sends rotation-due and weekly usage emails and prunes old
// usage buckets and expired retired secrets, every interval until ctx ends.
func (s *APIKeyService) NotificationLoop(ctx context.Context, interval time.Duration) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		s.runNotifications(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (s *APIKeyService) runNotifications(ctx context.Context) {
	if err := s.queries.PruneAPIKeyHousekeeping(ctx, time.Now().Add(-usageRetention)); err != nil {
		log.Printf("api key housekeeping: %v", err)
	}
	if s.notifier == nil {
		return
	}
	s.sendRotationDueNotices(ctx)
	s.sendWeeklyUsage(ctx)
}

func (s *APIKeyService) sendRotationDueNotices(ctx context.Context) {
	due, err := s.queries.ListAPIKeysRotationDueSoon(ctx, rotationDueLead)
	if err != nil {
		log.Printf("api key rotation notices: %v", err)
		return
	}
	now := time.Now()
	for _, o := range due {
		at := *o.Key.NextRotationAt
		err := s.notifier.SendAPIKeyRotationDue(ctx, o.Email, APIKeyRotationDueEmail{
			KeyName:   o.Key.Name,
			KeyPrefix: o.Key.KeyPrefix,
			DueAt:     at,
			StopsAt:   at.Add(time.Duration(o.GraceDays) * 24 * time.Hour),
			Overdue:   !now.Before(at),
			ManageURL: s.manageURL(nil),
		})
		if err != nil {
			log.Printf("api key %s: rotation due email: %v", o.Key.ID, err)
			continue
		}
		if err := s.queries.MarkAPIKeyRotationDueNotified(ctx, o.Key.ID); err != nil {
			log.Printf("api key %s: mark rotation notice: %v", o.Key.ID, err)
		}
	}
}

func (s *APIKeyService) sendWeeklyUsage(ctx context.Context) {
	s.FlushUsage(ctx)
	due, err := s.queries.ListAPIKeysWeeklyUsageDue(ctx)
	if err != nil {
		log.Printf("api key weekly usage: %v", err)
		return
	}
	// One email per owner covering all of their opted-in keys.
	byEmail := map[string][]db.APIKeyOwner{}
	for _, o := range due {
		byEmail[o.Email] = append(byEmail[o.Email], o)
	}
	emails := make([]string, 0, len(byEmail))
	for e := range byEmail {
		emails = append(emails, e)
	}
	sort.Strings(emails)
	now := time.Now()
	since := now.Add(-7 * 24 * time.Hour)
	for _, email := range emails {
		owners := byEmail[email]
		report := APIKeyWeeklyUsageEmail{From: since, To: now, ManageURL: s.manageURL(nil)}
		ids := make([]uuid.UUID, 0, len(owners))
		for _, o := range owners {
			t, err := s.queries.APIKeyUsageTotals(ctx, o.Key.ID, since)
			if err != nil {
				log.Printf("api key %s: weekly usage totals: %v", o.Key.ID, err)
				continue
			}
			report.Keys = append(report.Keys, APIKeyWeeklyUsageRow{
				Name: o.Key.Name, Prefix: o.Key.KeyPrefix,
				Reads: t.Reads, Writes: t.Writes, Deletes: t.Deletes, Throttled: t.Throttled,
				LastUsedAt: o.Key.LastUsedAt, NextRotationAt: o.Key.NextRotationAt,
				Disabled: o.Key.DisabledAt != nil,
			})
			ids = append(ids, o.Key.ID)
		}
		if len(report.Keys) == 0 {
			continue
		}
		if err := s.notifier.SendAPIKeyWeeklyUsage(ctx, email, report); err != nil {
			log.Printf("api key weekly usage email: %v", err)
			continue
		}
		if err := s.queries.MarkAPIKeysWeeklyUsageSent(ctx, ids); err != nil {
			log.Printf("api key weekly usage: mark sent: %v", err)
		}
	}
}
