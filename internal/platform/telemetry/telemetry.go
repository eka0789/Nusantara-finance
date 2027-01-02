// Package telemetry configures OpenTelemetry distributed tracing (OTLP/gRPC
// exporter) and provides instrumentation helpers for HTTP, gRPC, PostgreSQL,
// Redis and Kafka. Trace spans flow: HTTP/gRPC request -> PostgreSQL query /
// Redis command / Kafka publish. W3C trace context is propagated on inbound
// requests and injected into Kafka record headers.
package telemetry

import (
	"context"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/rs/zerolog"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracegrpc"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"

	"github.com/nusantara-finance/nusantara-finance/internal/platform/config"
)

// ShutdownFunc flushes and stops telemetry exporters.
type ShutdownFunc func(context.Context) error

// Setup installs the global OpenTelemetry tracer provider and W3C propagator.
// When cfg has no OTLP endpoint the provider stays the no-op default and the
// returned shutdown is a no-op. Callers must always invoke the shutdown func.
func Setup(ctx context.Context, cfg config.ObservabilityConfig, version, environment string, log zerolog.Logger) (ShutdownFunc, error) {
	// Propagate W3C trace context even when export is disabled so inbound
	// traceparent headers still produce a valid (unsampled) span context in logs.
	otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator(propagation.TraceContext{}, propagation.Baggage{}))

	if !cfg.TracingEnabled() {
		log.Info().Bool("tracing_enabled", false).Msg("opentelemetry tracing disabled (OTEL_EXPORTER_OTLP_ENDPOINT is empty)")
		return func(context.Context) error { return nil }, nil
	}

	endpoint, err := otlpEndpoint(cfg.OTLPEndpoint)
	if err != nil {
		return nil, err
	}
	opts := []otlptracegrpc.Option{
		otlptracegrpc.WithEndpoint(endpoint),
		otlptracegrpc.WithTimeout(5 * time.Second),
	}
	if strings.EqualFold(mustScheme(cfg.OTLPEndpoint), "http") {
		opts = append(opts, otlptracegrpc.WithInsecure())
	}
	exporter, err := otlptracegrpc.New(ctx, opts...)
	if err != nil {
		return nil, fmt.Errorf("create OTLP trace exporter: %w", err)
	}

	res := resource.NewSchemaless(
		attribute.String("service.name", cfg.OTLPServiceName),
		attribute.String("service.version", version),
		attribute.String("deployment.environment.name", environment),
	)
	sampler := sdktrace.ParentBased(sdktrace.TraceIDRatioBased(cfg.OTLPSampleRatio))
	tp := sdktrace.NewTracerProvider(
		sdktrace.WithResource(res),
		sdktrace.WithSampler(sampler),
		sdktrace.WithBatcher(exporter, sdktrace.WithBatchTimeout(2*time.Second)),
	)
	otel.SetTracerProvider(tp)

	log.Info().
		Bool("tracing_enabled", true).
		Str("otlp_endpoint", cfg.OTLPEndpoint).
		Str("otel_service_name", cfg.OTLPServiceName).
		Float64("sample_ratio", cfg.OTLPSampleRatio).
		Msg("opentelemetry tracing enabled")

	return func(shutdownCtx context.Context) error {
		if shutdownCtx == nil {
			var cancel context.CancelFunc
			shutdownCtx, cancel = context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
		}
		return tp.Shutdown(shutdownCtx)
	}, nil
}

func mustScheme(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return u.Scheme
}

// otlpEndpoint converts an http(s)://host:port URL into the host:port form
// expected by the OTLP gRPC exporter, defaulting to port 4317 when omitted.
func otlpEndpoint(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return "", fmt.Errorf("invalid OTEL_EXPORTER_OTLP_ENDPOINT %q: must be an absolute http(s) URL", raw)
	}
	host := u.Host
	if u.Port() == "" {
		if strings.EqualFold(u.Scheme, "https") {
			host = u.Hostname() + ":443"
		} else {
			host = u.Hostname() + ":4317"
		}
	}
	return host, nil
}
