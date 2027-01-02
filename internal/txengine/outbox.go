package txengine

import (
	"context"
	"time"
)

// OutboxPublishResult summarizes a single outbox publishing batch.
type OutboxPublishResult struct {
	Claimed   int `json:"claimed"`
	Published int `json:"published"`
	Failed    int `json:"failed"`
}

// PublishPendingOutbox claims up to batchSize pending outbox events in a short
// PostgreSQL transaction (`FOR UPDATE SKIP LOCKED` + lease extension), commits
// BEFORE invoking sink.Publish outside any DB transaction (preventing DB pool
// exhaustion during broker outages), and then records PUBLISHED or retry backoff.
func (e *Engine) PublishPendingOutbox(ctx context.Context, sink EventSink, batchSize, maxAttempts int) (OutboxPublishResult, error) {
	if sink == nil {
		return OutboxPublishResult{}, ErrInvalidInput
	}
	if batchSize <= 0 || batchSize > 500 {
		batchSize = 50
	}
	if maxAttempts <= 0 {
		maxAttempts = 5
	}

	// Phase A: Claim and lease rows in a short DB transaction, then commit before network I/O.
	tx, err := e.db.Begin(ctx)
	if err != nil {
		return OutboxPublishResult{}, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck

	rows, err := tx.Query(ctx, `
		SELECT id, event_id::text, aggregate_type, aggregate_id, event_type,
		       payload, headers, status, attempts, created_at
		FROM platform.outbox_events
		WHERE status = 'PENDING' AND available_at <= now()
		ORDER BY id ASC
		LIMIT $1
		FOR UPDATE SKIP LOCKED`, batchSize)
	if err != nil {
		return OutboxPublishResult{}, err
	}
	var events []OutboxEvent
	var ids []int64
	for rows.Next() {
		var evt OutboxEvent
		if err := rows.Scan(&evt.ID, &evt.EventID, &evt.AggregateType, &evt.AggregateID,
			&evt.EventType, &evt.Payload, &evt.Headers, &evt.Status, &evt.Attempts, &evt.CreatedAt); err != nil {
			rows.Close()
			return OutboxPublishResult{}, err
		}
		events = append(events, evt)
		ids = append(ids, evt.ID)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return OutboxPublishResult{}, err
	}
	if len(events) == 0 {
		return OutboxPublishResult{}, nil
	}

	// Lease claimed events for 60s so concurrent relay workers cannot double-claim while publishing.
	if _, err := tx.Exec(ctx, `
		UPDATE platform.outbox_events
		SET available_at = now() + interval '60 seconds'
		WHERE id = ANY($1::bigint[])`, ids); err != nil {
		return OutboxPublishResult{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return OutboxPublishResult{}, err
	}

	// Phase B & C: Publish outside DB transaction, then persist delivery outcome.
	res := OutboxPublishResult{Claimed: len(events)}
	for _, evt := range events {
		if ctx.Err() != nil {
			// Stop on shutdown/cancellation; unprocessed rows keep their lease and
			// are retried by the next relay cycle.
			break
		}
		if err := sink.Publish(ctx, evt); err != nil {
			nextAttempts := evt.Attempts + 1
			// Use a non-canceled context for bookkeeping so a shutdown mid-publish
			// still persists the retry/backoff outcome instead of leaking the lease.
			updateCtx := context.WithoutCancel(ctx)
			if nextAttempts >= maxAttempts {
				if _, uErr := e.db.Exec(updateCtx, `
					UPDATE platform.outbox_events
					SET status = 'FAILED', attempts = $2
					WHERE id = $1`, evt.ID, nextAttempts); uErr != nil {
					return res, uErr
				}
			} else {
				backoff := time.Duration(nextAttempts*nextAttempts) * time.Second
				if _, uErr := e.db.Exec(updateCtx, `
					UPDATE platform.outbox_events
					SET attempts = $2, available_at = now() + $3::interval
					WHERE id = $1`, evt.ID, nextAttempts, backoff.String()); uErr != nil {
					return res, uErr
				}
			}
			res.Failed++
			// Preserve per-aggregate ordering: do not publish later events while an
			// earlier event in this batch is waiting for retry.
			break
		}
		if _, err := e.db.Exec(context.WithoutCancel(ctx), `
			UPDATE platform.outbox_events
			SET status = 'PUBLISHED', attempts = attempts + 1, published_at = now()
			WHERE id = $1`, evt.ID); err != nil {
			return res, err
		}
		res.Published++
	}
	return res, nil
}

// StartOutboxRelay runs a background outbox publisher loop until ctx is canceled.
func (e *Engine) StartOutboxRelay(ctx context.Context, sink EventSink, interval time.Duration, batchSize, maxAttempts int) {
	if sink == nil {
		return
	}
	if interval <= 0 {
		interval = 2 * time.Second
	}
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				_, _ = e.PublishPendingOutbox(ctx, sink, batchSize, maxAttempts)
			}
		}
	}()
}
