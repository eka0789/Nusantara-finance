// Package app is the composition root that wires configuration, infrastructure,
// middleware, and HTTP routes.
package app

import (
	"fmt"

	"github.com/gin-gonic/gin"
	"github.com/rs/zerolog"

	"github.com/nusantara-finance/nusantara-finance/internal/customer"
	"github.com/nusantara-finance/nusantara-finance/internal/financial"
	"github.com/nusantara-finance/nusantara-finance/internal/hasura"
	"github.com/nusantara-finance/nusantara-finance/internal/identity"
	"github.com/nusantara-finance/nusantara-finance/internal/merchant"
	"github.com/nusantara-finance/nusantara-finance/internal/payments"
	"github.com/nusantara-finance/nusantara-finance/internal/platform/buildinfo"
	"github.com/nusantara-finance/nusantara-finance/internal/platform/config"
	"github.com/nusantara-finance/nusantara-finance/internal/platform/health"
	"github.com/nusantara-finance/nusantara-finance/internal/platform/httpx"
	"github.com/nusantara-finance/nusantara-finance/internal/platform/metrics"
	"github.com/nusantara-finance/nusantara-finance/internal/platform/middleware"
	"github.com/nusantara-finance/nusantara-finance/internal/platform/ratelimit"
	"github.com/nusantara-finance/nusantara-finance/internal/platform/telemetry"
	"github.com/nusantara-finance/nusantara-finance/internal/riskcompliance"
	"github.com/nusantara-finance/nusantara-finance/internal/txengine"
)

// Dependencies are the collaborators needed to construct the HTTP router.
type Dependencies struct {
	Config         config.Config
	Logger         zerolog.Logger
	Health         *health.Checker
	RateLimiter    ratelimit.Limiter
	Identity       *identity.Service
	Customer       *customer.Service
	Financial      *financial.Service
	TxEngine       *txengine.Engine
	Payments       *payments.Service
	Merchant       *merchant.Service
	RiskCompliance *riskcompliance.Service
	Hasura         *hasura.Handler
	Metrics        *metrics.Metrics
}

// NewRouter builds the Gin engine and registers every Phase 1 route.
func NewRouter(deps Dependencies) (*gin.Engine, error) {
	if deps.Health == nil {
		return nil, fmt.Errorf("health checker is required")
	}
	if deps.Config.RateLimit.Enabled && deps.RateLimiter == nil {
		return nil, fmt.Errorf("rate limiter is required when rate limiting is enabled")
	}

	if deps.Config.App.Environment == config.EnvTest {
		gin.SetMode(gin.TestMode)
	} else {
		gin.SetMode(gin.ReleaseMode)
	}

	router := gin.New()
	router.HandleMethodNotAllowed = true
	router.RedirectTrailingSlash = false
	router.RedirectFixedPath = false
	if err := router.SetTrustedProxies(deps.Config.HTTP.TrustedProxies); err != nil {
		return nil, fmt.Errorf("configure trusted proxies: %w", err)
	}

	if deps.Metrics != nil && deps.Config.Observability.MetricsEnabled {
		// RED metrics run outermost so even panics recovered below are counted.
		router.Use(deps.Metrics.HTTPMiddleware(deps.Config.App.Name, deps.Config.Observability.MetricsPath))
	}
	router.Use(
		telemetry.HTTPTracing(deps.Config.App.Name),
		middleware.RequestID(),
		middleware.RequestLogger(deps.Logger),
		middleware.Recovery(),
		middleware.SecurityHeaders(deps.Config.App.IsProduction()),
		middleware.CORS(deps.Config.HTTP.CORSAllowedOrigins),
	)

	router.NoRoute(func(c *gin.Context) { httpx.WriteError(c, httpx.NotFound()) })
	router.NoMethod(func(c *gin.Context) { httpx.WriteError(c, httpx.MethodNotAllowed()) })

	probes := health.NewHandler(deps.Config.App.Name, buildinfo.Version, deps.Health)
	router.GET("/health/live", probes.Live)
	router.GET("/health/ready", probes.Ready)
	if deps.Metrics != nil && deps.Config.Observability.MetricsEnabled {
		// Prometheus exposition endpoint. Scrapers reach it in-cluster; the
		// public WAF ingress must not expose /metrics (see docs/OBSERVABILITY.md).
		router.GET(deps.Config.Observability.MetricsPath, gin.WrapH(deps.Metrics.Handler()))
	}

	info := func(c *gin.Context) {
		httpx.Respond(c, 200, buildinfo.Current(deps.Config.App.Name))
	}
	apiV1 := router.Group("/api/v1")
	if deps.Config.RateLimit.Enabled && deps.RateLimiter != nil {
		apiV1.Use(middleware.RateLimit(deps.RateLimiter, deps.Config.RateLimit))
	}
	apiV1.GET("", info)
	if deps.Identity != nil {
		identity.RegisterRoutes(apiV1, deps.Identity, deps.Config.HTTP.MaxBodyBytes, deps.RateLimiter, deps.Config.RateLimit, deps.Logger)
	}
	if deps.Customer != nil {
		customer.RegisterRoutes(apiV1, deps.Customer, deps.Identity, deps.Config.HTTP.MaxBodyBytes, deps.Config.Customer.UploadMaxBytes)
	}
	if deps.Financial != nil {
		financial.RegisterRoutes(apiV1, deps.Financial, deps.Identity, deps.Config.HTTP.MaxBodyBytes)
	}
	if deps.TxEngine != nil {
		txengine.RegisterRoutes(apiV1, deps.TxEngine, deps.Identity, deps.Config.HTTP.MaxBodyBytes)
	}
	if deps.Payments != nil {
		payments.RegisterRoutes(apiV1, deps.Payments, deps.Identity, deps.Config.HTTP.MaxBodyBytes)
	}
	if deps.Merchant != nil {
		merchant.RegisterRoutes(apiV1, deps.Merchant, deps.Identity, deps.Config.HTTP.MaxBodyBytes)
	}
	if deps.RiskCompliance != nil {
		riskcompliance.RegisterRoutes(apiV1, deps.RiskCompliance, deps.Identity, deps.Config.HTTP.MaxBodyBytes)
	}
	// Hasura webhooks live outside /api/v1: they authenticate with shared
	// secrets and must never be exposed through public ingress.
	if deps.Hasura != nil {
		var hasuraMW []gin.HandlerFunc
		if deps.Config.RateLimit.Enabled && deps.RateLimiter != nil {
			hasuraMW = append(hasuraMW, middleware.RateLimit(deps.RateLimiter, deps.Config.RateLimit))
		}
		deps.Hasura.RegisterRoutes(router, hasuraMW...)
	}

	return router, nil
}
