package telemetry

import (
	"context"
	"runtime/debug"
	"time"

	"github.com/rs/zerolog"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	otelcodes "go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

// GRPCTracing returns unary and stream server interceptors that extract W3C
// trace context from gRPC metadata and create SERVER spans for each RPC.
func GRPCTracing(serviceName string) (grpc.UnaryServerInterceptor, grpc.StreamServerInterceptor) {
	tracer := otel.Tracer(serviceName + "/grpc")
	unary := func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		ctx = extractGRPC(ctx)
		ctx, span := tracer.Start(ctx, info.FullMethod, trace.WithSpanKind(trace.SpanKindServer),
			trace.WithAttributes(attribute.String("rpc.system", "grpc"), attribute.String("rpc.service", serviceOf(info.FullMethod)), attribute.String("rpc.method", methodOf(info.FullMethod))))
		defer span.End()
		resp, err := handler(ctx, req)
		setGRPCStatus(span, err)
		return resp, err
	}
	stream := func(srv any, ss grpc.ServerStream, info *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
		ctx := extractGRPC(ss.Context())
		ctx, span := tracer.Start(ctx, info.FullMethod, trace.WithSpanKind(trace.SpanKindServer),
			trace.WithAttributes(attribute.String("rpc.system", "grpc"), attribute.String("rpc.service", serviceOf(info.FullMethod)), attribute.String("rpc.method", methodOf(info.FullMethod))))
		defer span.End()
		err := handler(srv, &wrappedStream{ServerStream: ss, ctx: ctx})
		setGRPCStatus(span, err)
		return err
	}
	return unary, stream
}

func extractGRPC(ctx context.Context) context.Context {
	md, ok := metadata.FromIncomingContext(ctx)
	if !ok {
		return ctx
	}
	carrier := propagation.MapCarrier{}
	for k, v := range md {
		if len(v) > 0 {
			carrier[k] = v[0]
		}
	}
	return otel.GetTextMapPropagator().Extract(ctx, carrier)
}

func setGRPCStatus(span trace.Span, err error) {
	if err == nil {
		return
	}
	st, _ := status.FromError(err)
	span.SetAttributes(attribute.String("rpc.grpc.status_code", st.Code().String()))
	if st.Code() != codes.Canceled && st.Code() != codes.InvalidArgument && st.Code() != codes.NotFound && st.Code() != codes.Unauthenticated && st.Code() != codes.PermissionDenied && st.Code() != codes.AlreadyExists && st.Code() != codes.FailedPrecondition && st.Code() != codes.OutOfRange {
		span.RecordError(err)
		span.SetStatus(otelcodes.Error, st.Message())
	}
}

func serviceOf(fullMethod string) string {
	// fullMethod is "/package.Service/Method".
	for i := 1; i < len(fullMethod); i++ {
		if fullMethod[i] == '/' {
			return fullMethod[1:i]
		}
	}
	return fullMethod
}

func methodOf(fullMethod string) string {
	for i := len(fullMethod) - 1; i >= 0; i-- {
		if fullMethod[i] == '/' {
			return fullMethod[i+1:]
		}
	}
	return fullMethod
}

type wrappedStream struct {
	grpc.ServerStream
	ctx context.Context
}

func (w *wrappedStream) Context() context.Context { return w.ctx }

// GRPCLogging returns unary and stream server interceptors that emit one
// structured zerolog access log per RPC (method, code, duration) and recover
// from panics. It never logs request or response payloads.
func GRPCLogging(log zerolog.Logger) (grpc.UnaryServerInterceptor, grpc.StreamServerInterceptor) {
	unary := func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (resp any, err error) {
		start := time.Now()
		defer func() {
			if r := recover(); r != nil {
				log.Error().Interface("panic", r).Str("stack", string(debug.Stack())).Str("grpc_method", info.FullMethod).Msg("grpc handler panic")
				err = status.Error(codes.Internal, "internal error")
			}
			logGRPC(log, ctx, info.FullMethod, "unary", time.Since(start), err)
		}()
		return handler(ctx, req)
	}
	stream := func(srv any, ss grpc.ServerStream, info *grpc.StreamServerInfo, handler grpc.StreamHandler) (err error) {
		start := time.Now()
		defer func() {
			if r := recover(); r != nil {
				log.Error().Interface("panic", r).Str("stack", string(debug.Stack())).Str("grpc_method", info.FullMethod).Msg("grpc stream handler panic")
				err = status.Error(codes.Internal, "internal error")
			}
			logGRPC(log, ss.Context(), info.FullMethod, "stream", time.Since(start), err)
		}()
		return handler(srv, ss)
	}
	return unary, stream
}

func logGRPC(log zerolog.Logger, ctx context.Context, fullMethod, kind string, d time.Duration, err error) {
	code := status.Code(err).String()
	ev := log.With().
		Str("grpc_method", fullMethod).
		Str("grpc_type", kind).
		Str("grpc_code", code).
		Int64("duration_ms", d.Milliseconds())
	if sc := trace.SpanContextFromContext(ctx); sc.IsValid() {
		ev = ev.Str("trace_id", sc.TraceID().String()).Str("span_id", sc.SpanID().String())
	}
	l := ev.Logger()
	switch {
	case err == nil:
		l.Info().Msg("grpc_request")
	case code == codes.Internal.String() || code == codes.Unavailable.String() || code == codes.Unknown.String():
		l.Error().Err(err).Msg("grpc_request")
	default:
		l.Warn().Err(err).Msg("grpc_request")
	}
}

// KafkaPublishSpan starts a PRODUCER span for publishing one outbox event and
// returns the span plus the trace headers (W3C traceparent/tracestate) that
// must be attached to the Kafka record.
func KafkaPublishSpan(ctx context.Context, serviceName, topic, eventID, eventType string) (context.Context, trace.Span, map[string]string) {
	ctx, span := otel.Tracer(serviceName+"/kafka").Start(ctx, "publish "+topic,
		trace.WithSpanKind(trace.SpanKindProducer),
		trace.WithAttributes(
			attribute.String("messaging.system", "kafka"),
			attribute.String("messaging.operation.type", "publish"),
			attribute.String("messaging.destination.name", topic),
			attribute.String("messaging.message.id", eventID),
			attribute.String("messaging.message.type", eventType),
		),
	)
	carrier := propagation.MapCarrier{}
	otel.GetTextMapPropagator().Inject(ctx, carrier)
	headers := make(map[string]string, len(carrier))
	for k, v := range carrier {
		headers[k] = v
	}
	return ctx, span, headers
}
