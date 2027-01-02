package payments

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
)

// RefundPaymentOrder refunds a COMPLETED or SETTLED inbound payment order by
// invoking the provider refund API, posting an offsetting double-entry refund
// journal (DEBIT customer wallet / CREDIT SYS-1010-{CCY}), creating a linked
// REFUND order, and marking the original order REFUNDED.
func (s *Service) RefundPaymentOrder(ctx context.Context, p Principal, originalOrderID, reason, idempotencyKey string) (PaymentOrder, error) {
	reason = strings.TrimSpace(reason)
	if !isValidUUID(originalOrderID) || reason == "" || strings.TrimSpace(idempotencyKey) == "" {
		return PaymentOrder{}, ErrInvalidInput
	}
	if err := s.requirePermission(ctx, p, "payment.refund", originalOrderID, "", p.TenantID); err != nil {
		return PaymentOrder{}, err
	}

	reqHash, err := hashPayload(map[string]any{"originalOrderId": originalOrderID, "reason": reason})
	if err != nil {
		return PaymentOrder{}, err
	}

	tx, err := s.db.Begin(ctx)
	if err != nil {
		return PaymentOrder{}, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck

	scope := "payments.refund:" + p.UserID
	if err := lockIdempotencyScope(ctx, tx, scope, idempotencyKey); err != nil {
		return PaymentOrder{}, err
	}
	if cached, found, err := checkIdempotency(ctx, tx, scope, idempotencyKey, reqHash); err != nil {
		return PaymentOrder{}, err
	} else if found {
		var prev PaymentOrder
		if err := json.Unmarshal(cached, &prev); err != nil {
			return PaymentOrder{}, err
		}
		return prev, nil
	}

	var origRef, provCode, provRef, direction, status, accountID, walletID, walletLA, currency, tenantID string
	var amount int64
	err = tx.QueryRow(ctx, `
		SELECT po.reference, po.provider_code, coalesce(po.provider_reference,''), po.direction, po.status,
		       po.account_id::text, po.wallet_id::text, w.ledger_account_id::text, trim(po.currency),
		       coalesce(po.tenant_id::text,''), po.amount
		FROM payments.payment_orders po
		JOIN accounts.wallets w ON w.id = po.wallet_id
		WHERE po.id = $1::uuid
		FOR UPDATE OF po`, originalOrderID).
		Scan(&origRef, &provCode, &provRef, &direction, &status, &accountID, &walletID, &walletLA, &currency, &tenantID, &amount)
	if err != nil {
		return PaymentOrder{}, mapPGError(err)
	}
	if p.TenantID != "" && tenantID != "" && p.TenantID != tenantID {
		return PaymentOrder{}, ErrForbidden
	}
	if direction != "INBOUND" || (status != "COMPLETED" && status != "SETTLED") {
		return PaymentOrder{}, ErrConflict
	}

	provider, err := s.registry.Base(provCode)
	if err != nil {
		return PaymentOrder{}, err
	}
	if err := ensureProviderAllowed(provider); err != nil {
		return PaymentOrder{}, err
	}

	// Phase A: Debit customer wallet and commit PROCESSING refund order BEFORE external provider call.
	refundRef := generateReference("RFD")
	fundingLA, err := systemAccountIDTx(ctx, tx, "1010", currency)
	if err != nil {
		return PaymentOrder{}, err
	}
	jrnID, err := postTwoLegJournalTx(ctx, tx, p.UserID, tenantID, "REVERSAL", currency, refundRef, "rfd:"+idempotencyKey,
		"Refund of "+origRef+": "+reason, walletLA, fundingLA, amount, "")
	if err != nil {
		return PaymentOrder{}, err
	}

	var refundOrder PaymentOrder
	err = tx.QueryRow(ctx, `
		INSERT INTO payments.payment_orders
		    (reference, idempotency_key, order_type, direction, provider_code,
		     account_id, wallet_id, amount, currency, status, journal_id, refund_of_order_id, initiated_by, tenant_id)
		VALUES ($1, $2, 'REFUND', 'OUTBOUND', $3, $4::uuid, $5::uuid, $6, $7, 'PROCESSING', $8::uuid, $9::uuid, nullif($10,'')::uuid, nullif($11,'')::uuid)
		RETURNING id::text, reference, idempotency_key, order_type, direction, provider_code, coalesce(provider_reference,''),
		          account_id::text, wallet_id::text, amount, fee_amount, trim(currency), status, coalesce(journal_id::text,''),
		          coalesce(refund_of_order_id::text,''), created_at, updated_at`,
		refundRef, idempotencyKey, provCode,
		accountID, walletID, amount, currency, jrnID, originalOrderID, p.UserID, tenantID).
		Scan(&refundOrder.ID, &refundOrder.Reference, &refundOrder.IdempotencyKey, &refundOrder.OrderType, &refundOrder.Direction,
			&refundOrder.ProviderCode, &refundOrder.ProviderReference, &refundOrder.AccountID, &refundOrder.WalletID,
			&refundOrder.Amount, &refundOrder.FeeAmount, &refundOrder.Currency, &refundOrder.Status, &refundOrder.JournalID,
			&refundOrder.RefundOfOrderID, &refundOrder.CreatedAt, &refundOrder.UpdatedAt)
	if err != nil {
		return PaymentOrder{}, mapPGError(err)
	}
	if _, err := tx.Exec(ctx, `UPDATE payments.payment_orders SET status = 'REFUNDED', version = version + 1, updated_at = now() WHERE id = $1::uuid`, originalOrderID); err != nil {
		return PaymentOrder{}, mapPGError(err)
	}
	if err := tx.Commit(ctx); err != nil {
		return PaymentOrder{}, mapPGError(err)
	}

	// Phase B: Invoke external provider refund outside any open DB transaction.
	refRes, refErr := provider.Refund(ctx, RefundRequest{
		OriginalProviderReference: provRef,
		RefundReference:           refundRef,
		Amount:                    amount,
		Currency:                  currency,
		Reason:                    reason,
	})

	// Phase C: Finalize refund order outcome.
	tx2, err := s.db.Begin(ctx)
	if err != nil {
		return refundOrder, err
	}
	defer tx2.Rollback(ctx) //nolint:errcheck

	switch {
	case errors.Is(refErr, ErrProviderRejected):
		compJrnID, cErr := compensateOrderTx(ctx, tx2, p.UserID, tenantID, refundOrder.ID, refundRef, jrnID, walletLA, fundingLA, currency, amount, "REFUND_REJECTED", refErr.Error())
		if cErr != nil {
			return refundOrder, cErr
		}
		_, _ = tx2.Exec(ctx, `UPDATE payments.payment_orders SET status = $2, version = version + 1, updated_at = now() WHERE id = $1::uuid`, originalOrderID, status)
		refundOrder.Status = "COMPENSATED"
		refundOrder.CompensationJournalID = compJrnID
	case refErr != nil:
		_, _ = tx2.Exec(ctx, `UPDATE payments.payment_orders SET status = 'UNKNOWN', failure_code = 'REFUND_AMBIGUOUS', failure_reason = $2, version = version + 1, updated_at = now() WHERE id = $1::uuid`, refundOrder.ID, refErr.Error())
		_ = writeDeadLetter(ctx, tx2, "REFUND_DISPATCH", refundOrder.ID, provCode, refundOrder, refErr.Error(), 1)
		refundOrder.Status = "UNKNOWN"
	default:
		if _, err := tx2.Exec(ctx, `UPDATE payments.payment_orders SET status = 'COMPLETED', provider_reference = nullif($2,''), version = version + 1, updated_at = now() WHERE id = $1::uuid`, refundOrder.ID, refRes.ProviderRefundReference); err != nil {
			return refundOrder, mapPGError(err)
		}
		refundOrder.Status = "COMPLETED"
		refundOrder.ProviderReference = refRes.ProviderRefundReference
		_ = writeOutbox(ctx, tx2, "payment_order", refundOrder.ID, "payment.refunded", refundOrder)
		_ = writeAudit(ctx, tx2, p.UserID, tenantID, "payment.refunded", "payment_order", originalOrderID, map[string]any{
			"refundOrderId": refundOrder.ID, "reason": reason,
		})
	}
	if err := saveIdempotency(ctx, tx2, scope, idempotencyKey, reqHash, 201, refundOrder, refundOrder.ID); err != nil {
		return refundOrder, mapPGError(err)
	}
	if err := tx2.Commit(ctx); err != nil {
		return refundOrder, mapPGError(err)
	}
	return refundOrder, nil
}

// RunSettlementBatch settles all COMPLETED payment orders for a provider and currency.
func (s *Service) RunSettlementBatch(ctx context.Context, p Principal, providerCode, currency string) (SettlementBatch, error) {
	if err := s.requirePermission(ctx, p, "settlement.manage", "", "", p.TenantID); err != nil {
		return SettlementBatch{}, err
	}
	if providerCode == "" {
		providerCode = SandboxProviderCode
	}
	currency = strings.ToUpper(strings.TrimSpace(currency))
	if len(currency) != 3 {
		return SettlementBatch{}, ErrInvalidInput
	}

	tx, err := s.db.Begin(ctx)
	if err != nil {
		return SettlementBatch{}, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck

	rows, err := tx.Query(ctx, `
		SELECT id::text, amount
		FROM payments.payment_orders
		WHERE provider_code = $1 AND currency = $2 AND status = 'COMPLETED' AND order_type <> 'REFUND'
		ORDER BY created_at ASC
		FOR UPDATE SKIP LOCKED`, providerCode, currency)
	if err != nil {
		return SettlementBatch{}, err
	}
	type item struct {
		id     string
		amount int64
	}
	var items []item
	var totalAmount int64
	for rows.Next() {
		var it item
		if err := rows.Scan(&it.id, &it.amount); err != nil {
			rows.Close()
			return SettlementBatch{}, err
		}
		items = append(items, it)
		totalAmount += it.amount
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return SettlementBatch{}, err
	}

	var batch SettlementBatch
	err = tx.QueryRow(ctx, `
		INSERT INTO settlement.settlement_batches (reference, provider_code, currency, total_count, total_amount, status, created_by)
		VALUES ($1, $2, $3, $4, $5, 'COMPLETED', nullif($6,'')::uuid)
		RETURNING id::text, reference, provider_code, trim(currency), total_count, total_amount, status, settled_at`,
		generateReference("STL"), providerCode, currency, len(items), totalAmount, p.UserID).
		Scan(&batch.ID, &batch.Reference, &batch.ProviderCode, &batch.Currency, &batch.TotalCount, &batch.TotalAmount, &batch.Status, &batch.SettledAt)
	if err != nil {
		return SettlementBatch{}, mapPGError(err)
	}

	for _, it := range items {
		if _, err := tx.Exec(ctx, `
			INSERT INTO settlement.settlement_items (batch_id, payment_order_id, amount, currency)
			VALUES ($1::uuid, $2::uuid, $3, $4)`, batch.ID, it.id, it.amount, currency); err != nil {
			return SettlementBatch{}, mapPGError(err)
		}
		if _, err := tx.Exec(ctx, `
			UPDATE payments.payment_orders
			SET status = 'SETTLED', settled_at = now(), version = version + 1, updated_at = now()
			WHERE id = $1::uuid`, it.id); err != nil {
			return SettlementBatch{}, mapPGError(err)
		}
	}

	_ = writeOutbox(ctx, tx, "settlement_batch", batch.ID, "settlement.batch.completed", batch)
	_ = writeAudit(ctx, tx, p.UserID, p.TenantID, "settlement.batch.completed", "settlement_batch", batch.ID, map[string]any{
		"providerCode": providerCode, "currency": currency, "count": batch.TotalCount, "totalAmount": batch.TotalAmount,
	})
	if err := tx.Commit(ctx); err != nil {
		return SettlementBatch{}, mapPGError(err)
	}
	return batch, nil
}

// ReconcileProvider queries the provider for every tracked order (including
// UNKNOWN orders), reconciles status & amounts, auto-resolves confirmed UNKNOWN
// outcomes (completing or compensating), and records a reconciliation run.
func (s *Service) ReconcileProvider(ctx context.Context, p Principal, providerCode string) (ReconciliationRun, error) {
	if err := s.requirePermission(ctx, p, "reconciliation.run", "", "", p.TenantID); err != nil {
		return ReconciliationRun{}, err
	}
	if providerCode == "" {
		providerCode = SandboxProviderCode
	}
	provider, err := s.registry.Base(providerCode)
	if err != nil {
		return ReconciliationRun{}, err
	}

	tx, err := s.db.Begin(ctx)
	if err != nil {
		return ReconciliationRun{}, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck

	rows, err := tx.Query(ctx, `
		SELECT po.id::text, po.reference, po.provider_reference, po.direction, po.status,
		       po.amount, trim(po.currency), coalesce(po.journal_id::text,''),
		       w.ledger_account_id::text, coalesce(po.tenant_id::text,'')
		FROM payments.payment_orders po
		JOIN accounts.wallets w ON w.id = po.wallet_id
		WHERE po.provider_code = $1 AND po.provider_reference IS NOT NULL
		  AND po.status IN ('PENDING', 'UNKNOWN', 'PROCESSING', 'COMPLETED', 'SETTLED')
		ORDER BY po.created_at ASC
		FOR UPDATE OF po`, providerCode)
	if err != nil {
		return ReconciliationRun{}, err
	}
	type orderRow struct {
		id, ref, provRef, direction, status, currency, journalID, walletLA, tenantID string
		amount                                                                       int64
	}
	var orders []orderRow
	for rows.Next() {
		var o orderRow
		if err := rows.Scan(&o.id, &o.ref, &o.provRef, &o.direction, &o.status, &o.amount, &o.currency, &o.journalID, &o.walletLA, &o.tenantID); err != nil {
			rows.Close()
			return ReconciliationRun{}, err
		}
		orders = append(orders, o)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return ReconciliationRun{}, err
	}

	var run ReconciliationRun
	err = tx.QueryRow(ctx, `
		INSERT INTO reconciliation.reconciliation_runs (provider_code, status, triggered_by)
		VALUES ($1, 'RUNNING', nullif($2,'')::uuid)
		RETURNING id::text, provider_code, status, started_at`, providerCode, p.UserID).
		Scan(&run.ID, &run.ProviderCode, &run.Status, &run.StartedAt)
	if err != nil {
		return ReconciliationRun{}, mapPGError(err)
	}

	for _, o := range orders {
		run.CheckedCount++
		provRes, qErr := provider.QueryStatus(ctx, o.provRef)
		item := ReconciliationItem{
			PaymentOrderID:    o.id,
			ProviderReference: o.provRef,
			InternalStatus:    o.status,
			InternalAmount:    o.amount,
		}
		if qErr != nil {
			item.ProviderStatus = "MISSING"
			item.Result = "MISSING_PROVIDER"
			item.Notes = qErr.Error()
			run.MismatchCount++
		} else {
			item.ProviderStatus = provRes.Status
			item.ProviderAmount = provRes.Amount
			switch {
			case provRes.Amount > 0 && provRes.Amount != o.amount:
				item.Result = "AMOUNT_MISMATCH"
				run.MismatchCount++
			case o.status == "PENDING" && o.direction == "INBOUND" && provRes.Status == "COMPLETED":
				fundingLA, fErr := systemAccountIDTx(ctx, tx, "1010", o.currency)
				if fErr != nil {
					return ReconciliationRun{}, fErr
				}
				jID, jErr := postTwoLegJournalTx(ctx, tx, p.UserID, o.tenantID, "FUNDING", o.currency, o.ref, "recon-in:"+o.id, "Reconciled delayed inbound payment "+o.ref, fundingLA, o.walletLA, o.amount, "")
				if jErr != nil {
					return ReconciliationRun{}, jErr
				}
				if _, uErr := tx.Exec(ctx, `UPDATE payments.payment_orders SET status = 'COMPLETED', journal_id = $2::uuid, failure_code = NULL, failure_reason = NULL, version = version + 1, updated_at = now() WHERE id = $1::uuid`, o.id, jID); uErr != nil {
					return ReconciliationRun{}, mapPGError(uErr)
				}
				if _, vErr := tx.Exec(ctx, `UPDATE payments.virtual_accounts SET status = 'PAID', updated_at = now() WHERE order_id = $1::uuid AND status = 'ACTIVE'`, o.id); vErr != nil {
					return ReconciliationRun{}, mapPGError(vErr)
				}
				_ = writeOutbox(ctx, tx, "payment_order", o.id, "payment.inbound.reconciled", map[string]any{"orderId": o.id, "journalId": jID, "amount": o.amount})
				item.Result = "RESOLVED_UNKNOWN"
				item.Notes = "Reconciled delayed inbound PENDING order to COMPLETED and posted funding journal"
				run.ResolvedUnknownCount++
			case o.status == "UNKNOWN" && provRes.Status == "COMPLETED":
				_, _ = tx.Exec(ctx, `UPDATE payments.payment_orders SET status = 'COMPLETED', failure_code = NULL, failure_reason = NULL, version = version + 1, updated_at = now() WHERE id = $1::uuid`, o.id)
				item.Result = "RESOLVED_UNKNOWN"
				item.Notes = "Resolved UNKNOWN order to COMPLETED from provider inquiry"
				run.ResolvedUnknownCount++
			case o.status == "UNKNOWN" && provRes.Status == "FAILED" && o.direction == "OUTBOUND" && o.journalID != "":
				clearingLA, cErr := systemAccountIDTx(ctx, tx, "1900", o.currency)
				if cErr != nil {
					return ReconciliationRun{}, cErr
				}
				if _, cErr := compensateOrderTx(ctx, tx, p.UserID, o.tenantID, o.id, o.ref, o.journalID, o.walletLA, clearingLA, o.currency, o.amount, provRes.FailureCode, "Reconciliation confirmed provider failure"); cErr != nil {
					return ReconciliationRun{}, cErr
				}
				item.Result = "RESOLVED_UNKNOWN"
				item.Notes = "Resolved UNKNOWN order to COMPENSATED from provider failure"
				run.ResolvedUnknownCount++
			case (o.status == "COMPLETED" || o.status == "SETTLED") && provRes.Status == "COMPLETED":
				item.Result = "MATCHED"
				run.MatchedCount++
			case o.status == "PENDING" && provRes.Status == "PENDING":
				item.Result = "MATCHED"
				run.MatchedCount++
			default:
				item.Result = "STATUS_MISMATCH"
				run.MismatchCount++
			}
		}

		err = tx.QueryRow(ctx, `
			INSERT INTO reconciliation.reconciliation_items
			    (run_id, payment_order_id, provider_reference, internal_status, provider_status, internal_amount, provider_amount, result, notes)
			VALUES ($1::uuid, $2::uuid, $3, $4, $5, $6, $7, $8, $9)
			RETURNING id::text`,
			run.ID, o.id, item.ProviderReference, item.InternalStatus, item.ProviderStatus, item.InternalAmount, item.ProviderAmount, item.Result, item.Notes).
			Scan(&item.ID)
		if err != nil {
			return ReconciliationRun{}, mapPGError(err)
		}
		run.Items = append(run.Items, item)
	}

	err = tx.QueryRow(ctx, `
		UPDATE reconciliation.reconciliation_runs
		SET status = 'COMPLETED', checked_count = $2, matched_count = $3, mismatch_count = $4,
		    resolved_unknown_count = $5, completed_at = now()
		WHERE id = $1::uuid
		RETURNING status, completed_at`,
		run.ID, run.CheckedCount, run.MatchedCount, run.MismatchCount, run.ResolvedUnknownCount).
		Scan(&run.Status, &run.CompletedAt)
	if err != nil {
		return ReconciliationRun{}, mapPGError(err)
	}

	_ = writeOutbox(ctx, tx, "reconciliation_run", run.ID, "reconciliation.completed", run)
	_ = writeAudit(ctx, tx, p.UserID, p.TenantID, "reconciliation.completed", "reconciliation_run", run.ID, map[string]any{
		"providerCode": providerCode, "checked": run.CheckedCount, "matched": run.MatchedCount,
		"mismatches": run.MismatchCount, "resolvedUnknown": run.ResolvedUnknownCount,
	})
	if err := tx.Commit(ctx); err != nil {
		return ReconciliationRun{}, mapPGError(err)
	}
	return run, nil
}
