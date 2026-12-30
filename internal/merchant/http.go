package merchant

import (
	"errors"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/nusantara-finance/nusantara-finance/internal/identity"
	"github.com/nusantara-finance/nusantara-finance/internal/platform/httpx"
)

const principalKey = "merchant.principal"

type Handler struct {
	service  *Service
	identity *identity.Service
	maxBody  int64
}

func RegisterRoutes(router *gin.RouterGroup, service *Service, idSvc *identity.Service, maxBody int64) {
	h := &Handler{service: service, identity: idSvc, maxBody: maxBody}
	auth := h.authenticate()

	m := router.Group("/merchants")
	m.Use(auth)
	m.POST("", h.onboard)
	m.GET("/:merchantID", h.getMerchant)
	m.POST("/:merchantID/verify", h.verify)
	m.POST("/:merchantID/users", h.addUser)
	m.POST("/:merchantID/credentials", h.createCredential)
	m.POST("/:merchantID/collections", h.collectPayment)
	m.GET("/:merchantID/transactions", h.listTransactions)
	m.GET("/:merchantID/dashboard", h.dashboard)
	m.PUT("/:merchantID/settlement-schedule", h.updateSchedule)
	m.POST("/:merchantID/settlements", h.createSettlementBatch)
	m.GET("/:merchantID/settlements", h.listSettlements)

	stl := router.Group("/settlements")
	stl.Use(auth)
	stl.POST("/:batchID/approve", h.approveBatch)
	stl.POST("/:batchID/execute", h.executeBatch)

	rec := router.Group("/reconciliation")
	rec.Use(auth)
	rec.POST("/statements", h.importStatement)
	rec.POST("/exceptions/:exceptionID/resolve", h.resolveException)
}

func (h *Handler) authenticate() gin.HandlerFunc {
	return func(c *gin.Context) {
		parts := strings.Fields(c.GetHeader("Authorization"))
		if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") || h.identity == nil {
			h.writeError(c, identity.ErrInvalidToken)
			return
		}
		p, err := h.identity.ValidatePrincipal(c.Request.Context(), parts[1])
		if err != nil {
			h.writeError(c, err)
			return
		}
		c.Set(principalKey, p)
		c.Next()
	}
}

func principal(c *gin.Context) Principal {
	v, _ := c.Get(principalKey)
	p, _ := v.(Principal)
	return p
}

func idempotencyHeaderOrBody(c *gin.Context, bodyKey string) string {
	if k := strings.TrimSpace(c.GetHeader("Idempotency-Key")); k != "" {
		return k
	}
	return strings.TrimSpace(bodyKey)
}

func (h *Handler) onboard(c *gin.Context) {
	var in struct {
		BusinessName string `json:"businessName" validate:"required,min=2,max=160"`
		BusinessType string `json:"businessType" validate:"required,oneof=SOLE_PROPRIETOR PT CV COOPERATIVE ENTERPRISE"`
		TaxID        string `json:"taxId" validate:"required,min=4,max=32"`
		Currency     string `json:"currency" validate:"required,len=3"`
		FeeBPS       int32  `json:"feeBps" validate:"gte=0,lte=10000"`
	}
	if e := httpx.DecodeAndValidateJSON(c, &in, h.maxBody); e != nil {
		httpx.WriteError(c, e)
		return
	}
	out, err := h.service.OnboardMerchant(c.Request.Context(), principal(c), in.BusinessName, in.BusinessType, in.TaxID, in.Currency, in.FeeBPS)
	if err != nil {
		h.writeError(c, err)
		return
	}
	httpx.Respond(c, http.StatusCreated, out)
}

func (h *Handler) getMerchant(c *gin.Context) {
	out, err := h.service.GetMerchant(c.Request.Context(), principal(c), c.Param("merchantID"))
	if err != nil {
		h.writeError(c, err)
		return
	}
	httpx.Respond(c, http.StatusOK, out)
}

func (h *Handler) verify(c *gin.Context) {
	var in struct {
		Decision string `json:"decision" validate:"required,oneof=VERIFIED REJECTED"`
		Reason   string `json:"reason" validate:"required,min=3,max=500"`
	}
	if e := httpx.DecodeAndValidateJSON(c, &in, h.maxBody); e != nil {
		httpx.WriteError(c, e)
		return
	}
	out, err := h.service.VerifyMerchant(c.Request.Context(), principal(c), c.Param("merchantID"), in.Decision, in.Reason)
	if err != nil {
		h.writeError(c, err)
		return
	}
	httpx.Respond(c, http.StatusOK, out)
}

func (h *Handler) addUser(c *gin.Context) {
	var in struct {
		UserID string `json:"userId" validate:"required,uuid4"`
		Role   string `json:"role" validate:"required,oneof=OWNER FINANCE CASHIER DEVELOPER"`
	}
	if e := httpx.DecodeAndValidateJSON(c, &in, h.maxBody); e != nil {
		httpx.WriteError(c, e)
		return
	}
	out, err := h.service.AddMerchantUser(c.Request.Context(), principal(c), c.Param("merchantID"), in.UserID, in.Role)
	if err != nil {
		h.writeError(c, err)
		return
	}
	httpx.Respond(c, http.StatusCreated, out)
}

func (h *Handler) createCredential(c *gin.Context) {
	var in struct {
		Label  string   `json:"label" validate:"required,min=2,max=100"`
		Scopes []string `json:"scopes"`
	}
	if e := httpx.DecodeAndValidateJSON(c, &in, h.maxBody); e != nil {
		httpx.WriteError(c, e)
		return
	}
	out, err := h.service.CreateAPICredential(c.Request.Context(), principal(c), c.Param("merchantID"), in.Label, in.Scopes)
	if err != nil {
		h.writeError(c, err)
		return
	}
	httpx.Respond(c, http.StatusCreated, out)
}

func (h *Handler) collectPayment(c *gin.Context) {
	var in struct {
		ProviderCode      string `json:"providerCode" validate:"omitempty,max=40"`
		ProviderReference string `json:"providerReference" validate:"required,min=2,max=120"`
		GrossAmount       int64  `json:"grossAmount" validate:"required,gt=0"`
		Description       string `json:"description" validate:"omitempty,max=500"`
		IdempotencyKey    string `json:"idempotencyKey" validate:"omitempty,max=200"`
	}
	if e := httpx.DecodeAndValidateJSON(c, &in, h.maxBody); e != nil {
		httpx.WriteError(c, e)
		return
	}
	out, err := h.service.CollectPayment(c.Request.Context(), principal(c), c.Param("merchantID"), in.ProviderCode, in.ProviderReference, in.GrossAmount, idempotencyHeaderOrBody(c, in.IdempotencyKey), in.Description)
	if err != nil {
		h.writeError(c, err)
		return
	}
	httpx.Respond(c, http.StatusCreated, out)
}

func (h *Handler) listTransactions(c *gin.Context) {
	out, err := h.service.ListMerchantTransactions(c.Request.Context(), principal(c), c.Param("merchantID"))
	if err != nil {
		h.writeError(c, err)
		return
	}
	httpx.Respond(c, http.StatusOK, out)
}

func (h *Handler) dashboard(c *gin.Context) {
	out, err := h.service.GetMerchantDashboard(c.Request.Context(), principal(c), c.Param("merchantID"))
	if err != nil {
		h.writeError(c, err)
		return
	}
	httpx.Respond(c, http.StatusOK, out)
}

func (h *Handler) updateSchedule(c *gin.Context) {
	var in struct {
		Cadence            string `json:"cadence" validate:"required,oneof=DAILY WEEKLY T_PLUS_1 MANUAL"`
		SettlementFeeFixed int64  `json:"settlementFeeFixed" validate:"gte=0"`
		SettlementFeeBPS   int32  `json:"settlementFeeBps" validate:"gte=0,lte=10000"`
		MinPayoutAmount    int64  `json:"minPayoutAmount" validate:"gte=0"`
	}
	if e := httpx.DecodeAndValidateJSON(c, &in, h.maxBody); e != nil {
		httpx.WriteError(c, e)
		return
	}
	out, err := h.service.UpdateSettlementSchedule(c.Request.Context(), principal(c), c.Param("merchantID"), in.Cadence, in.SettlementFeeFixed, in.SettlementFeeBPS, in.MinPayoutAmount)
	if err != nil {
		h.writeError(c, err)
		return
	}
	httpx.Respond(c, http.StatusOK, out)
}

func (h *Handler) createSettlementBatch(c *gin.Context) {
	out, err := h.service.CreateSettlementBatch(c.Request.Context(), principal(c), c.Param("merchantID"))
	if err != nil {
		h.writeError(c, err)
		return
	}
	httpx.Respond(c, http.StatusCreated, out)
}

func (h *Handler) listSettlements(c *gin.Context) {
	out, err := h.service.ListSettlementHistory(c.Request.Context(), principal(c), c.Param("merchantID"))
	if err != nil {
		h.writeError(c, err)
		return
	}
	httpx.Respond(c, http.StatusOK, out)
}

func (h *Handler) approveBatch(c *gin.Context) {
	out, err := h.service.ApproveSettlementBatch(c.Request.Context(), principal(c), c.Param("batchID"))
	if err != nil {
		h.writeError(c, err)
		return
	}
	httpx.Respond(c, http.StatusOK, out)
}

func (h *Handler) executeBatch(c *gin.Context) {
	out, err := h.service.ExecuteSettlementBatch(c.Request.Context(), principal(c), c.Param("batchID"))
	if err != nil {
		h.writeError(c, err)
		return
	}
	httpx.Respond(c, http.StatusOK, out)
}

func (h *Handler) importStatement(c *gin.Context) {
	var in ImportStatementRequest
	if e := httpx.DecodeAndValidateJSON(c, &in, h.maxBody); e != nil {
		httpx.WriteError(c, e)
		return
	}
	out, err := h.service.ImportAndReconcileStatement(c.Request.Context(), principal(c), in)
	if err != nil {
		h.writeError(c, err)
		return
	}
	httpx.Respond(c, http.StatusCreated, out)
}

func (h *Handler) resolveException(c *gin.Context) {
	var in struct {
		Status string `json:"status" validate:"required,oneof=RESOLVED WAIVED"`
		Notes  string `json:"notes" validate:"required,min=3,max=500"`
	}
	if e := httpx.DecodeAndValidateJSON(c, &in, h.maxBody); e != nil {
		httpx.WriteError(c, e)
		return
	}
	out, err := h.service.ResolveReconciliationException(c.Request.Context(), principal(c), c.Param("exceptionID"), in.Status, in.Notes)
	if err != nil {
		h.writeError(c, err)
		return
	}
	httpx.Respond(c, http.StatusOK, out)
}

func (h *Handler) writeError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, identity.ErrInvalidToken), errors.Is(err, ErrInvalidCredential):
		httpx.WriteError(c, httpx.NewError(http.StatusUnauthorized, "UNAUTHENTICATED", "Credentials are invalid or expired."))
	case errors.Is(err, ErrMakerCheckerConflict):
		httpx.WriteError(c, httpx.NewError(http.StatusForbidden, "MAKER_CHECKER_CONFLICT", "Checker must be distinct from the settlement batch maker."))
	case errors.Is(err, ErrMerchantNotVerified):
		httpx.WriteError(c, httpx.NewError(http.StatusForbidden, "MERCHANT_NOT_VERIFIED", "Merchant business verification must be approved first."))
	case errors.Is(err, ErrForbidden), errors.Is(err, identity.ErrForbidden):
		httpx.WriteError(c, httpx.NewError(http.StatusForbidden, "FORBIDDEN", "You do not have permission to perform this action."))
	case errors.Is(err, ErrNotFound):
		httpx.WriteError(c, httpx.NotFound())
	case errors.Is(err, ErrLedgerReconciliationFailed):
		httpx.WriteError(c, httpx.NewError(http.StatusConflict, "LEDGER_RECONCILIATION_FAILED", "Settlement batch does not match posted ledger entries."))
	case errors.Is(err, ErrInsufficientFunds):
		httpx.WriteError(c, httpx.NewError(http.StatusUnprocessableEntity, "INSUFFICIENT_FUNDS", "Insufficient collection wallet balance."))
	case errors.Is(err, ErrIdempotencyConflict):
		httpx.WriteError(c, httpx.NewError(http.StatusConflict, "IDEMPOTENCY_CONFLICT", "The idempotency key was already used with a different payload."))
	case errors.Is(err, ErrConflict):
		httpx.WriteError(c, httpx.NewError(http.StatusConflict, "CONFLICT", "The requested change conflicts with the current state."))
	case errors.Is(err, ErrInvalidInput):
		httpx.WriteError(c, httpx.NewError(http.StatusBadRequest, "INVALID_INPUT", "The request parameters are invalid."))
	default:
		httpx.WriteError(c, httpx.Internal(err))
	}
}
