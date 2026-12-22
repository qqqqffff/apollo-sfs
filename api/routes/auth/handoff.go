package auth

import (
	"errors"
	"log"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"apollo-sfs.com/api/routes/services"
)

// HandoffHandler implements the "sign in on Apollo SFS, then return to a
// sub-application" endpoints. See docs/auth_handoff.md.
type HandoffHandler struct {
	svc *services.HandoffService
	// appOrigin is the scheme://host of APP_BASE_URL — the only Origin a
	// browser may send to the code-issuing endpoint.
	appOrigin string
}

// NewHandoffHandler builds the handler. appBaseURL is APP_BASE_URL.
func NewHandoffHandler(svc *services.HandoffService, appBaseURL string) *HandoffHandler {
	return &HandoffHandler{svc: svc, appOrigin: strings.TrimRight(appBaseURL, "/")}
}

type handoffRequest struct {
	Audience string `json:"audience" binding:"required"`
}

// Create handles POST /api/v1/auth/handoff (RequireAuth).
//
// It mints a 60-second, single-use code for the signed-in user and the named
// audience. Only the code's hash is stored. The response is the code; the
// frontend appends it to the sub-application's validated return URL.
//
// The session cookie is SameSite=Strict, but "same site" includes every
// subdomain of the registrable domain — a page on budjit.<domain> could still
// make a cookie-carrying request here — so a browser-supplied Origin must be
// exactly Apollo's own. Requests with no Origin (native apps, curl with a
// bearer token) are not browser CSRF vectors and pass.
func (h *HandoffHandler) Create(c *gin.Context) {
	c.Header("Cache-Control", "no-store")

	if origin := c.GetHeader("Origin"); origin != "" && origin != h.appOrigin {
		c.JSON(http.StatusForbidden, gin.H{"error": "forbidden"})
		return
	}

	var req handoffRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "audience is required"})
		return
	}
	if !h.svc.AudienceEnabled(req.Audience) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "unknown audience"})
		return
	}

	userID := c.GetString("userID")
	username := c.GetString("username")
	if userID == "" || username == "" {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "unauthorized"})
		return
	}
	roles, _ := c.Get("roles")
	roleList, _ := roles.([]string)

	code, err := h.svc.Issue(c.Request.Context(), req.Audience, services.HandoffIdentity{
		UserID:   userID,
		Username: username,
		Roles:    roleList,
	})
	if err != nil {
		log.Printf("handoff create: %v", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "could not create handoff code"})
		return
	}
	h.svc.Audit(c.Request.Context(), username, "auth.handoff_issued", req.Audience)
	c.JSON(http.StatusOK, gin.H{"code": code})
}

type handoffRedeemRequest struct {
	Code     string `json:"code" binding:"required"`
	Audience string `json:"audience" binding:"required"`
}

// Redeem handles POST /api/v1/auth/handoff/redeem. Server-to-server only: the
// sub-application's backend authenticates with the shared secret in
// X-Handoff-Secret. It is deliberately not reachable through the public nginx
// (nginx/conf.d/apollo-sfs.conf answers 404) — callers use the overlay network.
//
// Every failure after the request is well-formed is the same 401, so a caller
// learns nothing about why a code or secret was refused. When no audience has a
// secret configured the endpoint does not exist (404).
func (h *HandoffHandler) Redeem(c *gin.Context) {
	c.Header("Cache-Control", "no-store")

	if !h.svc.Enabled() {
		c.String(http.StatusNotFound, "404 page not found")
		return
	}

	var req handoffRedeemRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request"})
		return
	}
	if !h.svc.SecretMatches(req.Audience, c.GetHeader("X-Handoff-Secret")) {
		// Neither the secret nor the code is ever logged.
		log.Printf("handoff redeem: rejected request from %s (bad secret)", c.ClientIP())
		c.JSON(http.StatusUnauthorized, gin.H{"error": "unauthorized"})
		return
	}

	id, err := h.svc.Redeem(c.Request.Context(), req.Audience, req.Code)
	if err != nil {
		if !errors.Is(err, services.ErrHandoffInvalid) {
			log.Printf("handoff redeem: %v", err)
		}
		log.Printf("handoff redeem: rejected request from %s (code not redeemable)", c.ClientIP())
		c.JSON(http.StatusUnauthorized, gin.H{"error": "unauthorized"})
		return
	}
	h.svc.Audit(c.Request.Context(), id.Username, "auth.handoff_redeemed", req.Audience)
	c.JSON(http.StatusOK, id)
}
