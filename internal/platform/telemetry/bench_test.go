package telemetry

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

// Run with: go test -run '^$' -bench . -benchmem ./internal/platform/telemetry/...
// The benchmark uses the no-op tracer provider (tracing disabled) and a
// recording provider to compare middleware overhead.
func BenchmarkHTTPTracingNoop(b *testing.B) {
	benchHTTPTracing(b)
}

func BenchmarkHTTPTracingRecording(b *testing.B) {
	rec := tracetest.NewSpanRecorder()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec))
	prevTP := otel.GetTracerProvider()
	prevProp := otel.GetTextMapPropagator()
	otel.SetTracerProvider(tp)
	otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator(propagation.TraceContext{}, propagation.Baggage{}))
	b.Cleanup(func() {
		otel.SetTracerProvider(prevTP)
		otel.SetTextMapPropagator(prevProp)
		_ = tp.Shutdown(context.Background())
	})
	benchHTTPTracing(b)
}

func benchHTTPTracing(b *testing.B) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(HTTPTracing("svc"))
	router.GET("/api/v1/accounts/:id", func(c *gin.Context) { c.Status(http.StatusOK) })
	req := httptest.NewRequest(http.MethodGet, "/api/v1/accounts/11111111-1111-1111-1111-111111111111", nil)

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		router.ServeHTTP(httptest.NewRecorder(), req)
	}
}
