package sfs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"apollo-sfs.com/api/db"
	"apollo-sfs.com/api/models"
	"apollo-sfs.com/api/routes/middleware"
	"apollo-sfs.com/api/routes/services"
)

// APIKeyManager is the subset of *services.APIKeyService behind the
// /api/v1/sfs/api-key/* routes, where a key manages itself.
type APIKeyManager interface {
	RotateSelf(ctx context.Context, v *services.VerifyResult) (*services.RotatedKey, error)
	SetDisabledSelf(ctx context.Context, v *services.VerifyResult, disabled bool) (*models.APIKey, error)
	UpdateSelf(ctx context.Context, key *models.APIKey, userID string, in services.KeySettings) (*models.APIKey, error)
}

var _ APIKeyManager = (*services.APIKeyService)(nil)

// SetKeyManager enables the /api-key/* routes.
func (h *Handler) SetKeyManager(m APIKeyManager) { h.mgr = m }

func (h *Handler) verifyResult(c *gin.Context) (*services.VerifyResult, bool) {
	raw, _ := c.Get(middleware.CtxAPIKeyVerify)
	v, ok := raw.(*services.VerifyResult)
	if !ok || v == nil || h.mgr == nil {
		c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{"error": "invalid api key context"})
		return nil, false
	}
	return v, true
}

func writeKeyError(c *gin.Context, err error) {
	var verr *services.APIKeyValidationError
	switch {
	case errors.As(err, &verr):
		c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"error": err.Error()})
	case errors.Is(err, services.ErrAPIKeyDisabled),
		errors.Is(err, services.ErrAPIKeyWebDisabled),
		errors.Is(err, services.ErrAPIKeyRetiredSecret),
		errors.Is(err, services.ErrAPIKeyDriveAccess):
		c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": err.Error()})
	case errors.Is(err, services.ErrAPIKeyNotFound), errors.Is(err, services.ErrAPIKeyRevoked):
		c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "invalid api key"})
	default:
		_ = c.Error(err)
		c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{"error": "api key operation failed"})
	}
}

func (h *Handler) auditKey(c *gin.Context, v *services.VerifyResult, action string) {
	resourceType := "api_key"
	name := v.Key.Name
	if err := h.pool.InsertAuditLog(c.Request.Context(), db.AuditInput{
		TargetUsername: v.User.Username,
		ActorUsername:  v.User.Username,
		Action:         action,
		ResourceType:   &resourceType,
		ResourceID:     uuidPtrOrNil(v.Key.ID),
		ResourceName:   &name,
	}); err != nil {
		_ = c.Error(fmt.Errorf("audit %s: %w", action, err))
	}
}

// ── /api-key/rotate ───────────────────────────────────────────────────────────

// RotateKey is POST /api/v1/sfs/api-key/rotate. Rotates the key in the
// Authorization header: the response carries the new raw key (shown once)
// and the previous secret's expiry window. Requires the key's current secret.
func (h *Handler) RotateKey(c *gin.Context) {
	v, ok := h.verifyResult(c)
	if !ok {
		return
	}
	rotated, err := h.mgr.RotateSelf(c.Request.Context(), v)
	if err != nil {
		writeKeyError(c, err)
		return
	}
	// The secret that authenticated this request is now the retired one.
	if rotated.PreviousValidUntil != nil {
		c.Header(middleware.APIKeyWarningHeader, services.FormatKeyWarning(*rotated.PreviousValidUntil, time.Now()))
	}
	h.auditKey(c, v, "sfs.api_key.rotate")
	c.JSON(http.StatusOK, services.NewRotationResponse(rotated))
}

// ── /api-key/enable, /api-key/disable ─────────────────────────────────────────

// DisableKey is POST /api/v1/sfs/api-key/disable: pauses the key in the
// Authorization header. It can be resumed with /enable.
func (h *Handler) DisableKey(c *gin.Context) { h.setKeyDisabled(c, true) }

// EnableKey is POST /api/v1/sfs/api-key/enable: resumes the (paused) key in
// the Authorization header — unless it was paused from the website, which
// only the website can undo.
func (h *Handler) EnableKey(c *gin.Context) { h.setKeyDisabled(c, false) }

func (h *Handler) setKeyDisabled(c *gin.Context, disabled bool) {
	v, ok := h.verifyResult(c)
	if !ok {
		return
	}
	k, err := h.mgr.SetDisabledSelf(c.Request.Context(), v, disabled)
	if err != nil {
		writeKeyError(c, err)
		return
	}
	action := "sfs.api_key.enable"
	if disabled {
		action = "sfs.api_key.disable"
	}
	h.auditKey(c, v, action)
	c.JSON(http.StatusOK, gin.H{
		"id":           k.ID,
		"enabled":      k.DisabledAt == nil,
		"disabled_at":  k.DisabledAt,
		"disabled_via": k.DisabledVia,
	})
}

// ── /api-key/info ─────────────────────────────────────────────────────────────

// KeyInfo is the GET/POST /api-key/info body.
type KeyInfo struct {
	ID              uuid.UUID        `json:"id"`
	Name            string           `json:"name"`
	KeyPrefix       string           `json:"key_prefix"`
	SecretStatus    string           `json:"secret_status"` // "current" | "retired"
	Enabled         bool             `json:"enabled"`
	DisabledVia     *string          `json:"disabled_via"`
	Scopes          []KeyInfoScope   `json:"scopes"`
	RateLimitPerMin int              `json:"rate_limit_per_min"`
	RateLimitBounds Bounds           `json:"rate_limit_bounds"`
	RotationDays    int              `json:"rotation_days"`
	RotationBounds  Bounds           `json:"rotation_bounds"`
	LastRotatedAt   time.Time        `json:"last_rotated_at"`
	NextRotationAt  *time.Time       `json:"next_rotation_at"`
	Notifications   KeyNotifications `json:"notifications"`
	CreatedAt       time.Time        `json:"created_at"`
	LastUsedAt      *time.Time       `json:"last_used_at"`
}

// Bounds is an inclusive [min, max] an editable number must stay within.
type Bounds struct {
	Min int `json:"min"`
	Max int `json:"max"`
}

// KeyNotifications are the owner's email opt-ins for the key.
type KeyNotifications struct {
	Rotation       bool `json:"rotation"`
	WeeklyUsage    bool `json:"weekly_usage"`
	RateLimitAlert bool `json:"rate_limit_alert"`
}

// KeyInfoScope is one path's grant: the operations allowed under it and the
// storage node + speed its new folders/uploads land on. Pinned says whether
// the key pins that drive (false: derived from the path's folder, else the
// primary drive).
type KeyInfoScope struct {
	PathPrefix  string       `json:"path_prefix"`
	Operations  []string     `json:"operations"`
	StorageNode *StorageNode `json:"storage_node"`
	Speed       string       `json:"speed,omitempty"` // "fast" | "standard"
	Pinned      bool         `json:"pinned"`
}

// StorageNode identifies a storage server.
type StorageNode struct {
	ID   uuid.UUID `json:"id"`
	Name string    `json:"name"`
}

func speedOf(driveType string) string {
	if driveType == "nvme" {
		return "fast"
	}
	return "standard"
}

// GetKeyInfo is GET /api/v1/sfs/api-key/info: the key in the Authorization
// header's settings. Works for a paused key and a retired secret.
func (h *Handler) GetKeyInfo(c *gin.Context) {
	v, ok := h.verifyResult(c)
	if !ok {
		return
	}
	info, err := h.buildKeyInfo(c.Request.Context(), v, v.Key)
	if err != nil {
		writeKeyError(c, err)
		return
	}
	c.JSON(http.StatusOK, info)
}

func (h *Handler) userDrives(ctx context.Context, user *models.User) ([]db.UserDriveInfo, error) {
	userID, err := h.pool.ResolveUserID(ctx, user.Username)
	if err != nil {
		return nil, err
	}
	return h.pool.GetUserDrives(ctx, user.Username, userID.String())
}

func (h *Handler) buildKeyInfo(ctx context.Context, v *services.VerifyResult, key *models.APIKey) (*KeyInfo, error) {
	drives, err := h.userDrives(ctx, v.User)
	if err != nil {
		return nil, fmt.Errorf("load drives: %w", err)
	}
	byID := make(map[uuid.UUID]db.UserDriveInfo, len(drives))
	var primary *db.UserDriveInfo
	for i, d := range drives {
		byID[d.DriveID] = d
		if d.IsPrimary && primary == nil {
			primary = &drives[i]
		}
	}

	// Group scope rows by (path, pinned drive) into one object per path.
	type groupKey struct {
		path  string
		drive uuid.UUID
	}
	groups := map[groupKey]*KeyInfoScope{}
	var order []groupKey
	for _, sc := range key.Scopes {
		gk := groupKey{path: sc.PathPrefix}
		if sc.DriveID != nil {
			gk.drive = *sc.DriveID
		}
		g, ok := groups[gk]
		if !ok {
			g = &KeyInfoScope{PathPrefix: sc.PathPrefix, Operations: []string{}}
			if sc.DriveID != nil {
				g.Pinned = true
				if d, ok := byID[*sc.DriveID]; ok {
					g.StorageNode = &StorageNode{ID: d.ServerID, Name: d.ServerName}
					g.Speed = speedOf(d.DriveType)
				}
			} else if d := h.effectiveDrive(ctx, v.User, sc.PathPrefix, byID, primary); d != nil {
				g.StorageNode = &StorageNode{ID: d.ServerID, Name: d.ServerName}
				g.Speed = speedOf(d.DriveType)
			}
			groups[gk] = g
			order = append(order, gk)
		}
		g.Operations = append(g.Operations, sc.Operation)
	}
	scopes := make([]KeyInfoScope, 0, len(order))
	for _, gk := range order {
		g := groups[gk]
		sort.Strings(g.Operations)
		scopes = append(scopes, *g)
	}

	status := "current"
	if v.Retired {
		status = "retired"
	}
	return &KeyInfo{
		ID:              key.ID,
		Name:            key.Name,
		KeyPrefix:       key.KeyPrefix,
		SecretStatus:    status,
		Enabled:         key.DisabledAt == nil,
		DisabledVia:     key.DisabledVia,
		Scopes:          scopes,
		RateLimitPerMin: key.RateLimitPerMin,
		RateLimitBounds: Bounds{Min: services.MinRateLimitPerMin, Max: services.MaxRateLimitPerMin},
		RotationDays:    key.RotationIntervalDays,
		RotationBounds:  Bounds{Min: 0, Max: services.MaxRotationIntervalDays},
		LastRotatedAt:   key.RotatedAt,
		NextRotationAt:  key.NextRotationAt,
		Notifications: KeyNotifications{
			Rotation:       key.NotifyOnRotation,
			WeeklyUsage:    key.WeeklyUsageEmail,
			RateLimitAlert: key.RateLimitAlert,
		},
		CreatedAt:  key.CreatedAt,
		LastUsedAt: key.LastUsedAt,
	}, nil
}

// effectiveDrive is the drive an unpinned path's files live on: its folder's
// drive when the folder exists and has one, else the primary drive.
func (h *Handler) effectiveDrive(ctx context.Context, user *models.User, path string, byID map[uuid.UUID]db.UserDriveInfo, primary *db.UserDriveInfo) *db.UserDriveInfo {
	if folder := h.folderForPrefix(ctx, user, path); folder != nil && folder.DriveID != nil {
		if d, ok := byID[*folder.DriveID]; ok {
			return &d
		}
	}
	return primary
}

// folderForPrefix resolves a scope prefix to its folder, or nil when the
// prefix is the root, invalid, or does not exist yet.
func (h *Handler) folderForPrefix(ctx context.Context, user *models.User, path string) *models.Folder {
	prefix, err := ParsePrefix(path)
	if err != nil || len(prefix.Segments) == 0 {
		return nil
	}
	userID, err := h.pool.ResolveUserID(ctx, user.Username)
	if err != nil {
		return nil
	}
	q, tx, err := h.pool.ForUser(ctx, userID)
	if err != nil {
		return nil
	}
	defer func() { _ = tx.Rollback() }()
	id, err := LookupFolderByPath(ctx, q, userID, prefix.Segments)
	if err != nil || id == nil {
		return nil
	}
	f, err := q.GetFolderByID(ctx, *id)
	if err != nil {
		return nil
	}
	return f
}

// updateKeyInfoRequest is the POST /api-key/info body. Every field is
// optional; absent fields keep their current value. id, key_prefix and
// last_rotated_at are read-only and rejected if they differ.
type updateKeyInfoRequest struct {
	ID              *uuid.UUID             `json:"id"`
	KeyPrefix       *string                `json:"key_prefix"`
	LastRotatedAt   *time.Time             `json:"last_rotated_at"`
	Name            *string                `json:"name"`
	Scopes          *[]updateKeyInfoScope  `json:"scopes"`
	RateLimitPerMin *int                   `json:"rate_limit_per_min"`
	RotationDays    *int                   `json:"rotation_days"`
	Notifications   *updateKeyNotification `json:"notifications"`
}

type updateKeyInfoScope struct {
	PathPrefix string   `json:"path_prefix"`
	Operations []string `json:"operations"`
	// StorageNode is a server id or name; Speed is "fast" or "standard". Give
	// either or both to pin the drive; omit both (or send pinned:false) to
	// follow the folder's drive / primary drive.
	StorageNode *storageNodeRef `json:"storage_node"`
	Speed       string          `json:"speed"`
	Pinned      *bool           `json:"pinned"`
}

// storageNodeRef accepts either "name-or-id" or {"id": …, "name": …} (the
// GET shape), so a GET body can be posted straight back.
type storageNodeRef struct{ value string }

func (r *storageNodeRef) UnmarshalJSON(b []byte) error {
	s := strings.TrimSpace(string(b))
	if s == "null" {
		return nil
	}
	if strings.HasPrefix(s, "\"") {
		r.value = strings.Trim(s, "\"")
		return nil
	}
	var obj struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	if err := json.Unmarshal(b, &obj); err != nil {
		return fmt.Errorf("storage_node must be a server id/name or {id, name}")
	}
	r.value = obj.ID
	if r.value == "" {
		r.value = obj.Name
	}
	return nil
}

type updateKeyNotification struct {
	Rotation       *bool `json:"rotation"`
	WeeklyUsage    *bool `json:"weekly_usage"`
	RateLimitAlert *bool `json:"rate_limit_alert"`
}

// UpdateKeyInfo is POST /api/v1/sfs/api-key/info: partially updates the key
// in the Authorization header. Requires the current secret of an enabled
// key. Scope storage nodes/speeds must be ones the owner has an allocation
// on; rate limit and rotation days must stay within the bounds GET reports.
func (h *Handler) UpdateKeyInfo(c *gin.Context) {
	v, ok := h.verifyResult(c)
	if !ok {
		return
	}
	if v.Retired {
		writeKeyError(c, services.ErrAPIKeyRetiredSecret)
		return
	}
	if v.Disabled {
		writeKeyError(c, services.ErrAPIKeyDisabled)
		return
	}
	var req updateKeyInfoRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	key := v.Key
	switch {
	case req.ID != nil && *req.ID != key.ID:
		c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"error": "id is not editable"})
		return
	case req.KeyPrefix != nil && *req.KeyPrefix != key.KeyPrefix:
		c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"error": "key_prefix is not editable; use /api-key/rotate"})
		return
	case req.LastRotatedAt != nil && !req.LastRotatedAt.Equal(key.RotatedAt):
		c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"error": "last_rotated_at is not editable; use /api-key/rotate"})
		return
	}

	settings := services.SettingsOf(key)
	if req.Name != nil {
		settings.Name = *req.Name
	}
	if req.RateLimitPerMin != nil {
		if *req.RateLimitPerMin < services.MinRateLimitPerMin || *req.RateLimitPerMin > services.MaxRateLimitPerMin {
			c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"error": fmt.Sprintf(
				"rate_limit_per_min must be between %d and %d", services.MinRateLimitPerMin, services.MaxRateLimitPerMin)})
			return
		}
		settings.RateLimitPerMin = *req.RateLimitPerMin
	}
	if req.RotationDays != nil {
		settings.RotationDays = *req.RotationDays // range checked by the service
	}
	if n := req.Notifications; n != nil {
		if n.Rotation != nil {
			settings.NotifyOnRotation = *n.Rotation
		}
		if n.WeeklyUsage != nil {
			settings.WeeklyUsageEmail = *n.WeeklyUsage
		}
		if n.RateLimitAlert != nil {
			settings.RateLimitAlert = *n.RateLimitAlert
		}
	}
	if req.Scopes != nil {
		scopes, status, err := h.resolveInfoScopes(c.Request.Context(), v.User, *req.Scopes)
		if err != nil {
			c.AbortWithStatusJSON(status, gin.H{"error": err.Error()})
			return
		}
		settings.Scopes = scopes
	}

	ownerUUID, err := h.ownerID(c, v.User)
	if err != nil {
		return
	}
	updated, err := h.mgr.UpdateSelf(c.Request.Context(), key, ownerUUID.String(), settings)
	if err != nil {
		writeKeyError(c, err)
		return
	}
	h.auditKey(c, v, "sfs.api_key.update")
	info, err := h.buildKeyInfo(c.Request.Context(), v, updated)
	if err != nil {
		writeKeyError(c, err)
		return
	}
	c.JSON(http.StatusOK, info)
}

// resolveInfoScopes turns the POST scope objects into scope rows, resolving
// storage_node/speed to one of the owner's drives. Returns the HTTP status
// to use on error: 403 when the owner has no such drive, 409 when the path
// already exists on a different drive, 400 otherwise.
func (h *Handler) resolveInfoScopes(ctx context.Context, user *models.User, in []updateKeyInfoScope) ([]models.APIKeyScope, int, error) {
	if len(in) == 0 {
		return nil, http.StatusBadRequest, errors.New("scopes: at least one scope is required")
	}
	drives, err := h.userDrives(ctx, user)
	if err != nil {
		return nil, http.StatusInternalServerError, errors.New("could not load storage allocations")
	}
	var primary *db.UserDriveInfo
	for i := range drives {
		if drives[i].IsPrimary {
			primary = &drives[i]
			break
		}
	}
	var out []models.APIKeyScope
	for i, s := range in {
		if len(s.Operations) == 0 {
			return nil, http.StatusBadRequest, fmt.Errorf("scopes[%d]: operations must list at least one of read, write, delete, list", i)
		}
		if s.PathPrefix != "" {
			if _, err := ParsePrefix(s.PathPrefix); err != nil {
				return nil, http.StatusBadRequest, fmt.Errorf("scopes[%d].path_prefix: %v", i, err)
			}
		}
		var driveID *uuid.UUID
		node := ""
		if s.StorageNode != nil {
			node = s.StorageNode.value
		}
		if (s.Pinned == nil || *s.Pinned) && (node != "" || s.Speed != "") {
			d, status, err := pickDrive(drives, node, s.Speed)
			if err != nil {
				return nil, status, fmt.Errorf("scopes[%d]: %v", i, err)
			}
			// A path that already exists lives on its folder's drive; the pin
			// can only steer folders the key creates.
			if f := h.folderForPrefix(ctx, user, s.PathPrefix); f != nil {
				current := primary
				if f.DriveID != nil {
					for j := range drives {
						if drives[j].DriveID == *f.DriveID {
							current = &drives[j]
						}
					}
				}
				if current != nil && current.DriveID != d.DriveID {
					return nil, http.StatusConflict, fmt.Errorf(
						"scopes[%d]: %q already exists on %s (%s); migrate the folder from the website to change its storage",
						i, s.PathPrefix, current.ServerName, speedOf(current.DriveType))
				}
			}
			id := d.DriveID
			driveID = &id
		}
		seen := map[string]bool{}
		for _, op := range s.Operations {
			op = strings.ToLower(strings.TrimSpace(op))
			switch op {
			case "read", "write", "delete", "list":
			default:
				return nil, http.StatusBadRequest, fmt.Errorf("scopes[%d]: invalid operation %q (want read, write, delete or list)", i, op)
			}
			if seen[op] {
				continue
			}
			seen[op] = true
			out = append(out, models.APIKeyScope{Operation: op, PathPrefix: s.PathPrefix, DriveID: driveID})
		}
	}
	return out, http.StatusOK, nil
}

// pickDrive finds the owner's one drive matching node (server id or name,
// case-insensitive) and speed ("fast"/"standard", or "nvme"/"hdd").
func pickDrive(drives []db.UserDriveInfo, node, speed string) (*db.UserDriveInfo, int, error) {
	wantType := ""
	switch strings.ToLower(strings.TrimSpace(speed)) {
	case "":
	case "fast", "nvme":
		wantType = "nvme"
	case "standard", "hdd":
		wantType = "hdd"
	default:
		return nil, http.StatusBadRequest, fmt.Errorf("speed must be \"fast\" or \"standard\"")
	}
	node = strings.TrimSpace(node)
	var matches []*db.UserDriveInfo
	for i := range drives {
		d := &drives[i]
		if node != "" && !strings.EqualFold(d.ServerID.String(), node) && !strings.EqualFold(d.ServerName, node) {
			continue
		}
		if wantType != "" && d.DriveType != wantType {
			continue
		}
		matches = append(matches, d)
	}
	switch len(matches) {
	case 0:
		desc := strings.TrimSpace(strings.Join([]string{node, speed}, " "))
		return nil, http.StatusForbidden, fmt.Errorf("you don't have access to storage %q", desc)
	case 1:
		return matches[0], http.StatusOK, nil
	default:
		return nil, http.StatusBadRequest, errors.New("storage_node and speed match more than one of your drives; give both")
	}
}

// ownerID resolves the Keycloak subject UUID behind an API-key request's user
// (the id every files/folders row and RLS policy is keyed by), answering the
// request itself when it can't. The account name is NOT that id once an
// account has been renamed.
func (h *Handler) ownerID(c *gin.Context, user *models.User) (uuid.UUID, error) {
	id, err := h.pool.ResolveUserID(c.Request.Context(), user.Username)
	if err == nil {
		return id, nil
	}
	if errors.Is(err, db.ErrUserIDUnknown) {
		c.AbortWithStatusJSON(http.StatusConflict, gin.H{"error": "this account has been renamed and must sign in to the website once before its API keys can be used"})
		return uuid.Nil, err
	}
	_ = c.Error(err)
	c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{"error": "could not resolve the account"})
	return uuid.Nil, err
}
