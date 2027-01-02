package app

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync"

	"github.com/gin-gonic/gin"
	"github.com/rs/zerolog"

	"github.com/nusantara-finance/nusantara-finance/internal/customer"
	"github.com/nusantara-finance/nusantara-finance/internal/financial"
	"github.com/nusantara-finance/nusantara-finance/internal/hasura"
	"github.com/nusantara-finance/nusantara-finance/internal/identity"
	"github.com/nusantara-finance/nusantara-finance/internal/merchant"
	"github.com/nusantara-finance/nusantara-finance/internal/notification"
	"github.com/nusantara-finance/nusantara-finance/internal/payments"
	"github.com/nusantara-finance/nusantara-finance/internal/platform/config"
	"github.com/nusantara-finance/nusantara-finance/internal/platform/database"
	"github.com/nusantara-finance/nusantara-finance/internal/platform/health"
	"github.com/nusantara-finance/nusantara-finance/internal/platform/metrics"
	platformmigrations "github.com/nusantara-finance/nusantara-finance/internal/platform/migrations"
	"github.com/nusantara-finance/nusantara-finance/internal/platform/ratelimit"
	platformredis "github.com/nusantara-finance/nusantara-finance/internal/platform/redis"
	"github.com/nusantara-finance/nusantara-finance/internal/riskcompliance"
	"github.com/nusantara-finance/nusantara-finance/internal/txengine"
)

// App owns the process's infrastructure clients and HTTP handler.
type App struct {
	cfg            config.Config
	log            zerolog.Logger
	db             *database.DB
	redis          *platformredis.Client
	router         *gin.Engine
	identity       *identity.Service
	customer       *customer.Service
	financial      *financial.Service
	txengine       *txengine.Engine
	payments       *payments.Service
	sandbox        *payments.SandboxProvider
	merchant       *merchant.Service
	riskCompliance *riskcompliance.Service
	metrics        *metrics.Metrics

	closeOnce sync.Once
	closeErr  error
}

// New builds the application in dependency order. If any step fails, already
// opened resources are closed before the error is returned.
func New(ctx context.Context, cfg config.Config, log zerolog.Logger) (*App, error) {
	if cfg.Database.AutoMigrate {
		state, err := platformmigrations.Up(cfg.Database.ConnectionString())
		if err != nil {
			return nil, fmt.Errorf("automatic migration: %w", err)
		}
		log.Info().
			Uint("migration_version", state.Version).
			Bool("dirty", state.Dirty).
			Bool("changed", state.Changed).
			Msg("automatic database migration complete")
		if state.Dirty {
			return nil, fmt.Errorf("automatic migration left the database in a dirty state at version %d", state.Version)
		}
	}

	db, err := database.Open(ctx, cfg.Database, log)
	if err != nil {
		return nil, err
	}

	redisClient, err := platformredis.Open(ctx, cfg.Redis, log)
	if err != nil {
		db.Close()
		return nil, err
	}

	checker := health.NewChecker(cfg.Health.CheckTimeout,
		health.Probe{Name: "postgres", Check: db.Ping},
		health.Probe{Name: "redis", Check: redisClient.Ping},
	)
	limiter := ratelimit.NewRedisLimiter(redisClient.Client(), cfg.RateLimit)
	identityService, err := identity.NewService(db.Pool(), cfg.Identity)
	if err != nil {
		_ = redisClient.Close()
		db.Close()
		return nil, fmt.Errorf("initialize identity service: %w", err)
	}
	resetNotifier, err := buildPasswordResetNotifier(cfg, log)
	if err != nil {
		_ = redisClient.Close()
		db.Close()
		return nil, fmt.Errorf("initialize password reset notifier: %w", err)
	}
	identityService.SetPasswordResetNotifier(resetNotifier)
	privateStore, err := customer.NewLocalPrivateStore(cfg.Customer.ObjectRoot, cfg.Customer.PIIEncryptionKey)
	if err != nil {
		_ = redisClient.Close()
		db.Close()
		return nil, fmt.Errorf("initialize KYC private store: %w", err)
	}
	var kycProvider customer.Provider
	if !cfg.App.IsProduction() {
		// Sandbox mock KYC provider is registered only in non-production environments.
		kycProvider = customer.MockProvider{}
	}
	customerService, err := customer.NewService(db.Pool(), identityService, cfg.Customer.PIIEncryptionKey, privateStore, kycProvider, cfg.Customer.UploadMaxBytes, cfg.Customer.UploadURLTTL)
	if err != nil {
		_ = redisClient.Close()
		db.Close()
		return nil, fmt.Errorf("initialize customer service: %w", err)
	}
	financialService, err := financial.NewService(db.Pool(), identityService)
	if err != nil {
		_ = redisClient.Close()
		db.Close()
		return nil, fmt.Errorf("initialize financial service: %w", err)
	}
	txEngine, err := txengine.NewEngine(db.Pool(), identityService)
	if err != nil {
		_ = redisClient.Close()
		db.Close()
		return nil, fmt.Errorf("initialize transaction engine: %w", err)
	}
	obsMetrics := newMetrics(cfg, db)
	financialService.SetMetrics(obsMetrics)
	txEngine.SetMetrics(obsMetrics)
	paymentRegistry := payments.NewProviderRegistry()
	var sandboxProvider *payments.SandboxProvider
	if !cfg.App.IsProduction() {
		// Sandbox mock provider is registered only in non-production environments.
		// Production requires explicitly approved partner adapters and authorization.
		sandboxProvider = payments.NewSandboxProvider("")
		if err := paymentRegistry.Register(sandboxProvider); err != nil {
			_ = redisClient.Close()
			db.Close()
			return nil, fmt.Errorf("register sandbox payment provider: %w", err)
		}
	}
	paymentsService, err := payments.NewService(db.Pool(), identityService, paymentRegistry)
	if err != nil {
		_ = redisClient.Close()
		db.Close()
		return nil, fmt.Errorf("initialize payments service: %w", err)
	}
	merchantService, err := merchant.NewService(db.Pool(), identityService)
	if err != nil {
		_ = redisClient.Close()
		db.Close()
		return nil, fmt.Errorf("initialize merchant service: %w", err)
	}
	regAdapters := riskcompliance.NewRegulatoryAdapterRegistry()
	if !cfg.App.IsProduction() {
		_ = regAdapters.Register(riskcompliance.NewSandboxRegulatoryAdapter())
	}
	riskService, err := riskcompliance.NewService(db.Pool(), identityService, nil, regAdapters)
	if err != nil {
		_ = redisClient.Close()
		db.Close()
		return nil, fmt.Errorf("initialize risk & compliance service: %w", err)
	}

	var hasuraHandler *hasura.Handler
	if cfg.Hasura.Enabled {
		hasuraHandler, err = hasura.NewHandler(cfg.Hasura, db.Pool(), identityService, txEngine, merchantService, log)
		if err != nil {
			_ = redisClient.Close()
			db.Close()
			return nil, fmt.Errorf("initialize hasura bridge: %w", err)
		}
		log.Info().Msg("hasura GraphQL bridge enabled")
	}

	router, err := NewRouter(Dependencies{
		Config:         cfg,
		Logger:         log,
		Health:         checker,
		RateLimiter:    limiter,
		Identity:       identityService,
		Customer:       customerService,
		Financial:      financialService,
		TxEngine:       txEngine,
		Payments:       paymentsService,
		Merchant:       merchantService,
		RiskCompliance: riskService,
		Hasura:         hasuraHandler,
		Metrics:        obsMetrics,
	})
	if err != nil {
		_ = redisClient.Close()
		db.Close()
		return nil, err
	}

	return &App{
		cfg:            cfg,
		log:            log,
		db:             db,
		redis:          redisClient,
		router:         router,
		identity:       identityService,
		customer:       customerService,
		financial:      financialService,
		txengine:       txEngine,
		payments:       paymentsService,
		sandbox:        sandboxProvider,
		merchant:       merchantService,
		riskCompliance: riskService,
		metrics:        obsMetrics,
	}, nil
}

// buildPasswordResetNotifier selects the delivery adapter from validated
// configuration. Production is restricted to SMTP by config validation; the
// log adapter is development/test-only.
func buildPasswordResetNotifier(cfg config.Config, log zerolog.Logger) (identity.PasswordResetNotifier, error) {
	nc := cfg.Notification
	if nc.Email.Mode == "smtp" {
		sender, err := notification.NewSMTPSender(notification.EmailConfig{
			Host:     nc.Email.SMTPHost,
			Port:     nc.Email.SMTPPort,
			Username: nc.Email.SMTPUsername,
			Password: nc.Email.SMTPPassword,
			From:     nc.Email.SMTPFrom,
			TLSMode:  nc.Email.SMTPTLS,
		}, nc.DeliveryTimeout)
		if err != nil {
			return nil, err
		}
		return notification.NewResetEmailNotifier(sender, nc.ResetURLBase)
	}
	return notification.NewLogResetNotifier(log, nc.ResetURLBase)
}

// Handler returns the HTTP handler. It is safe for use with httptest and
// http.Server.
func (a *App) Handler() http.Handler {
	return a.router
}

// DB exposes the PostgreSQL wrapper for integration tests and future modules.
func (a *App) DB() *database.DB {
	return a.db
}

// Redis exposes the Redis wrapper for integration tests and future modules.
func (a *App) Redis() *platformredis.Client {
	return a.redis
}

// Metrics exposes the Prometheus registry for the gRPC server and tests.
func (a *App) Metrics() *metrics.Metrics { return a.metrics }

// Identity is exposed for integration tests and internal composition diagnostics.
func (a *App) Identity() *identity.Service { return a.identity }

// Customer is exposed for integration tests and internal composition diagnostics.
func (a *App) Customer() *customer.Service { return a.customer }

// Financial is exposed for integration tests and internal composition diagnostics.
func (a *App) Financial() *financial.Service { return a.financial }

// TxEngine is exposed for integration tests and internal composition diagnostics.
func (a *App) TxEngine() *txengine.Engine { return a.txengine }

// Payments is exposed for integration tests and internal composition diagnostics.
func (a *App) Payments() *payments.Service { return a.payments }

// SandboxProvider is exposed for local/CI integration tests only (nil in production).
func (a *App) SandboxProvider() *payments.SandboxProvider { return a.sandbox }

// Merchant is exposed for integration tests and internal composition diagnostics.
func (a *App) Merchant() *merchant.Service { return a.merchant }

// RiskCompliance is exposed for integration tests and internal composition diagnostics.
func (a *App) RiskCompliance() *riskcompliance.Service { return a.riskCompliance }

// Close releases Redis and PostgreSQL resources. It is safe to call more than
// once; the first close error is returned on every call.
func (a *App) Close() error {
	if a == nil {
		return nil
	}
	a.closeOnce.Do(func() {
		var errs []error
		if a.redis != nil {
			if err := a.redis.Close(); err != nil {
				errs = append(errs, fmt.Errorf("close redis: %w", err))
			}
		}
		if a.db != nil {
			a.db.Close()
		}
		a.closeErr = errors.Join(errs...)
	})
	return a.closeErr
}
