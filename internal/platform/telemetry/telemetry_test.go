package telemetry

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"
	goredis "github.com/redis/go-redis/v9"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
)

func init() { gin.SetMode(gin.TestMode) }

func installRecorder(t *testing.T) *tracetest.SpanRecorder {
	t.Helper()
	rec := tracetest.NewSpanRecorder()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec))
	prevTP := otel.GetTracerProvider()
	prevProp := otel.GetTextMapPropagator()
	otel.SetTracerProvider(tp)
	otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator(propagation.TraceContext{}, propagation.Baggage{}))
	t.Cleanup(func() {
		otel.SetTracerProvider(prevTP)
		otel.SetTextMapPropagator(prevProp)
		_ = tp.Shutdown(context.Background())
	})
	return rec
}

func TestSQLVerb(t *testing.T) {
	cases := map[string]string{
		"SELECT 1":                              "SELECT",
		"  insert into x values (1)":            "INSERT",
		"WITH x AS (SELECT 1) SELECT * FROM x":  "WITH",
		"/* comment */ update t set a = 1":      "UPDATE",
		"-- line\nDELETE FROM t WHERE secret=1": "DELETE",
		"":                                      "SQL",
		"123":                                   "SQL",
		"(select 1) union (select 2)":           "SELECT",
	}
	for sql, want := range cases {
		if got := sqlVerb(sql); got != want {
			t.Errorf("sqlVerb(%q) = %q, want %q", sql, got, want)
		}
	}
	if got := sqlVerb("SELECT * FROM users WHERE email = 'a@b.c'"); strings.Contains(got, "users") || strings.Contains(got, "@") {
		t.Errorf("sqlVerb leaked SQL text: %q", got)
	}
}

func TestOTLPEndpoint(t *testing.T) {
	cases := map[string]string{
		"http://otel-collector:4317": "otel-collector:4317",
		"https://collector.example":  "collector.example:443",
		"http://collector":           "collector:4317",
	}
	for raw, want := range cases {
		got, err := otlpEndpoint(raw)
		if err != nil || got != want {
			t.Errorf("otlpEndpoint(%q) = %q, %v; want %q", raw, got, err, want)
		}
	}
	for _, bad := range []string{"", "grpc://x:4317", "http://", "collector:4317"} {
		if _, err := otlpEndpoint(bad); err == nil {
			t.Errorf("otlpEndpoint(%q) expected error", bad)
		}
	}
}

func TestHTTPTracingExtractsTraceparentAndSetsStatus(t *testing.T) {
	rec := installRecorder(t)
	router := gin.New()
	router.Use(HTTPTracing("svc"))
	router.GET("/ok/:id", func(c *gin.Context) { c.Status(http.StatusOK) })
	router.GET("/boom", func(c *gin.Context) { c.Status(http.StatusInternalServerError) })

	const traceID = "4bf92f3577b34da6a3ce929d0e0e4736"
	req := httptest.NewRequest(http.MethodGet, "/ok/42", nil)
	req.Header.Set("Traceparent", "00-"+traceID+"-00f067aa0ba902b7-01")
	router.ServeHTTP(httptest.NewRecorder(), req)

	req2 := httptest.NewRequest(http.MethodGet, "/boom", nil)
	router.ServeHTTP(httptest.NewRecorder(), req2)

	spans := rec.Ended()
	if len(spans) != 2 {
		t.Fatalf("expected 2 spans, got %d", len(spans))
	}
	first := spans[0]
	if first.Name() != "GET /ok/:id" {
		t.Errorf("span name = %q", first.Name())
	}
	if first.SpanContext().TraceID().String() != traceID {
		t.Errorf("trace id not propagated: %s", first.SpanContext().TraceID())
	}
	attrs := map[string]string{}
	for _, a := range first.Attributes() {
		switch a.Value.Type() {
		case attribute.STRING:
			attrs[string(a.Key)] = a.Value.AsString()
		case attribute.INT64:
			attrs[string(a.Key)] = strconv.FormatInt(a.Value.AsInt64(), 10)
		}
	}
	if attrs["http.route"] != "/ok/:id" || attrs["http.response.status_code"] != "200" {
		t.Errorf("unexpected attributes: %v", attrs)
	}
	if spans[1].Status().Code.String() != "Error" {
		t.Errorf("5xx span status = %v, want Error", spans[1].Status().Code)
	}
}

func TestPGXTracerSpan(t *testing.T) {
	rec := installRecorder(t)
	tr := &pgxTracer{tracer: otel.Tracer("test")}

	// Pool maintenance queries without a parent span are deliberately not traced.
	orphanCtx := tr.TraceQueryStart(context.Background(), nil, pgx.TraceQueryStartData{SQL: "SELECT 1"})
	tr.TraceQueryEnd(orphanCtx, nil, pgx.TraceQueryEndData{})
	if got := len(rec.Ended()); got != 0 {
		t.Fatalf("expected no span for parentless query, got %d", got)
	}

	parentCtx, parent := otel.Tracer("test").Start(context.Background(), "GET /api/v1/transfer")
	ctx := tr.TraceQueryStart(parentCtx, nil, pgx.TraceQueryStartData{SQL: "select * from ledger.journal_transactions where id=$1"})
	tr.TraceQueryEnd(ctx, nil, pgx.TraceQueryEndData{})
	parent.End()
	spans := rec.Ended()
	if len(spans) != 2 {
		t.Fatalf("expected parent + 1 pgx span, got %d", len(spans))
	}
	var pgxSpan sdktrace.ReadOnlySpan
	for _, s := range spans {
		if s.Name() == "SELECT" {
			pgxSpan = s
		}
	}
	if pgxSpan == nil {
		t.Fatalf("no SELECT span recorded: %v", spans)
	}
	if pgxSpan.Parent().SpanID() != parent.SpanContext().SpanID() {
		t.Errorf("pgx span is not a child of the request span")
	}
}

func TestRedisHookTracesCommands(t *testing.T) {
	rec := installRecorder(t)
	srv := miniredis.RunT(t)
	client := goredis.NewClient(&goredis.Options{Addr: srv.Addr()})
	client.AddHook(NewRedisHook("svc", srv.Addr()))
	defer client.Close()

	if err := client.Set(context.Background(), "k", "v", time.Minute).Err(); err != nil {
		t.Fatalf("redis set: %v", err)
	}
	spans := rec.Ended()
	found := false
	for _, s := range spans {
		if s.Name() == "redis.set" {
			found = true
		}
	}
	if !found {
		t.Errorf("expected redis.set span, got %d spans", len(spans))
	}
}

func TestKafkaPublishSpanInjectsTraceHeaders(t *testing.T) {
	rec := installRecorder(t)
	ctx, span, headers := KafkaPublishSpan(context.Background(), "svc", "nusantara.outbox.v1", "evt-1", "transfer.completed")
	span.End()
	if headers["traceparent"] == "" {
		t.Fatalf("expected traceparent header, got %v", headers)
	}
	if !strings.Contains(headers["traceparent"], span.SpanContext().TraceID().String()) {
		t.Errorf("traceparent %q does not contain span trace id", headers["traceparent"])
	}
	// A downstream consumer extracting the header continues the same trace.
	extracted := otel.GetTextMapPropagator().Extract(context.Background(), propagation.MapCarrier(headers))
	if sc := trace.SpanContextFromContext(extracted); sc.TraceID() != span.SpanContext().TraceID() {
		t.Errorf("extracted trace id mismatch")
	}
	_ = ctx
	ended := rec.Ended()
	if len(ended) != 1 || ended[0].SpanKind().String() != "producer" {
		t.Errorf("expected one producer span, got %v", ended)
	}
}
