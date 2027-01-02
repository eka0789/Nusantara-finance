package hasura

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/nusantara-finance/nusantara-finance/internal/identity"
	"github.com/nusantara-finance/nusantara-finance/internal/merchant"
	"github.com/nusantara-finance/nusantara-finance/internal/txengine"
)

// actionEnvelope is the request shape Hasura posts to an Action handler.
type actionEnvelope struct {
	Action struct {
		Name string `json:"name"`
	} `json:"action"`
	Input            map[string]any    `json:"input"`
	SessionVariables map[string]string `json:"session_variables"`
}

// normalizeActionInput accepts both payload shapes Hasura can send to a
// synchronous Action handler. With a single argument named "input" the Go
// handler sees that argument's fields at the top level, while some Hasura
// versions wrap the argument object one level deeper under the argument name.
// Only the unambiguous nested shape is unwrapped so a genuinely flat input
// that happens to contain a field called "input" is left untouched.
func normalizeActionInput(in map[string]any) map[string]any {
	if len(in) == 1 {
		if nested, ok := in["input"].(map[string]any); ok {
			return nested
		}
	}
	if in == nil {
		return map[string]any{}
	}
	return in
}

// actionError is the error body Hasura forwards to GraphQL clients.
type actionError struct {
	Message    string            `json:"message"`
	Extensions map[string]string `json:"extensions"`
}

func (h *Handler) action(c *gin.Context) {
	if !h.secretMatches(c.GetHeader("X-Nusantara-Action-Secret"), h.cfg.ActionSecret) {
		writeJSON(c, http.StatusUnauthorized, actionError{Message: "action webhook secret missing or invalid", Extensions: map[string]string{"code": "unauthorized"}})
		return
	}
	var env actionEnvelope
	if err := decodeLimitedJSON(c, maxWebhookBodyBytes, &env); err != nil {
		writeJSON(c, http.StatusBadRequest, actionError{Message: "invalid action request body", Extensions: map[string]string{"code": "invalid_request"}})
		return
	}
	if env.Action.Name == "" {
		writeJSON(c, http.StatusBadRequest, actionError{Message: "action name is required", Extensions: map[string]string{"code": "invalid_request"}})
		return
	}
	env.Input = normalizeActionInput(env.Input)
	ctx := c.Request.Context()
	var (
		out any
		err error
	)
	switch env.Action.Name {
	case "register":
		out, err = h.actionRegister(ctx, env.Input)
	case "login":
		out, err = h.actionLogin(ctx, env.Input, c.ClientIP(), c.GetHeader("User-Agent"))
	case "requestPasswordReset":
		out, err = h.actionRequestPasswordReset(ctx, env.Input)
	case "completePasswordReset":
		out, err = h.actionCompletePasswordReset(ctx, env.Input)
	case "createTransfer":
		out, err = h.actionCreateTransfer(ctx, env)
	case "authorizeTransaction":
		out, err = h.actionAuthorizeTransaction(ctx, env)
	case "reverseTransaction":
		out, err = h.actionReverseTransaction(ctx, env)
	case "assignRole":
		out, err = h.actionAssignRole(ctx, env)
	case "decideApproval":
		out, err = h.actionDecideApproval(ctx, env)
	case "onboardMerchant":
		out, err = h.actionOnboardMerchant(ctx, env)
	case "verifyMerchant":
		out, err = h.actionVerifyMerchant(ctx, env)
	case "collectPayment":
		out, err = h.actionCollectPayment(ctx, env)
	default:
		writeJSON(c, http.StatusBadRequest, actionError{Message: "unknown action: " + env.Action.Name, Extensions: map[string]string{"code": "unknown_action"}})
		return
	}
	if err != nil {
		h.writeActionError(c, env.Action.Name, err)
		return
	}
	writeJSON(c, http.StatusOK, out)
}

// writeActionError maps domain errors to stable Hasura error codes. Internal
// errors are logged and returned as a generic 500 so database details never
// reach GraphQL clients (Hasura only forwards a 4xx body verbatim).
func (h *Handler) writeActionError(c *gin.Context, actionName string, err error) {
	type mapping struct {
		target error
		status int
		code   string
	}
	table := []mapping{
		{identity.ErrInvalidCredentials, http.StatusBadRequest, "invalid_credentials"},
		{identity.ErrLocked, http.StatusBadRequest, "account_locked"},
		{identity.ErrMFARequired, http.StatusBadRequest, "mfa_required"},
		{identity.ErrInvalidToken, http.StatusBadRequest, "invalid_token"},
		{identity.ErrForbidden, http.StatusBadRequest, "forbidden"},
		{identity.ErrConflict, http.StatusBadRequest, "conflict"},
		{identity.ErrResetDelivery, http.StatusBadRequest, "reset_delivery_failed"},
		{txengine.ErrInvalidInput, http.StatusBadRequest, "invalid_input"},
		{txengine.ErrNotFound, http.StatusBadRequest, "not_found"},
		{txengine.ErrForbidden, http.StatusBadRequest, "forbidden"},
		{txengine.ErrInvalidTransition, http.StatusBadRequest, "invalid_transition"},
		{txengine.ErrInsufficientFunds, http.StatusBadRequest, "insufficient_funds"},
		{txengine.ErrAccountFrozen, http.StatusBadRequest, "account_frozen"},
		{txengine.ErrAccountClosed, http.StatusBadRequest, "account_closed"},
		{txengine.ErrLimitExceeded, http.StatusBadRequest, "limit_exceeded"},
		{txengine.ErrIdempotencyConflict, http.StatusBadRequest, "idempotency_conflict"},
		{txengine.ErrAlreadyReversed, http.StatusBadRequest, "already_reversed"},
		{txengine.ErrCurrencyMismatch, http.StatusBadRequest, "currency_mismatch"},
		{txengine.ErrMakerCheckerConflict, http.StatusBadRequest, "maker_checker_conflict"},
		{merchant.ErrInvalidInput, http.StatusBadRequest, "invalid_input"},
		{merchant.ErrNotFound, http.StatusBadRequest, "not_found"},
		{merchant.ErrForbidden, http.StatusBadRequest, "forbidden"},
		{merchant.ErrConflict, http.StatusBadRequest, "conflict"},
		{merchant.ErrMerchantNotVerified, http.StatusBadRequest, "merchant_not_verified"},
		{errUnauthorized, http.StatusUnauthorized, "unauthorized"},
		{errInvalidInput, http.StatusBadRequest, "invalid_input"},
	}
	for _, m := range table {
		if errors.Is(err, m.target) {
			msg := err.Error()
			if errors.Is(err, identity.ErrResetDelivery) {
				// Never expose mail/SMS transport details to GraphQL clients.
				msg = "password reset delivery failed"
				h.log.Error().Err(err).Str("action", actionName).Msg("password reset delivery failed")
			}
			if m.status >= 500 {
				msg = "internal error"
			}
			writeJSON(c, m.status, actionError{Message: msg, Extensions: map[string]string{"code": m.code}})
			return
		}
	}
	h.log.Error().Err(err).Str("action", actionName).Msg("hasura action failed")
	writeJSON(c, http.StatusInternalServerError, actionError{Message: "internal error", Extensions: map[string]string{"code": "internal_error"}})
}

var (
	errUnauthorized = errors.New("unauthorized")
	errInvalidInput = errors.New("invalid input")
)

// principalFromSession rebuilds the caller identity from Hasura session
// variables and re-checks that the originating session is still live. Actions
// never trust a role name supplied by the client: domain services reload the
// user's permissions from PostgreSQL.
func (h *Handler) principalFromSession(ctx context.Context, env actionEnvelope) (identity.Principal, error) {
	vars := env.SessionVariables
	p := identity.Principal{
		UserID:    strings.TrimSpace(vars["x-hasura-user-id"]),
		SessionID: strings.TrimSpace(vars["x-hasura-session-id"]),
		TenantID:  strings.TrimSpace(vars["x-hasura-tenant-id"]),
	}
	if p.UserID == "" || p.SessionID == "" {
		return identity.Principal{}, errUnauthorized
	}
	active, err := h.identity.SessionActive(ctx, p.UserID, p.SessionID)
	if err != nil {
		return identity.Principal{}, err
	}
	if !active {
		return identity.Principal{}, errUnauthorized
	}
	return p, nil
}

// --- input extraction helpers -------------------------------------------------

func stringField(in map[string]any, key string) string {
	v, ok := in[key]
	if !ok || v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}

func int64Field(in map[string]any, key string) (int64, error) {
	v, ok := in[key]
	if !ok || v == nil {
		return 0, errInvalidInput
	}
	switch n := v.(type) {
	case float64:
		if n != float64(int64(n)) {
			return 0, errInvalidInput
		}
		return int64(n), nil
	case string:
		parsed, err := strconv.ParseInt(strings.TrimSpace(n), 10, 64)
		if err != nil {
			return 0, errInvalidInput
		}
		return parsed, nil
	default:
		return 0, errInvalidInput
	}
}

func int32Field(in map[string]any, key string) (int32, error) {
	n, err := int64Field(in, key)
	if err != nil {
		return 0, err
	}
	if n < -1<<31 || n > 1<<31-1 {
		return 0, errInvalidInput
	}
	return int32(n), nil
}

func boolField(in map[string]any, key string) bool {
	v, ok := in[key]
	if !ok || v == nil {
		return false
	}
	if b, ok := v.(bool); ok {
		return b
	}
	if s, ok := v.(string); ok {
		return strings.EqualFold(s, "true")
	}
	return false
}

func metadataField(in map[string]any, key string) map[string]any {
	if v, ok := in[key].(map[string]any); ok {
		return v
	}
	return nil
}

// --- anonymous actions --------------------------------------------------------

type authUserOutput struct {
	ID         string `json:"id"`
	Email      string `json:"email"`
	TenantID   string `json:"tenantId,omitempty"`
	Status     string `json:"status"`
	MFAEnabled bool   `json:"mfaEnabled"`
}

func (h *Handler) actionRegister(ctx context.Context, in map[string]any) (any, error) {
	user, err := h.identity.Register(ctx, stringField(in, "email"), stringField(in, "password"))
	if err != nil {
		if errors.Is(err, identity.ErrConflict) {
			return nil, identity.ErrConflict
		}
		// HashPassword and validation failures are invalid input, not server errors.
		if !errors.Is(err, identity.ErrConflict) && !errors.Is(err, identity.ErrForbidden) && !errors.Is(err, identity.ErrInvalidCredentials) {
			return nil, errInvalidInput
		}
		return nil, err
	}
	return authUserOutput{ID: user.ID, Email: user.Email, TenantID: user.TenantID, Status: user.Status, MFAEnabled: user.MFAEnabled}, nil
}

func (h *Handler) actionLogin(ctx context.Context, in map[string]any, ip, userAgent string) (any, error) {
	pair, err := h.identity.Login(ctx, stringField(in, "email"), stringField(in, "password"), stringField(in, "mfaCode"), stringField(in, "deviceLabel"), stringField(in, "deviceFingerprint"), ip, userAgent)
	if err != nil {
		return nil, err
	}
	return pair, nil
}

type acceptedOutput struct {
	Accepted bool `json:"accepted"`
}

// actionRequestPasswordReset never reveals whether the address exists; the
// reset token leaves the system only through the configured notifier.
func (h *Handler) actionRequestPasswordReset(ctx context.Context, in map[string]any) (any, error) {
	if _, err := h.identity.StartPasswordReset(ctx, stringField(in, "email")); err != nil {
		return nil, err
	}
	return acceptedOutput{Accepted: true}, nil
}

func (h *Handler) actionCompletePasswordReset(ctx context.Context, in map[string]any) (any, error) {
	if err := h.identity.CompletePasswordReset(ctx, stringField(in, "token"), stringField(in, "newPassword")); err != nil {
		if errors.Is(err, identity.ErrInvalidToken) {
			return nil, err
		}
		return nil, errInvalidInput
	}
	return acceptedOutput{Accepted: true}, nil
}

// --- transaction actions ------------------------------------------------------

type transferOutput struct {
	ID                  string `json:"id"`
	Reference           string `json:"reference"`
	TransactionType     string `json:"transactionType"`
	Status              string `json:"status"`
	SourceWalletID      string `json:"sourceWalletId"`
	DestinationWalletID string `json:"destinationWalletId"`
	Amount              string `json:"amount"`
	FeeAmount           string `json:"feeAmount"`
	TotalDebitAmount    string `json:"totalDebitAmount"`
	Currency            string `json:"currency"`
	Description         string `json:"description,omitempty"`
	FailureCode         string `json:"failureCode,omitempty"`
}

func toTransferOutput(tx txengine.Transaction) transferOutput {
	return transferOutput{
		ID:                  tx.ID,
		Reference:           tx.Reference,
		TransactionType:     tx.TransactionType,
		Status:              tx.Status,
		SourceWalletID:      tx.SourceWalletID,
		DestinationWalletID: tx.DestinationWalletID,
		Amount:              strconv.FormatInt(tx.Amount, 10),
		FeeAmount:           strconv.FormatInt(tx.FeeAmount, 10),
		TotalDebitAmount:    strconv.FormatInt(tx.TotalDebitAmount, 10),
		Currency:            tx.Currency,
		Description:         tx.Description,
		FailureCode:         tx.FailureCode,
	}
}

func (h *Handler) actionCreateTransfer(ctx context.Context, env actionEnvelope) (any, error) {
	p, err := h.principalFromSession(ctx, env)
	if err != nil {
		return nil, err
	}
	amount, err := int64Field(env.Input, "amount")
	if err != nil {
		return nil, err
	}
	req := txengine.CreateTransferRequest{
		TransactionType:      stringField(env.Input, "transactionType"),
		SourceWalletID:       stringField(env.Input, "sourceWalletId"),
		DestinationWalletID:  stringField(env.Input, "destinationWalletId"),
		Amount:               amount,
		Description:          stringField(env.Input, "description"),
		IdempotencyKey:       stringField(env.Input, "idempotencyKey"),
		RequireAuthorization: boolField(env.Input, "requireAuthorization"),
		Metadata:             metadataField(env.Input, "metadata"),
	}
	tx, err := h.txengine.CreateInternalTransfer(ctx, p, req)
	if err != nil {
		return nil, err
	}
	return toTransferOutput(tx), nil
}

func (h *Handler) actionAuthorizeTransaction(ctx context.Context, env actionEnvelope) (any, error) {
	p, err := h.principalFromSession(ctx, env)
	if err != nil {
		return nil, err
	}
	tx, err := h.txengine.AuthorizeTransaction(ctx, p, stringField(env.Input, "transactionId"), stringField(env.Input, "idempotencyKey"))
	if err != nil {
		return nil, err
	}
	return toTransferOutput(tx), nil
}

func (h *Handler) actionReverseTransaction(ctx context.Context, env actionEnvelope) (any, error) {
	p, err := h.principalFromSession(ctx, env)
	if err != nil {
		return nil, err
	}
	tx, err := h.txengine.ReverseTransaction(ctx, p, stringField(env.Input, "transactionId"), stringField(env.Input, "reason"), stringField(env.Input, "idempotencyKey"))
	if err != nil {
		return nil, err
	}
	return toTransferOutput(tx), nil
}

// --- governance actions -------------------------------------------------------

type approvalOutput struct {
	ApprovalID string `json:"approvalId"`
	Approved   bool   `json:"approved"`
}

func (h *Handler) actionAssignRole(ctx context.Context, env actionEnvelope) (any, error) {
	p, err := h.principalFromSession(ctx, env)
	if err != nil {
		return nil, err
	}
	roleCode := strings.ToUpper(strings.TrimSpace(stringField(env.Input, "roleCode")))
	approvalID, err := h.identity.AssignRole(ctx, p, stringField(env.Input, "userId"), roleCode, stringField(env.Input, "tenantId"))
	if err != nil {
		return nil, err
	}
	return approvalOutput{ApprovalID: approvalID}, nil
}

func (h *Handler) actionDecideApproval(ctx context.Context, env actionEnvelope) (any, error) {
	p, err := h.principalFromSession(ctx, env)
	if err != nil {
		return nil, err
	}
	approvalID := stringField(env.Input, "approvalId")
	approve := boolField(env.Input, "approve")
	if err := h.identity.DecideApproval(ctx, p, approvalID, approve); err != nil {
		return nil, err
	}
	return approvalOutput{ApprovalID: approvalID, Approved: approve}, nil
}

// --- merchant actions ---------------------------------------------------------

type merchantOutput struct {
	ID                 string `json:"id"`
	MerchantCode       string `json:"merchantCode"`
	BusinessName       string `json:"businessName"`
	BusinessType       string `json:"businessType"`
	Currency           string `json:"currency"`
	FeeBPS             int32  `json:"feeBps"`
	VerificationStatus string `json:"verificationStatus"`
	Status             string `json:"status"`
}

func toMerchantOutput(m merchant.Merchant) merchantOutput {
	return merchantOutput{
		ID: m.ID, MerchantCode: m.MerchantCode, BusinessName: m.BusinessName, BusinessType: m.BusinessType,
		Currency: m.Currency, FeeBPS: m.FeeBPS, VerificationStatus: m.VerificationStatus, Status: m.Status,
	}
}

func (h *Handler) actionOnboardMerchant(ctx context.Context, env actionEnvelope) (any, error) {
	p, err := h.principalFromSession(ctx, env)
	if err != nil {
		return nil, err
	}
	feeBPS, err := int32Field(env.Input, "feeBps")
	if err != nil {
		return nil, err
	}
	m, err := h.merchant.OnboardMerchant(ctx, p, stringField(env.Input, "businessName"), stringField(env.Input, "businessType"), stringField(env.Input, "taxId"), stringField(env.Input, "currency"), feeBPS)
	if err != nil {
		return nil, err
	}
	return toMerchantOutput(m), nil
}

func (h *Handler) actionVerifyMerchant(ctx context.Context, env actionEnvelope) (any, error) {
	p, err := h.principalFromSession(ctx, env)
	if err != nil {
		return nil, err
	}
	m, err := h.merchant.VerifyMerchant(ctx, p, stringField(env.Input, "merchantId"), stringField(env.Input, "decision"), stringField(env.Input, "reason"))
	if err != nil {
		return nil, err
	}
	return toMerchantOutput(m), nil
}

type merchantPaymentOutput struct {
	ID          string `json:"id"`
	Reference   string `json:"reference"`
	MerchantID  string `json:"merchantId"`
	GrossAmount string `json:"grossAmount"`
	FeeAmount   string `json:"feeAmount"`
	NetAmount   string `json:"netAmount"`
	Currency    string `json:"currency"`
	Status      string `json:"status"`
}

func (h *Handler) actionCollectPayment(ctx context.Context, env actionEnvelope) (any, error) {
	p, err := h.principalFromSession(ctx, env)
	if err != nil {
		return nil, err
	}
	gross, err := int64Field(env.Input, "grossAmount")
	if err != nil {
		return nil, err
	}
	tx, err := h.merchant.CollectPayment(ctx, p, stringField(env.Input, "merchantId"), stringField(env.Input, "providerCode"), stringField(env.Input, "providerRef"), gross, stringField(env.Input, "idempotencyKey"), stringField(env.Input, "description"))
	if err != nil {
		return nil, err
	}
	return merchantPaymentOutput{
		ID: tx.ID, Reference: tx.Reference, MerchantID: tx.MerchantID,
		GrossAmount: strconv.FormatInt(tx.GrossAmount, 10), FeeAmount: strconv.FormatInt(tx.FeeAmount, 10),
		NetAmount: strconv.FormatInt(tx.NetAmount, 10), Currency: tx.Currency, Status: tx.Status,
	}, nil
}
