// Package hasura implements the Go webhooks required by the Hasura GraphQL
// layer: the authentication webhook, Action handlers, and Event Trigger
// handlers. Hasura only exposes a read model over PostgreSQL; every write goes
// through these Actions and the existing domain services so business
// invariants (double-entry ledger, maker-checker, session validation) remain
// enforced in Go.
package hasura

import (
	"crypto/subtle"
	"errors"
	"io"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/rs/zerolog"

	"github.com/nusantara-finance/nusantara-finance/internal/identity"
	"github.com/nusantara-finance/nusantara-finance/internal/merchant"
	"github.com/nusantara-finance/nusantara-finance/internal/platform/config"
	"github.com/nusantara-finance/nusantara-finance/internal/txengine"
)

const maxWebhookBodyBytes = 1 << 20

// Handler serves the HTTP endpoints Hasura calls. All endpoints are mounted
// under /internal/hasura and must not be exposed through public ingress.
type Handler struct {
	cfg      config.HasuraConfig
	db       *pgxpool.Pool
	identity *identity.Service
	txengine *txengine.Engine
	merchant *merchant.Service
	log      zerolog.Logger
}

// NewHandler validates dependencies and returns a Hasura webhook handler.
func NewHandler(cfg config.HasuraConfig, db *pgxpool.Pool, idSvc *identity.Service, engine *txengine.Engine, merchantSvc *merchant.Service, log zerolog.Logger) (*Handler, error) {
	if !cfg.Enabled {
		return nil, errors.New("hasura bridge is disabled")
	}
	if db == nil || idSvc == nil || engine == nil || merchantSvc == nil {
		return nil, errors.New("hasura bridge requires database, identity, transaction engine, and merchant services")
	}
	return &Handler{cfg: cfg, db: db, identity: idSvc, txengine: engine, merchant: merchantSvc, log: log}, nil
}

// RegisterRoutes mounts the internal Hasura webhook endpoints.
func (h *Handler) RegisterRoutes(router *gin.Engine, mw ...gin.HandlerFunc) {
	group := router.Group("/internal/hasura", mw...)
	group.GET("/auth", h.auth)
	group.POST("/actions", h.action)
	group.POST("/events", h.event)
}

func (h *Handler) secretMatches(provided, expected string) bool {
	if provided == "" || expected == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(provided), []byte(expected)) == 1
}

func bearerToken(header string) string {
	parts := strings.Fields(header)
	if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") {
		return ""
	}
	return parts[1]
}

func decodeLimitedJSON(c *gin.Context, limit int64, dst any) error {
	if c.Request.Body == nil {
		return errors.New("request body is required")
	}
	body, err := io.ReadAll(io.LimitReader(c.Request.Body, limit+1))
	if err != nil {
		return err
	}
	if int64(len(body)) > limit {
		return errors.New("request body too large")
	}
	if len(strings.TrimSpace(string(body))) == 0 {
		return errors.New("request body is required")
	}
	return jsonUnmarshal(body, dst)
}

func writeJSON(c *gin.Context, status int, payload any) {
	c.Header("Cache-Control", "no-store")
	c.JSON(status, payload)
}
