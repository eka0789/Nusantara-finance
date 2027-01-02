package config

import (
	"net/url"
	"strings"
	"testing"
	"time"
)

func mapLookup(values map[string]string) func(string) (string, bool) {
	return func(key string) (string, bool) {
		v, ok := values[key]
		return v, ok
	}
}

func TestLoadDefaults(t *testing.T) {
	cfg, err := load(mapLookup(nil))
	if err != nil {
		t.Fatalf("load defaults: %v", err)
	}

	if cfg.App.Name != "nusantara-finance-api" || cfg.App.Environment != EnvDevelopment {
		t.Fatalf("unexpected app defaults: %+v", cfg.App)
	}
	if cfg.HTTP.Port != 8080 || cfg.HTTP.MaxBodyBytes != 1<<20 {
		t.Fatalf("unexpected HTTP defaults: %+v", cfg.HTTP)
	}
	if cfg.HTTP.ReadHeaderTimeout != 5*time.Second || cfg.HTTP.ShutdownTimeout != 15*time.Second {
		t.Fatalf("unexpected HTTP timeouts: %+v", cfg.HTTP)
	}
	if cfg.Health.CheckTimeout != 2*time.Second {
		t.Fatalf("unexpected health timeout: %s", cfg.Health.CheckTimeout)
	}
	if cfg.Database.Port != 55432 || cfg.Database.AutoMigrate {
		t.Fatalf("unexpected database defaults: %+v", cfg.Database)
	}
	if cfg.Redis.Addr != "localhost:56379" {
		t.Fatalf("unexpected redis default: %q", cfg.Redis.Addr)
	}
	if !cfg.RateLimit.Enabled || cfg.RateLimit.Requests != 120 || cfg.RateLimit.Window != time.Minute || !cfg.RateLimit.FailClosed {
		t.Fatalf("unexpected rate limit defaults: %+v", cfg.RateLimit)
	}
	if len(cfg.HTTP.CORSAllowedOrigins) != 0 || len(cfg.HTTP.TrustedProxies) != 0 {
		t.Fatalf("expected no CORS origins or trusted proxies by default")
	}
	if cfg.Notification.Email.Mode != "log" || cfg.Notification.DeliveryTimeout != 10*time.Second {
		t.Fatalf("unexpected notification defaults: %+v", cfg.Notification)
	}
	if cfg.Outbox.KafkaTopic != "nusantara.outbox.v1" || cfg.Outbox.Interval != 2*time.Second || cfg.Outbox.BatchSize != 50 || len(cfg.Outbox.KafkaBrokers) != 0 {
		t.Fatalf("unexpected outbox defaults: %+v", cfg.Outbox)
	}
}

func TestLoadOverridesAndConnectionStringEscaping(t *testing.T) {
	values := map[string]string{
		"APP_ENV":                      "production",
		"IDENTITY_JWT_SECRET":          "test-production-signing-secret-at-least-32-bytes",
		"IDENTITY_TOKEN_PEPPER":        "test-production-token-pepper-at-least-16-bytes",
		"IDENTITY_MFA_ENCRYPTION_KEY":  "test-production-mfa-encryption-secret",
		"LOG_LEVEL":                    "warn",
		"HTTP_HOST":                    "127.0.0.1",
		"HTTP_PORT":                    "9090",
		"HTTP_MAX_BODY_BYTES":          "2048",
		"HTTP_TRUSTED_PROXIES":         "10.0.0.0/8, 192.168.1.10",
		"HTTP_CORS_ALLOWED_ORIGINS":    "https://app.example.com, https://admin.example.com:8443",
		"STARTUP_TIMEOUT":              "9s",
		"HEALTH_CHECK_TIMEOUT":         "750ms",
		"DB_HOST":                      "db.internal",
		"DB_PORT":                      "5432",
		"DB_NAME":                      "finance",
		"DB_USER":                      "api user",
		"DB_PASSWORD":                  "p@ss:/word?#",
		"DB_SSLMODE":                   "verify-full",
		"DB_MAX_CONNS":                 "30",
		"DB_MIN_CONNS":                 "3",
		"DB_MAX_CONN_LIFETIME":         "1h",
		"DB_MAX_CONN_IDLE_TIME":        "2m",
		"DB_CONNECT_TIMEOUT":           "4s",
		"REDIS_ADDR":                   "redis.internal:6379",
		"REDIS_USERNAME":               "app",
		"REDIS_PASSWORD":               "redis-secret",
		"REDIS_DB":                     "2",
		"REDIS_TLS":                    "true",
		"REDIS_CONNECT_TIMEOUT":        "1s",
		"REDIS_READ_TIMEOUT":           "1500ms",
		"REDIS_WRITE_TIMEOUT":          "2s",
		"RATE_LIMIT_ENABLED":           "false",
		"RATE_LIMIT_REQUESTS":          "9",
		"RATE_LIMIT_WINDOW":            "30s",
		"RATE_LIMIT_FAIL_CLOSED":       "false",
		"RATE_LIMIT_KEY_PREFIX":        "custom:",
		"CUSTOMER_PII_ENCRYPTION_KEY":  "test-production-pii-encryption-key-32-bytes",
		"KYC_PRIVATE_OBJECT_ROOT":      "/var/lib/nusantara/private-kyc",
		"KYC_UPLOAD_MAX_BYTES":         "5242880",
		"KYC_UPLOAD_URL_TTL":           "2m",
		"NOTIFICATION_EMAIL_MODE":      "smtp",
		"NOTIFICATION_SMTP_HOST":       "smtp.example.com",
		"NOTIFICATION_SMTP_PORT":       "465",
		"NOTIFICATION_SMTP_USERNAME":   "mailer",
		"NOTIFICATION_SMTP_PASSWORD":   "smtp-secret",
		"NOTIFICATION_SMTP_FROM":       "no-reply@example.com",
		"NOTIFICATION_SMTP_TLS":        "tls",
		"NOTIFICATION_RESET_URL":       "https://app.example.com/reset-password",
		"NOTIFICATION_SMS_GATEWAY_URL": "https://sms.example.com/send",
		"KAFKA_BROKERS":                "kafka-0.internal:9092, kafka-1.internal:9092",
		"OUTBOX_RELAY_BATCH_SIZE":      "25",
	}

	cfg, err := load(mapLookup(values))
	if err != nil {
		t.Fatalf("load overrides: %v", err)
	}
	if !cfg.App.IsProduction() || cfg.App.LogLevel != "warn" || cfg.App.StartupTimeout != 9*time.Second {
		t.Fatalf("unexpected app config: %+v", cfg.App)
	}
	if cfg.HTTP.Address() != "127.0.0.1:9090" || cfg.HTTP.MaxBodyBytes != 2048 {
		t.Fatalf("unexpected HTTP config: %+v", cfg.HTTP)
	}
	if len(cfg.HTTP.TrustedProxies) != 2 || cfg.HTTP.TrustedProxies[0] != "10.0.0.0/8" {
		t.Fatalf("unexpected proxies: %#v", cfg.HTTP.TrustedProxies)
	}
	if len(cfg.HTTP.CORSAllowedOrigins) != 2 || cfg.HTTP.CORSAllowedOrigins[0] != "https://app.example.com" {
		t.Fatalf("unexpected origins: %#v", cfg.HTTP.CORSAllowedOrigins)
	}
	if cfg.Database.MaxConns != 30 || cfg.Database.MinConns != 3 {
		t.Fatalf("unexpected database pool: %+v", cfg.Database)
	}

	parsed, err := url.Parse(cfg.Database.ConnectionString())
	if err != nil {
		t.Fatalf("parse connection string: %v", err)
	}
	password, _ := parsed.User.Password()
	if password != "p@ss:/word?#" {
		t.Fatalf("password was not round-tripped: %q", password)
	}
	if parsed.User.Username() != "api user" || parsed.Query().Get("sslmode") != "verify-full" {
		t.Fatalf("unexpected connection string fields: %s", parsed.Redacted())
	}
	if cfg.Redis.TLS != true || cfg.Redis.DB != 2 || cfg.Redis.ReadTimeout != 1500*time.Millisecond {
		t.Fatalf("unexpected redis config: %+v", cfg.Redis)
	}
	if cfg.RateLimit.Enabled || cfg.RateLimit.Requests != 9 || cfg.RateLimit.FailClosed || cfg.RateLimit.Window != 30*time.Second {
		t.Fatalf("unexpected rate limit config: %+v", cfg.RateLimit)
	}
	if cfg.Customer.UploadMaxBytes != 5242880 || cfg.Customer.UploadURLTTL != 2*time.Minute || cfg.Customer.ObjectRoot != "/var/lib/nusantara/private-kyc" {
		t.Fatalf("unexpected customer config: %+v", cfg.Customer)
	}
	if cfg.Notification.Email.Mode != "smtp" || cfg.Notification.Email.SMTPPort != 465 || cfg.Notification.Email.SMTPTLS != "tls" || cfg.Notification.SMS.GatewayURL != "https://sms.example.com/send" {
		t.Fatalf("unexpected notification config: %+v", cfg.Notification)
	}
	if len(cfg.Outbox.KafkaBrokers) != 2 || cfg.Outbox.KafkaBrokers[1] != "kafka-1.internal:9092" || cfg.Outbox.BatchSize != 25 {
		t.Fatalf("unexpected outbox config: %+v", cfg.Outbox)
	}
}

func TestLoadURLsTakePrecedence(t *testing.T) {
	values := map[string]string{
		"DATABASE_URL":                "postgresql://user:secret@db.example.com:5432/finance?sslmode=require",
		"REDIS_URL":                   "rediss://user:secret@redis.example.com:6380/1",
		"APP_ENV":                     "production",
		"IDENTITY_JWT_SECRET":         "test-production-signing-secret-at-least-32-bytes",
		"IDENTITY_TOKEN_PEPPER":       "test-production-token-pepper-at-least-16-bytes",
		"IDENTITY_MFA_ENCRYPTION_KEY": "test-production-mfa-encryption-secret",
		"CUSTOMER_PII_ENCRYPTION_KEY": "test-production-pii-encryption-key-32-bytes",
		"DB_SSLMODE":                  "disable",
		"REDIS_ADDR":                  "not-a-host-port",
		"RATE_LIMIT_ENABLED":          "false",
		"NOTIFICATION_EMAIL_MODE":     "smtp",
		"NOTIFICATION_SMTP_HOST":      "smtp.example.com",
		"NOTIFICATION_SMTP_FROM":      "no-reply@example.com",
		"NOTIFICATION_RESET_URL":      "https://app.example.com/reset-password",
	}
	cfg, err := load(mapLookup(values))
	if err != nil {
		t.Fatalf("load URL config: %v", err)
	}
	if cfg.Database.ConnectionString() != values["DATABASE_URL"] {
		t.Fatalf("DATABASE_URL did not take precedence")
	}
	if cfg.Redis.URL != values["REDIS_URL"] {
		t.Fatalf("REDIS_URL did not take precedence")
	}
}

func TestLoadRejectsInvalidConfiguration(t *testing.T) {
	tests := []struct {
		name  string
		value map[string]string
		want  string
	}{
		{"bad environment", map[string]string{"APP_ENV": "qa"}, "APP_ENV"},
		{"bad log level", map[string]string{"LOG_LEVEL": "trace"}, "LOG_LEVEL"},
		{"bad port", map[string]string{"HTTP_PORT": "70000"}, "HTTP_PORT"},
		{"non-numeric port", map[string]string{"HTTP_PORT": "http"}, "HTTP_PORT"},
		{"bad duration", map[string]string{"HTTP_READ_TIMEOUT": "soon"}, "HTTP_READ_TIMEOUT"},
		{"zero duration", map[string]string{"HTTP_WRITE_TIMEOUT": "0s"}, "HTTP_WRITE_TIMEOUT"},
		{"zero startup timeout", map[string]string{"STARTUP_TIMEOUT": "0s"}, "STARTUP_TIMEOUT"},
		{"zero health timeout", map[string]string{"HEALTH_CHECK_TIMEOUT": "0s"}, "HEALTH_CHECK_TIMEOUT"},
		{"zero body limit", map[string]string{"HTTP_MAX_BODY_BYTES": "0"}, "HTTP_MAX_BODY_BYTES"},
		{"huge body limit", map[string]string{"HTTP_MAX_BODY_BYTES": "10485761"}, "HTTP_MAX_BODY_BYTES"},
		{"bad proxy", map[string]string{"HTTP_TRUSTED_PROXIES": "localhost"}, "HTTP_TRUSTED_PROXIES"},
		{"wildcard origin", map[string]string{"HTTP_CORS_ALLOWED_ORIGINS": "*"}, "wildcard"},
		{"origin with path", map[string]string{"HTTP_CORS_ALLOWED_ORIGINS": "https://app.example.com/login"}, "path"},
		{"origin with credentials", map[string]string{"HTTP_CORS_ALLOWED_ORIGINS": "https://user@app.example.com"}, "credentials"},
		{"bad origin scheme", map[string]string{"HTTP_CORS_ALLOWED_ORIGINS": "ftp://app.example.com"}, "scheme"},
		{"bad database URL scheme", map[string]string{"DATABASE_URL": "mysql://db/finance"}, "DATABASE_URL"},
		{"bad redis URL scheme", map[string]string{"REDIS_URL": "http://redis:6379"}, "REDIS_URL"},
		{"missing database port", map[string]string{"DB_PORT": "0"}, "DB_PORT"},
		{"bad ssl mode", map[string]string{"DB_SSLMODE": "sometimes"}, "DB_SSLMODE"},
		{"production plaintext database", map[string]string{"APP_ENV": "production", "IDENTITY_JWT_SECRET": "test-production-signing-secret-at-least-32-bytes", "IDENTITY_TOKEN_PEPPER": "test-production-token-pepper-at-least-16-bytes", "IDENTITY_MFA_ENCRYPTION_KEY": "test-production-mfa-encryption-secret"}, "DB_SSLMODE=disable"},
		{"production auto migrate", map[string]string{"APP_ENV": "production", "DB_SSLMODE": "require", "DB_AUTO_MIGRATE": "true", "IDENTITY_JWT_SECRET": "test-production-signing-secret-at-least-32-bytes", "IDENTITY_TOKEN_PEPPER": "test-production-token-pepper-at-least-16-bytes", "IDENTITY_MFA_ENCRYPTION_KEY": "test-production-mfa-encryption-secret"}, "DB_AUTO_MIGRATE"},
		{"zero max connections", map[string]string{"DB_MAX_CONNS": "0"}, "DB_MAX_CONNS"},
		{"min greater than max", map[string]string{"DB_MAX_CONNS": "2", "DB_MIN_CONNS": "3"}, "DB_MIN_CONNS"},
		{"negative min connections", map[string]string{"DB_MIN_CONNS": "-1"}, "DB_MIN_CONNS"},
		{"negative connect timeout", map[string]string{"DB_CONNECT_TIMEOUT": "-1s"}, "DB_CONNECT_TIMEOUT"},
		{"bad redis address", map[string]string{"REDIS_ADDR": "localhost"}, "REDIS_ADDR"},
		{"negative redis db", map[string]string{"REDIS_DB": "-1"}, "REDIS_DB"},
		{"bad redis bool", map[string]string{"REDIS_TLS": "sometimes"}, "REDIS_TLS"},
		{"zero rate limit", map[string]string{"RATE_LIMIT_REQUESTS": "0"}, "RATE_LIMIT_REQUESTS"},
		{"too short rate window", map[string]string{"RATE_LIMIT_WINDOW": "500ms"}, "RATE_LIMIT_WINDOW"},
		{"bad rate bool", map[string]string{"RATE_LIMIT_ENABLED": "perhaps"}, "RATE_LIMIT_ENABLED"},
		{"bad email mode", map[string]string{"NOTIFICATION_EMAIL_MODE": "carrier-pigeon"}, "NOTIFICATION_EMAIL_MODE"},
		{"smtp mode missing host", map[string]string{"NOTIFICATION_EMAIL_MODE": "smtp", "NOTIFICATION_SMTP_FROM": "no-reply@example.com"}, "NOTIFICATION_SMTP_HOST"},
		{"smtp mode invalid from", map[string]string{"NOTIFICATION_EMAIL_MODE": "smtp", "NOTIFICATION_SMTP_HOST": "smtp.example.com", "NOTIFICATION_SMTP_FROM": "not-an-address"}, "NOTIFICATION_SMTP_FROM"},
		{"smtp bad tls", map[string]string{"NOTIFICATION_EMAIL_MODE": "smtp", "NOTIFICATION_SMTP_HOST": "smtp.example.com", "NOTIFICATION_SMTP_FROM": "no-reply@example.com", "NOTIFICATION_SMTP_TLS": "ssl2"}, "NOTIFICATION_SMTP_TLS"},
		{"smtp password without username", map[string]string{"NOTIFICATION_EMAIL_MODE": "smtp", "NOTIFICATION_SMTP_HOST": "smtp.example.com", "NOTIFICATION_SMTP_FROM": "no-reply@example.com", "NOTIFICATION_SMTP_PASSWORD": "secret"}, "NOTIFICATION_SMTP_PASSWORD"},
		{"bad reset url", map[string]string{"NOTIFICATION_RESET_URL": "not-a-url"}, "NOTIFICATION_RESET_URL"},
		{"bad sms gateway url", map[string]string{"NOTIFICATION_SMS_GATEWAY_URL": "ftp://sms.example.com"}, "NOTIFICATION_SMS_GATEWAY_URL"},
		{"production log email mode", map[string]string{"APP_ENV": "production", "DB_SSLMODE": "require", "REDIS_TLS": "true", "IDENTITY_JWT_SECRET": "test-production-signing-secret-at-least-32-bytes", "IDENTITY_TOKEN_PEPPER": "test-production-token-pepper-at-least-16-bytes", "IDENTITY_MFA_ENCRYPTION_KEY": "test-production-mfa-encryption-secret", "CUSTOMER_PII_ENCRYPTION_KEY": "test-production-pii-encryption-key-32-bytes"}, "NOTIFICATION_EMAIL_MODE=smtp"},
		{"production plaintext smtp", map[string]string{"APP_ENV": "production", "DB_SSLMODE": "require", "REDIS_TLS": "true", "IDENTITY_JWT_SECRET": "test-production-signing-secret-at-least-32-bytes", "IDENTITY_TOKEN_PEPPER": "test-production-token-pepper-at-least-16-bytes", "IDENTITY_MFA_ENCRYPTION_KEY": "test-production-mfa-encryption-secret", "CUSTOMER_PII_ENCRYPTION_KEY": "test-production-pii-encryption-key-32-bytes", "NOTIFICATION_EMAIL_MODE": "smtp", "NOTIFICATION_SMTP_HOST": "smtp.example.com", "NOTIFICATION_SMTP_FROM": "no-reply@example.com", "NOTIFICATION_RESET_URL": "https://app.example.com/reset-password", "NOTIFICATION_SMTP_TLS": "none"}, "NOTIFICATION_SMTP_TLS=none"},
		{"production http reset url", map[string]string{"APP_ENV": "production", "DB_SSLMODE": "require", "REDIS_TLS": "true", "IDENTITY_JWT_SECRET": "test-production-signing-secret-at-least-32-bytes", "IDENTITY_TOKEN_PEPPER": "test-production-token-pepper-at-least-16-bytes", "IDENTITY_MFA_ENCRYPTION_KEY": "test-production-mfa-encryption-secret", "CUSTOMER_PII_ENCRYPTION_KEY": "test-production-pii-encryption-key-32-bytes", "NOTIFICATION_EMAIL_MODE": "smtp", "NOTIFICATION_SMTP_HOST": "smtp.example.com", "NOTIFICATION_SMTP_FROM": "no-reply@example.com", "NOTIFICATION_RESET_URL": "http://app.example.com/reset-password"}, "NOTIFICATION_RESET_URL must use https"},
		{"bad kafka broker", map[string]string{"KAFKA_BROKERS": "kafka-without-port"}, "KAFKA_BROKERS"},
		{"bad outbox batch", map[string]string{"OUTBOX_RELAY_BATCH_SIZE": "501"}, "OUTBOX_RELAY_BATCH_SIZE"},
		{"outbox interval too short", map[string]string{"OUTBOX_RELAY_INTERVAL": "10ms"}, "OUTBOX_RELAY_INTERVAL"},
		{"outbox max attempts too high", map[string]string{"OUTBOX_RELAY_MAX_ATTEMPTS": "51"}, "OUTBOX_RELAY_MAX_ATTEMPTS"},
		{"kafka ca without tls", map[string]string{"KAFKA_TLS_CA_FILE": "/etc/kafka/ca.crt"}, "KAFKA_TLS_ENABLED=true"},
		{"kafka sasl without mechanism", map[string]string{"KAFKA_SASL_USERNAME": "relay"}, "KAFKA_SASL_MECHANISM"},
		{"kafka sasl bad mechanism", map[string]string{"KAFKA_SASL_MECHANISM": "gssapi"}, "KAFKA_SASL_MECHANISM"},
		{"kafka sasl missing password", map[string]string{"KAFKA_SASL_MECHANISM": "scram-sha-512", "KAFKA_SASL_USERNAME": "relay"}, "KAFKA_SASL_PASSWORD"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := load(mapLookup(tc.value))
			if err == nil {
				t.Fatalf("expected an error")
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error %q does not contain %q", err.Error(), tc.want)
			}
		})
	}
}

func TestLoadFromProcessEnvironment(t *testing.T) {
	t.Setenv("APP_NAME", "nusantara-finance-test")
	t.Setenv("HTTP_PORT", "18081")
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.App.Name != "nusantara-finance-test" || cfg.HTTP.Port != 18081 {
		t.Fatalf("environment overrides not loaded: %+v %+v", cfg.App, cfg.HTTP)
	}
}

func TestObservabilityConfigDefaultsAndValidation(t *testing.T) {
	cfg, err := load(mapLookup(nil))
	if err != nil {
		t.Fatalf("load defaults: %v", err)
	}
	o := cfg.Observability
	if !o.MetricsEnabled || o.MetricsPath != "/metrics" || o.PprofEnabled || o.GRPCEnabled || o.TracingEnabled() {
		t.Fatalf("unexpected observability defaults: %+v", o)
	}
	if o.PprofHost != "127.0.0.1" || o.PprofPort != 6060 || o.GRPCPort != 9090 || o.OTLPSampleRatio != 1.0 {
		t.Fatalf("unexpected observability listener defaults: %+v", o)
	}

	cfg, err = load(mapLookup(map[string]string{
		"METRICS_ENABLED":             "false",
		"METRICS_PATH":                "/internal/metrics",
		"PPROF_ENABLED":               "true",
		"PPROF_HOST":                  "127.0.0.1",
		"PPROF_PORT":                  "6061",
		"GRPC_ENABLED":                "true",
		"GRPC_HOST":                   "127.0.0.1",
		"GRPC_PORT":                   "9091",
		"OTEL_EXPORTER_OTLP_ENDPOINT": "http://otel-collector:4317",
		"OTEL_SERVICE_NAME":           "nusantara-finance-api",
		"OTEL_TRACES_SAMPLER_RATIO":   "0.25",
	}))
	if err != nil {
		t.Fatalf("load observability overrides: %v", err)
	}
	o = cfg.Observability
	if o.MetricsEnabled || o.MetricsPath != "/internal/metrics" || !o.PprofEnabled || !o.GRPCEnabled || !o.TracingEnabled() {
		t.Fatalf("observability overrides not applied: %+v", o)
	}
	if o.PprofAddress() != "127.0.0.1:6061" || o.GRPCAddress() != "127.0.0.1:9091" || o.OTLPSampleRatio != 0.25 {
		t.Fatalf("unexpected derived observability config: %+v", o)
	}

	invalid := []struct {
		name  string
		value map[string]string
		want  string
	}{
		{"relative metrics path", map[string]string{"METRICS_PATH": "metrics"}, "METRICS_PATH"},
		{"metrics path with query", map[string]string{"METRICS_PATH": "/metrics?x=1"}, "METRICS_PATH"},
		{"metrics path collides with health live", map[string]string{"METRICS_PATH": "/health/live"}, "METRICS_PATH must not collide"},
		{"metrics path collides with api v1", map[string]string{"METRICS_PATH": "/api/v1/transactions"}, "METRICS_PATH must not collide"},
		{"metrics path collides with internal webhook", map[string]string{"METRICS_PATH": "/internal/hasura/events"}, "METRICS_PATH must not collide"},
		{"bad otlp endpoint", map[string]string{"OTEL_EXPORTER_OTLP_ENDPOINT": "otel-collector:4317"}, "OTEL_EXPORTER_OTLP_ENDPOINT"},
		{"bad sample ratio", map[string]string{"OTEL_TRACES_SAMPLER_RATIO": "1.5"}, "OTEL_TRACES_SAMPLER_RATIO"},
		{"non numeric sample ratio", map[string]string{"OTEL_TRACES_SAMPLER_RATIO": "half"}, "OTEL_TRACES_SAMPLER_RATIO"},
		{"NaN sample ratio", map[string]string{"OTEL_TRACES_SAMPLER_RATIO": "NaN"}, "OTEL_TRACES_SAMPLER_RATIO"},
		{"infinite sample ratio", map[string]string{"OTEL_TRACES_SAMPLER_RATIO": "+Inf"}, "OTEL_TRACES_SAMPLER_RATIO"},
		{"pprof port equals http", map[string]string{"PPROF_ENABLED": "true", "PPROF_PORT": "8080"}, "PPROF_PORT must differ from HTTP_PORT"},
		{"grpc port equals http", map[string]string{"GRPC_ENABLED": "true", "GRPC_PORT": "8080"}, "GRPC_PORT must differ from HTTP_PORT"},
		{"grpc port equals pprof", map[string]string{"GRPC_ENABLED": "true", "GRPC_PORT": "6060", "PPROF_ENABLED": "true"}, "PPROF_PORT must differ from GRPC_PORT"},
		{"empty otel service name", map[string]string{"OTEL_EXPORTER_OTLP_ENDPOINT": "http://collector:4317", "APP_NAME": " "}, ""},
	}
	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			_, err := load(mapLookup(tc.value))
			if tc.want == "" {
				// APP_NAME blank falls back to the default service name, so this is valid.
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error %v does not contain %q", err, tc.want)
			}
		})
	}
}

func TestPprofMustBindLoopbackInProduction(t *testing.T) {
	cfg, err := load(mapLookup(nil))
	if err != nil {
		t.Fatalf("load defaults: %v", err)
	}
	cfg.App.Environment = EnvProduction
	cfg.Observability.PprofEnabled = true
	cfg.Observability.PprofHost = "0.0.0.0"
	var errs []error
	validate(&cfg, &errs)
	found := false
	for _, e := range errs {
		if strings.Contains(e.Error(), "PPROF_HOST must bind to loopback in production") {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected production pprof loopback error, got %v", errs)
	}
}
