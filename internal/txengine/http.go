package txengine

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/nusantara-finance/nusantara-finance/internal/identity"
	"github.com/nusantara-finance/nusantara-finance/internal/platform/httpx"
)

const principalKey = "txengine.principal"

// Handler serves Phase 5 Transaction & Transfer Engine endpoints under /api/v1/transactions.
type Handler struct {
	engine   *Engine
	identity *identity.Service
	maxBody  int64
}

func RegisterRoutes(router *gin.RouterGroup, engine *Engine, idSvc *identity.Service, maxBody int64) {
	h := &Handler{engine: engine, identity: idSvc, maxBody: maxBody}
	g := router.Group("/transactions")
	g.Use(h.authenticate())

	g.POST("/transfers", h.createTransfer)
	g.GET("", h.listTransactions)
	g.GET("/fee-schedules", h.listFeeSchedules)
	g.GET("/statements", h.getStatement)
	g.GET("/:txID", h.getTransaction)
	g.POST("/:txID/authorize", h.authorize)
	g.POST("/:txID/cancel", h.cancel)
	g.POST("/:txID/reverse", h.reverse)
	g.POST("/:txID/mark-unknown", h.markUnknown)
	g.POST("/:txID/resolve-failed", h.resolveFailed)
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

func (h *Handler) createTransfer(c *gin.Context) {
	var in CreateTransferRequest
	if e := httpx.DecodeAndValidateJSON(c, &in, h.maxBody); e != nil {
		httpx.WriteError(c, e)
		return
	}
	in.IdempotencyKey = idempotencyHeaderOrBody(c, in.IdempotencyKey)
	out, err := h.engine.CreateInternalTransfer(c.Request.Context(), principal(c), in)
	if err != nil {
		h.writeError(c, err)
		return
	}
	status := http.StatusCreated
	if out.Status == StatusPending {
		status = http.StatusAccepted
	}
	httpx.Respond(c, status, out)
}

func (h *Handler) getTransaction(c *gin.Context) {
	out, err := h.engine.GetTransaction(c.Request.Context(), principal(c), c.Param("txID"))
	if err != nil {
		h.writeError(c, err)
		return
	}
	httpx.Respond(c, http.StatusOK, out)
}

func (h *Handler) listTransactions(c *gin.Context) {
	limit, _ := strconv.Atoi(c.Query("limit"))
	offset, _ := strconv.Atoi(c.Query("offset"))
	f := HistoryFilter{
		Status:   c.Query("status"),
		Type:     c.Query("type"),
		WalletID: c.Query("walletId"),
		Limit:    limit,
		Offset:   offset,
	}
	if rawFrom := strings.TrimSpace(c.Query("from")); rawFrom != "" {
		t, err := time.Parse(time.RFC3339, rawFrom)
		if err != nil {
			h.writeError(c, ErrInvalidInput)
			return
		}
		f.From = &t
	}
	if rawTo := strings.TrimSpace(c.Query("to")); rawTo != "" {
		t, err := time.Parse(time.RFC3339, rawTo)
		if err != nil {
			h.writeError(c, ErrInvalidInput)
			return
		}
		f.To = &t
	}
	items, err := h.engine.ListTransactions(c.Request.Context(), principal(c), f)
	if err != nil {
		h.writeError(c, err)
		return
	}
	httpx.Respond(c, http.StatusOK, items)
}

func (h *Handler) listFeeSchedules(c *gin.Context) {
	items, err := h.engine.ListFeeSchedules(c.Request.Context(), principal(c))
	if err != nil {
		h.writeError(c, err)
		return
	}
	httpx.Respond(c, http.StatusOK, items)
}

func (h *Handler) getStatement(c *gin.Context) {
	walletID := strings.TrimSpace(c.Query("walletId"))
	to := time.Now().UTC()
	from := to.AddDate(0, -1, 0)
	if rawFrom := strings.TrimSpace(c.Query("from")); rawFrom != "" {
		parsed, err := time.Parse(time.RFC3339, rawFrom)
		if err != nil {
			h.writeError(c, ErrInvalidInput)
			return
		}
		from = parsed
	}
	if rawTo := strings.TrimSpace(c.Query("to")); rawTo != "" {
		parsed, err := time.Parse(time.RFC3339, rawTo)
		if err != nil {
			h.writeError(c, ErrInvalidInput)
			return
		}
		to = parsed
	}
	stmt, err := h.engine.GetTransactionStatement(c.Request.Context(), principal(c), walletID, from, to)
	if err != nil {
		h.writeError(c, err)
		return
	}
	httpx.Respond(c, http.StatusOK, stmt)
}

func (h *Handler) authorize(c *gin.Context) {
	key := strings.TrimSpace(c.GetHeader("Idempotency-Key"))
	out, err := h.engine.AuthorizeTransaction(c.Request.Context(), principal(c), c.Param("txID"), key)
	if err != nil {
		h.writeError(c, err)
		return
	}
	httpx.Respond(c, http.StatusOK, out)
}

func (h *Handler) cancel(c *gin.Context) {
	var in struct {
		Reason string `json:"reason" validate:"required,min=3,max=500"`
	}
	if e := httpx.DecodeAndValidateJSON(c, &in, h.maxBody); e != nil {
		httpx.WriteError(c, e)
		return
	}
	out, err := h.engine.CancelTransaction(c.Request.Context(), principal(c), c.Param("txID"), in.Reason)
	if err != nil {
		h.writeError(c, err)
		return
	}
	httpx.Respond(c, http.StatusOK, out)
}

func (h *Handler) reverse(c *gin.Context) {
	var in struct {
		Reason         string `json:"reason" validate:"required,min=3,max=500"`
		IdempotencyKey string `json:"idempotencyKey" validate:"omitempty,max=200"`
	}
	if e := httpx.DecodeAndValidateJSON(c, &in, h.maxBody); e != nil {
		httpx.WriteError(c, e)
		return
	}
	key := idempotencyHeaderOrBody(c, in.IdempotencyKey)
	out, err := h.engine.ReverseTransaction(c.Request.Context(), principal(c), c.Param("txID"), in.Reason, key)
	if err != nil {
		h.writeError(c, err)
		return
	}
	httpx.Respond(c, http.StatusOK, out)
}

func (h *Handler) markUnknown(c *gin.Context) {
	var in struct {
		Reason string `json:"reason" validate:"required,min=3,max=500"`
	}
	if e := httpx.DecodeAndValidateJSON(c, &in, h.maxBody); e != nil {
		httpx.WriteError(c, e)
		return
	}
	out, err := h.engine.MarkUnknown(c.Request.Context(), principal(c), c.Param("txID"), in.Reason)
	if err != nil {
		h.writeError(c, err)
		return
	}
	httpx.Respond(c, http.StatusOK, out)
}

func (h *Handler) resolveFailed(c *gin.Context) {
	var in struct {
		FailureCode string `json:"failureCode" validate:"required,min=2,max=80"`
		Reason      string `json:"reason" validate:"required,min=3,max=500"`
	}
	if e := httpx.DecodeAndValidateJSON(c, &in, h.maxBody); e != nil {
		httpx.WriteError(c, e)
		return
	}
	out, err := h.engine.ResolveUnknownFailed(c.Request.Context(), principal(c), c.Param("txID"), in.FailureCode, in.Reason)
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
	case errors.Is(err, ErrForbidden), errors.Is(err, identity.ErrForbidden):
		httpx.WriteError(c, httpx.NewError(http.StatusForbidden, "FORBIDDEN", "You do not have permission to perform this action."))
	case errors.Is(err, ErrMakerCheckerConflict):
		httpx.WriteError(c, httpx.NewError(http.StatusForbidden, "MAKER_CHECKER_CONFLICT", "The authorizer must be distinct from the transaction initiator."))
	case errors.Is(err, ErrNotFound):
		httpx.WriteError(c, httpx.NotFound())
	case errors.Is(err, ErrInsufficientFunds):
		httpx.WriteError(c, httpx.NewError(http.StatusUnprocessableEntity, "INSUFFICIENT_FUNDS", "Available balance is insufficient to cover amount and transfer fee."))
	case errors.Is(err, ErrLimitExceeded):
		httpx.WriteError(c, httpx.NewError(http.StatusUnprocessableEntity, "LIMIT_EXCEEDED", "The transaction exceeds configured account limits."))
	case errors.Is(err, ErrInvalidTransition):
		httpx.WriteError(c, httpx.NewError(http.StatusConflict, "INVALID_STATE_TRANSITION", "The requested transaction state transition is not permitted."))
	case errors.Is(err, ErrAccountFrozen):
		httpx.WriteError(c, httpx.NewError(http.StatusConflict, "ACCOUNT_FROZEN", "The source or destination account/wallet is frozen."))
	case errors.Is(err, ErrAccountClosed):
		httpx.WriteError(c, httpx.NewError(http.StatusConflict, "ACCOUNT_CLOSED", "The source or destination account/wallet is closed."))
	case errors.Is(err, ErrAlreadyReversed):
		httpx.WriteError(c, httpx.NewError(http.StatusConflict, "ALREADY_REVERSED", "This transaction has already been reversed."))
	case errors.Is(err, ErrIdempotencyConflict):
		httpx.WriteError(c, httpx.NewError(http.StatusConflict, "IDEMPOTENCY_CONFLICT", "The idempotency key was already used with a different request payload."))
	case errors.Is(err, ErrCurrencyMismatch):
		httpx.WriteError(c, httpx.NewError(http.StatusBadRequest, "CURRENCY_MISMATCH", "Source and destination wallets must share the same currency."))
	case errors.Is(err, ErrInvalidInput):
		httpx.WriteError(c, httpx.NewError(http.StatusBadRequest, "INVALID_INPUT", "The transaction request parameters are invalid."))
	default:
		httpx.WriteError(c, httpx.Internal(err))
	}
}
