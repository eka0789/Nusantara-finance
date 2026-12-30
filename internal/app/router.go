// Package app is the composition root that wires configuration, infrastructure,
// middleware, and HTTP routes.
package app

import (
	"fmt"

	"github.com/gin-gonic/gin"
	"github.com/rs/zerolog"

	"github.com/nusantara-finance/nusantara-finance/internal/customer"
	"github.com/nusantara-finance/nusantara-finance/internal/financial"
	"github.com/nusantara-finance/nusantara-finance/internal/identity"
	"github.com/nusantara-finance/nusantara-finance/internal/merchant"
	"github.com/nusantara-finance/nusantara-finance/internal/payments"
	"github.com/nusantara-finance/nusantara-finance/internal/platform/buildinfo"
	"github.com/nusantara-finance/nusantara-finance/internal/platform/config"
	"github.com/nusantara-finance/nusantara-finance/internal/platform/health"
	"github.com/nusantara-finance/nusantara-finance/internal/platform/httpx"
	"github.com/nusantara-finance/nusantara-finance/internal/platform/middleware"
	"github.com/nusantara-finance/nusantara-finance/internal/platform/ratelimit"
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

	router.Use(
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

	info := func(c *gin.Context) {
		httpx.Respond(c, 200, buildinfo.Current(deps.Config.App.Name))
	}
	if deps.Config.RateLimit.Enabled {
		router.GET("/api/v1",
			middleware.RateLimit(deps.RateLimiter, deps.Config.RateLimit),
			info,
		)
	} else {
		router.GET("/api/v1", info)
	}
	if deps.Identity != nil {
		identity.RegisterRoutes(router.Group("/api/v1"), deps.Identity, deps.Config.HTTP.MaxBodyBytes, deps.RateLimiter, deps.Config.RateLimit)
	}
	if deps.Customer != nil {
		customer.RegisterRoutes(router.Group("/api/v1"), deps.Customer, deps.Identity, deps.Config.HTTP.MaxBodyBytes, deps.Config.Customer.UploadMaxBytes)
	}
	if deps.Financial != nil {
		financial.RegisterRoutes(router.Group("/api/v1"), deps.Financial, deps.Identity, deps.Config.HTTP.MaxBodyBytes)
	}
	if deps.TxEngine != nil {
		txengine.RegisterRoutes(router.Group("/api/v1"), deps.TxEngine, deps.Identity, deps.Config.HTTP.MaxBodyBytes)
	}
	if deps.Payments != nil {
		payments.RegisterRoutes(router.Group("/api/v1"), deps.Payments, deps.Identity, deps.Config.HTTP.MaxBodyBytes)
	}
	if deps.Merchant != nil {
		merchant.RegisterRoutes(router.Group("/api/v1"), deps.Merchant, deps.Identity, deps.Config.HTTP.MaxBodyBytes)
	}
	if deps.RiskCompliance != nil {
		riskcompliance.RegisterRoutes(router.Group("/api/v1"), deps.RiskCompliance, deps.Identity, deps.Config.HTTP.MaxBodyBytes)
	}

	return router, nil
}
