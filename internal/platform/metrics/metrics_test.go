package metrics

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

func init() { gin.SetMode(gin.TestMode) }

func scrape(t *testing.T, m *Metrics) string {
	t.Helper()
	rec := httptest.NewRecorder()
	m.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("scrape status = %d", rec.Code)
	}
	body, _ := io.ReadAll(rec.Body)
	return string(body)
}

func TestHTTPMiddlewareRecordsREDMetricsAndSkipsScrape(t *testing.T) {
	m := New("svc", "1.2.3", Providers{}, time.Second)
	router := gin.New()
	router.Use(m.HTTPMiddleware("svc", "/metrics"))
	router.GET("/ping", func(c *gin.Context) { c.String(http.StatusOK, "pong") })
	router.GET("/metrics", gin.WrapH(m.Handler()))

	for i := 0; i < 3; i++ {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/ping", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("ping status = %d", rec.Code)
		}
	}
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/does-not-exist", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("unmatched status = %d", rec.Code)
	}
	// Two scrapes must not appear in HTTP metrics.
	router.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/metrics", nil))

	text := scrape(t, m)
	for _, want := range []string{
		`http_requests_total{method="GET",route="/ping",service="svc",status="200"} 3`,
		`http_requests_total{method="GET",route="unmatched",service="svc",status="404"} 1`,
		`http_request_duration_seconds_count{method="GET",route="/ping",service="svc"} 3`,
		`nusantara_build_info{service="svc",version="1.2.3"} 1`,
		`http_requests_in_flight 0`,
		`go_goroutines`,
	} {
		if !strings.Contains(text, want) {
			t.Errorf("metrics output missing %q", want)
		}
	}
	if strings.Contains(text, `route="/metrics"`) {
		t.Errorf("scrape endpoint must not be counted in HTTP metrics")
	}
}

func TestBusinessGaugesAndLedgerHistogram(t *testing.T) {
	m := New("svc", "dev", Providers{
		Outbox: func(context.Context) (OutboxStats, error) { return OutboxStats{Pending: 7, Failed: 2}, nil },
		Ledger: func(context.Context) (LedgerStats, error) { return LedgerStats{Unbalanced: 0}, nil },
		DB: func() (DBStats, error) {
			return DBStats{Acquired: 3, Idle: 5, Total: 8, Max: 20}, nil
		},
	}, time.Second)
	m.ObserveLedgerPost(20*time.Millisecond, nil)
	m.ObserveLedgerPost(5*time.Millisecond, errors.New("boom"))
	m.ObserveLedgerPost(time.Millisecond, nil) // nil receiver safety checked separately

	var nilMetrics *Metrics
	nilMetrics.ObserveLedgerPost(time.Second, nil)

	text := scrape(t, m)
	for _, want := range []string{
		`nusantara_outbox_pending_events 7`,
		`nusantara_outbox_failed_events 2`,
		`nusantara_ledger_unbalanced_journals_total 0`,
		`nusantara_db_pool_acquired_connections 3`,
		`nusantara_db_pool_idle_connections 5`,
		`nusantara_db_pool_total_connections 8`,
		`nusantara_db_pool_max_connections 20`,
		`financial_ledger_post_duration_seconds_count{status="ok"} 2`,
		`financial_ledger_post_duration_seconds_count{status="error"} 1`,
	} {
		if !strings.Contains(text, want) {
			t.Errorf("metrics output missing %q", want)
		}
	}
}

func TestProviderErrorsExportNaN(t *testing.T) {
	m := New("svc", "dev", Providers{
		Outbox: func(context.Context) (OutboxStats, error) { return OutboxStats{}, errors.New("db down") },
	}, time.Second)
	text := scrape(t, m)
	if !strings.Contains(text, "nusantara_outbox_pending_events NaN") {
		t.Errorf("expected NaN for failing provider, got:\n%s", text)
	}
}
