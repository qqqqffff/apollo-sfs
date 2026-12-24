package middleware

import (
	"errors"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"apollo-sfs.com/api/models"
	"apollo-sfs.com/api/routes/services"
)

// APIKeyMiddleware wires the SFS API key chain. It is constructed once at
// startup and shares the underlying APIKeyService with the management
// handlers (/api/v1/me/api-keys) so issuance, listing, and revocation use
// the same code path that Verify reads from.
type APIKeyMiddleware struct {
	svc *services.APIKeyService
}

// NewAPIKeyMiddleware builds a middleware backed by svc.
func NewAPIKeyMiddleware(svc *services.APIKeyService) *APIKeyMiddleware {
	return &APIKeyMiddleware{svc: svc}
}

// Gin context keys populated by RequireAPIKey on success.
const (
	CtxAPIKey       = "apiKey"
	CtxAPIKeyID     = "apiKeyID"
	CtxAPIKeyScopes = "apiKeyScopes"
	CtxAPIKeyUser   = "apiKeyUser"
	// CtxAPIKeyVerify holds the full *services.VerifyResult (retired-secret
	// flag, grace info) for the key-management routes.
	CtxAPIKeyVerify = "apiKeyVerify"
)

// APIKeyWarningHeader is set on every response to a request authenticated
// with a secret that is on borrowed time: a rotated-out secret inside its
// grace window, or a current one past its rotation date.
const APIKeyWarningHeader = "X-API-Key-Warning"

// RequireAPIKey parses `Authorization: Bearer <raw>` and validates the
// token via APIKeyService.Verify. Successful auth populates the Gin
// context with the key, scopes, and the owning user. Unknown, malformed,
// revoked, and expired keys all collapse to 401 to avoid leaking which keys
// exist. A paused key gets 403.
func (m *APIKeyMiddleware) RequireAPIKey() gin.HandlerFunc {
	return m.requireAPIKey(false)
}

// RequireAPIKeyAllowDisabled is RequireAPIKey for the /sfs/api-key routes:
// a paused key still authenticates there so it can be re-enabled (each
// handler decides what a paused key may do).
func (m *APIKeyMiddleware) RequireAPIKeyAllowDisabled() gin.HandlerFunc {
	return m.requireAPIKey(true)
}

func (m *APIKeyMiddleware) requireAPIKey(allowDisabled bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		raw := extractBearer(c)
		if raw == "" {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "missing api key"})
			return
		}
		result, err := m.svc.Verify(c.Request.Context(), raw)
		if err != nil {
			switch {
			case errors.Is(err, services.ErrAPIKeyRotationOverdue):
				// Only reachable after the secret matched, so this leaks
				// nothing to someone without the key.
				c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{
					"error": "api key is overdue for rotation and its grace window has ended; rotate it from the website",
				})
				return
			case errors.Is(err, services.ErrAPIKeyMalformed),
				errors.Is(err, services.ErrAPIKeyNotFound),
				errors.Is(err, services.ErrAPIKeyRevoked),
				errors.Is(err, services.ErrAPIKeyExpired),
				errors.Is(err, services.ErrAPIKeyOwnerNotFound):
				c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "invalid api key"})
				return
			default:
				log.Printf("RequireAPIKey: verify: %v", err)
				c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{"error": "internal error"})
				return
			}
		}
		if result.ValidUntil != nil {
			c.Header(APIKeyWarningHeader, services.FormatKeyWarning(*result.ValidUntil, time.Now()))
		}
		if result.Disabled && !allowDisabled {
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "api key is disabled"})
			return
		}
		c.Set(CtxAPIKey, result.Key)
		c.Set(CtxAPIKeyID, result.Key.ID)
		c.Set(CtxAPIKeyScopes, result.Scopes)
		c.Set(CtxAPIKeyUser, result.User)
		c.Set(CtxAPIKeyVerify, result)
		c.Next()
	}
}

// RequireKeyRateLimit enforces the per-key requests/minute cap set on the
// key (models.APIKey.RateLimitPerMin), separate from the shared per-IP limit
// applied earlier in the chain (mw.RateLimit()). Must run after
// RequireAPIKey, which populates CtxAPIKey. A rejected request is counted in
// the key's usage and may trigger the owner's rate-limit alarm email.
func (m *APIKeyMiddleware) RequireKeyRateLimit() gin.HandlerFunc {
	return func(c *gin.Context) {
		raw, ok := c.Get(CtxAPIKey)
		if !ok {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "missing api key"})
			return
		}
		key, ok := raw.(*models.APIKey)
		if !ok {
			c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{"error": "invalid api key context"})
			return
		}
		if !m.svc.Allow(key.ID, key.RateLimitPerMin) {
			m.svc.OnThrottled(key)
			c.AbortWithStatusJSON(http.StatusTooManyRequests, gin.H{
				"error": "api key rate limit exceeded",
				"limit": key.RateLimitPerMin,
			})
			return
		}
		c.Next()
	}
}

// RecordKeyUsage counts each request that got past authentication and rate
// limiting toward the key's read/write/delete metrics, by route. Must run
// after RequireAPIKey.
func (m *APIKeyMiddleware) RecordKeyUsage() gin.HandlerFunc {
	return func(c *gin.Context) {
		if id, ok := c.Get(CtxAPIKeyID); ok {
			if keyID, ok := id.(uuid.UUID); ok {
				m.svc.RecordUsage(keyID, UsageKindForRoute(c.Request.Method, c.FullPath()))
			}
		}
		c.Next()
	}
}

// UsageKindForRoute classifies an SFS route for the usage graph: object
// writes and moves are writes, deletes are deletes, and everything else
// (get/head/list and reading key info) is a read. Key-management calls that
// change the key (rotate, enable/disable, info POST) count as writes.
func UsageKindForRoute(method, fullPath string) string {
	switch {
	case strings.HasSuffix(fullPath, "/delete"):
		return services.UsageDelete
	case strings.HasSuffix(fullPath, "/put"),
		strings.HasSuffix(fullPath, "/move"),
		strings.Contains(fullPath, "/api-key/") && method != http.MethodGet:
		return services.UsageWrite
	default:
		return services.UsageRead
	}
}

// RequirePremiumAPI asserts the API key's owner is premium or admin.
// Returns 402 Payment Required for free users so clients can show a
// targeted upgrade prompt.
func (m *APIKeyMiddleware) RequirePremiumAPI() gin.HandlerFunc {
	return func(c *gin.Context) {
		raw, ok := c.Get(CtxAPIKeyUser)
		if !ok {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "missing api key"})
			return
		}
		user, ok := raw.(*models.User)
		if !ok {
			c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{"error": "invalid api key context"})
			return
		}
		if !(user.IsPremium || user.IsAdmin) {
			c.AbortWithStatusJSON(http.StatusPaymentRequired, gin.H{"error": "premium tier required"})
			return
		}
		c.Next()
	}
}

// extractBearer reads the token from `Authorization: Bearer <token>`.
func extractBearer(c *gin.Context) string {
	h := c.GetHeader("Authorization")
	if h == "" {
		return ""
	}
	const prefix = "Bearer "
	if !strings.HasPrefix(h, prefix) {
		return ""
	}
	return strings.TrimSpace(h[len(prefix):])
}
