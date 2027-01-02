// Package metrics owns the application's Prometheus registry, RED/USE
// instrumentation and business gauges (outbox lag, ledger invariants, DB pool).
//
// Metric names in this package are the contract consumed by
// deploy/observability/prometheus/alerts.yaml and the Grafana dashboard.
package metrics

import (
	"context"
	"net/http"
	"strconv"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// OutboxStats is a point-in-time snapshot of the transactional outbox.
type OutboxStats struct {
	Pending int64
	Failed  int64
}

// LedgerStats is a point-in-time snapshot of ledger invariants.
type LedgerStats struct {
	Unbalanced int64
}

// DBStats is a point-in-time snapshot of the PostgreSQL pool.
type DBStats struct {
	Acquired int32
	Idle     int32
	Total    int32
	Max      int32
}

// Providers supply scrape-time snapshots. Each function is called with a short
// timeout context on every Prometheus scrape; an error is exported as NaN.
type Providers struct {
	Outbox func(ctx context.Context) (OutboxStats, error)
	Ledger func(ctx context.Context) (LedgerStats, error)
	DB     func() (DBStats, error)
}

// Metrics bundles the Prometheus registry and every collector owned by the API.
type Metrics struct {
	Registry *prometheus.Registry

	HTTPRequests *prometheus.CounterVec
	HTTPDuration *prometheus.HistogramVec
	HTTPInFlight prometheus.Gauge

	LedgerPostDuration *prometheus.HistogramVec

	BuildInfo *prometheus.GaugeVec

	GRPCStarted  *prometheus.CounterVec
	GRPCHandled  *prometheus.CounterVec
	GRPCDuration *prometheus.HistogramVec
}

// New builds an isolated registry (no global state) with Go/process collectors,
// HTTP RED metrics, ledger posting latency and business gauges backed by
// Providers. scrapeTimeout bounds each provider query.
func New(serviceName, version string, providers Providers, scrapeTimeout time.Duration) *Metrics {
	if scrapeTimeout <= 0 {
		scrapeTimeout = 2 * time.Second
	}
	reg := prometheus.NewRegistry()
	m := &Metrics{
		Registry: reg,
		HTTPRequests: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "http_requests_total",
			Help: "Total HTTP requests handled by the API, labelled by method, route and status.",
		}, []string{"service", "method", "route", "status"}),
		HTTPDuration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "http_request_duration_seconds",
			Help:    "HTTP request latency in seconds, labelled by method and route.",
			Buckets: []float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10},
		}, []string{"service", "method", "route"}),
		HTTPInFlight: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "http_requests_in_flight",
			Help: "Current number of HTTP requests being served.",
		}),
		LedgerPostDuration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "financial_ledger_post_duration_seconds",
			Help:    "Latency of double-entry journal posting in seconds, labelled by outcome.",
			Buckets: []float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5},
		}, []string{"status"}),
		BuildInfo: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: "nusantara_build_info",
			Help: "Build information for the running service.",
		}, []string{"service", "version"}),
		GRPCStarted: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "grpc_server_started_total",
			Help: "Total gRPC server RPCs started, labelled by service, method and type.",
		}, []string{"grpc_service", "grpc_method", "grpc_type"}),
		GRPCHandled: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "grpc_server_handled_total",
			Help: "Total gRPC server RPCs completed, labelled by service, method, type and status code.",
		}, []string{"grpc_service", "grpc_method", "grpc_type", "grpc_code"}),
		GRPCDuration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "grpc_server_handling_seconds",
			Help:    "gRPC server RPC latency in seconds.",
			Buckets: []float64{0.001, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5},
		}, []string{"grpc_service", "grpc_method", "grpc_type"}),
	}

	reg.MustRegister(
		collectors.NewGoCollector(),
		collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}),
		m.HTTPRequests,
		m.HTTPDuration,
		m.HTTPInFlight,
		m.LedgerPostDuration,
		m.BuildInfo,
		m.GRPCStarted,
		m.GRPCHandled,
		m.GRPCDuration,
	)
	m.BuildInfo.WithLabelValues(serviceName, version).Set(1)

	queryGauge := func(name, help string, fn func(context.Context) (float64, error)) {
		reg.MustRegister(prometheus.NewGaugeFunc(prometheus.GaugeOpts{
			Name: name,
			Help: help,
		}, func() float64 {
			ctx, cancel := context.WithTimeout(context.Background(), scrapeTimeout)
			defer cancel()
			v, err := fn(ctx)
			if err != nil {
				return nan()
			}
			return v
		}))
	}

	if providers.Outbox != nil {
		queryGauge("nusantara_outbox_pending_events", "Outbox events currently in PENDING status.", func(ctx context.Context) (float64, error) {
			s, err := providers.Outbox(ctx)
			return float64(s.Pending), err
		})
		queryGauge("nusantara_outbox_failed_events", "Outbox events currently in FAILED status.", func(ctx context.Context) (float64, error) {
			s, err := providers.Outbox(ctx)
			return float64(s.Failed), err
		})
	}
	if providers.Ledger != nil {
		queryGauge("nusantara_ledger_unbalanced_journals_total", "Journals whose DEBIT total differs from CREDIT total (must stay 0).", func(ctx context.Context) (float64, error) {
			s, err := providers.Ledger(ctx)
			return float64(s.Unbalanced), err
		})
	}
	if providers.DB != nil {
		reg.MustRegister(
			prometheus.NewGaugeFunc(prometheus.GaugeOpts{
				Name: "nusantara_db_pool_acquired_connections",
				Help: "PostgreSQL pool connections currently acquired.",
			}, func() float64 {
				s, err := providers.DB()
				if err != nil {
					return nan()
				}
				return float64(s.Acquired)
			}),
			prometheus.NewGaugeFunc(prometheus.GaugeOpts{
				Name: "nusantara_db_pool_idle_connections",
				Help: "PostgreSQL pool connections currently idle.",
			}, func() float64 {
				s, err := providers.DB()
				if err != nil {
					return nan()
				}
				return float64(s.Idle)
			}),
			prometheus.NewGaugeFunc(prometheus.GaugeOpts{
				Name: "nusantara_db_pool_total_connections",
				Help: "Total PostgreSQL pool connections (acquired + idle).",
			}, func() float64 {
				s, err := providers.DB()
				if err != nil {
					return nan()
				}
				return float64(s.Total)
			}),
			prometheus.NewGaugeFunc(prometheus.GaugeOpts{
				Name: "nusantara_db_pool_max_connections",
				Help: "Configured maximum PostgreSQL pool connections.",
			}, func() float64 {
				s, err := providers.DB()
				if err != nil {
					return nan()
				}
				return float64(s.Max)
			}),
		)
	}
	return m
}

func nan() float64 {
	v, _ := strconv.ParseFloat("NaN", 64)
	return v
}

// Handler returns the Prometheus exposition handler for this registry.
func (m *Metrics) Handler() http.Handler {
	return promhttp.HandlerFor(m.Registry, promhttp.HandlerOpts{
		ErrorHandling: promhttp.ContinueOnError,
	})
}

// ObserveLedgerPost records one journal posting attempt. A nil error is
// recorded as status="ok"; any error is status="error".
func (m *Metrics) ObserveLedgerPost(d time.Duration, err error) {
	if m == nil {
		return
	}
	status := "ok"
	if err != nil {
		status = "error"
	}
	m.LedgerPostDuration.WithLabelValues(status).Observe(d.Seconds())
}
