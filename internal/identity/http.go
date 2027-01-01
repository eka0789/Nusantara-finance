package identity

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/rs/zerolog"

	"github.com/nusantara-finance/nusantara-finance/internal/platform/config"
	"github.com/nusantara-finance/nusantara-finance/internal/platform/httpx"
	"github.com/nusantara-finance/nusantara-finance/internal/platform/ratelimit"
)

const principalKey = "identity.principal"

// Handler registers identity endpoints under /api/v1/identity.
type Handler struct {
	service    *Service
	maxBody    int64
	limiter    ratelimit.Limiter
	failClosed bool
	logger     zerolog.Logger
}

func RegisterRoutes(router *gin.RouterGroup, service *Service, maxBody int64, limiter ratelimit.Limiter, rate config.RateLimitConfig, logger zerolog.Logger) {
	h := &Handler{service: service, maxBody: maxBody, limiter: limiter, failClosed: rate.FailClosed, logger: logger}
	identity := router.Group("/identity")
	identity.POST("/register", h.throttle("register"), h.register)
	identity.POST("/login", h.throttle("login"), h.login)
	identity.POST("/refresh", h.throttle("refresh"), h.refresh)
	identity.POST("/oidc/challenge", h.throttle("oidc"), h.oidcChallenge)
	identity.POST("/oidc", h.throttle("oidc"), h.oidc)
	identity.POST("/password-reset/request", h.throttle("password-reset"), h.startReset)
	identity.POST("/password-reset/complete", h.throttle("password-reset"), h.completeReset)
	auth := identity.Group("")
	auth.Use(h.authenticate())
	auth.GET("/me", h.me)
	auth.POST("/logout", h.logout)
	auth.GET("/sessions", h.sessions)
	auth.DELETE("/devices/:deviceID", h.revokeDevice)
	auth.POST("/mfa/enroll", h.enrollMFA)
	auth.POST("/mfa/confirm", h.confirmMFA)
	auth.POST("/roles/assign", h.assignRole)
	auth.GET("/permissions", h.permissions)
	auth.POST("/permissions/grant", h.grantPermission)
	auth.POST("/approvals/:approvalID/decision", h.decideApproval)
}

func (h *Handler) throttle(name string) gin.HandlerFunc {
	return func(c *gin.Context) {
		if h.limiter == nil {
			if h.failClosed {
				httpx.WriteError(c, httpx.ServiceUnavailable("The service is temporarily unavailable."))
				return
			}
			c.Next()
			return
		}
		decision, err := h.limiter.Allow(c.Request.Context(), "identity:"+name+":"+c.ClientIP())
		if err != nil {
			if h.failClosed {
				httpx.WriteError(c, httpx.ServiceUnavailable("The service is temporarily unavailable."))
				return
			}
			c.Next()
			return
		}
		if !decision.Allowed {
			seconds := int(decision.ResetAfter.Seconds())
			if seconds < 1 {
				seconds = 1
			}
			c.Header("Retry-After", strconvI(seconds))
			httpx.WriteError(c, httpx.TooManyRequests(seconds))
			return
		}
		c.Next()
	}
}

func (h *Handler) register(c *gin.Context) {
	var in struct {
		Email    string `json:"email" validate:"required,email,max=254"`
		Password string `json:"password" validate:"required,min=12,max=1024"`
	}
	if e := httpx.DecodeAndValidateJSON(c, &in, h.maxBody); e != nil {
		httpx.WriteError(c, e)
		return
	}
	user, err := h.service.Register(c.Request.Context(), in.Email, in.Password)
	if err != nil {
		h.writeError(c, err)
		return
	}
	httpx.Respond(c, http.StatusCreated, user)
}
func (h *Handler) login(c *gin.Context) {
	var in struct {
		Email             string `json:"email" validate:"required,email,max=254"`
		Password          string `json:"password" validate:"required,min=1,max=1024"`
		MFACode           string `json:"mfaCode" validate:"omitempty,len=6,numeric"`
		DeviceLabel       string `json:"deviceLabel" validate:"omitempty,max=120"`
		DeviceFingerprint string `json:"deviceFingerprint" validate:"omitempty,max=512"`
	}
	if e := httpx.DecodeAndValidateJSON(c, &in, h.maxBody); e != nil {
		httpx.WriteError(c, e)
		return
	}
	pair, err := h.service.Login(c.Request.Context(), in.Email, in.Password, in.MFACode, in.DeviceLabel, in.DeviceFingerprint, c.ClientIP(), c.GetHeader("User-Agent"))
	if err != nil {
		h.writeError(c, err)
		return
	}
	httpx.Respond(c, http.StatusOK, pair)
}
func (h *Handler) refresh(c *gin.Context) {
	var in struct {
		RefreshToken string `json:"refreshToken" validate:"required,min=40,max=256"`
	}
	if e := httpx.DecodeAndValidateJSON(c, &in, h.maxBody); e != nil {
		httpx.WriteError(c, e)
		return
	}
	pair, err := h.service.Refresh(c.Request.Context(), in.RefreshToken)
	if err != nil {
		h.writeError(c, err)
		return
	}
	httpx.Respond(c, http.StatusOK, pair)
}
func (h *Handler) oidc(c *gin.Context) {
	var in struct {
		IDToken           string `json:"idToken" validate:"required,min=32,max=8192"`
		Nonce             string `json:"nonce" validate:"required,min=32,max=256"`
		DeviceLabel       string `json:"deviceLabel" validate:"omitempty,max=120"`
		DeviceFingerprint string `json:"deviceFingerprint" validate:"omitempty,max=512"`
	}
	if e := httpx.DecodeAndValidateJSON(c, &in, h.maxBody); e != nil {
		httpx.WriteError(c, e)
		return
	}
	pair, err := h.service.OIDCLoginWithNonce(c.Request.Context(), in.IDToken, in.Nonce, in.DeviceLabel, in.DeviceFingerprint, c.ClientIP(), c.GetHeader("User-Agent"))
	if err != nil {
		h.writeError(c, err)
		return
	}
	httpx.Respond(c, http.StatusOK, pair)
}

func (h *Handler) oidcChallenge(c *gin.Context) {
	nonce, err := h.service.StartOIDCChallenge(c.Request.Context())
	if err != nil {
		h.writeError(c, err)
		return
	}
	httpx.Respond(c, http.StatusOK, gin.H{"nonce": nonce, "expiresIn": 300})
}
func (h *Handler) authenticate() gin.HandlerFunc {
	return func(c *gin.Context) {
		parts := strings.Fields(c.GetHeader("Authorization"))
		if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") {
			h.writeError(c, ErrInvalidToken)
			return
		}
		p, err := h.service.ValidatePrincipal(c.Request.Context(), parts[1])
		if err != nil {
			h.writeError(c, err)
			return
		}
		c.Set(principalKey, p)
		c.Next()
	}
}
func (h *Handler) me(c *gin.Context) {
	p := principal(c)
	var user User
	err := h.service.db.QueryRow(c.Request.Context(), `SELECT id::text,email,coalesce(tenant_id::text,''),status,mfa_enabled FROM identity.users WHERE id=$1::uuid AND status='active'`, p.UserID).Scan(&user.ID, &user.Email, &user.TenantID, &user.Status, &user.MFAEnabled)
	if err != nil {
		h.writeError(c, err)
		return
	}
	httpx.Respond(c, 200, user)
}
func (h *Handler) logout(c *gin.Context) {
	p := principal(c)
	var in struct {
		SessionID string `json:"sessionId" validate:"omitempty,uuid4"`
	}
	if c.Request.ContentLength > 0 {
		if e := httpx.DecodeAndValidateJSON(c, &in, h.maxBody); e != nil {
			httpx.WriteError(c, e)
			return
		}
	}
	if err := h.service.RevokeSession(c.Request.Context(), p, in.SessionID); err != nil {
		h.writeError(c, err)
		return
	}
	httpx.Respond(c, 200, gin.H{"revoked": true})
}
func (h *Handler) sessions(c *gin.Context) {
	items, err := h.service.Sessions(c.Request.Context(), principal(c))
	if err != nil {
		h.writeError(c, err)
		return
	}
	httpx.Respond(c, 200, items)
}
func (h *Handler) revokeDevice(c *gin.Context) {
	if err := h.service.RevokeDevice(c.Request.Context(), principal(c), c.Param("deviceID")); err != nil {
		h.writeError(c, err)
		return
	}
	httpx.Respond(c, 200, gin.H{"revoked": true})
}
func (h *Handler) enrollMFA(c *gin.Context) {
	secret, err := h.service.EnrollMFA(c.Request.Context(), principal(c))
	if err != nil {
		h.writeError(c, err)
		return
	}
	httpx.Respond(c, 200, gin.H{"secret": secret, "algorithm": "SHA1", "digits": 6, "periodSeconds": 30})
}
func (h *Handler) confirmMFA(c *gin.Context) {
	var in struct {
		Code string `json:"code" validate:"required,len=6,numeric"`
	}
	if e := httpx.DecodeAndValidateJSON(c, &in, h.maxBody); e != nil {
		httpx.WriteError(c, e)
		return
	}
	if err := h.service.ConfirmMFA(c.Request.Context(), principal(c), in.Code); err != nil {
		h.writeError(c, err)
		return
	}
	httpx.Respond(c, 200, gin.H{"enabled": true})
}
func (h *Handler) startReset(c *gin.Context) {
	var in struct {
		Email string `json:"email" validate:"required,email,max=254"`
	}
	if e := httpx.DecodeAndValidateJSON(c, &in, h.maxBody); e != nil {
		httpx.WriteError(c, e)
		return
	}
	_, err := h.service.StartPasswordReset(c.Request.Context(), in.Email)
	if errors.Is(err, ErrResetDelivery) {
		// Keep the response identical for existing and unknown accounts so the
		// endpoint cannot be used to enumerate registered emails.
		h.logger.Error().Err(err).Msg("password reset delivery failed")
		httpx.Respond(c, 202, gin.H{"message": "If the account exists, password recovery instructions will be sent."})
		return
	}
	if err != nil {
		h.writeError(c, err)
		return
	}
	httpx.Respond(c, 202, gin.H{"message": "If the account exists, password recovery instructions will be sent."})
}
func (h *Handler) completeReset(c *gin.Context) {
	var in struct {
		Token    string `json:"token" validate:"required,min=40,max=256"`
		Password string `json:"newPassword" validate:"required,min=12,max=1024"`
	}
	if e := httpx.DecodeAndValidateJSON(c, &in, h.maxBody); e != nil {
		httpx.WriteError(c, e)
		return
	}
	if err := h.service.CompletePasswordReset(c.Request.Context(), in.Token, in.Password); err != nil {
		h.writeError(c, err)
		return
	}
	httpx.Respond(c, 200, gin.H{"passwordChanged": true, "sessionsRevoked": true})
}
func (h *Handler) assignRole(c *gin.Context) {
	var in struct {
		UserID   string `json:"userId" validate:"required,uuid4"`
		RoleCode string `json:"roleCode" validate:"required,oneof=CUSTOMER MERCHANT SUPPORT_AGENT KYC_ANALYST OPERATIONS FINANCE RISK_ANALYST COMPLIANCE_OFFICER BRANCH_MANAGER ADMIN SUPER_ADMIN AUDITOR"`
		TenantID string `json:"tenantId" validate:"omitempty,uuid4"`
	}
	if e := httpx.DecodeAndValidateJSON(c, &in, h.maxBody); e != nil {
		httpx.WriteError(c, e)
		return
	}
	id, err := h.service.AssignRole(c.Request.Context(), principal(c), in.UserID, in.RoleCode, in.TenantID)
	if err != nil {
		h.writeError(c, err)
		return
	}
	httpx.Respond(c, 202, gin.H{"approvalId": id, "status": "pending"})
}
func (h *Handler) permissions(c *gin.Context) {
	items, err := h.service.Permissions(c.Request.Context(), principal(c))
	if err != nil {
		h.writeError(c, err)
		return
	}
	httpx.Respond(c, 200, items)
}
func (h *Handler) grantPermission(c *gin.Context) {
	var in struct {
		RoleCode       string `json:"roleCode" validate:"required,oneof=CUSTOMER MERCHANT SUPPORT_AGENT KYC_ANALYST OPERATIONS FINANCE RISK_ANALYST COMPLIANCE_OFFICER BRANCH_MANAGER ADMIN SUPER_ADMIN AUDITOR"`
		PermissionCode string `json:"permissionCode" validate:"required,max=120"`
		TenantID       string `json:"tenantId" validate:"omitempty,uuid4"`
	}
	if e := httpx.DecodeAndValidateJSON(c, &in, h.maxBody); e != nil {
		httpx.WriteError(c, e)
		return
	}
	id, err := h.service.GrantPermission(c.Request.Context(), principal(c), in.RoleCode, in.PermissionCode, in.TenantID)
	if err != nil {
		h.writeError(c, err)
		return
	}
	httpx.Respond(c, 202, gin.H{"approvalId": id, "status": "pending"})
}
func (h *Handler) decideApproval(c *gin.Context) {
	var in struct {
		Approve bool `json:"approve"`
	}
	if e := httpx.DecodeAndValidateJSON(c, &in, h.maxBody); e != nil {
		httpx.WriteError(c, e)
		return
	}
	if err := h.service.DecideApproval(c.Request.Context(), principal(c), c.Param("approvalID"), in.Approve); err != nil {
		h.writeError(c, err)
		return
	}
	httpx.Respond(c, 200, gin.H{"decided": true})
}
func (h *Handler) writeError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, ErrInvalidCredentials), errors.Is(err, ErrInvalidToken):
		httpx.WriteError(c, httpx.NewError(401, "UNAUTHENTICATED", "Credentials are invalid or expired."))
	case errors.Is(err, ErrLocked):
		httpx.WriteError(c, httpx.NewError(423, "ACCOUNT_LOCKED", "Account is temporarily locked."))
	case errors.Is(err, ErrMFARequired):
		httpx.WriteError(c, httpx.NewError(401, "MFA_REQUIRED", "A valid multi-factor code is required."))
	case errors.Is(err, ErrForbidden):
		httpx.WriteError(c, httpx.NewError(403, "FORBIDDEN", "You do not have permission to perform this action."))
	case errors.Is(err, ErrConflict):
		httpx.WriteError(c, httpx.NewError(409, "CONFLICT", "The requested identity change cannot be applied."))
	default:
		httpx.WriteError(c, httpx.Internal(err))
	}
}
func principal(c *gin.Context) Principal {
	v, _ := c.Get(principalKey)
	p, _ := v.(Principal)
	return p
}
func strconvI(n int) string {
	if n < 0 {
		return "1"
	}
	return strconv.Itoa(n)
}
