package telemetry

import (
	"context"
	"net"

	"github.com/redis/go-redis/v9"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

// RedisHook instruments go-redis commands with CLIENT spans. Each command is
// named "redis.<command>" with db.system.name=redis, db.operation.name and the
// server address; pipeline calls produce a single "redis.pipeline" span.
type RedisHook struct {
	tracer trace.Tracer
	addr   string
}

// NewRedisHook returns a go-redis Hook that traces commands against addr.
func NewRedisHook(serviceName, addr string) *RedisHook {
	return &RedisHook{tracer: otel.Tracer(serviceName + "/redis"), addr: addr}
}

func (h *RedisHook) attrs(op string) []attribute.KeyValue {
	attrs := []attribute.KeyValue{
		attribute.String("db.system.name", "redis"),
		attribute.String("db.operation.name", op),
	}
	if host, port, err := net.SplitHostPort(h.addr); err == nil {
		attrs = append(attrs, attribute.String("server.address", host), attribute.String("server.port", port))
	} else if h.addr != "" {
		attrs = append(attrs, attribute.String("server.address", h.addr))
	}
	return attrs
}

// DialHook is a pass-through; connection dials are covered by command spans.
func (h *RedisHook) DialHook(next redis.DialHook) redis.DialHook {
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		return next(ctx, network, addr)
	}
}

// ProcessHook traces a single Redis command.
func (h *RedisHook) ProcessHook(next redis.ProcessHook) redis.ProcessHook {
	return func(ctx context.Context, cmd redis.Cmder) error {
		op := cmd.Name()
		ctx, span := h.tracer.Start(ctx, "redis."+op,
			trace.WithSpanKind(trace.SpanKindClient),
			trace.WithAttributes(h.attrs(op)...),
		)
		err := next(ctx, cmd)
		finishSpan(span, err)
		return err
	}
}

// ProcessPipelineHook traces a pipelined batch as one span.
func (h *RedisHook) ProcessPipelineHook(next redis.ProcessPipelineHook) redis.ProcessPipelineHook {
	return func(ctx context.Context, cmds []redis.Cmder) error {
		ctx, span := h.tracer.Start(ctx, "redis.pipeline",
			trace.WithSpanKind(trace.SpanKindClient),
			trace.WithAttributes(append(h.attrs("pipeline"), attribute.Int("redis.pipeline.commands", len(cmds)))...),
		)
		err := next(ctx, cmds)
		finishSpan(span, err)
		return err
	}
}

func finishSpan(span trace.Span, err error) {
	if err != nil && err != redis.Nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
	}
	span.End()
}
