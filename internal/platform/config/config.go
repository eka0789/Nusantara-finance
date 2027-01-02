// Package config loads and validates runtime configuration from the environment.
package config

import (
	"errors"
	"fmt"
	"math"
	"net"
	"net/mail"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

const (
	EnvDevelopment = "development"
	EnvTest        = "test"
	EnvStaging     = "staging"
	EnvProduction  = "production"
)

// Config is the complete, validated runtime configuration for the API.
type Config struct {
	App           AppConfig
	HTTP          HTTPConfig
	Health        HealthConfig
	Database      DatabaseConfig
	Redis         RedisConfig
	RateLimit     RateLimitConfig
	Identity      IdentityConfig
	Customer      CustomerConfig
	Notification  NotificationConfig
	Outbox        OutboxConfig
	Hasura        HasuraConfig
	Observability ObservabilityConfig
}

// ObservabilityConfig controls Prometheus metrics, admin pprof, gRPC serving
// and OpenTelemetry trace export. Metrics are enabled by default; tracing is
// enabled by setting OTEL_EXPORTER_OTLP_ENDPOINT; pprof and gRPC are opt-in.
type ObservabilityConfig struct {
	MetricsEnabled  bool
	MetricsPath     string
	PprofEnabled    bool
	PprofHost       string
	PprofPort       int
	GRPCEnabled     bool
	GRPCHost        string
	GRPCPort        int
	OTLPEndpoint    string
	OTLPServiceName string
	OTLPSampleRatio float64
}

// TracingEnabled reports whether an OTLP trace exporter should be configured.
func (o ObservabilityConfig) TracingEnabled() bool { return o.OTLPEndpoint != "" }

// PprofAddress returns the host:port address for the pprof admin listener.
func (o ObservabilityConfig) PprofAddress() string {
	return net.JoinHostPort(o.PprofHost, strconv.Itoa(o.PprofPort))
}

// GRPCAddress returns the host:port address for the optional gRPC listener.
func (o ObservabilityConfig) GRPCAddress() string {
	return net.JoinHostPort(o.GRPCHost, strconv.Itoa(o.GRPCPort))
}

// HasuraConfig controls the Hasura GraphQL bridge (auth webhook, Actions and
// Event Trigger webhooks). It is disabled unless HASURA_ENABLED=true.
type HasuraConfig struct {
	Enabled      bool
	ActionSecret string
	EventSecret  string
}

// NotificationConfig controls transactional message delivery.
type NotificationConfig struct {
	ResetURLBase    string
	DeliveryTimeout time.Duration
	Email           NotificationEmailConfig
	SMS             NotificationSMSConfig
}

// NotificationEmailConfig selects the password-reset email transport. Mode is
// "log" for local development or "smtp" for an operator-supplied SMTP relay.
type NotificationEmailConfig struct {
	Mode         string
	SMTPHost     string
	SMTPPort     int
	SMTPUsername string
	SMTPPassword string
	SMTPFrom     string
	SMTPTLS      string
}

// NotificationSMSConfig configures the optional HTTP SMS gateway adapter.
type NotificationSMSConfig struct {
	GatewayURL string
	APIKey     string
	SenderID   string
}

// OutboxConfig controls the Kafka transactional-outbox relay worker.
type OutboxConfig struct {
	KafkaBrokers  []string
	KafkaTopic    string
	ClientID      string
	Interval      time.Duration
	BatchSize     int
	MaxAttempts   int
	KafkaTLS      bool
	KafkaTLSCA    string
	SASLMechanism string
	SASLUsername  string
	SASLPassword  string
}

// CustomerConfig controls encrypted customer PII and private KYC file storage.
type CustomerConfig struct {
	PIIEncryptionKey string
	ObjectRoot       string
	UploadMaxBytes   int64
	UploadURLTTL     time.Duration
}

// AppConfig contains process-level settings.
type AppConfig struct {
	Name           string
	Environment    string
	LogLevel       string
	StartupTimeout time.Duration
}

// IsProduction reports whether the service runs in the production environment.
func (a AppConfig) IsProduction() bool {
	return a.Environment == EnvProduction
}

// HTTPConfig contains HTTP server, proxy, CORS, and body-size settings.
type HTTPConfig struct {
	Host               string
	Port               int
	ReadHeaderTimeout  time.Duration
	ReadTimeout        time.Duration
	WriteTimeout       time.Duration
	IdleTimeout        time.Duration
	ShutdownTimeout    time.Duration
	MaxBodyBytes       int64
	TrustedProxies     []string
	CORSAllowedOrigins []string
}

// Address returns the host:port address used by the HTTP listener.
func (h HTTPConfig) Address() string {
	return net.JoinHostPort(h.Host, strconv.Itoa(h.Port))
}

// HealthConfig controls dependency probe timeouts.
type HealthConfig struct {
	CheckTimeout time.Duration
}

// DatabaseConfig contains PostgreSQL connection and pool settings.
type DatabaseConfig struct {
	URL             string
	Host            string
	Port            int
	Name            string
	User            string
	Password        string
	SSLMode         string
	MaxConns        int
	MinConns        int
	MaxConnLifetime time.Duration
	MaxConnIdleTime time.Duration
	ConnectTimeout  time.Duration
	AutoMigrate     bool
}

// ConnectionString returns a PostgreSQL URL with credentials safely escaped.
func (d DatabaseConfig) ConnectionString() string {
	if d.URL != "" {
		return d.URL
	}

	u := &url.URL{
		Scheme: "postgres",
		Host:   net.JoinHostPort(d.Host, strconv.Itoa(d.Port)),
		Path:   "/" + d.Name,
	}
	if d.Password == "" {
		u.User = url.User(d.User)
	} else {
		u.User = url.UserPassword(d.User, d.Password)
	}
	q := u.Query()
	q.Set("sslmode", d.SSLMode)
	u.RawQuery = q.Encode()
	return u.String()
}

// RedisConfig contains Redis connection settings. URL takes precedence over
// the discrete fields when it is set.
type RedisConfig struct {
	URL            string
	Addr           string
	Username       string
	Password       string
	DB             int
	TLS            bool
	ConnectTimeout time.Duration
	ReadTimeout    time.Duration
	WriteTimeout   time.Duration
}

// RateLimitConfig controls the distributed API rate limiter.
type RateLimitConfig struct {
	Enabled    bool
	Requests   int
	Window     time.Duration
	FailClosed bool
	KeyPrefix  string
}

// IdentityConfig controls local identity, token lifetimes, and optional OIDC.
// Secrets must be supplied from a secret manager in production.
type IdentityConfig struct {
	JWTSecret        string
	TokenPepper      string
	MFAEncryptionKey string
	Issuer           string
	Audience         string
	OIDCIssuer       string
	AccessTTL        time.Duration
	RefreshTTL       time.Duration
	SessionTTL       time.Duration
	LockoutAttempts  int
	LockoutDuration  time.Duration
}

// Load reads configuration from environment variables and validates it.
func Load() (Config, error) {
	return load(os.LookupEnv)
}

func load(lookup func(string) (string, bool)) (Config, error) {
	var errs []error
	get := func(key, fallback string) string {
		if v, ok := lookup(key); ok && strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
		return fallback
	}

	cfg := Config{
		App: AppConfig{
			Name:           get("APP_NAME", "nusantara-finance-api"),
			Environment:    strings.ToLower(get("APP_ENV", EnvDevelopment)),
			LogLevel:       strings.ToLower(get("LOG_LEVEL", "info")),
			StartupTimeout: duration(lookup, "STARTUP_TIMEOUT", 15*time.Second, &errs),
		},
		HTTP: HTTPConfig{
			Host:              get("HTTP_HOST", "0.0.0.0"),
			Port:              integer(lookup, "HTTP_PORT", 8080, &errs),
			ReadHeaderTimeout: duration(lookup, "HTTP_READ_HEADER_TIMEOUT", 5*time.Second, &errs),
			ReadTimeout:       duration(lookup, "HTTP_READ_TIMEOUT", 15*time.Second, &errs),
			WriteTimeout:      duration(lookup, "HTTP_WRITE_TIMEOUT", 15*time.Second, &errs),
			IdleTimeout:       duration(lookup, "HTTP_IDLE_TIMEOUT", 60*time.Second, &errs),
			ShutdownTimeout:   duration(lookup, "HTTP_SHUTDOWN_TIMEOUT", 15*time.Second, &errs),
			MaxBodyBytes:      int64Value(lookup, "HTTP_MAX_BODY_BYTES", 1<<20, &errs),
		},
		Health: HealthConfig{
			CheckTimeout: duration(lookup, "HEALTH_CHECK_TIMEOUT", 2*time.Second, &errs),
		},
		Database: DatabaseConfig{
			URL:             get("DATABASE_URL", ""),
			Host:            get("DB_HOST", "localhost"),
			Port:            integer(lookup, "DB_PORT", 55432, &errs),
			Name:            get("DB_NAME", "nusantara_finance"),
			User:            get("DB_USER", "nusantara"),
			Password:        get("DB_PASSWORD", ""),
			SSLMode:         get("DB_SSLMODE", "disable"),
			MaxConns:        integer(lookup, "DB_MAX_CONNS", 20, &errs),
			MinConns:        integer(lookup, "DB_MIN_CONNS", 2, &errs),
			MaxConnLifetime: duration(lookup, "DB_MAX_CONN_LIFETIME", 30*time.Minute, &errs),
			MaxConnIdleTime: duration(lookup, "DB_MAX_CONN_IDLE_TIME", 5*time.Minute, &errs),
			ConnectTimeout:  duration(lookup, "DB_CONNECT_TIMEOUT", 5*time.Second, &errs),
			AutoMigrate:     boolean(lookup, "DB_AUTO_MIGRATE", false, &errs),
		},
		Redis: RedisConfig{
			URL:            get("REDIS_URL", ""),
			Addr:           get("REDIS_ADDR", "localhost:56379"),
			Username:       get("REDIS_USERNAME", ""),
			Password:       get("REDIS_PASSWORD", ""),
			DB:             integer(lookup, "REDIS_DB", 0, &errs),
			TLS:            boolean(lookup, "REDIS_TLS", false, &errs),
			ConnectTimeout: duration(lookup, "REDIS_CONNECT_TIMEOUT", 3*time.Second, &errs),
			ReadTimeout:    duration(lookup, "REDIS_READ_TIMEOUT", 2*time.Second, &errs),
			WriteTimeout:   duration(lookup, "REDIS_WRITE_TIMEOUT", 2*time.Second, &errs),
		},
		RateLimit: RateLimitConfig{
			Enabled:    boolean(lookup, "RATE_LIMIT_ENABLED", true, &errs),
			Requests:   integer(lookup, "RATE_LIMIT_REQUESTS", 120, &errs),
			Window:     duration(lookup, "RATE_LIMIT_WINDOW", time.Minute, &errs),
			FailClosed: boolean(lookup, "RATE_LIMIT_FAIL_CLOSED", true, &errs),
			KeyPrefix:  get("RATE_LIMIT_KEY_PREFIX", "nf:ratelimit:"),
		},
		Identity: IdentityConfig{
			JWTSecret:        get("IDENTITY_JWT_SECRET", "development-only-change-this-jwt-secret-32-bytes"),
			TokenPepper:      get("IDENTITY_TOKEN_PEPPER", "development-only-change-this-token-pepper"),
			MFAEncryptionKey: get("IDENTITY_MFA_ENCRYPTION_KEY", "development-only-change-this-mfa-key"),
			Issuer:           get("IDENTITY_ISSUER", "nusantara-finance-api"),
			Audience:         get("IDENTITY_AUDIENCE", "nusantara-finance-clients"),
			OIDCIssuer:       get("OIDC_ISSUER", ""),
			AccessTTL:        duration(lookup, "IDENTITY_ACCESS_TTL", 15*time.Minute, &errs),
			RefreshTTL:       duration(lookup, "IDENTITY_REFRESH_TTL", 30*24*time.Hour, &errs),
			SessionTTL:       duration(lookup, "IDENTITY_SESSION_TTL", 30*24*time.Hour, &errs),
			LockoutAttempts:  integer(lookup, "IDENTITY_LOCKOUT_ATTEMPTS", 5, &errs),
			LockoutDuration:  duration(lookup, "IDENTITY_LOCKOUT_DURATION", 15*time.Minute, &errs),
		},
		Customer: CustomerConfig{
			PIIEncryptionKey: get("CUSTOMER_PII_ENCRYPTION_KEY", "development-only-change-this-customer-pii-key"),
			ObjectRoot:       get("KYC_PRIVATE_OBJECT_ROOT", "./var/private-kyc"),
			UploadMaxBytes:   int64Value(lookup, "KYC_UPLOAD_MAX_BYTES", 10<<20, &errs),
			UploadURLTTL:     duration(lookup, "KYC_UPLOAD_URL_TTL", 5*time.Minute, &errs),
		},
		Notification: NotificationConfig{
			ResetURLBase:    get("NOTIFICATION_RESET_URL", "http://localhost:3001/reset-password"),
			DeliveryTimeout: duration(lookup, "NOTIFICATION_DELIVERY_TIMEOUT", 10*time.Second, &errs),
			Email: NotificationEmailConfig{
				Mode:         strings.ToLower(get("NOTIFICATION_EMAIL_MODE", "log")),
				SMTPHost:     get("NOTIFICATION_SMTP_HOST", ""),
				SMTPPort:     integer(lookup, "NOTIFICATION_SMTP_PORT", 587, &errs),
				SMTPUsername: get("NOTIFICATION_SMTP_USERNAME", ""),
				SMTPPassword: get("NOTIFICATION_SMTP_PASSWORD", ""),
				SMTPFrom:     get("NOTIFICATION_SMTP_FROM", ""),
				SMTPTLS:      strings.ToLower(get("NOTIFICATION_SMTP_TLS", "starttls")),
			},
			SMS: NotificationSMSConfig{
				GatewayURL: get("NOTIFICATION_SMS_GATEWAY_URL", ""),
				APIKey:     get("NOTIFICATION_SMS_API_KEY", ""),
				SenderID:   get("NOTIFICATION_SMS_SENDER", ""),
			},
		},
		Outbox: OutboxConfig{
			KafkaBrokers:  csv(get("KAFKA_BROKERS", "")),
			KafkaTopic:    get("KAFKA_OUTBOX_TOPIC", "nusantara.outbox.v1"),
			ClientID:      get("KAFKA_CLIENT_ID", "nusantara-outbox-relay"),
			Interval:      duration(lookup, "OUTBOX_RELAY_INTERVAL", 2*time.Second, &errs),
			BatchSize:     integer(lookup, "OUTBOX_RELAY_BATCH_SIZE", 50, &errs),
			MaxAttempts:   integer(lookup, "OUTBOX_RELAY_MAX_ATTEMPTS", 5, &errs),
			KafkaTLS:      boolean(lookup, "KAFKA_TLS_ENABLED", false, &errs),
			KafkaTLSCA:    get("KAFKA_TLS_CA_FILE", ""),
			SASLMechanism: strings.ToLower(get("KAFKA_SASL_MECHANISM", "")),
			SASLUsername:  get("KAFKA_SASL_USERNAME", ""),
			SASLPassword:  get("KAFKA_SASL_PASSWORD", ""),
		},
		Hasura: HasuraConfig{
			Enabled:      boolean(lookup, "HASURA_ENABLED", false, &errs),
			ActionSecret: get("HASURA_ACTION_SECRET", ""),
			EventSecret:  get("HASURA_EVENT_SECRET", ""),
		},
		Observability: ObservabilityConfig{
			MetricsEnabled:  boolean(lookup, "METRICS_ENABLED", true, &errs),
			MetricsPath:     get("METRICS_PATH", "/metrics"),
			PprofEnabled:    boolean(lookup, "PPROF_ENABLED", false, &errs),
			PprofHost:       get("PPROF_HOST", "127.0.0.1"),
			PprofPort:       integer(lookup, "PPROF_PORT", 6060, &errs),
			GRPCEnabled:     boolean(lookup, "GRPC_ENABLED", false, &errs),
			GRPCHost:        get("GRPC_HOST", "0.0.0.0"),
			GRPCPort:        integer(lookup, "GRPC_PORT", 9090, &errs),
			OTLPEndpoint:    get("OTEL_EXPORTER_OTLP_ENDPOINT", ""),
			OTLPServiceName: get("OTEL_SERVICE_NAME", get("APP_NAME", "nusantara-finance-api")),
			OTLPSampleRatio: floatValue(lookup, "OTEL_TRACES_SAMPLER_RATIO", 1.0, &errs),
		},
	}

	cfg.HTTP.TrustedProxies = csv(get("HTTP_TRUSTED_PROXIES", ""))
	cfg.HTTP.CORSAllowedOrigins = csv(get("HTTP_CORS_ALLOWED_ORIGINS", ""))

	validate(&cfg, &errs)
	if len(errs) > 0 {
		return Config{}, fmt.Errorf("invalid configuration: %w", errors.Join(errs...))
	}
	return cfg, nil
}

func validate(cfg *Config, errs *[]error) {
	switch cfg.App.Environment {
	case EnvDevelopment, EnvTest, EnvStaging, EnvProduction:
	default:
		*errs = append(*errs, fmt.Errorf("APP_ENV must be one of development, test, staging, production"))
	}
	switch cfg.App.LogLevel {
	case "debug", "info", "warn", "error":
	default:
		*errs = append(*errs, fmt.Errorf("LOG_LEVEL must be one of debug, info, warn, error"))
	}
	if cfg.App.StartupTimeout <= 0 {
		*errs = append(*errs, fmt.Errorf("STARTUP_TIMEOUT must be greater than zero"))
	}

	if cfg.HTTP.Port < 1 || cfg.HTTP.Port > 65535 {
		*errs = append(*errs, fmt.Errorf("HTTP_PORT must be between 1 and 65535"))
	}
	for name, d := range map[string]time.Duration{
		"HTTP_READ_HEADER_TIMEOUT": cfg.HTTP.ReadHeaderTimeout,
		"HTTP_READ_TIMEOUT":        cfg.HTTP.ReadTimeout,
		"HTTP_WRITE_TIMEOUT":       cfg.HTTP.WriteTimeout,
		"HTTP_IDLE_TIMEOUT":        cfg.HTTP.IdleTimeout,
		"HTTP_SHUTDOWN_TIMEOUT":    cfg.HTTP.ShutdownTimeout,
		"HEALTH_CHECK_TIMEOUT":     cfg.Health.CheckTimeout,
	} {
		if d <= 0 {
			*errs = append(*errs, fmt.Errorf("%s must be greater than zero", name))
		}
	}
	if cfg.HTTP.MaxBodyBytes < 1 || cfg.HTTP.MaxBodyBytes > 10<<20 {
		*errs = append(*errs, fmt.Errorf("HTTP_MAX_BODY_BYTES must be between 1 and 10485760"))
	}

	for _, proxy := range cfg.HTTP.TrustedProxies {
		if net.ParseIP(proxy) == nil {
			if _, _, err := net.ParseCIDR(proxy); err != nil {
				*errs = append(*errs, fmt.Errorf("HTTP_TRUSTED_PROXIES entry %q is not an IP address or CIDR", proxy))
			}
		}
	}
	for _, origin := range cfg.HTTP.CORSAllowedOrigins {
		if err := validateOrigin(origin); err != nil {
			*errs = append(*errs, fmt.Errorf("HTTP_CORS_ALLOWED_ORIGINS entry %q: %w", origin, err))
		}
	}

	if cfg.Database.URL != "" {
		u, err := url.Parse(cfg.Database.URL)
		if err != nil || (u.Scheme != "postgres" && u.Scheme != "postgresql") || u.Host == "" {
			*errs = append(*errs, fmt.Errorf("DATABASE_URL must be a valid postgres:// or postgresql:// URL"))
		}
	} else {
		if cfg.Database.Host == "" {
			*errs = append(*errs, fmt.Errorf("DB_HOST must not be empty"))
		}
		if cfg.Database.Port < 1 || cfg.Database.Port > 65535 {
			*errs = append(*errs, fmt.Errorf("DB_PORT must be between 1 and 65535"))
		}
		if cfg.Database.Name == "" {
			*errs = append(*errs, fmt.Errorf("DB_NAME must not be empty"))
		}
		if cfg.Database.User == "" {
			*errs = append(*errs, fmt.Errorf("DB_USER must not be empty"))
		}
		switch cfg.Database.SSLMode {
		case "disable", "allow", "prefer", "require", "verify-ca", "verify-full":
		default:
			*errs = append(*errs, fmt.Errorf("DB_SSLMODE is invalid"))
		}
		if cfg.App.IsProduction() && cfg.Database.SSLMode == "disable" {
			*errs = append(*errs, fmt.Errorf("DB_SSLMODE=disable is not allowed in production"))
		}
	}
	if cfg.Database.MaxConns < 1 {
		*errs = append(*errs, fmt.Errorf("DB_MAX_CONNS must be at least 1"))
	}
	if cfg.Database.MinConns < 0 || cfg.Database.MinConns > cfg.Database.MaxConns {
		*errs = append(*errs, fmt.Errorf("DB_MIN_CONNS must be between 0 and DB_MAX_CONNS"))
	}
	for name, d := range map[string]time.Duration{
		"DB_MAX_CONN_LIFETIME":  cfg.Database.MaxConnLifetime,
		"DB_MAX_CONN_IDLE_TIME": cfg.Database.MaxConnIdleTime,
		"DB_CONNECT_TIMEOUT":    cfg.Database.ConnectTimeout,
	} {
		if d <= 0 {
			*errs = append(*errs, fmt.Errorf("%s must be greater than zero", name))
		}
	}
	if cfg.App.IsProduction() && cfg.Database.AutoMigrate {
		*errs = append(*errs, fmt.Errorf("DB_AUTO_MIGRATE must be false in production; run the migration job instead"))
	}

	if cfg.Redis.URL != "" {
		u, err := url.Parse(cfg.Redis.URL)
		if err != nil || (u.Scheme != "redis" && u.Scheme != "rediss") || u.Host == "" {
			*errs = append(*errs, fmt.Errorf("REDIS_URL must be a valid redis:// or rediss:// URL"))
		} else if cfg.App.IsProduction() && u.Scheme != "rediss" {
			*errs = append(*errs, fmt.Errorf("REDIS_URL must use rediss:// (TLS) in production"))
		}
	} else {
		if _, _, err := net.SplitHostPort(cfg.Redis.Addr); err != nil {
			*errs = append(*errs, fmt.Errorf("REDIS_ADDR must be host:port"))
		}
		if cfg.Redis.DB < 0 {
			*errs = append(*errs, fmt.Errorf("REDIS_DB must not be negative"))
		}
		if cfg.App.IsProduction() && !cfg.Redis.TLS {
			*errs = append(*errs, fmt.Errorf("REDIS_TLS=true is required in production"))
		}
	}
	for name, d := range map[string]time.Duration{
		"REDIS_CONNECT_TIMEOUT": cfg.Redis.ConnectTimeout,
		"REDIS_READ_TIMEOUT":    cfg.Redis.ReadTimeout,
		"REDIS_WRITE_TIMEOUT":   cfg.Redis.WriteTimeout,
	} {
		if d <= 0 {
			*errs = append(*errs, fmt.Errorf("%s must be greater than zero", name))
		}
	}

	if cfg.RateLimit.Requests < 1 {
		*errs = append(*errs, fmt.Errorf("RATE_LIMIT_REQUESTS must be at least 1"))
	}
	if cfg.RateLimit.Window < time.Second {
		*errs = append(*errs, fmt.Errorf("RATE_LIMIT_WINDOW must be at least 1s"))
	}
	if cfg.RateLimit.KeyPrefix == "" {
		*errs = append(*errs, fmt.Errorf("RATE_LIMIT_KEY_PREFIX must not be empty"))
	}
	if len(cfg.Identity.JWTSecret) < 32 {
		*errs = append(*errs, fmt.Errorf("IDENTITY_JWT_SECRET must contain at least 32 bytes"))
	}
	if len(cfg.Identity.TokenPepper) < 16 {
		*errs = append(*errs, fmt.Errorf("IDENTITY_TOKEN_PEPPER must contain at least 16 bytes"))
	}
	if len(cfg.Identity.MFAEncryptionKey) < 16 {
		*errs = append(*errs, fmt.Errorf("IDENTITY_MFA_ENCRYPTION_KEY must contain at least 16 bytes"))
	}
	if cfg.Identity.Issuer == "" || cfg.Identity.Audience == "" {
		*errs = append(*errs, fmt.Errorf("IDENTITY_ISSUER and IDENTITY_AUDIENCE must not be empty"))
	}
	if cfg.Identity.OIDCIssuer != "" {
		u, err := url.Parse(cfg.Identity.OIDCIssuer)
		if err != nil || u.Host == "" || (u.Scheme != "https" && !(u.Scheme == "http" && (u.Hostname() == "localhost" || u.Hostname() == "127.0.0.1"))) {
			*errs = append(*errs, fmt.Errorf("OIDC_ISSUER must be an HTTPS issuer URL (HTTP is allowed only for localhost)"))
		}
	}
	if cfg.Identity.AccessTTL < time.Minute || cfg.Identity.AccessTTL > time.Hour {
		*errs = append(*errs, fmt.Errorf("IDENTITY_ACCESS_TTL must be between 1m and 1h"))
	}
	if cfg.Identity.RefreshTTL < time.Hour || cfg.Identity.RefreshTTL > 90*24*time.Hour {
		*errs = append(*errs, fmt.Errorf("IDENTITY_REFRESH_TTL must be between 1h and 2160h"))
	}
	if cfg.Identity.SessionTTL < cfg.Identity.RefreshTTL {
		*errs = append(*errs, fmt.Errorf("IDENTITY_SESSION_TTL must be at least IDENTITY_REFRESH_TTL"))
	}
	if cfg.Identity.LockoutAttempts < 3 || cfg.Identity.LockoutAttempts > 20 {
		*errs = append(*errs, fmt.Errorf("IDENTITY_LOCKOUT_ATTEMPTS must be between 3 and 20"))
	}
	if cfg.Identity.LockoutDuration < time.Minute || cfg.Identity.LockoutDuration > 24*time.Hour {
		*errs = append(*errs, fmt.Errorf("IDENTITY_LOCKOUT_DURATION must be between 1m and 24h"))
	}
	if cfg.App.IsProduction() && (strings.HasPrefix(cfg.Identity.JWTSecret, "development-only-") || strings.HasPrefix(cfg.Identity.TokenPepper, "development-only-") || strings.HasPrefix(cfg.Identity.MFAEncryptionKey, "development-only-")) {
		*errs = append(*errs, fmt.Errorf("IDENTITY_JWT_SECRET, IDENTITY_TOKEN_PEPPER, and IDENTITY_MFA_ENCRYPTION_KEY must be set to production secrets"))
	}
	if len(cfg.Customer.PIIEncryptionKey) < 32 {
		*errs = append(*errs, fmt.Errorf("CUSTOMER_PII_ENCRYPTION_KEY must contain at least 32 bytes"))
	}
	if cfg.Customer.ObjectRoot == "" {
		*errs = append(*errs, fmt.Errorf("KYC_PRIVATE_OBJECT_ROOT must not be empty"))
	}
	if cfg.Customer.UploadMaxBytes < 1 || cfg.Customer.UploadMaxBytes > 10<<20 {
		*errs = append(*errs, fmt.Errorf("KYC_UPLOAD_MAX_BYTES must be between 1 and 10485760"))
	}
	if cfg.Customer.UploadURLTTL < time.Second || cfg.Customer.UploadURLTTL > time.Hour {
		*errs = append(*errs, fmt.Errorf("KYC_UPLOAD_URL_TTL must be between 1s and 1h"))
	}
	if cfg.App.IsProduction() && strings.HasPrefix(cfg.Customer.PIIEncryptionKey, "development-only-") {
		*errs = append(*errs, fmt.Errorf("CUSTOMER_PII_ENCRYPTION_KEY must be set to a production secret"))
	}

	if cfg.Notification.DeliveryTimeout < time.Second || cfg.Notification.DeliveryTimeout > 2*time.Minute {
		*errs = append(*errs, fmt.Errorf("NOTIFICATION_DELIVERY_TIMEOUT must be between 1s and 2m"))
	}
	email := cfg.Notification.Email
	switch email.Mode {
	case "log", "smtp":
	default:
		*errs = append(*errs, fmt.Errorf("NOTIFICATION_EMAIL_MODE must be log or smtp"))
	}
	if cfg.App.IsProduction() && email.Mode != "smtp" {
		*errs = append(*errs, fmt.Errorf("NOTIFICATION_EMAIL_MODE=smtp is required in production"))
	}
	resetURL, resetErr := url.Parse(cfg.Notification.ResetURLBase)
	if resetErr != nil || resetURL.Host == "" || (resetURL.Scheme != "http" && resetURL.Scheme != "https") {
		*errs = append(*errs, fmt.Errorf("NOTIFICATION_RESET_URL must be an absolute http(s) URL"))
	} else if cfg.App.IsProduction() && resetURL.Scheme != "https" {
		*errs = append(*errs, fmt.Errorf("NOTIFICATION_RESET_URL must use https in production"))
	}
	if email.Mode == "smtp" {
		if email.SMTPHost == "" {
			*errs = append(*errs, fmt.Errorf("NOTIFICATION_SMTP_HOST is required when NOTIFICATION_EMAIL_MODE=smtp"))
		}
		if email.SMTPPort < 1 || email.SMTPPort > 65535 {
			*errs = append(*errs, fmt.Errorf("NOTIFICATION_SMTP_PORT must be between 1 and 65535"))
		}
		if _, err := mail.ParseAddress(email.SMTPFrom); err != nil {
			*errs = append(*errs, fmt.Errorf("NOTIFICATION_SMTP_FROM must be a valid email address"))
		}
		if email.SMTPUsername != "" && email.SMTPPassword == "" {
			*errs = append(*errs, fmt.Errorf("NOTIFICATION_SMTP_PASSWORD is required when NOTIFICATION_SMTP_USERNAME is set"))
		}
		if email.SMTPUsername == "" && email.SMTPPassword != "" {
			*errs = append(*errs, fmt.Errorf("NOTIFICATION_SMTP_USERNAME is required when NOTIFICATION_SMTP_PASSWORD is set"))
		}
		switch email.SMTPTLS {
		case "starttls", "tls":
		case "none":
			if cfg.App.IsProduction() {
				*errs = append(*errs, fmt.Errorf("NOTIFICATION_SMTP_TLS=none is not allowed in production"))
			}
		default:
			*errs = append(*errs, fmt.Errorf("NOTIFICATION_SMTP_TLS must be starttls, tls, or none"))
		}
	}
	if raw := cfg.Notification.SMS.GatewayURL; raw != "" {
		u, err := url.Parse(raw)
		if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
			*errs = append(*errs, fmt.Errorf("NOTIFICATION_SMS_GATEWAY_URL must be an absolute http(s) URL"))
		} else if cfg.App.IsProduction() && u.Scheme != "https" {
			*errs = append(*errs, fmt.Errorf("NOTIFICATION_SMS_GATEWAY_URL must use https in production"))
		}
	}

	if cfg.Outbox.KafkaTopic == "" {
		*errs = append(*errs, fmt.Errorf("KAFKA_OUTBOX_TOPIC must not be empty"))
	}
	if cfg.Outbox.ClientID == "" {
		*errs = append(*errs, fmt.Errorf("KAFKA_CLIENT_ID must not be empty"))
	}
	for _, broker := range cfg.Outbox.KafkaBrokers {
		if _, _, err := net.SplitHostPort(broker); err != nil {
			*errs = append(*errs, fmt.Errorf("KAFKA_BROKERS entry %q must be host:port", broker))
		}
	}
	if cfg.Outbox.Interval < 100*time.Millisecond || cfg.Outbox.Interval > 5*time.Minute {
		*errs = append(*errs, fmt.Errorf("OUTBOX_RELAY_INTERVAL must be between 100ms and 5m"))
	}
	if cfg.Outbox.BatchSize < 1 || cfg.Outbox.BatchSize > 500 {
		*errs = append(*errs, fmt.Errorf("OUTBOX_RELAY_BATCH_SIZE must be between 1 and 500"))
	}
	if cfg.Outbox.MaxAttempts < 1 || cfg.Outbox.MaxAttempts > 50 {
		*errs = append(*errs, fmt.Errorf("OUTBOX_RELAY_MAX_ATTEMPTS must be between 1 and 50"))
	}
	if cfg.Outbox.KafkaTLSCA != "" && !cfg.Outbox.KafkaTLS {
		*errs = append(*errs, fmt.Errorf("KAFKA_TLS_ENABLED=true is required when KAFKA_TLS_CA_FILE is set"))
	}
	switch cfg.Outbox.SASLMechanism {
	case "":
		if cfg.Outbox.SASLUsername != "" || cfg.Outbox.SASLPassword != "" {
			*errs = append(*errs, fmt.Errorf("KAFKA_SASL_MECHANISM is required when Kafka SASL credentials are set"))
		}
	case "scram-sha-256", "scram-sha-512", "plain":
		if cfg.Outbox.SASLUsername == "" || cfg.Outbox.SASLPassword == "" {
			*errs = append(*errs, fmt.Errorf("KAFKA_SASL_USERNAME and KAFKA_SASL_PASSWORD are required when KAFKA_SASL_MECHANISM is set"))
		}
		if cfg.App.IsProduction() && (!cfg.Outbox.KafkaTLS || cfg.Outbox.SASLMechanism == "plain") {
			*errs = append(*errs, fmt.Errorf("kafka in production requires KAFKA_TLS_ENABLED=true and a SCRAM SASL mechanism (plain is not allowed)"))
		}
	default:
		*errs = append(*errs, fmt.Errorf("KAFKA_SASL_MECHANISM must be scram-sha-256, scram-sha-512, or plain"))
	}

	if cfg.Observability.MetricsPath == "" || !strings.HasPrefix(cfg.Observability.MetricsPath, "/") || strings.ContainsAny(cfg.Observability.MetricsPath, " ?#") {
		*errs = append(*errs, fmt.Errorf("METRICS_PATH must be an absolute path without whitespace or query string"))
	} else if collidesWithAppRoutes(cfg.Observability.MetricsPath) {
		*errs = append(*errs, fmt.Errorf("METRICS_PATH must not collide with application routes (/health/*, /internal/hasura/*, /api/v1)"))
	}
	if cfg.Observability.PprofEnabled {
		if cfg.Observability.PprofPort < 1 || cfg.Observability.PprofPort > 65535 {
			*errs = append(*errs, fmt.Errorf("PPROF_PORT must be between 1 and 65535"))
		}
		if cfg.Observability.PprofPort == cfg.HTTP.Port {
			*errs = append(*errs, fmt.Errorf("PPROF_PORT must differ from HTTP_PORT"))
		}
		if cfg.Observability.GRPCEnabled && cfg.Observability.PprofPort == cfg.Observability.GRPCPort {
			*errs = append(*errs, fmt.Errorf("PPROF_PORT must differ from GRPC_PORT"))
		}
		if cfg.App.IsProduction() && !isLoopbackHost(cfg.Observability.PprofHost) {
			*errs = append(*errs, fmt.Errorf("PPROF_HOST must bind to loopback in production when PPROF_ENABLED=true"))
		}
	}
	if cfg.Observability.GRPCEnabled {
		if cfg.Observability.GRPCPort < 1 || cfg.Observability.GRPCPort > 65535 {
			*errs = append(*errs, fmt.Errorf("GRPC_PORT must be between 1 and 65535"))
		}
		if cfg.Observability.GRPCPort == cfg.HTTP.Port {
			*errs = append(*errs, fmt.Errorf("GRPC_PORT must differ from HTTP_PORT"))
		}
	}
	if math.IsNaN(cfg.Observability.OTLPSampleRatio) || math.IsInf(cfg.Observability.OTLPSampleRatio, 0) || cfg.Observability.OTLPSampleRatio < 0 || cfg.Observability.OTLPSampleRatio > 1 {
		*errs = append(*errs, fmt.Errorf("OTEL_TRACES_SAMPLER_RATIO must be between 0 and 1"))
	}
	if cfg.Observability.OTLPServiceName == "" {
		*errs = append(*errs, fmt.Errorf("OTEL_SERVICE_NAME must not be empty"))
	}
	if raw := cfg.Observability.OTLPEndpoint; raw != "" {
		u, err := url.Parse(raw)
		if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
			*errs = append(*errs, fmt.Errorf("OTEL_EXPORTER_OTLP_ENDPOINT must be an absolute http(s) URL such as http://otel-collector:4317"))
		}
	}

	if cfg.Hasura.Enabled {
		if len(cfg.Hasura.ActionSecret) < 32 {
			*errs = append(*errs, fmt.Errorf("HASURA_ACTION_SECRET must contain at least 32 bytes when HASURA_ENABLED=true"))
		}
		if len(cfg.Hasura.EventSecret) < 32 {
			*errs = append(*errs, fmt.Errorf("HASURA_EVENT_SECRET must contain at least 32 bytes when HASURA_ENABLED=true"))
		}
		if cfg.App.IsProduction() {
			if strings.HasPrefix(cfg.Hasura.ActionSecret, "development-only-") || strings.HasPrefix(cfg.Hasura.EventSecret, "development-only-") {
				*errs = append(*errs, fmt.Errorf("HASURA_ACTION_SECRET and HASURA_EVENT_SECRET must be production secrets"))
			}
			if cfg.Hasura.ActionSecret == cfg.Hasura.EventSecret {
				*errs = append(*errs, fmt.Errorf("HASURA_ACTION_SECRET and HASURA_EVENT_SECRET must be different in production"))
			}
		}
	}
}

func collidesWithAppRoutes(path string) bool {
	switch {
	case path == "/health/live", path == "/health/ready", path == "/api/v1":
		return true
	case strings.HasPrefix(path, "/health/"), strings.HasPrefix(path, "/internal/hasura"), strings.HasPrefix(path, "/api/v1/"):
		return true
	default:
		return false
	}
}

func validateOrigin(raw string) error {
	if strings.Contains(raw, "*") {
		return fmt.Errorf("wildcards are not allowed")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("invalid URL")
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("scheme must be http or https")
	}
	if u.Host == "" || u.Hostname() == "" {
		return fmt.Errorf("host is required")
	}
	if u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
		return fmt.Errorf("origin must not include credentials, a path, query, or fragment")
	}
	return nil
}

func csv(raw string) []string {
	if raw == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		if v := strings.TrimSpace(part); v != "" {
			out = append(out, v)
		}
	}
	return out
}

func duration(lookup func(string) (string, bool), key string, fallback time.Duration, errs *[]error) time.Duration {
	raw, ok := lookup(key)
	if !ok || strings.TrimSpace(raw) == "" {
		return fallback
	}
	d, err := time.ParseDuration(strings.TrimSpace(raw))
	if err != nil {
		*errs = append(*errs, fmt.Errorf("%s must be a Go duration such as 5s or 1m", key))
		return fallback
	}
	return d
}

func integer(lookup func(string) (string, bool), key string, fallback int, errs *[]error) int {
	raw, ok := lookup(key)
	if !ok || strings.TrimSpace(raw) == "" {
		return fallback
	}
	v, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil {
		*errs = append(*errs, fmt.Errorf("%s must be an integer", key))
		return fallback
	}
	return v
}

func int64Value(lookup func(string) (string, bool), key string, fallback int64, errs *[]error) int64 {
	raw, ok := lookup(key)
	if !ok || strings.TrimSpace(raw) == "" {
		return fallback
	}
	v, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
	if err != nil {
		*errs = append(*errs, fmt.Errorf("%s must be an integer", key))
		return fallback
	}
	return v
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func floatValue(lookup func(string) (string, bool), key string, fallback float64, errs *[]error) float64 {
	raw, ok := lookup(key)
	if !ok || strings.TrimSpace(raw) == "" {
		return fallback
	}
	v, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
	if err != nil {
		*errs = append(*errs, fmt.Errorf("%s must be a number", key))
		return fallback
	}
	return v
}

func boolean(lookup func(string) (string, bool), key string, fallback bool, errs *[]error) bool {
	raw, ok := lookup(key)
	if !ok || strings.TrimSpace(raw) == "" {
		return fallback
	}
	v, err := strconv.ParseBool(strings.TrimSpace(raw))
	if err != nil {
		*errs = append(*errs, fmt.Errorf("%s must be true or false", key))
		return fallback
	}
	return v
}
