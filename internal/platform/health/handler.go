package health

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/nusantara-finance/nusantara-finance/internal/platform/httpx"
)

// Handler serves Kubernetes-style liveness and readiness endpoints.
type Handler struct {
	service string
	version string
	checker *Checker
}

// NewHandler creates probe handlers for the given service identity.
func NewHandler(service, version string, checker *Checker) *Handler {
	return &Handler{service: service, version: version, checker: checker}
}

// Live returns 200 whenever the process can serve HTTP. It does not touch
// dependencies, so a database outage does not cause a restart loop.
func (h *Handler) Live(c *gin.Context) {
	httpx.Respond(c, http.StatusOK, struct {
		Status  string `json:"status"`
		Service string `json:"service"`
		Version string `json:"version"`
	}{Status: "ok", Service: h.service, Version: h.version})
}

// Ready returns 200 only when every required dependency answers within the
// configured timeout. Failure returns 503 with only up/down statuses.
func (h *Handler) Ready(c *gin.Context) {
	checks, ready := h.checker.Check(c.Request.Context())
	if !ready {
		details := struct {
			Checks map[string]string `json:"checks"`
		}{Checks: checks}
		httpx.WriteError(c, httpx.ServiceUnavailable("Service dependencies are not ready.").WithDetails(details))
		return
	}
	httpx.Respond(c, http.StatusOK, struct {
		Status string            `json:"status"`
		Checks map[string]string `json:"checks"`
	}{Status: "ready", Checks: checks})
}
