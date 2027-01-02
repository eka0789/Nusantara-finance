package merchant

import (
	"context"
	"fmt"
	"strings"
)

// UpdateSettlementSchedule configures cadence, fees, and minimum payout for a merchant.
func (s *Service) UpdateSettlementSchedule(ctx context.Context, p Principal, merchantID, cadence string, feeFixed int64, feeBPS int32, minPayout int64) (SettlementSchedule, error) {
	cadence = strings.ToUpper(strings.TrimSpace(cadence))
	if !isValidUUID(merchantID) || feeFixed < 0 || feeBPS < 0 || feeBPS > 10000 || minPayout < 0 {
		return SettlementSchedule{}, ErrInvalidInput
	}
	switch cadence {
	case "DAILY", "WEEKLY", "T_PLUS_1", "MANUAL":
	default:
		return SettlementSchedule{}, ErrInvalidInput
	}
	if err := s.requirePermission(ctx, p, "settlement.manage", merchantID, "", p.TenantID); err != nil {
		return SettlementSchedule{}, err
	}
	var merchantTenantID string
	if err := s.db.QueryRow(ctx, `SELECT coalesce(tenant_id::text,'') FROM merchants.merchants WHERE id = $1::uuid`, merchantID).Scan(&merchantTenantID); err != nil {
		return SettlementSchedule{}, mapPGError(err)
	}
	if p.TenantID != "" && merchantTenantID != "" && p.TenantID != merchantTenantID {
		return SettlementSchedule{}, ErrForbidden
	}
	var out SettlementSchedule
	err := s.db.QueryRow(ctx, `
		UPDATE settlement.settlement_schedules
		SET cadence = $2, settlement_fee_fixed = $3, settlement_fee_bps = $4,
		    min_payout_amount = $5, updated_by = nullif($6,'')::uuid, updated_at = now()
		WHERE merchant_id = $1::uuid
		RETURNING merchant_id::text, cadence, settlement_fee_fixed, settlement_fee_bps, min_payout_amount, active, next_run_at`,
		merchantID, cadence, feeFixed, feeBPS, minPayout, p.UserID).
		Scan(&out.MerchantID, &out.Cadence, &out.SettlementFeeFixed, &out.SettlementFeeBPS, &out.MinPayoutAmount, &out.Active, &out.NextRunAt)
	if err != nil {
		return SettlementSchedule{}, mapPGError(err)
	}
	return out, nil
}

// CreateSettlementBatch gathers all unsettled COLLECTED transactions for a
// merchant into a PENDING_APPROVAL batch with an immutable MSTL-... reference.
func (s *Service) CreateSettlementBatch(ctx context.Context, p Principal, merchantID string) (MerchantSettlementBatch, error) {
	if !isValidUUID(merchantID) {
		return MerchantSettlementBatch{}, ErrInvalidInput
	}
	if err := s.requirePermission(ctx, p, "settlement.manage", merchantID, "", p.TenantID); err != nil {
		return MerchantSettlementBatch{}, err
	}

	tx, err := s.db.Begin(ctx)
	if err != nil {
		return MerchantSettlementBatch{}, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck

	var currency, tenantID string
	var feeFixed, minPayout int64
	var feeBPS int32
	err = tx.QueryRow(ctx, `
		SELECT trim(m.currency), m.tenant_id::text, ss.settlement_fee_fixed, ss.settlement_fee_bps, ss.min_payout_amount
		FROM merchants.merchants m
		JOIN settlement.settlement_schedules ss ON ss.merchant_id = m.id
		WHERE m.id = $1::uuid
		FOR UPDATE OF m`, merchantID).Scan(&currency, &tenantID, &feeFixed, &feeBPS, &minPayout)
	if err != nil {
		return MerchantSettlementBatch{}, mapPGError(err)
	}
	if p.TenantID != "" && tenantID != "" && p.TenantID != tenantID {
		return MerchantSettlementBatch{}, ErrForbidden
	}

	rows, err := tx.Query(ctx, `
		SELECT mt.id::text, mt.net_amount
		FROM merchants.merchant_transactions mt
		WHERE mt.merchant_id = $1::uuid
		  AND mt.status = 'COLLECTED'
		  AND NOT EXISTS (SELECT 1 FROM settlement.merchant_settlement_items msi WHERE msi.merchant_transaction_id = mt.id)
		ORDER BY mt.collected_at ASC
		FOR UPDATE OF mt SKIP LOCKED`, merchantID)
	if err != nil {
		return MerchantSettlementBatch{}, err
	}
	type item struct {
		id  string
		net int64
	}
	var items []item
	var grossTotal int64
	for rows.Next() {
		var it item
		if err := rows.Scan(&it.id, &it.net); err != nil {
			rows.Close()
			return MerchantSettlementBatch{}, err
		}
		items = append(items, it)
		grossTotal += it.net
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return MerchantSettlementBatch{}, err
	}
	if len(items) == 0 || grossTotal < minPayout {
		return MerchantSettlementBatch{}, ErrConflict
	}

	settlementFee := feeFixed + int64((uint64(grossTotal)*uint64(feeBPS)+9999)/10000)
	netPayout := grossTotal - settlementFee
	if netPayout <= 0 {
		return MerchantSettlementBatch{}, ErrInvalidInput
	}

	var batch MerchantSettlementBatch
	err = tx.QueryRow(ctx, `
		INSERT INTO settlement.merchant_settlement_batches
		    (reference, merchant_id, currency, item_count, gross_amount, fee_amount, net_amount, status, maker_user_id)
		VALUES ($1, $2::uuid, $3, $4, $5, $6, $7, 'PENDING_APPROVAL', $8::uuid)
		RETURNING id::text, reference, merchant_id::text, trim(currency), item_count, gross_amount, fee_amount, net_amount, status, maker_user_id::text, created_at`,
		generateReference("MSTL"), merchantID, currency, len(items), grossTotal, settlementFee, netPayout, p.UserID).
		Scan(&batch.ID, &batch.Reference, &batch.MerchantID, &batch.Currency, &batch.ItemCount,
			&batch.GrossAmount, &batch.FeeAmount, &batch.NetAmount, &batch.Status, &batch.MakerUserID, &batch.CreatedAt)
	if err != nil {
		return MerchantSettlementBatch{}, mapPGError(err)
	}

	for _, it := range items {
		if _, err := tx.Exec(ctx, `
			INSERT INTO settlement.merchant_settlement_items (batch_id, merchant_transaction_id, net_amount, currency)
			VALUES ($1::uuid, $2::uuid, $3, $4)`, batch.ID, it.id, it.net, currency); err != nil {
			return MerchantSettlementBatch{}, mapPGError(err)
		}
	}

	_ = writeOutbox(ctx, tx, "merchant_settlement_batch", batch.ID, "settlement.merchant.created", batch)
	_ = writeAudit(ctx, tx, p.UserID, tenantID, "settlement.merchant.created", "merchant_settlement_batch", batch.ID, map[string]any{
		"reference": batch.Reference, "itemCount": batch.ItemCount, "grossAmount": batch.GrossAmount,
	})
	if err := tx.Commit(ctx); err != nil {
		return MerchantSettlementBatch{}, mapPGError(err)
	}
	return batch, nil
}

// ApproveSettlementBatch performs maker-checker approval (checker != maker).
func (s *Service) ApproveSettlementBatch(ctx context.Context, p Principal, batchID string) (MerchantSettlementBatch, error) {
	if !isValidUUID(batchID) {
		return MerchantSettlementBatch{}, ErrInvalidInput
	}
	if err := s.requirePermission(ctx, p, "settlement.approve", batchID, "", p.TenantID); err != nil {
		return MerchantSettlementBatch{}, err
	}

	tx, err := s.db.Begin(ctx)
	if err != nil {
		return MerchantSettlementBatch{}, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck

	var makerID, status, tenantID string
	if err := tx.QueryRow(ctx, `
		SELECT b.maker_user_id::text, b.status, coalesce(m.tenant_id::text,'')
		FROM settlement.merchant_settlement_batches b
		JOIN merchants.merchants m ON m.id = b.merchant_id
		WHERE b.id = $1::uuid
		FOR UPDATE OF b`, batchID).
		Scan(&makerID, &status, &tenantID); err != nil {
		return MerchantSettlementBatch{}, mapPGError(err)
	}
	if p.TenantID != "" && tenantID != "" && p.TenantID != tenantID {
		return MerchantSettlementBatch{}, ErrForbidden
	}
	if status != "PENDING_APPROVAL" {
		return MerchantSettlementBatch{}, ErrConflict
	}
	if makerID == p.UserID {
		return MerchantSettlementBatch{}, ErrMakerCheckerConflict
	}

	var batch MerchantSettlementBatch
	err = tx.QueryRow(ctx, `
		UPDATE settlement.merchant_settlement_batches
		SET status = 'APPROVED', checker_user_id = $2::uuid, approved_at = now(), updated_at = now()
		WHERE id = $1::uuid
		RETURNING id::text, reference, merchant_id::text, trim(currency), item_count, gross_amount, fee_amount, net_amount,
		          status, maker_user_id::text, coalesce(checker_user_id::text,''), approved_at, created_at`,
		batchID, p.UserID).
		Scan(&batch.ID, &batch.Reference, &batch.MerchantID, &batch.Currency, &batch.ItemCount,
			&batch.GrossAmount, &batch.FeeAmount, &batch.NetAmount, &batch.Status,
			&batch.MakerUserID, &batch.CheckerUserID, &batch.ApprovedAt, &batch.CreatedAt)
	if err != nil {
		return MerchantSettlementBatch{}, mapPGError(err)
	}
	_ = writeOutbox(ctx, tx, "merchant_settlement_batch", batch.ID, "settlement.merchant.approved", batch)
	_ = writeAudit(ctx, tx, p.UserID, p.TenantID, "settlement.merchant.approved", "merchant_settlement_batch", batch.ID, map[string]any{"reference": batch.Reference})
	if err := tx.Commit(ctx); err != nil {
		return MerchantSettlementBatch{}, mapPGError(err)
	}
	return batch, nil
}

// ExecuteSettlementBatch reconciles the approved batch against posted financial
// ledger entries for every included merchant transaction, then atomically posts
// the settlement journal from the collection wallet (CoA 2300) to the payout
// wallet (CoA 2100) + fee revenue (CoA 4100), marking the batch EXECUTED.
func (s *Service) ExecuteSettlementBatch(ctx context.Context, p Principal, batchID string) (MerchantSettlementBatch, error) {
	if !isValidUUID(batchID) {
		return MerchantSettlementBatch{}, ErrInvalidInput
	}
	if err := s.requirePermission(ctx, p, "settlement.manage", batchID, "", p.TenantID); err != nil {
		return MerchantSettlementBatch{}, err
	}

	tx, err := s.db.Begin(ctx)
	if err != nil {
		return MerchantSettlementBatch{}, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck

	var batch MerchantSettlementBatch
	var tenantID, colWalletLA, stlWalletLA string
	err = tx.QueryRow(ctx, `
		SELECT b.id::text, b.reference, b.merchant_id::text, trim(b.currency), b.item_count,
		       b.gross_amount, b.fee_amount, b.net_amount, b.status,
		       b.maker_user_id::text, coalesce(b.checker_user_id::text,''), b.approved_at, b.created_at,
		       m.tenant_id::text, cw.ledger_account_id::text, sw.ledger_account_id::text
		FROM settlement.merchant_settlement_batches b
		JOIN merchants.merchants m ON m.id = b.merchant_id
		JOIN accounts.wallets cw ON cw.id = m.collection_wallet_id
		JOIN accounts.wallets sw ON sw.id = m.settlement_wallet_id
		WHERE b.id = $1::uuid
		FOR UPDATE OF b`, batchID).
		Scan(&batch.ID, &batch.Reference, &batch.MerchantID, &batch.Currency, &batch.ItemCount,
			&batch.GrossAmount, &batch.FeeAmount, &batch.NetAmount, &batch.Status,
			&batch.MakerUserID, &batch.CheckerUserID, &batch.ApprovedAt, &batch.CreatedAt,
			&tenantID, &colWalletLA, &stlWalletLA)
	if err != nil {
		return MerchantSettlementBatch{}, mapPGError(err)
	}
	if p.TenantID != "" && tenantID != "" && p.TenantID != tenantID {
		return MerchantSettlementBatch{}, ErrForbidden
	}
	if batch.Status != "APPROVED" {
		return MerchantSettlementBatch{}, ErrConflict
	}

	// STRICT INVARIANT: Reconcile settlement batch directly against unreversed posted ledger.journal_entries.
	var ledgerVerifiedSum int64
	var ledgerMatchedItems int
	err = tx.QueryRow(ctx, `
		SELECT COUNT(DISTINCT msi.merchant_transaction_id), COALESCE(SUM(je.amount), 0)
		FROM settlement.merchant_settlement_items msi
		JOIN merchants.merchant_transactions mt ON mt.id = msi.merchant_transaction_id
		  AND NOT EXISTS (SELECT 1 FROM ledger.journal_reversals jr WHERE jr.original_journal_id = mt.journal_id)
		JOIN ledger.journal_entries je ON je.journal_id = mt.journal_id
		WHERE msi.batch_id = $1::uuid
		  AND je.ledger_account_id = $2::uuid
		  AND je.side = 'CREDIT'`, batch.ID, colWalletLA).Scan(&ledgerMatchedItems, &ledgerVerifiedSum)
	if err != nil {
		return MerchantSettlementBatch{}, err
	}
	if ledgerMatchedItems != batch.ItemCount || ledgerVerifiedSum != batch.GrossAmount {
		return MerchantSettlementBatch{}, fmt.Errorf("%w: batch items=%d/%d amount=%d/%d",
			ErrLedgerReconciliationFailed, ledgerMatchedItems, batch.ItemCount, ledgerVerifiedSum, batch.GrossAmount)
	}

	legs := []journalLeg{
		{ledgerAccountID: colWalletLA, side: "DEBIT", amount: batch.GrossAmount, desc: "Merchant settlement " + batch.Reference},
		{ledgerAccountID: stlWalletLA, side: "CREDIT", amount: batch.NetAmount, desc: "Merchant settlement payout " + batch.Reference},
	}
	if batch.FeeAmount > 0 {
		feeLA, err := systemAccountIDTx(ctx, tx, "4100", batch.Currency)
		if err != nil {
			return MerchantSettlementBatch{}, err
		}
		legs = append(legs, journalLeg{ledgerAccountID: feeLA, side: "CREDIT", amount: batch.FeeAmount, desc: "Settlement fee " + batch.Reference})
	}

	jrnID, err := postMultiLegJournalTx(ctx, tx, p.UserID, tenantID, "TRANSFER", batch.Currency, batch.Reference, "mstl:"+batch.Reference,
		"Merchant settlement execution "+batch.Reference, legs)
	if err != nil {
		return MerchantSettlementBatch{}, err
	}

	if _, err := tx.Exec(ctx, `
		UPDATE merchants.merchant_transactions mt
		SET status = 'SETTLED', settled_at = now()
		FROM settlement.merchant_settlement_items msi
		WHERE msi.merchant_transaction_id = mt.id AND msi.batch_id = $1::uuid`, batch.ID); err != nil {
		return MerchantSettlementBatch{}, mapPGError(err)
	}

	err = tx.QueryRow(ctx, `
		UPDATE settlement.merchant_settlement_batches
		SET status = 'EXECUTED', journal_id = $2::uuid, executed_at = now(), updated_at = now()
		WHERE id = $1::uuid
		RETURNING status, coalesce(journal_id::text,''), executed_at`, batch.ID, jrnID).
		Scan(&batch.Status, &batch.JournalID, &batch.ExecutedAt)
	if err != nil {
		return MerchantSettlementBatch{}, mapPGError(err)
	}

	_ = writeOutbox(ctx, tx, "merchant_settlement_batch", batch.ID, "settlement.merchant.executed", batch)
	_ = writeAudit(ctx, tx, p.UserID, tenantID, "settlement.merchant.executed", "merchant_settlement_batch", batch.ID, map[string]any{
		"reference": batch.Reference, "journalId": jrnID, "netAmount": batch.NetAmount,
	})
	if err := tx.Commit(ctx); err != nil {
		return MerchantSettlementBatch{}, mapPGError(err)
	}
	return batch, nil
}

// ListSettlementHistory returns settlement batches for a merchant.
func (s *Service) ListSettlementHistory(ctx context.Context, p Principal, merchantID string) ([]MerchantSettlementBatch, error) {
	if !isValidUUID(merchantID) {
		return nil, ErrInvalidInput
	}
	if err := s.ensureMerchantAccess(ctx, p, merchantID, false); err != nil {
		return nil, err
	}
	rows, err := s.db.Query(ctx, `
		SELECT id::text, reference, merchant_id::text, trim(currency), item_count,
		       gross_amount, fee_amount, net_amount, status, maker_user_id::text,
		       coalesce(checker_user_id::text,''), coalesce(journal_id::text,''),
		       coalesce(rejection_reason,''), approved_at, executed_at, created_at
		FROM settlement.merchant_settlement_batches
		WHERE merchant_id = $1::uuid
		ORDER BY created_at DESC`, merchantID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]MerchantSettlementBatch, 0)
	for rows.Next() {
		var b MerchantSettlementBatch
		if err := rows.Scan(&b.ID, &b.Reference, &b.MerchantID, &b.Currency, &b.ItemCount,
			&b.GrossAmount, &b.FeeAmount, &b.NetAmount, &b.Status, &b.MakerUserID,
			&b.CheckerUserID, &b.JournalID, &b.RejectionReason, &b.ApprovedAt, &b.ExecutedAt, &b.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}
