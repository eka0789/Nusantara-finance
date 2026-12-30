package payments

import (
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/nusantara-finance/nusantara-finance/internal/identity"
	"github.com/nusantara-finance/nusantara-finance/internal/platform/httpx"
)

const principalKey = "payments.principal"

// Handler serves Phase 6 Payment, Webhook, Settlement, Refund, and Reconciliation endpoints.
type Handler struct {
	service  *Service
	identity *identity.Service
	maxBody  int64
}

func RegisterRoutes(router *gin.RouterGroup, service *Service, idSvc *identity.Service, maxBody int64) {
	h := &Handler{service: service, identity: idSvc, maxBody: maxBody}

	// Signed partner webhook endpoint (authenticated via HMAC-SHA256 signature + timestamp, not user JWT).
	router.POST("/payments/webhooks/:providerCode", h.handleWebhook)

	p := router.Group("/payments")
	p.Use(h.authenticate())
	p.POST("/qr", h.createQR)
	p.POST("/virtual-accounts", h.createVA)
	p.POST("/disbursements", h.createDisbursement)
	p.POST("/bills", h.createBillPayment)
	p.GET("/orders/:orderID", h.getOrder)
	p.POST("/orders/:orderID/refund", h.refundOrder)
	p.POST("/settlements/run", h.runSettlement)
	p.POST("/reconciliation/run", h.runReconciliation)
}

func (h *Handler) authenticate() gin.HandlerFunc {
	return func(c *gin.Context) {
		parts := strings.Fields(c.GetHeader("Authorization"))
		if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") || h.identity == nil {
			h.writeError(c, identity.ErrInvalidToken)
			return
		}
		pr, err := h.identity.ValidatePrincipal(c.Request.Context(), parts[1])
		if err != nil {
			h.writeError(c, err)
			return
		}
		c.Set(principalKey, pr)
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

func (h *Handler) handleWebhook(c *gin.Context) {
	raw, err := io.ReadAll(io.LimitReader(c.Request.Body, h.maxBody+1))
	if err != nil || int64(len(raw)) > h.maxBody {
		httpx.WriteError(c, httpx.PayloadTooLarge())
		return
	}
	res, err := h.service.ProcessWebhookCallback(
		c.Request.Context(),
		strings.ToUpper(strings.TrimSpace(c.Param("providerCode"))),
		c.GetHeader("X-Timestamp"),
		c.GetHeader("X-Signature"),
		raw,
	)
	if err != nil {
		h.writeError(c, err)
		return
	}
	httpx.Respond(c, http.StatusOK, res)
}

func (h *Handler) createQR(c *gin.Context) {
	var in struct {
		WalletID       string `json:"walletId" validate:"required,uuid4"`
		ProviderCode   string `json:"providerCode" validate:"omitempty,max=40"`
		QRType         string `json:"qrType" validate:"omitempty,oneof=DYNAMIC STATIC"`
		MerchantLabel  string `json:"merchantLabel" validate:"required,min=2,max=120"`
		Amount         int64  `json:"amount" validate:"required,gt=0"`
		IdempotencyKey string `json:"idempotencyKey" validate:"omitempty,max=200"`
	}
	if e := httpx.DecodeAndValidateJSON(c, &in, h.maxBody); e != nil {
		httpx.WriteError(c, e)
		return
	}
	out, err := h.service.CreateQRPayment(c.Request.Context(), principal(c), in.WalletID, in.ProviderCode, in.QRType, in.MerchantLabel, in.Amount, idempotencyHeaderOrBody(c, in.IdempotencyKey))
	if err != nil {
		h.writeError(c, err)
		return
	}
	httpx.Respond(c, http.StatusCreated, out)
}

func (h *Handler) createVA(c *gin.Context) {
	var in struct {
		WalletID       string `json:"walletId" validate:"required,uuid4"`
		ProviderCode   string `json:"providerCode" validate:"omitempty,max=40"`
		BankCode       string `json:"bankCode" validate:"required,min=2,max=20"`
		CustomerName   string `json:"customerName" validate:"required,min=2,max=120"`
		ExpectedAmount int64  `json:"expectedAmount" validate:"required,gt=0"`
		IdempotencyKey string `json:"idempotencyKey" validate:"omitempty,max=200"`
	}
	if e := httpx.DecodeAndValidateJSON(c, &in, h.maxBody); e != nil {
		httpx.WriteError(c, e)
		return
	}
	out, err := h.service.CreateVirtualAccount(c.Request.Context(), principal(c), in.WalletID, in.ProviderCode, in.BankCode, in.CustomerName, in.ExpectedAmount, idempotencyHeaderOrBody(c, in.IdempotencyKey))
	if err != nil {
		h.writeError(c, err)
		return
	}
	httpx.Respond(c, http.StatusCreated, out)
}

func (h *Handler) createDisbursement(c *gin.Context) {
	var in struct {
		WalletID       string `json:"walletId" validate:"required,uuid4"`
		ProviderCode   string `json:"providerCode" validate:"omitempty,max=40"`
		BankCode       string `json:"bankCode" validate:"required,min=2,max=20"`
		AccountNumber  string `json:"accountNumber" validate:"required,min=4,max=40"`
		AccountName    string `json:"accountName" validate:"required,min=2,max=120"`
		Amount         int64  `json:"amount" validate:"required,gt=0"`
		Description    string `json:"description" validate:"omitempty,max=500"`
		IdempotencyKey string `json:"idempotencyKey" validate:"omitempty,max=200"`
	}
	if e := httpx.DecodeAndValidateJSON(c, &in, h.maxBody); e != nil {
		httpx.WriteError(c, e)
		return
	}
	out, err := h.service.CreateDisbursement(c.Request.Context(), principal(c), in.WalletID, in.ProviderCode, in.BankCode, in.AccountNumber, in.AccountName, in.Amount, idempotencyHeaderOrBody(c, in.IdempotencyKey), in.Description)
	if err != nil {
		h.writeError(c, err)
		return
	}
	status := http.StatusCreated
	if out.Status == "UNKNOWN" {
		status = http.StatusAccepted
	}
	httpx.Respond(c, status, out)
}

func (h *Handler) createBillPayment(c *gin.Context) {
	var in struct {
		WalletID       string `json:"walletId" validate:"required,uuid4"`
		ProviderCode   string `json:"providerCode" validate:"omitempty,max=40"`
		BillerCode     string `json:"billerCode" validate:"required,min=2,max=40"`
		CustomerNumber string `json:"customerNumber" validate:"required,min=4,max=60"`
		Amount         int64  `json:"amount" validate:"required,gt=0"`
		Description    string `json:"description" validate:"omitempty,max=500"`
		IdempotencyKey string `json:"idempotencyKey" validate:"omitempty,max=200"`
	}
	if e := httpx.DecodeAndValidateJSON(c, &in, h.maxBody); e != nil {
		httpx.WriteError(c, e)
		return
	}
	out, err := h.service.CreateBillPayment(c.Request.Context(), principal(c), in.WalletID, in.ProviderCode, in.BillerCode, in.CustomerNumber, in.Amount, idempotencyHeaderOrBody(c, in.IdempotencyKey), in.Description)
	if err != nil {
		h.writeError(c, err)
		return
	}
	status := http.StatusCreated
	if out.Status == "UNKNOWN" {
		status = http.StatusAccepted
	}
	httpx.Respond(c, status, out)
}

func (h *Handler) getOrder(c *gin.Context) {
	out, err := h.service.GetPaymentOrder(c.Request.Context(), principal(c), c.Param("orderID"))
	if err != nil {
		h.writeError(c, err)
		return
	}
	httpx.Respond(c, http.StatusOK, out)
}

func (h *Handler) refundOrder(c *gin.Context) {
	var in struct {
		Reason         string `json:"reason" validate:"required,min=3,max=500"`
		IdempotencyKey string `json:"idempotencyKey" validate:"omitempty,max=200"`
	}
	if e := httpx.DecodeAndValidateJSON(c, &in, h.maxBody); e != nil {
		httpx.WriteError(c, e)
		return
	}
	out, err := h.service.RefundPaymentOrder(c.Request.Context(), principal(c), c.Param("orderID"), in.Reason, idempotencyHeaderOrBody(c, in.IdempotencyKey))
	if err != nil {
		h.writeError(c, err)
		return
	}
	httpx.Respond(c, http.StatusCreated, out)
}

func (h *Handler) runSettlement(c *gin.Context) {
	var in struct {
		ProviderCode string `json:"providerCode" validate:"omitempty,max=40"`
		Currency     string `json:"currency" validate:"required,len=3"`
	}
	if e := httpx.DecodeAndValidateJSON(c, &in, h.maxBody); e != nil {
		httpx.WriteError(c, e)
		return
	}
	out, err := h.service.RunSettlementBatch(c.Request.Context(), principal(c), in.ProviderCode, in.Currency)
	if err != nil {
		h.writeError(c, err)
		return
	}
	httpx.Respond(c, http.StatusOK, out)
}

func (h *Handler) runReconciliation(c *gin.Context) {
	var in struct {
		ProviderCode string `json:"providerCode" validate:"omitempty,max=40"`
	}
	if e := httpx.DecodeAndValidateJSON(c, &in, h.maxBody); e != nil {
		httpx.WriteError(c, e)
		return
	}
	out, err := h.service.ReconcileProvider(c.Request.Context(), principal(c), in.ProviderCode)
	if err != nil {
		h.writeError(c, err)
		return
	}
	httpx.Respond(c, http.StatusOK, out)
}

func (h *Handler) writeError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, identity.ErrInvalidToken):
		httpx.WriteError(c, httpx.NewError(http.StatusUnauthorized, "UNAUTHENTICATED", "Credentials are invalid or expired."))
	case errors.Is(err, ErrInvalidWebhookSignature):
		httpx.WriteError(c, httpx.NewError(http.StatusUnauthorized, "INVALID_WEBHOOK_SIGNATURE", "Webhook signature verification failed."))
	case errors.Is(err, ErrStaleWebhookTimestamp):
		httpx.WriteError(c, httpx.NewError(http.StatusBadRequest, "STALE_WEBHOOK_TIMESTAMP", "Webhook timestamp is missing, invalid, or outside the allowed window."))
	case errors.Is(err, ErrProviderNotApproved):
		httpx.WriteError(c, httpx.NewError(http.StatusForbidden, "PROVIDER_NOT_APPROVED", "Real-money partner integration is not approved for activation."))
	case errors.Is(err, ErrForbidden), errors.Is(err, identity.ErrForbidden):
		httpx.WriteError(c, httpx.NewError(http.StatusForbidden, "FORBIDDEN", "You do not have permission to perform this action."))
	case errors.Is(err, ErrNotFound), errors.Is(err, ErrProviderNotFound):
		httpx.WriteError(c, httpx.NotFound())
	case errors.Is(err, ErrInsufficientFunds):
		httpx.WriteError(c, httpx.NewError(http.StatusUnprocessableEntity, "INSUFFICIENT_FUNDS", "Available balance is insufficient for this payment."))
	case errors.Is(err, ErrIdempotencyConflict):
		httpx.WriteError(c, httpx.NewError(http.StatusConflict, "IDEMPOTENCY_CONFLICT", "The idempotency key was already used with a different request payload."))
	case errors.Is(err, ErrConflict):
		httpx.WriteError(c, httpx.NewError(http.StatusConflict, "CONFLICT", "The payment operation conflicts with the current state."))
	case errors.Is(err, ErrInvalidInput):
		httpx.WriteError(c, httpx.NewError(http.StatusBadRequest, "INVALID_INPUT", "The payment request parameters are invalid."))
	default:
		httpx.WriteError(c, httpx.Internal(err))
	}
}
