package payments

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"strings"

	"github.com/jackc/pgx/v5"
)

type WebhookPayload struct {
	EventID           string `json:"eventId"`
	ProviderReference string `json:"providerReference"`
	EventType         string `json:"eventType"` // PAYMENT_SUCCEEDED, PAYMENT_FAILED
	Amount            int64  `json:"amount"`
	Currency          string `json:"currency"`
	FailureCode       string `json:"failureCode,omitempty"`
	FailureReason     string `json:"failureReason,omitempty"`
}

type CallbackResult struct {
	CallbackID string `json:"callbackId"`
	Status     string `json:"status"` // PROCESSED, DUPLICATE, DEAD_LETTERED
	OrderID    string `json:"orderId,omitempty"`
	OrderState string `json:"orderStatus,omitempty"`
}

// ProcessWebhookCallback verifies timestamp freshness and HMAC-SHA256 signature,
// enforces replay protection via UNIQUE(provider_code, event_id), applies
// idempotent financial state updates, and routes unprocessable payloads to DLQ.
func (s *Service) ProcessWebhookCallback(ctx context.Context, providerCode, timestampHeader, signatureHeader string, rawBody []byte) (CallbackResult, error) {
	provider, err := s.registry.Base(providerCode)
	if err != nil {
		return CallbackResult{}, err
	}
	eventTS, err := ValidateWebhookTimestamp(timestampHeader, s.now(), s.webhookTolerance)
	if err != nil {
		return CallbackResult{}, err
	}
	if err := VerifyWebhookSignature(provider.WebhookSecret(), timestampHeader, signatureHeader, rawBody); err != nil {
		return CallbackResult{}, err
	}

	var body WebhookPayload
	if err := json.Unmarshal(rawBody, &body); err != nil || strings.TrimSpace(body.EventID) == "" || strings.TrimSpace(body.ProviderReference) == "" {
		return CallbackResult{}, ErrInvalidInput
	}
	sum := sha256.Sum256(rawBody)

	tx, err := s.db.Begin(ctx)
	if err != nil {
		return CallbackResult{}, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck

	// Replay protection: insert callback record; conflict on (provider_code, event_id) => duplicate.
	var cbID string
	err = tx.QueryRow(ctx, `
		INSERT INTO payments.provider_callbacks
		    (provider_code, event_id, provider_reference, event_type, signature_verified, event_timestamp, payload_hash, payload, processing_status, attempts)
		VALUES ($1, $2, $3, $4, true, $5, $6, $7::jsonb, 'RECEIVED', 1)
		ON CONFLICT (provider_code, event_id) DO NOTHING
		RETURNING id::text`,
		providerCode, body.EventID, body.ProviderReference, body.EventType, eventTS, sum[:], string(rawBody)).Scan(&cbID)
	if errors.Is(err, pgx.ErrNoRows) {
		return CallbackResult{Status: "DUPLICATE"}, nil
	}
	if err != nil {
		return CallbackResult{}, mapPGError(err)
	}

	// Lock the matching payment order.
	var orderID, orderRef, orderType, direction, status, walletID, walletLA, currency, tenantID, origJournalID string
	var orderAmount int64
	err = tx.QueryRow(ctx, `
		SELECT po.id::text, po.reference, po.order_type, po.direction, po.status,
		       po.wallet_id::text, w.ledger_account_id::text, trim(po.currency),
		       coalesce(po.tenant_id::text,''), coalesce(po.journal_id::text,''), po.amount
		FROM payments.payment_orders po
		JOIN accounts.wallets w ON w.id = po.wallet_id
		WHERE po.provider_code = $1 AND po.provider_reference = $2
		FOR UPDATE OF po`, providerCode, body.ProviderReference).
		Scan(&orderID, &orderRef, &orderType, &direction, &status, &walletID, &walletLA, &currency, &tenantID, &origJournalID, &orderAmount)
	if errors.Is(err, pgx.ErrNoRows) {
		// Unmatched callback -> dead-letter queue for operations investigation.
		_, _ = tx.Exec(ctx, `UPDATE payments.provider_callbacks SET processing_status = 'DEAD_LETTERED', last_error = 'unknown provider_reference', processed_at = now() WHERE id = $1::uuid`, cbID)
		_ = writeDeadLetter(ctx, tx, "WEBHOOK_CALLBACK", cbID, providerCode, body, "unknown provider_reference: "+body.ProviderReference, 1)
		if err := tx.Commit(ctx); err != nil {
			return CallbackResult{}, err
		}
		return CallbackResult{CallbackID: cbID, Status: "DEAD_LETTERED"}, nil
	}
	if err != nil {
		return CallbackResult{}, mapPGError(err)
	}

	// Idempotent terminal-state guard: never double-post if already finalized.
	if status == "COMPLETED" || status == "SETTLED" || status == "COMPENSATED" || status == "REFUNDED" {
		_, _ = tx.Exec(ctx, `UPDATE payments.provider_callbacks SET processing_status = 'PROCESSED', processed_at = now() WHERE id = $1::uuid`, cbID)
		if err := tx.Commit(ctx); err != nil {
			return CallbackResult{}, err
		}
		return CallbackResult{CallbackID: cbID, Status: "PROCESSED", OrderID: orderID, OrderState: status}, nil
	}

	newStatus := status
	switch strings.ToUpper(body.EventType) {
	case "PAYMENT_SUCCEEDED":
		if direction == "INBOUND" {
			if body.Amount != orderAmount || strings.ToUpper(body.Currency) != currency {
				_, _ = tx.Exec(ctx, `UPDATE payments.provider_callbacks SET processing_status = 'DEAD_LETTERED', last_error = 'amount or currency mismatch', processed_at = now() WHERE id = $1::uuid`, cbID)
				_ = writeDeadLetter(ctx, tx, "WEBHOOK_CALLBACK", cbID, providerCode, body, "amount or currency mismatch", 1)
				if err := tx.Commit(ctx); err != nil {
					return CallbackResult{}, err
				}
				return CallbackResult{CallbackID: cbID, Status: "DEAD_LETTERED", OrderID: orderID, OrderState: status}, nil
			}
			fundingLA, err := systemAccountIDTx(ctx, tx, "1010", currency)
			if err != nil {
				return CallbackResult{}, err
			}
			jrnID, err := postTwoLegJournalTx(ctx, tx, "", tenantID, "FUNDING", currency, orderRef, "cb:"+cbID,
				"Inbound "+orderType+" payment "+orderRef, fundingLA, walletLA, orderAmount, "")
			if err != nil {
				return CallbackResult{}, err
			}
			_, err = tx.Exec(ctx, `
				UPDATE payments.payment_orders
				SET status = 'COMPLETED', journal_id = $2::uuid, version = version + 1, updated_at = now()
				WHERE id = $1::uuid`, orderID, jrnID)
			if err != nil {
				return CallbackResult{}, mapPGError(err)
			}
			if orderType == "VIRTUAL_ACCOUNT" {
				_, _ = tx.Exec(ctx, `UPDATE payments.virtual_accounts SET status = 'PAID', updated_at = now() WHERE order_id = $1::uuid`, orderID)
			}
			newStatus = "COMPLETED"
		} else {
			_, err = tx.Exec(ctx, `UPDATE payments.payment_orders SET status = 'COMPLETED', version = version + 1, updated_at = now() WHERE id = $1::uuid`, orderID)
			if err != nil {
				return CallbackResult{}, mapPGError(err)
			}
			newStatus = "COMPLETED"
		}
		_ = writeOutbox(ctx, tx, "payment_order", orderID, "payment.completed", map[string]any{
			"orderId": orderID, "reference": orderRef, "providerReference": body.ProviderReference, "amount": orderAmount, "currency": currency,
		})
		_ = writeAudit(ctx, tx, "", tenantID, "payment.completed", "payment_order", orderID, map[string]any{"callbackId": cbID})

	case "PAYMENT_FAILED":
		if direction == "OUTBOUND" && origJournalID != "" {
			clearingLA, err := systemAccountIDTx(ctx, tx, "1900", currency)
			if err != nil {
				return CallbackResult{}, err
			}
			if _, err := compensateOrderTx(ctx, tx, "", tenantID, orderID, orderRef, origJournalID, walletLA, clearingLA, currency, orderAmount, body.FailureCode, body.FailureReason); err != nil {
				return CallbackResult{}, err
			}
			newStatus = "COMPENSATED"
		} else {
			_, err = tx.Exec(ctx, `
				UPDATE payments.payment_orders
				SET status = 'FAILED', failure_code = nullif($2,''), failure_reason = nullif($3,''), version = version + 1, updated_at = now()
				WHERE id = $1::uuid`, orderID, body.FailureCode, body.FailureReason)
			if err != nil {
				return CallbackResult{}, mapPGError(err)
			}
			newStatus = "FAILED"
		}
	}

	_, _ = tx.Exec(ctx, `UPDATE payments.provider_callbacks SET processing_status = 'PROCESSED', processed_at = now() WHERE id = $1::uuid`, cbID)
	if err := tx.Commit(ctx); err != nil {
		return CallbackResult{}, mapPGError(err)
	}
	return CallbackResult{CallbackID: cbID, Status: "PROCESSED", OrderID: orderID, OrderState: newStatus}, nil
}
