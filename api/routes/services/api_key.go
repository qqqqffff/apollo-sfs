package services

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"log"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"golang.org/x/crypto/argon2"
	"golang.org/x/time/rate"

	"apollo-sfs.com/api/db"
	"apollo-sfs.com/api/models"
)

// keyPrefixBytes is the number of random bytes encoded into the public
// prefix half of an API key. 8 bytes → 11-char base64url (no padding).
// The prefix is what the lookup query uses, and what the user sees in the
// UI to identify their keys after issuance.
const keyPrefixBytes = 8

// keySecretBytes is the number of random bytes encoded into the secret half.
// 24 bytes → 32-char base64url (no padding) of entropy that the user must
// store; only its argon2id hash is persisted.
const keySecretBytes = 24

// Argon2id parameters. Chosen for fast verify against ~32-char input on
// commodity hardware: the SFS hot path runs Verify on every request.
const (
	argonTime    = 2
	argonMemory  = 32 * 1024 // 32 MiB
	argonThreads = 2
	argonKeyLen  = 32
)

// Per-key rate limit bounds (requests/minute against the SFS API).
// MaxRateLimitPerMin is the global ceiling no key may exceed, regardless of
// what the owner requests via the UI or API.
const (
	MinRateLimitPerMin     = 1
	MaxRateLimitPerMin     = 1000
	DefaultRateLimitPerMin = 300
)

// MaxRotationIntervalDays bounds "rotates in N days" (1 year). 0 = never.
// Mirrors the api_keys.rotation_interval_days CHECK (migration 066) and the
// routes' request bindings.
const MaxRotationIntervalDays = 365

// MaxAPIKeyGraceDays is the longest a rotated-out secret may keep working.
const MaxAPIKeyGraceDays = db.MaxAPIKeyGraceDays

// Sentinel errors. Callers should treat them as 401s unless noted.
var (
	ErrAPIKeyMalformed     = errors.New("api key: malformed token")
	ErrAPIKeyNotFound      = errors.New("api key: not found")
	ErrAPIKeyRevoked       = errors.New("api key: revoked")
	ErrAPIKeyExpired       = errors.New("api key: expired")
	ErrAPIKeyOwnerNotFound = errors.New("api key: owner not found")
	// ErrAPIKeyRotationOverdue: the current secret is past its rotation date
	// and the grace window after it. Rotate the key from the website.
	ErrAPIKeyRotationOverdue = errors.New("api key: rotation overdue")

	// The rest are not authentication failures; callers map them to 4xx.
	ErrAPIKeyDisabled      = errors.New("api key is disabled")
	ErrAPIKeyWebDisabled   = errors.New("this api key was disabled from the website and can only be re-enabled there")
	ErrAPIKeyRetiredSecret = errors.New("this api key secret has been rotated out; use the current secret")
	ErrAPIKeyDriveAccess   = errors.New("api key: storage node/speed is not one of your drives")
)

// APIKeyValidationError marks owner input the service rejected (400).
type APIKeyValidationError struct{ msg string }

func (e *APIKeyValidationError) Error() string { return e.msg }

func invalidf(format string, args ...any) error {
	return &APIKeyValidationError{msg: fmt.Sprintf(format, args...)}
}

// APIKeyService issues, verifies, lists, and revokes SFS API keys.
// All persistence runs through db.Queries; argon2id parameters are package
// constants. The pepper is loaded once at construction and mixed into the
// hash so a stolen database cannot be brute-forced offline.
//
// It also owns the per-key rate limiters enforced by the SFS middleware
// (Allow). These are in-memory only — safe because every Swarm service in
// docker-stack.yml runs a single replica (see api/CLAUDE.md); a multi-replica
// deployment would need a shared store (e.g. Redis) instead.
type APIKeyService struct {
	queries *db.Queries
	pepper  []byte

	limiterMu sync.Mutex
	limiters  map[uuid.UUID]*keyLimiter

	// usage: per-minute invocation counts not yet flushed to api_key_usage.
	usageMu sync.Mutex
	usage   map[usageBucketKey]*usageCounts
	// alertChecked throttles the rate-limit-alert DB claim to once a minute
	// per key, so a client hammering a 429 doesn't turn into a write storm.
	alertChecked map[uuid.UUID]time.Time

	notifier APIKeyNotifier
	appURL   string
}

// keyLimiter pairs a token-bucket limiter with the rate it was built at (so
// Allow can detect an edit changed the limit) and the last time it was used
// (so the background sweep can evict idle entries).
type keyLimiter struct {
	limiter    *rate.Limiter
	perMin     int
	lastAccess time.Time
}

// keyLimiterTTL/keyLimiterSweepInterval mirror the eviction pattern in
// routes/middleware/rate_limit.go so idle keys' limiters don't accumulate
// forever in memory.
const (
	keyLimiterTTL           = 10 * time.Minute
	keyLimiterSweepInterval = 5 * time.Minute
)

// NewAPIKeyService constructs the service. pepper must be at least 32 bytes
// of random data sourced from SFS_API_KEY_PEPPER; the constructor panics on
// shorter input because that's a deployment misconfiguration, not a runtime
// error path the caller can recover from.
func NewAPIKeyService(q *db.Queries, pepper []byte) *APIKeyService {
	if len(pepper) < 32 {
		panic("api key service: SFS_API_KEY_PEPPER must be at least 32 bytes")
	}
	s := &APIKeyService{
		queries:      q,
		pepper:       pepper,
		limiters:     make(map[uuid.UUID]*keyLimiter),
		usage:        make(map[usageBucketKey]*usageCounts),
		alertChecked: make(map[uuid.UUID]time.Time),
	}
	go s.sweepLimiters()
	go s.flushUsageLoop()
	return s
}

func (s *APIKeyService) sweepLimiters() {
	ticker := time.NewTicker(keyLimiterSweepInterval)
	defer ticker.Stop()
	for range ticker.C {
		cutoff := time.Now().Add(-keyLimiterTTL)
		s.limiterMu.Lock()
		for id, l := range s.limiters {
			if l.lastAccess.Before(cutoff) {
				delete(s.limiters, id)
			}
		}
		s.limiterMu.Unlock()
	}
}

// Allow reports whether keyID may make another request right now, given its
// current rate_limit_per_min. Builds (or rebuilds, if the rate changed since
// last seen — e.g. via Update) a token-bucket limiter per key, burst equal to
// the per-minute rate so a key can spend its whole allowance immediately
// after being idle, then must trickle in at the sustained rate.
func (s *APIKeyService) Allow(keyID uuid.UUID, ratePerMin int) bool {
	if ratePerMin <= 0 {
		ratePerMin = DefaultRateLimitPerMin
	}
	s.limiterMu.Lock()
	l, ok := s.limiters[keyID]
	if !ok || l.perMin != ratePerMin {
		l = &keyLimiter{
			limiter: rate.NewLimiter(rate.Limit(float64(ratePerMin)/60.0), ratePerMin),
			perMin:  ratePerMin,
		}
		s.limiters[keyID] = l
	}
	l.lastAccess = time.Now()
	limiter := l.limiter
	s.limiterMu.Unlock()
	return limiter.Allow()
}

// resetLimiter drops keyID's cached limiter so the next Allow call rebuilds
// it — used after Update in case the rate limit changed but Allow hasn't
// happened to notice via the perMin check yet (e.g. immediately after a
// large decrease, we want the new, smaller burst to apply right away rather
// than after the old limiter drains).
func (s *APIKeyService) resetLimiter(keyID uuid.UUID) {
	s.limiterMu.Lock()
	delete(s.limiters, keyID)
	s.limiterMu.Unlock()
}

// normalizeRateLimit applies the "0 means default" convention and enforces
// [MinRateLimitPerMin, MaxRateLimitPerMin].
func normalizeRateLimit(perMin int) (int, error) {
	if perMin == 0 {
		return DefaultRateLimitPerMin, nil
	}
	if perMin < MinRateLimitPerMin || perMin > MaxRateLimitPerMin {
		return 0, fmt.Errorf("api key: rate_limit_per_min must be between %d and %d", MinRateLimitPerMin, MaxRateLimitPerMin)
	}
	return perMin, nil
}

// IssuedKey is the once-only issuance result. RawKey is the only place the
// secret half is materialised; the caller must show it to the user
// immediately and never persist it.
type IssuedKey struct {
	RawKey string
	Key    *models.APIKey
}

// KeySettings is the owner-editable configuration shared by Issue and Update.
type KeySettings struct {
	Name             string
	Scopes           []models.APIKeyScope
	RateLimitPerMin  int // 0 → DefaultRateLimitPerMin
	RotationDays     int // 0 → never rotates; max MaxRotationIntervalDays
	NotifyOnRotation bool
	WeeklyUsageEmail bool
	RateLimitAlert   bool
}

// IssueInput is the user-facing parameter set for Issue.
type IssueInput struct {
	Username string
	UserID   string // Keycloak sub — used with Username to load drive allocations
	KeySettings
}

// validateSettings normalises and checks s in place. ownerDrives is the set
// of drive ids the owner holds an allocation on; every pinned scope drive
// must be one of them.
func validateSettings(in *KeySettings, ownerDrives map[uuid.UUID]bool) error {
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" {
		return invalidf("api key: name is required")
	}
	if len(in.Scopes) == 0 {
		return invalidf("api key: at least one scope is required")
	}
	for _, sc := range in.Scopes {
		if _, ok := validOperations[sc.Operation]; !ok {
			return invalidf("api key: invalid operation %q", sc.Operation)
		}
		if sc.DriveID != nil && !ownerDrives[*sc.DriveID] {
			return ErrAPIKeyDriveAccess
		}
	}
	rl, err := normalizeRateLimit(in.RateLimitPerMin)
	if err != nil {
		return invalidf("%s", err.Error())
	}
	in.RateLimitPerMin = rl
	if in.RotationDays < 0 || in.RotationDays > MaxRotationIntervalDays {
		return invalidf("api key: rotation_days must be between 0 and %d", MaxRotationIntervalDays)
	}
	return nil
}

// ownerDriveSet returns the drive ids username holds an allocation on. Only
// loaded when a scope actually pins a drive.
func (s *APIKeyService) ownerDriveSet(ctx context.Context, username, userID string, scopes []models.APIKeyScope) (map[uuid.UUID]bool, error) {
	pinned := false
	for _, sc := range scopes {
		if sc.DriveID != nil {
			pinned = true
			break
		}
	}
	if !pinned {
		return nil, nil
	}
	drives, err := s.queries.GetUserDrives(ctx, username, userID)
	if err != nil {
		return nil, fmt.Errorf("api key: load drives: %w", err)
	}
	set := make(map[uuid.UUID]bool, len(drives))
	for _, d := range drives {
		set[d.DriveID] = true
	}
	return set, nil
}

func rotationDate(days int, from time.Time) *time.Time {
	if days <= 0 {
		return nil
	}
	t := from.Add(time.Duration(days) * 24 * time.Hour).UTC()
	return &t
}

// Issue generates a new API key, persists it (plus its scopes) inside a
// ForUser transaction, and returns the raw token to the caller exactly once.
//
// Token shape: `sfs_<prefix>_<secret>` — both halves base64url-encoded.
// Prefix is stored verbatim for lookup; secret is hashed with argon2id over
// (secret || pepper). The split lets Verify hit a UNIQUE index instead of
// scanning every key.
func (s *APIKeyService) Issue(ctx context.Context, userID uuid.UUID, in IssueInput) (*IssuedKey, error) {
	drives, err := s.ownerDriveSet(ctx, in.Username, in.UserID, in.Scopes)
	if err != nil {
		return nil, err
	}
	if err := validateSettings(&in.KeySettings, drives); err != nil {
		return nil, err
	}
	prefix, secret, err := generateKeyHalves()
	if err != nil {
		return nil, fmt.Errorf("api key: generate: %w", err)
	}
	hash := s.hash(secret)

	q, tx, err := s.queries.ForOwner(ctx, userID, in.Username)
	if err != nil {
		return nil, fmt.Errorf("api key: tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	stored, err := q.CreateAPIKey(ctx, db.CreateAPIKeyInput{
		Username:             in.Username,
		Name:                 in.Name,
		KeyPrefix:            prefix,
		KeyHash:              hash,
		Scopes:               in.Scopes,
		RateLimitPerMin:      in.RateLimitPerMin,
		RotationIntervalDays: in.RotationDays,
		NextRotationAt:       rotationDate(in.RotationDays, time.Now()),
		NotifyOnRotation:     in.NotifyOnRotation,
		WeeklyUsageEmail:     in.WeeklyUsageEmail,
		RateLimitAlert:       in.RateLimitAlert,
	})
	if err != nil {
		return nil, fmt.Errorf("api key: persist: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("api key: commit: %w", err)
	}
	return &IssuedKey{
		RawKey: "sfs_" + prefix + "_" + secret,
		Key:    stored,
	}, nil
}

// VerifyResult is the success payload of Verify.
type VerifyResult struct {
	Key    *models.APIKey
	Scopes []models.APIKeyScope
	User   *models.User
	// Retired is true when the token is a rotated-out secret still inside its
	// grace window. Such a token may use the SFS API but not manage the key.
	Retired bool
	// ValidUntil is set when the presented secret is on borrowed time — a
	// retired secret, or a current one past its rotation date — and is the
	// moment it stops working. The middleware turns it into X-API-Key-Warning.
	ValidUntil *time.Time
	// Disabled: the key is paused. Only the enable/info routes accept it.
	Disabled bool
	// GraceDays is the owner's rotation grace preference.
	GraceDays int
}

// Verify parses raw, locates the key by its prefix (current or retired
// secret), performs a constant-time hash check on the secret half, and
// asserts the key is still usable and owned by an existing user. Touches
// last_used_at fire-and-forget on success.
//
// A paused key verifies (Disabled is set) so the enable route can accept it;
// the middleware rejects it everywhere else.
//
// Caller responsibility: enforcing the "user is premium or admin" check
// after Verify. The user record returned carries IsAdmin and IsPremium so
// the middleware can decide.
func (s *APIKeyService) Verify(ctx context.Context, raw string) (*VerifyResult, error) {
	prefix, secret, err := parseRawKey(raw)
	if err != nil {
		return nil, err
	}
	match, err := s.queries.LookupAPIKeySecret(ctx, prefix)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrAPIKeyNotFound
		}
		return nil, fmt.Errorf("api key: lookup: %w", err)
	}
	key := match.Key
	if key.RevokedAt != nil {
		return nil, ErrAPIKeyRevoked
	}
	now := time.Now()
	if key.ExpiresAt != nil && key.ExpiresAt.Before(now) {
		return nil, ErrAPIKeyExpired
	}

	expected := s.hash(secret)
	if subtle.ConstantTimeCompare([]byte(expected), []byte(match.Hash)) != 1 {
		return nil, ErrAPIKeyNotFound
	}

	validUntil, err := secretValidUntil(match, now)
	if err != nil {
		return nil, err
	}

	user, err := s.queries.GetUserByUsername(ctx, key.Username)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrAPIKeyOwnerNotFound
		}
		return nil, fmt.Errorf("api key: load owner: %w", err)
	}

	scopes, err := s.queries.GetAPIKeyScopes(ctx, key.ID)
	if err != nil {
		return nil, fmt.Errorf("api key: load scopes: %w", err)
	}
	key.Scopes = scopes

	// Fire-and-forget touch. Failure is logged but does not block the request.
	go func(id uuid.UUID) {
		c, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if err := s.queries.TouchAPIKeyLastUsed(c, id); err != nil {
			log.Printf("APIKeyService.Verify: touch last_used_at for %s: %v", id, err)
		}
	}(key.ID)

	return &VerifyResult{
		Key:        key,
		Scopes:     scopes,
		User:       user,
		Retired:    match.Retired,
		ValidUntil: validUntil,
		Disabled:   key.DisabledAt != nil,
		GraceDays:  match.GraceDays,
	}, nil
}

// secretValidUntil decides whether the matched secret still works at now and,
// if it is on borrowed time, until when. nil means "no end in sight".
//   - retired secret: until its own grace expiry.
//   - current secret past next_rotation_at: until rotation date + grace days.
func secretValidUntil(m *db.APIKeySecretMatch, now time.Time) (*time.Time, error) {
	if m.Retired {
		if m.RetiredExpiresAt == nil || !m.RetiredExpiresAt.After(now) {
			return nil, ErrAPIKeyExpired
		}
		return m.RetiredExpiresAt, nil
	}
	due := m.Key.NextRotationAt
	if due == nil || now.Before(*due) {
		return nil, nil
	}
	until := due.Add(time.Duration(m.GraceDays) * 24 * time.Hour)
	if !until.After(now) {
		return nil, ErrAPIKeyRotationOverdue
	}
	return &until, nil
}

// FormatKeyWarning renders the X-API-Key-Warning value for a secret that
// stops working at until: "API Key used expires in hh:mm:ss." Hours are not
// wrapped at 24, so a 14-day grace window reads "336:00:00".
func FormatKeyWarning(until, now time.Time) string {
	d := until.Sub(now)
	if d < 0 {
		d = 0
	}
	secs := int64(d / time.Second)
	return fmt.Sprintf("API Key used expires in %02d:%02d:%02d.", secs/3600, (secs/60)%60, secs%60)
}

// List returns the calling user's keys with scopes populated.
func (s *APIKeyService) List(ctx context.Context, userID uuid.UUID, username string) ([]models.APIKey, error) {
	q, tx, err := s.queries.ForOwner(ctx, userID, username)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	return q.ListAPIKeys(ctx, username)
}

// ownedKey loads keyID and checks it belongs to username. RLS (ForUser) is
// not relied on for this: the API connects to Postgres as the database
// owner, which bypasses row-level security, so every by-id key operation
// checks ownership itself. A foreign key reads as not found.
func ownedKey(ctx context.Context, q *db.Queries, keyID uuid.UUID, username string) (*models.APIKey, error) {
	k, err := q.GetAPIKeyByID(ctx, keyID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrAPIKeyNotFound
		}
		return nil, fmt.Errorf("api key: load: %w", err)
	}
	if !strings.EqualFold(k.Username, username) {
		return nil, ErrAPIKeyNotFound
	}
	return k, nil
}

// UpdateInput is the parameter set for Update: the full settings (every field
// is replaced wholesale, matching the edit panel's "full form" UX).
//
// RotationDays only moves the rotation date when it changes: an edit that
// leaves it alone keeps the current schedule, and a new value counts from
// today ("rotates in N days from today").
type UpdateInput struct {
	Username string
	UserID   string
	KeySettings
}

// Update rewrites an existing key's settings. RLS in ForUser ensures only the
// owner's key can be edited. Editing never touches key_prefix/key_hash — the
// current secret keeps working against the new rules immediately.
func (s *APIKeyService) Update(ctx context.Context, userID, keyID uuid.UUID, in UpdateInput) (*models.APIKey, error) {
	drives, err := s.ownerDriveSet(ctx, in.Username, in.UserID, in.Scopes)
	if err != nil {
		return nil, err
	}
	if err := validateSettings(&in.KeySettings, drives); err != nil {
		return nil, err
	}
	q, tx, err := s.queries.ForOwner(ctx, userID, in.Username)
	if err != nil {
		return nil, fmt.Errorf("api key: tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	current, err := ownedKey(ctx, q, keyID, in.Username)
	if err != nil {
		return nil, err
	}
	updated, err := s.applyUpdate(ctx, q, current, in.KeySettings)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("api key: commit: %w", err)
	}
	s.resetLimiter(keyID)
	return updated, nil
}

// UpdateSelf applies settings to a key that authenticated itself (the
// /sfs/api-key/info POST). The caller has already merged the partial request
// over the current settings; this validates and persists them.
func (s *APIKeyService) UpdateSelf(ctx context.Context, key *models.APIKey, userID string, in KeySettings) (*models.APIKey, error) {
	drives, err := s.ownerDriveSet(ctx, key.Username, userID, in.Scopes)
	if err != nil {
		return nil, err
	}
	if err := validateSettings(&in, drives); err != nil {
		return nil, err
	}
	// One transaction (the key row and its scopes change together), scoped by
	// RLS to the key's owner.
	q, tx, err := s.queries.ForOwner(ctx, uuid.Nil, key.Username)
	if err != nil {
		return nil, fmt.Errorf("api key: tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	updated, err := s.applyUpdate(ctx, q, key, in)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("api key: commit: %w", err)
	}
	s.resetLimiter(key.ID)
	return updated, nil
}

func (s *APIKeyService) applyUpdate(ctx context.Context, q *db.Queries, current *models.APIKey, in KeySettings) (*models.APIKey, error) {
	if current.RevokedAt != nil {
		return nil, ErrAPIKeyRevoked
	}
	next := current.NextRotationAt
	if in.RotationDays != current.RotationIntervalDays {
		next = rotationDate(in.RotationDays, time.Now())
	}
	updated, err := q.UpdateAPIKey(ctx, db.UpdateAPIKeyInput{
		ID:                   current.ID,
		Name:                 in.Name,
		Scopes:               in.Scopes,
		RateLimitPerMin:      in.RateLimitPerMin,
		RotationIntervalDays: in.RotationDays,
		NextRotationAt:       next,
		NotifyOnRotation:     in.NotifyOnRotation,
		WeeklyUsageEmail:     in.WeeklyUsageEmail,
		RateLimitAlert:       in.RateLimitAlert,
	})
	if err != nil {
		return nil, fmt.Errorf("api key: update: %w", err)
	}
	return updated, nil
}

// SettingsOf returns key's current settings, the starting point for a
// partial update.
func SettingsOf(key *models.APIKey) KeySettings {
	scopes := make([]models.APIKeyScope, len(key.Scopes))
	copy(scopes, key.Scopes)
	return KeySettings{
		Name:             key.Name,
		Scopes:           scopes,
		RateLimitPerMin:  key.RateLimitPerMin,
		RotationDays:     key.RotationIntervalDays,
		NotifyOnRotation: key.NotifyOnRotation,
		WeeklyUsageEmail: key.WeeklyUsageEmail,
		RateLimitAlert:   key.RateLimitAlert,
	}
}

// Revoke marks the given key revoked. Only the owner's keys can be revoked;
// a foreign or unknown id returns ErrAPIKeyNotFound.
func (s *APIKeyService) Revoke(ctx context.Context, userID, keyID uuid.UUID, username string) error {
	q, tx, err := s.queries.ForOwner(ctx, userID, username)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := ownedKey(ctx, q, keyID, username); err != nil {
		return err
	}
	if err := q.RevokeAPIKey(ctx, keyID); err != nil {
		return err
	}
	return tx.Commit()
}

// Authorize returns true iff the supplied scopes grant `op` on `objectKey`.
// The object key is normalised (leading slashes stripped, lower-cased) before
// the prefix compare so user-input keys with `/foo` or `foo` both match a
// scope with prefix `foo`. An empty path_prefix grants the operation across
// the entire user namespace.
//
// "list" against a prefix is satisfied by either a "list" or a "read" scope
// that covers the same prefix — listing without reading is rarely useful
// and surfacing the distinction in the UI would add noise.
func (s *APIKeyService) Authorize(scopes []models.APIKeyScope, op, objectKey string) bool {
	normKey := normalizeKey(objectKey)
	for _, sc := range scopes {
		if !operationMatches(sc.Operation, op) {
			continue
		}
		if pathCovers(sc.PathPrefix, normKey) {
			return true
		}
	}
	return false
}

// MatchingOperations returns the set of operations the supplied scopes grant
// over `objectKey`. Used by the share-directory modal to show which keys
// already cover a folder so the user can decide whether to create one.
func (s *APIKeyService) MatchingOperations(scopes []models.APIKeyScope, objectKey string) []string {
	normKey := normalizeKey(objectKey)
	seen := map[string]bool{}
	out := []string{}
	for _, sc := range scopes {
		if seen[sc.Operation] {
			continue
		}
		if pathCovers(sc.PathPrefix, normKey) {
			seen[sc.Operation] = true
			out = append(out, sc.Operation)
		}
	}
	return out
}

// ScopeDriveFor returns the drive pinned by the most specific scope granting
// op on objectKey, or nil when the covering scope pins none.
func ScopeDriveFor(scopes []models.APIKeyScope, op, objectKey string) *uuid.UUID {
	normKey := normalizeKey(objectKey)
	var best *models.APIKeyScope
	for i := range scopes {
		sc := &scopes[i]
		if !operationMatches(sc.Operation, op) || !pathCovers(sc.PathPrefix, normKey) {
			continue
		}
		if best == nil || len(normalizeKey(sc.PathPrefix)) > len(normalizeKey(best.PathPrefix)) {
			best = sc
		}
	}
	if best == nil {
		return nil
	}
	return best.DriveID
}

// hash digests secret || pepper with argon2id and returns a base64-encoded
// fixed-width string. The salt is empty because the pepper provides the
// secret-side entropy and the secret itself is uniformly random — argon2id
// remains preimage-resistant in this regime, and a fixed empty salt lets the
// equality check be a simple constant-time byte compare.
func (s *APIKeyService) hash(secret string) string {
	in := append([]byte(secret), s.pepper...)
	sum := argon2.IDKey(in, nil, argonTime, argonMemory, argonThreads, argonKeyLen)
	return base64.RawStdEncoding.EncodeToString(sum)
}

// ── Helpers ───────────────────────────────────────────────────────────────────

var validOperations = map[string]struct{}{
	"read":   {},
	"write":  {},
	"delete": {},
	"list":   {},
}

func generateKeyHalves() (prefix, secret string, err error) {
	pb := make([]byte, keyPrefixBytes)
	if _, err := io.ReadFull(rand.Reader, pb); err != nil {
		return "", "", err
	}
	sb := make([]byte, keySecretBytes)
	if _, err := io.ReadFull(rand.Reader, sb); err != nil {
		return "", "", err
	}
	return base64.RawURLEncoding.EncodeToString(pb),
		base64.RawURLEncoding.EncodeToString(sb), nil
}

func parseRawKey(raw string) (prefix, secret string, err error) {
	parts := strings.Split(raw, "_")
	if len(parts) != 3 || parts[0] != "sfs" || parts[1] == "" || parts[2] == "" {
		return "", "", ErrAPIKeyMalformed
	}
	return parts[1], parts[2], nil
}

// normalizeKey strips a single leading slash and lower-cases. Trailing
// slashes are preserved so a scope on "photos/" only covers "photos/..." and
// not "photographer".
func normalizeKey(s string) string {
	s = strings.ToLower(s)
	if strings.HasPrefix(s, "/") {
		s = s[1:]
	}
	return s
}

// pathCovers reports whether the (normalised) prefix dominates the
// (normalised) object key. Empty prefix covers everything. To prevent the
// "photos" prefix from leaking into "photographer", a non-trailing-slash
// prefix is treated as either an exact match or a directory boundary.
func pathCovers(prefix, key string) bool {
	prefix = normalizeKey(prefix)
	if prefix == "" {
		return true
	}
	if !strings.HasPrefix(key, prefix) {
		return false
	}
	if len(key) == len(prefix) {
		return true
	}
	// Boundary check: char after the prefix must be `/` so "photo" doesn't
	// match "photos/cat.jpg", but "photo/" does cover "photo/cat.jpg".
	if strings.HasSuffix(prefix, "/") {
		return true
	}
	return key[len(prefix)] == '/'
}

// operationMatches handles the "list ⊆ read" relationship described on
// Authorize.
func operationMatches(scope, requested string) bool {
	if scope == requested {
		return true
	}
	if requested == "list" && scope == "read" {
		return true
	}
	return false
}
