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

// PublishPendingOutbox claims up to batchSize pending outbox events using
// PostgreSQL `FOR UPDATE SKIP LOCKED` (safe across concurrent relay workers),
// delivers each event to sink, and marks it PUBLISHED or schedules retry backoff.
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
	for rows.Next() {
		var evt OutboxEvent
		if err := rows.Scan(&evt.ID, &evt.EventID, &evt.AggregateType, &evt.AggregateID,
			&evt.EventType, &evt.Payload, &evt.Headers, &evt.Status, &evt.Attempts, &evt.CreatedAt); err != nil {
			rows.Close()
			return OutboxPublishResult{}, err
		}
		events = append(events, evt)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return OutboxPublishResult{}, err
	}

	res := OutboxPublishResult{Claimed: len(events)}
	for _, evt := range events {
		if err := sink.Publish(ctx, evt); err != nil {
			nextAttempts := evt.Attempts + 1
			if nextAttempts >= maxAttempts {
				if _, uErr := tx.Exec(ctx, `
					UPDATE platform.outbox_events
					SET status = 'FAILED', attempts = $2
					WHERE id = $1`, evt.ID, nextAttempts); uErr != nil {
					return OutboxPublishResult{}, uErr
				}
			} else {
				backoff := time.Duration(nextAttempts*nextAttempts) * time.Second
				if _, uErr := tx.Exec(ctx, `
					UPDATE platform.outbox_events
					SET attempts = $2, available_at = now() + $3::interval
					WHERE id = $1`, evt.ID, nextAttempts, backoff.String()); uErr != nil {
					return OutboxPublishResult{}, uErr
				}
			}
			res.Failed++
			continue
		}
		if _, err := tx.Exec(ctx, `
			UPDATE platform.outbox_events
			SET status = 'PUBLISHED', attempts = attempts + 1, published_at = now()
			WHERE id = $1`, evt.ID); err != nil {
			return OutboxPublishResult{}, err
		}
		res.Published++
	}

	if err := tx.Commit(ctx); err != nil {
		return OutboxPublishResult{}, err
	}
	return res, nil
}
