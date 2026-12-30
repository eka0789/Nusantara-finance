package riskcompliance

import (
	"errors"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/nusantara-finance/nusantara-finance/internal/identity"
	"github.com/nusantara-finance/nusantara-finance/internal/platform/httpx"
)

const principalKey = "riskcompliance.principal"

type Handler struct {
	service  *Service
	identity *identity.Service
	maxBody  int64
}

func RegisterRoutes(router *gin.RouterGroup, service *Service, idSvc *identity.Service, maxBody int64) {
	h := &Handler{service: service, identity: idSvc, maxBody: maxBody}
	auth := h.authenticate()

	r := router.Group("/risk")
	r.Use(auth)
	r.GET("/rules", h.listRules)
	r.POST("/evaluate", h.evaluate)
	r.POST("/alerts/:alertID/status", h.updateAlert)
	r.POST("/cases/:caseID/evidence", h.attachRiskEvidence)
	r.POST("/cases/:caseID/propose", h.proposeRiskCase)
	r.POST("/cases/:caseID/approve", h.approveRiskCase)

	c := router.Group("/compliance")
	c.Use(auth)
	c.POST("/aml-cases/:caseID/propose", h.proposeAML)
	c.POST("/aml-cases/:caseID/approve", h.approveAML)
	c.POST("/sars", h.draftSAR)
	c.POST("/sars/:sarID/approve-submit", h.approveSubmitSAR)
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

func (h *Handler) listRules(c *gin.Context) {
	items, err := h.service.ListRules(c.Request.Context(), principal(c))
	if err != nil {
		h.writeError(c, err)
		return
	}
	httpx.Respond(c, http.StatusOK, items)
}

func (h *Handler) evaluate(c *gin.Context) {
	var in EvaluateRiskRequest
	if e := httpx.DecodeAndValidateJSON(c, &in, h.maxBody); e != nil {
		httpx.WriteError(c, e)
		return
	}
	out, err := h.service.EvaluateTransactionRisk(c.Request.Context(), principal(c), in)
	if err != nil {
		h.writeError(c, err)
		return
	}
	httpx.Respond(c, http.StatusCreated, out)
}

func (h *Handler) updateAlert(c *gin.Context) {
	var in struct {
		Status string `json:"status" validate:"required,oneof=ACKNOWLEDGED ESCALATED DISMISSED RESOLVED"`
		Notes  string `json:"notes" validate:"omitempty,max=500"`
	}
	if e := httpx.DecodeAndValidateJSON(c, &in, h.maxBody); e != nil {
		httpx.WriteError(c, e)
		return
	}
	out, err := h.service.UpdateAlertStatus(c.Request.Context(), principal(c), c.Param("alertID"), in.Status, in.Notes)
	if err != nil {
		h.writeError(c, err)
		return
	}
	httpx.Respond(c, http.StatusOK, out)
}

func (h *Handler) attachRiskEvidence(c *gin.Context) {
	var in struct {
		CaseScope    string `json:"caseScope" validate:"omitempty,oneof=RISK_CASE AML_CASE SAR"`
		EvidenceType string `json:"evidenceType" validate:"required,oneof=TRANSACTION_LOG DEVICE_TELEMETRY KYC_DOCUMENT SCREENING_HIT STATEMENT_EXPORT ANALYST_NOTE"`
		ReferenceID  string `json:"referenceId" validate:"required,min=1,max=160"`
		Summary      string `json:"summary" validate:"required,min=2,max=500"`
	}
	if e := httpx.DecodeAndValidateJSON(c, &in, h.maxBody); e != nil {
		httpx.WriteError(c, e)
		return
	}
	scope := in.CaseScope
	if scope == "" {
		scope = "RISK_CASE"
	}
	out, err := h.service.AttachEvidence(c.Request.Context(), principal(c), scope, c.Param("caseID"), in.EvidenceType, in.ReferenceID, in.Summary)
	if err != nil {
		h.writeError(c, err)
		return
	}
	httpx.Respond(c, http.StatusCreated, out)
}

func (h *Handler) proposeRiskCase(c *gin.Context) {
	var in struct {
		ProposedDecision string `json:"proposedDecision" validate:"required,oneof=APPROVED_RELEASE CONFIRMED_FRAUD ESCALATED_AML"`
		Notes            string `json:"notes" validate:"required,min=3,max=1000"`
	}
	if e := httpx.DecodeAndValidateJSON(c, &in, h.maxBody); e != nil {
		httpx.WriteError(c, e)
		return
	}
	out, err := h.service.ProposeRiskCaseOutcome(c.Request.Context(), principal(c), c.Param("caseID"), in.ProposedDecision, in.Notes)
	if err != nil {
		h.writeError(c, err)
		return
	}
	httpx.Respond(c, http.StatusOK, out)
}

func (h *Handler) approveRiskCase(c *gin.Context) {
	var in struct {
		Notes string `json:"notes" validate:"omitempty,max=1000"`
	}
	if e := httpx.DecodeAndValidateJSON(c, &in, h.maxBody); e != nil {
		httpx.WriteError(c, e)
		return
	}
	out, err := h.service.ApproveRiskCaseOutcome(c.Request.Context(), principal(c), c.Param("caseID"), in.Notes)
	if err != nil {
		h.writeError(c, err)
		return
	}
	httpx.Respond(c, http.StatusOK, out)
}

func (h *Handler) proposeAML(c *gin.Context) {
	var in struct {
		ProposedOutcome string `json:"proposedOutcome" validate:"required,oneof=CLEARED SAR_FILED BLOCKED"`
		Notes           string `json:"notes" validate:"required,min=3,max=1000"`
	}
	if e := httpx.DecodeAndValidateJSON(c, &in, h.maxBody); e != nil {
		httpx.WriteError(c, e)
		return
	}
	out, err := h.service.ProposeAMLOutcome(c.Request.Context(), principal(c), c.Param("caseID"), in.ProposedOutcome, in.Notes)
	if err != nil {
		h.writeError(c, err)
		return
	}
	httpx.Respond(c, http.StatusOK, out)
}

func (h *Handler) approveAML(c *gin.Context) {
	out, err := h.service.ApproveAMLOutcome(c.Request.Context(), principal(c), c.Param("caseID"))
	if err != nil {
		h.writeError(c, err)
		return
	}
	httpx.Respond(c, http.StatusOK, out)
}

func (h *Handler) draftSAR(c *gin.Context) {
	var in struct {
		ScreeningCaseID    string              `json:"screeningCaseId" validate:"required,uuid4"`
		SuspiciousAmount   int64               `json:"suspiciousAmount" validate:"gte=0"`
		Currency           string              `json:"currency" validate:"required,len=3"`
		Narrative          string              `json:"narrative" validate:"required,min=10,max=4000"`
		AdapterCode        string              `json:"adapterCode" validate:"omitempty,max=60"`
		AdapterVersion     string              `json:"adapterVersion" validate:"omitempty,max=32"`
		EvidenceReferences []EvidenceReference `json:"evidenceReferences"`
	}
	if e := httpx.DecodeAndValidateJSON(c, &in, h.maxBody); e != nil {
		httpx.WriteError(c, e)
		return
	}
	out, err := h.service.DraftSAR(c.Request.Context(), principal(c), in.ScreeningCaseID, in.SuspiciousAmount, in.Currency, in.Narrative, in.AdapterCode, in.AdapterVersion, in.EvidenceReferences)
	if err != nil {
		h.writeError(c, err)
		return
	}
	httpx.Respond(c, http.StatusCreated, out)
}

func (h *Handler) approveSubmitSAR(c *gin.Context) {
	out, err := h.service.ApproveAndSubmitSAR(c.Request.Context(), principal(c), c.Param("sarID"))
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
	case errors.Is(err, ErrMakerCheckerConflict):
		httpx.WriteError(c, httpx.NewError(http.StatusForbidden, "MAKER_CHECKER_CONFLICT", "Checker must be distinct from the maker."))
	case errors.Is(err, ErrForbidden), errors.Is(err, identity.ErrForbidden):
		httpx.WriteError(c, httpx.NewError(http.StatusForbidden, "FORBIDDEN", "You do not have permission to perform this action."))
	case errors.Is(err, ErrNotFound), errors.Is(err, ErrAdapterNotFound):
		httpx.WriteError(c, httpx.NotFound())
	case errors.Is(err, ErrConflict):
		httpx.WriteError(c, httpx.NewError(http.StatusConflict, "CONFLICT", "The requested change conflicts with the current state."))
	case errors.Is(err, ErrInvalidInput):
		httpx.WriteError(c, httpx.NewError(http.StatusBadRequest, "INVALID_INPUT", "The risk or compliance request parameters are invalid."))
	default:
		httpx.WriteError(c, httpx.Internal(err))
	}
}
