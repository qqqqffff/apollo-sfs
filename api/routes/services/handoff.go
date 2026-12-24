package services

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"apollo-sfs.com/api/db"
)

// HandoffCodeTTL is how long an issued handoff code can be redeemed.
const HandoffCodeTTL = 60 * time.Second

// ErrHandoffInvalid is returned for every redeem failure — unknown, expired,
// already used, or issued for another audience. Callers must not be told which.
var ErrHandoffInvalid = errors.New("handoff code invalid")

// HandoffIdentity is the only thing a sub-application learns about a user: who
// they are and which realm roles they hold. It is never a token or a cookie.
type HandoffIdentity struct {
	UserID   string   `json:"user_id"` // Keycloak sub
	Username string   `json:"username"`
	Roles    []string `json:"roles"`
}

// HandoffStore is the persistence the service needs; *db.Queries satisfies it.
type HandoffStore interface {
	CreateHandoffCode(ctx context.Context, codeHash []byte, audience string, identityJSON []byte, expiresAt time.Time) error
	ConsumeHandoffCode(ctx context.Context, codeHash []byte, audience string) ([]byte, bool, error)
	PurgeHandoffCodes(ctx context.Context, grace time.Duration) (int64, error)
	InsertAuditLog(ctx context.Context, in db.AuditInput) error
}

// HandoffService issues and redeems the one-time codes behind "sign in on
// Apollo SFS, then return to a sub-application" (docs/auth_handoff.md).
type HandoffService struct {
	store HandoffStore
	// secrets maps an audience (e.g. "budjit") to the shared secret its backend
	// presents when redeeming. An audience with no secret is disabled: codes are
	// neither issued nor redeemed for it.
	secrets map[string]string
	now     func() time.Time
}

// NewHandoffService builds the service. Audiences whose secret is empty are
// dropped, so an unconfigured sub-application is simply off.
func NewHandoffService(store HandoffStore, secrets map[string]string) *HandoffService {
	active := make(map[string]string, len(secrets))
	for aud, secret := range secrets {
		if secret != "" {
			active[aud] = secret
		}
	}
	return &HandoffService{store: store, secrets: active, now: time.Now}
}

// Enabled reports whether any audience is configured at all.
func (s *HandoffService) Enabled() bool { return len(s.secrets) > 0 }

// AudienceEnabled reports whether codes may be issued for the audience.
func (s *HandoffService) AudienceEnabled(audience string) bool {
	_, ok := s.secrets[audience]
	return ok
}

// SecretMatches compares the presented secret with the audience's, in constant
// time. An unknown audience is compared against a throwaway value so the work
// done does not reveal which audiences exist.
func (s *HandoffService) SecretMatches(audience, presented string) bool {
	want, known := s.secrets[audience]
	if !known {
		want = "\x00unknown-audience"
	}
	// Hash first so the comparison is over equal-length values.
	a, b := sha256.Sum256([]byte(want)), sha256.Sum256([]byte(presented))
	return subtle.ConstantTimeCompare(a[:], b[:]) == 1 && known
}

// keycloakBuiltinRole reports realm roles every Keycloak user carries that mean
// nothing to a sub-application.
func keycloakBuiltinRole(role string) bool {
	return role == "offline_access" || role == "uma_authorization" || strings.HasPrefix(role, "default-roles-")
}

// Issue creates a code for the audience that redeems to the identity. Only the
// code's SHA-256 is stored; the plaintext is returned once and never logged.
func (s *HandoffService) Issue(ctx context.Context, audience string, id HandoffIdentity) (string, error) {
	if !s.AudienceEnabled(audience) {
		return "", fmt.Errorf("handoff: audience %q is not enabled", audience)
	}
	roles := make([]string, 0, len(id.Roles))
	for _, r := range id.Roles {
		if !keycloakBuiltinRole(r) {
			roles = append(roles, r)
		}
	}
	id.Roles = roles
	identityJSON, err := json.Marshal(id)
	if err != nil {
		return "", fmt.Errorf("handoff: marshal identity: %w", err)
	}

	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", fmt.Errorf("handoff: random code: %w", err)
	}
	code := base64.RawURLEncoding.EncodeToString(raw)

	if err := s.store.CreateHandoffCode(ctx, db.HashHandoffCode(code), audience, identityJSON, s.now().Add(HandoffCodeTTL)); err != nil {
		return "", err
	}
	return code, nil
}

// Redeem consumes a code and returns the identity it was issued for. Any
// failure to match — including a store error — is ErrHandoffInvalid to the
// caller; store errors are logged (never with the code) and still refuse.
func (s *HandoffService) Redeem(ctx context.Context, audience, code string) (*HandoffIdentity, error) {
	if !s.AudienceEnabled(audience) || code == "" {
		return nil, ErrHandoffInvalid
	}
	raw, ok, err := s.store.ConsumeHandoffCode(ctx, db.HashHandoffCode(code), audience)
	if err != nil {
		log.Printf("handoff redeem: store error: %v", err)
		return nil, ErrHandoffInvalid
	}
	if !ok {
		return nil, ErrHandoffInvalid
	}
	var id HandoffIdentity
	if err := json.Unmarshal(raw, &id); err != nil || id.UserID == "" {
		log.Printf("handoff redeem: unreadable identity snapshot")
		return nil, ErrHandoffInvalid
	}
	if id.Roles == nil {
		id.Roles = []string{}
	}
	return &id, nil
}

// Audit records a handoff event in the user's audit trail. Failures are logged
// and swallowed: a missing audit row must not block a sign-in. details never
// includes the code.
func (s *HandoffService) Audit(ctx context.Context, username, action, audience string) {
	err := s.store.InsertAuditLog(ctx, db.AuditInput{
		TargetUsername: username,
		ActorUsername:  username,
		Action:         action,
		ResourceType:   strPtr("auth_handoff"),
		ResourceName:   &audience,
	})
	if err != nil {
		log.Printf("handoff audit: %v", err)
	}
}

func strPtr(s string) *string { return &s }

// PurgeLoop deletes expired codes every interval until ctx is cancelled.
func (s *HandoffService) PurgeLoop(ctx context.Context, interval time.Duration) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if n, err := s.store.PurgeHandoffCodes(ctx, time.Hour); err != nil {
				log.Printf("handoff purge: %v", err)
			} else if n > 0 {
				log.Printf("handoff purge: removed %d expired code(s)", n)
			}
		}
	}
}
