package financial

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/nusantara-finance/nusantara-finance/internal/identity"
	"github.com/nusantara-finance/nusantara-finance/internal/platform/httpx"
)

const principalKey = "financial.principal"

// Handler exposes Phase 4 Financial Core endpoints under /api/v1.
type Handler struct {
	service  *Service
	identity *identity.Service
	maxBody  int64
}

func RegisterRoutes(router *gin.RouterGroup, service *Service, idSvc *identity.Service, maxBody int64) {
	h := &Handler{service: service, identity: idSvc, maxBody: maxBody}
	auth := h.authenticate()

	accounts := router.Group("/accounts")
	accounts.Use(auth)
	accounts.POST("", h.createAccount)
	accounts.GET("", h.listMyAccounts)
	accounts.GET("/:accountID", h.getAccount)
	accounts.PUT("/:accountID/limits", h.updateLimits)
	accounts.POST("/:accountID/freeze", h.freezeAccount)
	accounts.POST("/:accountID/unfreeze", h.unfreezeAccount)
	accounts.POST("/:accountID/closure/request", h.requestClosure)
	accounts.POST("/:accountID/closure/complete", h.completeClosure)
	accounts.GET("/:accountID/statement", h.getStatement)
	accounts.POST("/:accountID/wallets", h.createWallet)

	wallets := router.Group("/wallets")
	wallets.Use(auth)
	wallets.GET("/:walletID", h.getWallet)
	wallets.GET("/:walletID/balance", h.getWalletBalance)
	wallets.POST("/:walletID/fund", h.fundWallet)
	wallets.POST("/:walletID/debit", h.debitWallet)

	transfers := router.Group("/transfers")
	transfers.Use(auth)
	transfers.POST("", h.createTransfer)

	ledger := router.Group("/ledger")
	ledger.Use(auth)
	ledger.GET("/chart-of-accounts", h.listChartOfAccounts)
	ledger.POST("/accounts", h.createLedgerAccount)
	ledger.GET("/accounts/:ledgerAccountID", h.getLedgerAccount)
	ledger.POST("/journals", h.postJournal)
	ledger.GET("/journals/:journalID", h.getJournal)
	ledger.POST("/journals/:journalID/reverse", h.reverseJournal)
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

func (h *Handler) createAccount(c *gin.Context) {
	var in struct {
		AccountType string `json:"accountType" validate:"omitempty,oneof=PERSONAL BUSINESS MERCHANT TREASURY"`
		Currency    string `json:"currency" validate:"required,len=3"`
	}
	if e := httpx.DecodeAndValidateJSON(c, &in, h.maxBody); e != nil {
		httpx.WriteError(c, e)
		return
	}
	acc, err := h.service.CreateAccount(c.Request.Context(), principal(c), in.AccountType, in.Currency)
	if err != nil {
		h.writeError(c, err)
		return
	}
	httpx.Respond(c, http.StatusCreated, acc)
}

func (h *Handler) listMyAccounts(c *gin.Context) {
	items, err := h.service.ListMyAccounts(c.Request.Context(), principal(c))
	if err != nil {
		h.writeError(c, err)
		return
	}
	httpx.Respond(c, http.StatusOK, items)
}

func (h *Handler) getAccount(c *gin.Context) {
	acc, err := h.service.GetAccount(c.Request.Context(), principal(c), c.Param("accountID"))
	if err != nil {
		h.writeError(c, err)
		return
	}
	httpx.Respond(c, http.StatusOK, acc)
}

func (h *Handler) updateLimits(c *gin.Context) {
	var in struct {
		SingleDebitLimit  int64 `json:"singleDebitLimit" validate:"gte=0"`
		DailyDebitLimit   int64 `json:"dailyDebitLimit" validate:"gte=0"`
		MonthlyDebitLimit int64 `json:"monthlyDebitLimit" validate:"gte=0"`
		DailyCreditLimit  int64 `json:"dailyCreditLimit" validate:"gte=0"`
		MaxBalanceLimit   int64 `json:"maxBalanceLimit" validate:"gte=0"`
	}
	if e := httpx.DecodeAndValidateJSON(c, &in, h.maxBody); e != nil {
		httpx.WriteError(c, e)
		return
	}
	out, err := h.service.UpdateAccountLimits(c.Request.Context(), principal(c), c.Param("accountID"), AccountLimits{
		SingleDebitLimit:  in.SingleDebitLimit,
		DailyDebitLimit:   in.DailyDebitLimit,
		MonthlyDebitLimit: in.MonthlyDebitLimit,
		DailyCreditLimit:  in.DailyCreditLimit,
		MaxBalanceLimit:   in.MaxBalanceLimit,
	})
	if err != nil {
		h.writeError(c, err)
		return
	}
	httpx.Respond(c, http.StatusOK, out)
}

func (h *Handler) freezeAccount(c *gin.Context) {
	var in struct {
		Reason string `json:"reason" validate:"required,min=3,max=500"`
	}
	if e := httpx.DecodeAndValidateJSON(c, &in, h.maxBody); e != nil {
		httpx.WriteError(c, e)
		return
	}
	acc, err := h.service.FreezeAccount(c.Request.Context(), principal(c), c.Param("accountID"), in.Reason)
	if err != nil {
		h.writeError(c, err)
		return
	}
	httpx.Respond(c, http.StatusOK, acc)
}

func (h *Handler) unfreezeAccount(c *gin.Context) {
	var in struct {
		Reason string `json:"reason" validate:"required,min=3,max=500"`
	}
	if e := httpx.DecodeAndValidateJSON(c, &in, h.maxBody); e != nil {
		httpx.WriteError(c, e)
		return
	}
	acc, err := h.service.UnfreezeAccount(c.Request.Context(), principal(c), c.Param("accountID"), in.Reason)
	if err != nil {
		h.writeError(c, err)
		return
	}
	httpx.Respond(c, http.StatusOK, acc)
}

func (h *Handler) requestClosure(c *gin.Context) {
	var in struct {
		Reason string `json:"reason" validate:"required,min=3,max=500"`
	}
	if e := httpx.DecodeAndValidateJSON(c, &in, h.maxBody); e != nil {
		httpx.WriteError(c, e)
		return
	}
	acc, err := h.service.RequestAccountClosure(c.Request.Context(), principal(c), c.Param("accountID"), in.Reason)
	if err != nil {
		h.writeError(c, err)
		return
	}
	httpx.Respond(c, http.StatusOK, acc)
}

func (h *Handler) completeClosure(c *gin.Context) {
	acc, err := h.service.CompleteAccountClosure(c.Request.Context(), principal(c), c.Param("accountID"))
	if err != nil {
		h.writeError(c, err)
		return
	}
	httpx.Respond(c, http.StatusOK, acc)
}

func (h *Handler) getStatement(c *gin.Context) {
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
	stmt, err := h.service.GetAccountStatement(c.Request.Context(), principal(c), c.Param("accountID"), strings.TrimSpace(c.Query("walletId")), from, to)
	if err != nil {
		h.writeError(c, err)
		return
	}
	httpx.Respond(c, http.StatusOK, stmt)
}

func (h *Handler) createWallet(c *gin.Context) {
	var in struct {
		WalletType string `json:"walletType" validate:"required,oneof=MAIN SAVINGS ESCROW MERCHANT_SETTLEMENT FEES"`
		Currency   string `json:"currency" validate:"required,len=3"`
	}
	if e := httpx.DecodeAndValidateJSON(c, &in, h.maxBody); e != nil {
		httpx.WriteError(c, e)
		return
	}
	w, err := h.service.CreateWallet(c.Request.Context(), principal(c), c.Param("accountID"), in.WalletType, in.Currency)
	if err != nil {
		h.writeError(c, err)
		return
	}
	httpx.Respond(c, http.StatusCreated, w)
}

func (h *Handler) getWallet(c *gin.Context) {
	w, err := h.service.GetWallet(c.Request.Context(), principal(c), c.Param("walletID"))
	if err != nil {
		h.writeError(c, err)
		return
	}
	httpx.Respond(c, http.StatusOK, w)
}

func (h *Handler) getWalletBalance(c *gin.Context) {
	bal, err := h.service.GetWalletBalance(c.Request.Context(), principal(c), c.Param("walletID"))
	if err != nil {
		h.writeError(c, err)
		return
	}
	httpx.Respond(c, http.StatusOK, bal)
}

func (h *Handler) fundWallet(c *gin.Context) {
	var in struct {
		Amount         int64  `json:"amount" validate:"required,gt=0"`
		Description    string `json:"description" validate:"omitempty,max=500"`
		IdempotencyKey string `json:"idempotencyKey" validate:"omitempty,max=200"`
	}
	if e := httpx.DecodeAndValidateJSON(c, &in, h.maxBody); e != nil {
		httpx.WriteError(c, e)
		return
	}
	key := idempotencyHeaderOrBody(c, in.IdempotencyKey)
	jrn, err := h.service.FundWallet(c.Request.Context(), principal(c), c.Param("walletID"), in.Amount, key, in.Description)
	if err != nil {
		h.writeError(c, err)
		return
	}
	httpx.Respond(c, http.StatusCreated, jrn)
}

func (h *Handler) debitWallet(c *gin.Context) {
	var in struct {
		Amount         int64  `json:"amount" validate:"required,gt=0"`
		Description    string `json:"description" validate:"omitempty,max=500"`
		IdempotencyKey string `json:"idempotencyKey" validate:"omitempty,max=200"`
	}
	if e := httpx.DecodeAndValidateJSON(c, &in, h.maxBody); e != nil {
		httpx.WriteError(c, e)
		return
	}
	key := idempotencyHeaderOrBody(c, in.IdempotencyKey)
	jrn, err := h.service.DebitWallet(c.Request.Context(), principal(c), c.Param("walletID"), in.Amount, key, in.Description)
	if err != nil {
		h.writeError(c, err)
		return
	}
	httpx.Respond(c, http.StatusCreated, jrn)
}

func (h *Handler) createTransfer(c *gin.Context) {
	var in struct {
		SourceWalletID      string `json:"sourceWalletId" validate:"required,uuid4"`
		DestinationWalletID string `json:"destinationWalletId" validate:"required,uuid4"`
		Amount              int64  `json:"amount" validate:"required,gt=0"`
		Description         string `json:"description" validate:"omitempty,max=500"`
		IdempotencyKey      string `json:"idempotencyKey" validate:"omitempty,max=200"`
	}
	if e := httpx.DecodeAndValidateJSON(c, &in, h.maxBody); e != nil {
		httpx.WriteError(c, e)
		return
	}
	key := idempotencyHeaderOrBody(c, in.IdempotencyKey)
	tr, err := h.service.Transfer(c.Request.Context(), principal(c), in.SourceWalletID, in.DestinationWalletID, in.Amount, key, in.Description)
	if err != nil {
		h.writeError(c, err)
		return
	}
	httpx.Respond(c, http.StatusCreated, tr)
}

func (h *Handler) listChartOfAccounts(c *gin.Context) {
	items, err := h.service.ListChartOfAccounts(c.Request.Context(), principal(c))
	if err != nil {
		h.writeError(c, err)
		return
	}
	httpx.Respond(c, http.StatusOK, items)
}

func (h *Handler) createLedgerAccount(c *gin.Context) {
	var in struct {
		Code             string `json:"code" validate:"required,min=3,max=80"`
		ChartAccountCode string `json:"chartAccountCode" validate:"required,min=4,max=12"`
		Name             string `json:"name" validate:"required,min=2,max=160"`
		Currency         string `json:"currency" validate:"required,len=3"`
		AllowNegative    bool   `json:"allowNegative"`
	}
	if e := httpx.DecodeAndValidateJSON(c, &in, h.maxBody); e != nil {
		httpx.WriteError(c, e)
		return
	}
	la, err := h.service.CreateLedgerAccount(c.Request.Context(), principal(c), in.Code, in.ChartAccountCode, in.Name, in.Currency, in.AllowNegative)
	if err != nil {
		h.writeError(c, err)
		return
	}
	httpx.Respond(c, http.StatusCreated, la)
}

func (h *Handler) getLedgerAccount(c *gin.Context) {
	la, err := h.service.GetLedgerAccount(c.Request.Context(), principal(c), c.Param("ledgerAccountID"))
	if err != nil {
		h.writeError(c, err)
		return
	}
	httpx.Respond(c, http.StatusOK, la)
}

func (h *Handler) postJournal(c *gin.Context) {
	var in PostJournalRequest
	if e := httpx.DecodeAndValidateJSON(c, &in, h.maxBody); e != nil {
		httpx.WriteError(c, e)
		return
	}
	in.IdempotencyKey = idempotencyHeaderOrBody(c, in.IdempotencyKey)
	jrn, err := h.service.PostJournal(c.Request.Context(), principal(c), in)
	if err != nil {
		h.writeError(c, err)
		return
	}
	httpx.Respond(c, http.StatusCreated, jrn)
}

func (h *Handler) getJournal(c *gin.Context) {
	jrn, err := h.service.GetJournal(c.Request.Context(), principal(c), c.Param("journalID"))
	if err != nil {
		h.writeError(c, err)
		return
	}
	httpx.Respond(c, http.StatusOK, jrn)
}

func (h *Handler) reverseJournal(c *gin.Context) {
	var in struct {
		Reason         string `json:"reason" validate:"required,min=3,max=500"`
		IdempotencyKey string `json:"idempotencyKey" validate:"omitempty,max=200"`
	}
	if e := httpx.DecodeAndValidateJSON(c, &in, h.maxBody); e != nil {
		httpx.WriteError(c, e)
		return
	}
	key := idempotencyHeaderOrBody(c, in.IdempotencyKey)
	jrn, err := h.service.ReverseJournal(c.Request.Context(), principal(c), c.Param("journalID"), in.Reason, key)
	if err != nil {
		h.writeError(c, err)
		return
	}
	httpx.Respond(c, http.StatusCreated, jrn)
}

func (h *Handler) writeError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, identity.ErrInvalidToken):
		httpx.WriteError(c, httpx.NewError(http.StatusUnauthorized, "UNAUTHENTICATED", "Credentials are invalid or expired."))
	case errors.Is(err, ErrForbidden), errors.Is(err, identity.ErrForbidden):
		httpx.WriteError(c, httpx.NewError(http.StatusForbidden, "FORBIDDEN", "You do not have permission to perform this action."))
	case errors.Is(err, ErrNotFound):
		httpx.WriteError(c, httpx.NotFound())
	case errors.Is(err, ErrUnbalancedJournal):
		httpx.WriteError(c, httpx.NewError(http.StatusUnprocessableEntity, "UNBALANCED_JOURNAL", "Journal entries must have at least two legs with equal total debits and credits."))
	case errors.Is(err, ErrInsufficientFunds):
		httpx.WriteError(c, httpx.NewError(http.StatusUnprocessableEntity, "INSUFFICIENT_FUNDS", "Available balance is insufficient for this operation."))
	case errors.Is(err, ErrLimitExceeded):
		httpx.WriteError(c, httpx.NewError(http.StatusUnprocessableEntity, "LIMIT_EXCEEDED", "The requested amount exceeds configured account limits."))
	case errors.Is(err, ErrAccountFrozen):
		httpx.WriteError(c, httpx.NewError(http.StatusConflict, "ACCOUNT_FROZEN", "The account or wallet is currently frozen."))
	case errors.Is(err, ErrAccountClosed):
		httpx.WriteError(c, httpx.NewError(http.StatusConflict, "ACCOUNT_CLOSED", "The account or wallet is closed."))
	case errors.Is(err, ErrNonZeroBalance):
		httpx.WriteError(c, httpx.NewError(http.StatusConflict, "NON_ZERO_BALANCE", "All wallet balances must be zero before closing the account."))
	case errors.Is(err, ErrAlreadyReversed):
		httpx.WriteError(c, httpx.NewError(http.StatusConflict, "ALREADY_REVERSED", "This journal transaction has already been reversed."))
	case errors.Is(err, ErrIdempotencyConflict):
		httpx.WriteError(c, httpx.NewError(http.StatusConflict, "IDEMPOTENCY_CONFLICT", "The idempotency key was already used with a different request payload."))
	case errors.Is(err, ErrCurrencyMismatch):
		httpx.WriteError(c, httpx.NewError(http.StatusBadRequest, "CURRENCY_MISMATCH", "All accounts and entries in a financial operation must share the same currency."))
	case errors.Is(err, ErrInvalidInput):
		httpx.WriteError(c, httpx.NewError(http.StatusBadRequest, "INVALID_INPUT", "The financial request parameters are invalid."))
	case errors.Is(err, ErrConflict):
		httpx.WriteError(c, httpx.NewError(http.StatusConflict, "CONFLICT", "The requested change conflicts with the current state."))
	default:
		httpx.WriteError(c, httpx.Internal(err))
	}
}
