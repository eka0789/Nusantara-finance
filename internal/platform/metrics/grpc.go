package metrics

import (
	"context"
	"strings"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/status"
)

func grpcLabels(fullMethod, kind string) (service, method string) {
	trimmed := strings.TrimPrefix(fullMethod, "/")
	if i := strings.LastIndex(trimmed, "/"); i >= 0 {
		return trimmed[:i], trimmed[i+1:]
	}
	return "unknown", trimmed
}

// UnaryServerMetrics returns a gRPC unary interceptor recording started,
// handled and handling_seconds metrics. It must run inside the logging/recovery
// interceptor so panics have already been converted to codes.Internal.
func (m *Metrics) UnaryServerMetrics() grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		service, method := grpcLabels(info.FullMethod, "unary")
		m.GRPCStarted.WithLabelValues(service, method, "unary").Inc()
		start := time.Now()
		resp, err := handler(ctx, req)
		m.GRPCDuration.WithLabelValues(service, method, "unary").Observe(time.Since(start).Seconds())
		m.GRPCHandled.WithLabelValues(service, method, "unary", status.Code(err).String()).Inc()
		return resp, err
	}
}

// StreamServerMetrics returns a gRPC stream interceptor recording the same
// metrics for streaming RPCs.
func (m *Metrics) StreamServerMetrics() grpc.StreamServerInterceptor {
	return func(srv any, ss grpc.ServerStream, info *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
		service, method := grpcLabels(info.FullMethod, "stream")
		m.GRPCStarted.WithLabelValues(service, method, "stream").Inc()
		start := time.Now()
		err := handler(srv, ss)
		m.GRPCDuration.WithLabelValues(service, method, "stream").Observe(time.Since(start).Seconds())
		m.GRPCHandled.WithLabelValues(service, method, "stream", status.Code(err).String()).Inc()
		return err
	}
}
