// Package grpcsrv runs the optional gRPC listener. It exposes the standard
// gRPC Health Checking service and server reflection, instrumented with
// OpenTelemetry tracing and Prometheus metrics through shared interceptors.
package grpcsrv

import (
	"context"
	"errors"
	"fmt"
	"net"
	"time"

	"github.com/rs/zerolog"
	"google.golang.org/grpc"
	"google.golang.org/grpc/health"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/reflection"

	"github.com/nusantara-finance/nusantara-finance/internal/platform/metrics"
	"github.com/nusantara-finance/nusantara-finance/internal/platform/telemetry"
)

// New builds an instrumented gRPC server. m may be nil (metrics disabled);
// tracing is always installed (no-op when no tracer provider is configured).
func New(serviceName string, m *metrics.Metrics, log zerolog.Logger) *grpc.Server {
	logUnary, logStream := telemetry.GRPCLogging(log)
	traceUnary, traceStream := telemetry.GRPCTracing(serviceName)
	unary := []grpc.UnaryServerInterceptor{logUnary}
	stream := []grpc.StreamServerInterceptor{logStream}
	if m != nil {
		unary = append(unary, m.UnaryServerMetrics())
		stream = append(stream, m.StreamServerMetrics())
	}
	unary = append(unary, traceUnary)
	stream = append(stream, traceStream)

	srv := grpc.NewServer(
		grpc.ChainUnaryInterceptor(unary...),
		grpc.ChainStreamInterceptor(stream...),
	)
	healthSrv := health.NewServer()
	healthSrv.SetServingStatus("", healthpb.HealthCheckResponse_SERVING)
	healthSrv.SetServingStatus(serviceName, healthpb.HealthCheckResponse_SERVING)
	healthpb.RegisterHealthServer(srv, healthSrv)
	reflection.Register(srv)
	return srv
}

// Run serves srv on ln until ctx is cancelled, then gracefully stops with the
// provided timeout before force-stopping remaining streams.
func Run(ctx context.Context, srv *grpc.Server, ln net.Listener, shutdownTimeout time.Duration, log zerolog.Logger) error {
	if srv == nil || ln == nil {
		return fmt.Errorf("grpc server and listener are required")
	}
	if shutdownTimeout <= 0 {
		shutdownTimeout = 15 * time.Second
	}
	errCh := make(chan error, 1)
	go func() {
		errCh <- srv.Serve(ln)
	}()
	log.Info().Str("address", ln.Addr().String()).Msg("grpc server listening")

	select {
	case err := <-errCh:
		if err == nil {
			return nil
		}
		return fmt.Errorf("grpc server: %w", err)
	case <-ctx.Done():
		log.Info().Msg("grpc shutdown requested")
		done := make(chan struct{})
		go func() {
			srv.GracefulStop()
			close(done)
		}()
		timer := time.NewTimer(shutdownTimeout)
		defer timer.Stop()
		select {
		case <-done:
		case <-timer.C:
			srv.Stop()
			<-done
		}
		err := <-errCh
		if err != nil && !errors.Is(err, grpc.ErrServerStopped) {
			return fmt.Errorf("grpc server during shutdown: %w", err)
		}
		log.Info().Msg("grpc server stopped gracefully")
		return nil
	}
}
