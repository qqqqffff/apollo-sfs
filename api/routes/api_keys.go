package routes

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"apollo-sfs.com/api/models"
	"apollo-sfs.com/api/routes/services"
)

// apiKeySettingsRequest is the body of create and update: the key's full
// settings (update replaces every field).
type apiKeySettingsRequest struct {
	Name   string               `json:"name"   binding:"required"`
	Scopes []apiKeyScopeRequest `json:"scopes" binding:"required,min=1,dive"`
	// RotationDays: "rotates in N days from today"; 0 = never. Max 365 is
	// also enforced service-side (services.MaxRotationIntervalDays).
	RotationDays     int  `json:"rotation_days"      binding:"min=0,max=365"`
	RateLimitPerMin  int  `json:"rate_limit_per_min" binding:"omitempty,min=1,max=1000"`
	NotifyOnRotation bool `json:"notify_on_rotation"`
	WeeklyUsageEmail bool `json:"weekly_usage_email"`
	RateLimitAlert   bool `json:"rate_limit_alert"`
}

type apiKeyScopeRequest struct {
	Operation  string `json:"operation"   binding:"required,oneof=read write delete list"`
	PathPrefix string `json:"path_prefix"`
	// DriveID optionally pins the storage node + speed this scope's new
	// folders/uploads land on. Must be one of the caller's drives.
	DriveID *uuid.UUID `json:"drive_id"`
}

func (r apiKeySettingsRequest) settings() services.KeySettings {
	scopes := make([]models.APIKeyScope, 0, len(r.Scopes))
	for _, s := range r.Scopes {
		scopes = append(scopes, models.APIKeyScope{
			Operation:  s.Operation,
			PathPrefix: s.PathPrefix,
			DriveID:    s.DriveID,
		})
	}
	return services.KeySettings{
		Name:             r.Name,
		Scopes:           scopes,
		RateLimitPerMin:  r.RateLimitPerMin,
		RotationDays:     r.RotationDays,
		NotifyOnRotation: r.NotifyOnRotation,
		WeeklyUsageEmail: r.WeeklyUsageEmail,
		RateLimitAlert:   r.RateLimitAlert,
	}
}

type createAPIKeyResponse struct {
	RawKey string         `json:"raw_key"`
	Key    *models.APIKey `json:"key"`
}

// writeAPIKeyError maps services API key errors onto HTTP statuses.
func writeAPIKeyError(c *gin.Context, err error) {
	var verr *services.APIKeyValidationError
	switch {
	case errors.As(err, &verr):
		c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"error": err.Error()})
	case errors.Is(err, services.ErrAPIKeyNotFound):
		c.AbortWithStatusJSON(http.StatusNotFound, gin.H{"error": "api key not found"})
	case errors.Is(err, services.ErrAPIKeyRevoked):
		c.AbortWithStatusJSON(http.StatusConflict, gin.H{"error": "api key is revoked"})
	case errors.Is(err, services.ErrAPIKeyDriveAccess),
		errors.Is(err, services.ErrAPIKeyDisabled),
		errors.Is(err, services.ErrAPIKeyWebDisabled),
		errors.Is(err, services.ErrAPIKeyRetiredSecret):
		c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": err.Error()})
	default:
		_ = c.Error(err)
		c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{"error": "api key operation failed"})
	}
}

// premiumKeyOwner is the shared preamble of every key-management handler:
// API keys configured, caller loaded and premium-or-admin, and the caller's
// Keycloak sub parsed for RLS.
func (h *Handler) premiumKeyOwner(c *gin.Context) (*models.User, uuid.UUID, bool) {
	if h.apiKeys == nil {
		c.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{"error": "api keys not configured"})
		return nil, uuid.Nil, false
	}
	user, ok := h.loadCurrentUser(c)
	if !ok {
		return nil, uuid.Nil, false
	}
	if !(user.IsPremium || user.IsAdmin) {
		c.AbortWithStatusJSON(http.StatusPaymentRequired, gin.H{"error": "premium tier required"})
		return nil, uuid.Nil, false
	}
	userID, err := uuid.Parse(c.GetString("userID"))
	if err != nil {
		c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{"error": "invalid user id"})
		return nil, uuid.Nil, false
	}
	return user, userID, true
}

func keyIDParam(c *gin.Context) (uuid.UUID, bool) {
	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"error": "invalid key id"})
		return uuid.Nil, false
	}
	return id, true
}

// CreateAPIKey is POST /api/v1/me/api-keys.
// Premium-or-admin only; non-premium callers receive 402 so the UI can
// route them to the upgrade page.
func (h *Handler) CreateAPIKey(c *gin.Context) {
	user, userID, ok := h.premiumKeyOwner(c)
	if !ok {
		return
	}
	var req apiKeySettingsRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	issued, err := h.apiKeys.Issue(c.Request.Context(), userID, services.IssueInput{
		Username:    user.Username,
		UserID:      userID.String(),
		KeySettings: req.settings(),
	})
	if err != nil {
		writeAPIKeyError(c, err)
		return
	}
	c.JSON(http.StatusCreated, createAPIKeyResponse{
		RawKey: issued.RawKey,
		Key:    issued.Key,
	})
}

// UpdateAPIKey is PATCH /api/v1/me/api-keys/:id. Full-replace semantics —
// every setting is overwritten from the request body. rotation_days only
// moves the rotation date when it differs from the key's current value (a
// new value counts from today). The secret never changes here; see
// RotateAPIKey.
func (h *Handler) UpdateAPIKey(c *gin.Context) {
	user, userID, ok := h.premiumKeyOwner(c)
	if !ok {
		return
	}
	id, ok := keyIDParam(c)
	if !ok {
		return
	}
	var req apiKeySettingsRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	updated, err := h.apiKeys.Update(c.Request.Context(), userID, id, services.UpdateInput{
		Username:    user.Username,
		UserID:      userID.String(),
		KeySettings: req.settings(),
	})
	if err != nil {
		writeAPIKeyError(c, err)
		return
	}
	c.JSON(http.StatusOK, updated)
}

// RotateAPIKey is POST /api/v1/me/api-keys/:id/rotate. Mints a new secret
// (returned once, like issuance); the old one keeps working for the owner's
// grace window (Profile → API key rotation), or stops at once if the key is
// paused.
func (h *Handler) RotateAPIKey(c *gin.Context) {
	user, userID, ok := h.premiumKeyOwner(c)
	if !ok {
		return
	}
	id, ok := keyIDParam(c)
	if !ok {
		return
	}
	rotated, err := h.apiKeys.Rotate(c.Request.Context(), userID, id, user.Username)
	if err != nil {
		writeAPIKeyError(c, err)
		return
	}
	c.JSON(http.StatusOK, services.NewRotationResponse(rotated))
}

type setAPIKeyDisabledRequest struct {
	Disabled *bool `json:"disabled" binding:"required"`
}

// SetAPIKeyDisabled is PUT /api/v1/me/api-keys/:id/disabled — the pause /
// resume button, and the target of the rotation email's "disable" link.
func (h *Handler) SetAPIKeyDisabled(c *gin.Context) {
	user, userID, ok := h.premiumKeyOwner(c)
	if !ok {
		return
	}
	id, ok := keyIDParam(c)
	if !ok {
		return
	}
	var req setAPIKeyDisabledRequest
	if err := c.ShouldBindJSON(&req); err != nil || req.Disabled == nil {
		c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"error": "disabled is required"})
		return
	}
	k, err := h.apiKeys.SetDisabled(c.Request.Context(), userID, id, user.Username, *req.Disabled)
	if err != nil {
		writeAPIKeyError(c, err)
		return
	}
	c.JSON(http.StatusOK, k)
}

// GetAPIKeyUsage is GET /api/v1/me/api-keys/:id/usage?window=15m|30m|1h|12h|24h|48h —
// the info panel's invocation graph (reads/writes/deletes per bucket).
func (h *Handler) GetAPIKeyUsage(c *gin.Context) {
	user, userID, ok := h.premiumKeyOwner(c)
	if !ok {
		return
	}
	id, ok := keyIDParam(c)
	if !ok {
		return
	}
	window := c.DefaultQuery("window", "1h")
	points, w, err := h.apiKeys.UsageSeries(c.Request.Context(), userID, id, user.Username, window)
	if err != nil {
		writeAPIKeyError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"window":       window,
		"step_seconds": int(w.Step.Seconds()),
		"points":       points,
	})
}

type updateAPIKeyGraceRequest struct {
	Days *int `json:"api_key_grace_days" binding:"required"`
}

// UpdateAPIKeyGracePreference is PUT /api/v1/me/preferences/api-key-grace:
// how long a rotated-out API key secret keeps working (0 = immediately, max
// 30 days). Premium-only (registered in the premium group).
func (h *Handler) UpdateAPIKeyGracePreference(c *gin.Context) {
	var req updateAPIKeyGraceRequest
	if err := c.ShouldBindJSON(&req); err != nil || req.Days == nil {
		c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"error": "api_key_grace_days is required"})
		return
	}
	if *req.Days < 0 || *req.Days > services.MaxAPIKeyGraceDays {
		c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"error": "api_key_grace_days must be between 0 and 30"})
		return
	}
	prefs, err := h.queries.SetAPIKeyGraceDays(c.Request.Context(), c.GetString("username"), *req.Days)
	if err != nil {
		_ = c.Error(err)
		c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{"error": "could not save preferences"})
		return
	}
	c.JSON(http.StatusOK, prefs)
}

// listAPIKeyEntry is the shape returned by ListAPIKeys. MatchingOperations
// is populated per-key when the caller passes ?path=... — an optional path
// filter showing which existing keys already cover the given prefix.
type listAPIKeyEntry struct {
	models.APIKey
	MatchingOperations []string `json:"matching_operations,omitempty"`
}

// ListAPIKeys is GET /api/v1/me/api-keys[?path=<prefix>].
func (h *Handler) ListAPIKeys(c *gin.Context) {
	if h.apiKeys == nil {
		c.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{"error": "api keys not configured"})
		return
	}
	user, ok := h.loadCurrentUser(c)
	if !ok {
		return
	}
	if !(user.IsPremium || user.IsAdmin) {
		c.JSON(http.StatusOK, gin.H{"items": []listAPIKeyEntry{}})
		return
	}
	userID, err := uuid.Parse(c.GetString("userID"))
	if err != nil {
		c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{"error": "invalid user id"})
		return
	}
	keys, err := h.apiKeys.List(c.Request.Context(), userID, user.Username)
	if err != nil {
		c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{"error": "list failed"})
		return
	}
	path := c.Query("path")
	entries := make([]listAPIKeyEntry, 0, len(keys))
	for _, k := range keys {
		e := listAPIKeyEntry{APIKey: k}
		if path != "" {
			e.MatchingOperations = h.apiKeys.MatchingOperations(k.Scopes, path)
		}
		entries = append(entries, e)
	}
	c.JSON(http.StatusOK, gin.H{"items": entries})
}

// RevokeAPIKey is DELETE /api/v1/me/api-keys/:id.
func (h *Handler) RevokeAPIKey(c *gin.Context) {
	if h.apiKeys == nil {
		c.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{"error": "api keys not configured"})
		return
	}
	user, ok := h.loadCurrentUser(c)
	if !ok {
		return
	}
	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"error": "invalid key id"})
		return
	}
	userID, err := uuid.Parse(c.GetString("userID"))
	if err != nil {
		c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{"error": "invalid user id"})
		return
	}
	if err := h.apiKeys.Revoke(c.Request.Context(), userID, id, user.Username); err != nil {
		if errors.Is(err, services.ErrAPIKeyNotFound) {
			c.AbortWithStatusJSON(http.StatusNotFound, gin.H{"error": "api key not found"})
			return
		}
		c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{"error": "revoke failed"})
		return
	}
	c.Status(http.StatusNoContent)
}

// loadCurrentUser pulls the username from the Gin context (set by
// RequireAuth) and fetches the full *models.User row via the existing
// Querier interface.
func (h *Handler) loadCurrentUser(c *gin.Context) (*models.User, bool) {
	usernameAny, exists := c.Get("username")
	if !exists {
		c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "unauthorized"})
		return nil, false
	}
	username, _ := usernameAny.(string)
	if username == "" {
		c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "unauthorized"})
		return nil, false
	}
	user, err := h.queries.GetUserByUsername(c.Request.Context(), username)
	if err != nil {
		if errors.Is(err, errNotFoundUserSentinel) {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "unauthorized"})
			return nil, false
		}
		c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{"error": "load user"})
		return nil, false
	}
	return user, true
}

// errNotFoundUserSentinel is a placeholder to silence unused-import. The
// real not-found sentinel from db.Queries is sql.ErrNoRows; this branch is
// only here to keep loadCurrentUser monomorphic for the test stub Querier.
var errNotFoundUserSentinel = errors.New("user not found")
