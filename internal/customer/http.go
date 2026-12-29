package customer

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"

	"github.com/nusantara-finance/nusantara-finance/internal/identity"
	"github.com/nusantara-finance/nusantara-finance/internal/platform/httpx"
)

const principalKey = "customer.principal"

// Handler serves customer/KYC endpoints under /api/v1/customer.
type Handler struct {
	service   *Service
	identity  *identity.Service
	maxBody   int64
	uploadMax int64
}

func RegisterRoutes(router *gin.RouterGroup, service *Service, idSvc *identity.Service, maxBody, uploadMax int64) {
	h := &Handler{service: service, identity: idSvc, maxBody: maxBody, uploadMax: uploadMax}
	g := router.Group("/customer")
	g.Use(h.authenticate())
	g.POST("/profiles", h.createProfile)
	g.GET("/profiles/me", h.myProfile)
	g.GET("/profiles/:userID", h.getProfile)
	g.POST("/addresses", h.addAddress)
	g.POST("/consents", h.recordConsent)
	g.POST("/kyc/submit", h.submit)
	g.GET("/kyc/cases", h.queue)
	g.POST("/kyc/cases/:caseID/documents", h.upload)
	g.POST("/kyc/cases/:caseID/review", h.review)
	g.POST("/kyc/cases/:caseID/expire", h.expire)
	g.GET("/documents/:documentID", h.download)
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

func (h *Handler) createProfile(c *gin.Context) {
	var in struct {
		FullName       string `json:"fullName" validate:"required,min=2,max=160"`
		DateOfBirth    string `json:"dateOfBirth" validate:"required,len=10"`
		IdentityNumber string `json:"identityNumber" validate:"required,min=8,max=32"`
	}
	if e := httpx.DecodeAndValidateJSON(c, &in, h.maxBody); e != nil {
		httpx.WriteError(c, e)
		return
	}
	profile, err := h.service.CreateProfile(c.Request.Context(), principal(c), in.FullName, in.DateOfBirth, in.IdentityNumber)
	if err != nil {
		h.writeError(c, err)
		return
	}
	httpx.Respond(c, http.StatusCreated, profile)
}

func (h *Handler) myProfile(c *gin.Context) {
	p := principal(c)
	profile, err := h.service.Profile(c.Request.Context(), p, p.UserID)
	if err != nil {
		h.writeError(c, err)
		return
	}
	httpx.Respond(c, http.StatusOK, profile)
}

func (h *Handler) getProfile(c *gin.Context) {
	profile, err := h.service.Profile(c.Request.Context(), principal(c), c.Param("userID"))
	if err != nil {
		h.writeError(c, err)
		return
	}
	httpx.Respond(c, http.StatusOK, profile)
}

func (h *Handler) addAddress(c *gin.Context) {
	var in struct {
		Label   string `json:"label" validate:"required,min=1,max=60"`
		Address string `json:"address" validate:"required,min=8,max=1000"`
	}
	if e := httpx.DecodeAndValidateJSON(c, &in, h.maxBody); e != nil {
		httpx.WriteError(c, e)
		return
	}
	id, err := h.service.AddAddress(c.Request.Context(), principal(c), in.Label, in.Address)
	if err != nil {
		h.writeError(c, err)
		return
	}
	httpx.Respond(c, http.StatusCreated, gin.H{"id": id})
}

func (h *Handler) recordConsent(c *gin.Context) {
	var in struct {
		Purpose string `json:"purpose" validate:"required,min=1,max=100"`
		Version string `json:"version" validate:"required,min=1,max=32"`
		Granted bool   `json:"granted"`
	}
	if e := httpx.DecodeAndValidateJSON(c, &in, h.maxBody); e != nil {
		httpx.WriteError(c, e)
		return
	}
	if err := h.service.RecordConsent(c.Request.Context(), principal(c), in.Purpose, in.Version, in.Granted, c.ClientIP()); err != nil {
		h.writeError(c, err)
		return
	}
	httpx.Respond(c, http.StatusOK, gin.H{"recorded": true})
}

func (h *Handler) submit(c *gin.Context) {
	id, err := h.service.Submit(c.Request.Context(), principal(c))
	if err != nil {
		h.writeError(c, err)
		return
	}
	httpx.Respond(c, http.StatusOK, gin.H{"caseId": id, "status": "SUBMITTED"})
}

func (h *Handler) queue(c *gin.Context) {
	items, err := h.service.Queue(c.Request.Context(), principal(c))
	if err != nil {
		h.writeError(c, err)
		return
	}
	httpx.Respond(c, http.StatusOK, items)
}

// upload accepts the raw file body. Headers: Content-Type is the document
// MIME type; query ?kind=identity_front|identity_back|selfie|address_proof|other.
func (h *Handler) upload(c *gin.Context) {
	kind := c.Query("kind")
	contentType := c.GetHeader("Content-Type")
	data, err := io.ReadAll(io.LimitReader(c.Request.Body, h.uploadMax+1))
	if err != nil {
		h.writeError(c, ErrInvalidDocument)
		return
	}
	docID, url, err := h.service.Upload(c.Request.Context(), principal(c), c.Param("caseID"), kind, contentType, bytes.NewReader(data), int64(len(data)))
	if err != nil {
		h.writeError(c, err)
		return
	}
	httpx.Respond(c, http.StatusCreated, gin.H{"documentId": docID, "downloadUrl": url, "scanStatus": "clean"})
}

func (h *Handler) review(c *gin.Context) {
	var in struct {
		Action string `json:"action" validate:"required,oneof=start_review approve reject needs_correction"`
		Reason string `json:"reason" validate:"omitempty,max=500"`
	}
	if e := httpx.DecodeAndValidateJSON(c, &in, h.maxBody); e != nil {
		httpx.WriteError(c, e)
		return
	}
	status, err := h.service.Review(c.Request.Context(), principal(c), c.Param("caseID"), in.Action, in.Reason)
	if err != nil {
		h.writeError(c, err)
		return
	}
	httpx.Respond(c, http.StatusOK, gin.H{"caseId": c.Param("caseID"), "status": status})
}

func (h *Handler) expire(c *gin.Context) {
	status, err := h.service.Expire(c.Request.Context(), principal(c), c.Param("caseID"))
	if err != nil {
		h.writeError(c, err)
		return
	}
	httpx.Respond(c, http.StatusOK, gin.H{"caseId": c.Param("caseID"), "status": status})
}

func (h *Handler) download(c *gin.Context) {
	expires, err := strconv.ParseInt(c.Query("expires"), 10, 64)
	if err != nil {
		h.writeError(c, ErrForbidden)
		return
	}
	rc, err := h.service.Download(c.Request.Context(), principal(c), c.Param("documentID"), expires, c.Query("signature"))
	if err != nil {
		h.writeError(c, err)
		return
	}
	defer rc.Close() //nolint:errcheck
	c.Header("Cache-Control", "no-store")
	c.DataFromReader(http.StatusOK, -1, "application/octet-stream", rc, nil)
}

func (h *Handler) writeError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, ErrInvalidDocument):
		httpx.WriteError(c, httpx.NewError(400, "INVALID_DOCUMENT", "The uploaded document is invalid."))
	case errors.Is(err, ErrForbidden), errors.Is(err, identity.ErrForbidden):
		httpx.WriteError(c, httpx.NewError(403, "FORBIDDEN", "You do not have permission to perform this action."))
	case errors.Is(err, ErrConflict), errors.Is(err, identity.ErrConflict):
		httpx.WriteError(c, httpx.NewError(409, "CONFLICT", "The requested change conflicts with the current state."))
	case errors.Is(err, pgx.ErrNoRows):
		httpx.WriteError(c, httpx.NotFound())
	case errors.Is(err, identity.ErrInvalidToken):
		httpx.WriteError(c, httpx.NewError(401, "UNAUTHENTICATED", "Credentials are invalid or expired."))
	default:
		httpx.WriteError(c, httpx.Internal(err))
	}
}
