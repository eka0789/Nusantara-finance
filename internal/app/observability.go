package app

import (
	"context"
	"time"

	"github.com/nusantara-finance/nusantara-finance/internal/platform/buildinfo"
	"github.com/nusantara-finance/nusantara-finance/internal/platform/config"
	"github.com/nusantara-finance/nusantara-finance/internal/platform/database"
	"github.com/nusantara-finance/nusantara-finance/internal/platform/metrics"
)

// newMetrics builds the API's Prometheus registry and wires scrape-time
// business gauges (outbox lag, ledger invariants, PostgreSQL pool usage).
func newMetrics(cfg config.Config, db *database.DB) *metrics.Metrics {
	return metrics.New(cfg.App.Name, buildinfo.Version, metrics.Providers{
		Outbox: func(ctx context.Context) (metrics.OutboxStats, error) {
			var s metrics.OutboxStats
			err := db.Pool().QueryRow(ctx, `
				SELECT count(*) FILTER (WHERE status = 'PENDING'),
				       count(*) FILTER (WHERE status = 'FAILED')
				FROM platform.outbox_events
				WHERE status IN ('PENDING', 'FAILED')`).Scan(&s.Pending, &s.Failed)
			return s, err
		},
		Ledger: func(ctx context.Context) (metrics.LedgerStats, error) {
			var s metrics.LedgerStats
			err := db.Pool().QueryRow(ctx, `
				SELECT count(*) FROM (
					SELECT j.id
					FROM ledger.journal_transactions j
					JOIN ledger.journal_entries e ON e.journal_id = j.id
					GROUP BY j.id
					HAVING COALESCE(SUM(CASE WHEN e.side = 'DEBIT' THEN e.amount ELSE 0 END), 0)
					    <> COALESCE(SUM(CASE WHEN e.side = 'CREDIT' THEN e.amount ELSE 0 END), 0)
				) unbalanced`).Scan(&s.Unbalanced)
			return s, err
		},
		DB: func() (metrics.DBStats, error) {
			st := db.Stats()
			if st == nil {
				return metrics.DBStats{}, context.Canceled
			}
			return metrics.DBStats{
				Acquired: st.AcquiredConns(),
				Idle:     st.IdleConns(),
				Total:    st.TotalConns(),
				Max:      st.MaxConns(),
			}, nil
		},
	}, 3*time.Second)
}
