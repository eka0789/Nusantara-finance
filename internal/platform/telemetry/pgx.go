package telemetry

import (
	"context"
	"strings"
	"unicode"

	"github.com/jackc/pgx/v5"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

// pgxTracer instruments every PostgreSQL statement executed through pgx with a
// CLIENT span named "<SQL verb> <database>". SQL text itself is never attached
// to spans (it can contain PII); only the leading verb is used.
type pgxTracer struct {
	tracer trace.Tracer
}

// NewPGXTracer returns a pgx.QueryTracer suitable for
// pgxpool.Config.ConnConfig.Tracer.
func NewPGXTracer(serviceName string) pgx.QueryTracer {
	return &pgxTracer{tracer: otel.Tracer(serviceName + "/postgres")}
}

func (t *pgxTracer) TraceQueryStart(ctx context.Context, conn *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	// Pool maintenance queries (health checks, connection setup) have no
	// parent span; tracing them would create noisy standalone DB roots.
	// Only queries made on behalf of a traced request/message get a span.
	if !trace.SpanContextFromContext(ctx).IsValid() {
		return ctx
	}
	op := sqlVerb(data.SQL)
	dbName := ""
	host := ""
	if conn != nil && conn.Config() != nil {
		dbName = conn.Config().Database
		host = conn.Config().Host
	}
	attrs := []attribute.KeyValue{
		attribute.String("db.system.name", "postgresql"),
		attribute.String("db.operation.name", op),
		attribute.String("db.namespace", dbName),
		attribute.String("server.address", host),
	}
	name := op
	if dbName != "" {
		name = op + " " + dbName
	}
	ctx, _ = t.tracer.Start(ctx, name, trace.WithSpanKind(trace.SpanKindClient), trace.WithAttributes(attrs...))
	return ctx
}

func (t *pgxTracer) TraceQueryEnd(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryEndData) {
	span := trace.SpanFromContext(ctx)
	if span == nil || !span.IsRecording() {
		return
	}
	if data.Err != nil {
		span.RecordError(data.Err)
		span.SetStatus(codes.Error, data.Err.Error())
	} else if data.CommandTag.RowsAffected() >= 0 {
		span.SetAttributes(attribute.Int64("db.response.returned_rows", data.CommandTag.RowsAffected()))
	}
	span.End()
}

// sqlVerb extracts the leading SQL keyword without leaking literals.
func sqlVerb(sql string) string {
	sql = strings.TrimSpace(sql)
	// Skip leading comments and opening parentheses for CTE/grouped queries.
	for {
		switch {
		case strings.HasPrefix(sql, "("):
			sql = strings.TrimSpace(sql[1:])
		case strings.HasPrefix(sql, "--"):
			if i := strings.IndexByte(sql, '\n'); i >= 0 {
				sql = strings.TrimSpace(sql[i+1:])
			} else {
				return "SQL"
			}
		case strings.HasPrefix(sql, "/*"):
			if i := strings.Index(sql, "*/"); i >= 0 {
				sql = strings.TrimSpace(sql[i+2:])
			} else {
				return "SQL"
			}
		default:
			goto done
		}
	}
done:
	end := 0
	for end < len(sql) && end < 16 && (unicode.IsLetter(rune(sql[end]))) {
		end++
	}
	if end == 0 {
		return "SQL"
	}
	return strings.ToUpper(sql[:end])
}
