package metrics

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

// Run with: go test -run '^$' -bench . -benchmem ./internal/platform/metrics/...
func BenchmarkHTTPMiddleware(b *testing.B) {
	m := New("svc", "bench", Providers{}, time.Second)
	router := gin.New()
	router.Use(m.HTTPMiddleware("svc", "/metrics"))
	router.GET("/api/v1/transactions/:id", func(c *gin.Context) { c.Status(http.StatusOK) })
	req := httptest.NewRequest(http.MethodGet, "/api/v1/transactions/11111111-1111-1111-1111-111111111111", nil)

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
	}
}

func BenchmarkMetricsScrape(b *testing.B) {
	m := New("svc", "bench", Providers{
		Outbox: func(context.Context) (OutboxStats, error) { return OutboxStats{Pending: 12, Failed: 0}, nil },
		Ledger: func(context.Context) (LedgerStats, error) { return LedgerStats{}, nil },
		DB:     func() (DBStats, error) { return DBStats{Acquired: 1, Idle: 4, Total: 5, Max: 20}, nil },
	}, time.Second)
	m.ObserveLedgerPost(10*time.Millisecond, nil)
	m.ObserveLedgerPost(time.Millisecond, errors.New("x"))
	handler := m.Handler()
	req := httptest.NewRequest(http.MethodGet, "/metrics", nil)

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		_, _ = io.Copy(io.Discard, rec.Body)
	}
}
