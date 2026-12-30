package merchant

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// ImportAndReconcileStatement imports a partner settlement statement and
// reconciles every line against internal merchant_transactions, posted ledger
// journals, and executed settlement batches, detecting:
// - DUPLICATE provider references
// - MISSING_INTERNAL transactions (present in provider statement, absent internally)
// - AMOUNT_MISMATCH (provider amount != internal gross amount)
// - DELAYED transactions (provider settlement exceeds delay threshold after collection)
// - MISSING_PROVIDER transactions (internal transactions in period absent from statement)
// - SETTLEMENT_MISMATCH (internal SETTLED tx missing executed settlement batch item)
func (s *Service) ImportAndReconcileStatement(ctx context.Context, p Principal, req ImportStatementRequest) (StatementReconciliationReport, error) {
	if strings.TrimSpace(req.ProviderCode) == "" || strings.TrimSpace(req.StatementReference) == "" ||
		len(strings.TrimSpace(req.Currency)) != 3 || !req.PeriodEnd.After(req.PeriodStart) {
		return StatementReconciliationReport{}, ErrInvalidInput
	}
	if err := s.requirePermission(ctx, p, "reconciliation.manage", "", "", p.TenantID); err != nil {
		return StatementReconciliationReport{}, err
	}
	currency := strings.ToUpper(strings.TrimSpace(req.Currency))
	delayThreshold := time.Duration(req.DelayThresholdSec) * time.Second
	if delayThreshold <= 0 {
		delayThreshold = 24 * time.Hour
	}

	tx, err := s.db.Begin(ctx)
	if err != nil {
		return StatementReconciliationReport{}, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck

	var totalAmt int64
	for _, l := range req.Lines {
		if l.Amount <= 0 || strings.TrimSpace(l.ProviderReference) == "" {
			return StatementReconciliationReport{}, ErrInvalidInput
		}
		totalAmt += l.Amount
	}

	var stmtID string
	err = tx.QueryRow(ctx, `
		INSERT INTO reconciliation.provider_statements
		    (provider_code, statement_reference, currency, period_start, period_end, record_count, total_amount, imported_by)
		VALUES ($1, $2, $3, $4, $5, $6, $7, nullif($8,'')::uuid)
		RETURNING id::text`,
		req.ProviderCode, req.StatementReference, currency, req.PeriodStart.UTC(), req.PeriodEnd.UTC(),
		len(req.Lines), totalAmt, p.UserID).Scan(&stmtID)
	if err != nil {
		return StatementReconciliationReport{}, mapPGError(err)
	}

	for i, l := range req.Lines {
		lineCurr := strings.ToUpper(strings.TrimSpace(l.Currency))
		if lineCurr != "" && lineCurr != currency {
			return StatementReconciliationReport{}, fmt.Errorf("%w: line %d currency %s != statement currency %s", ErrInvalidInput, i+1, lineCurr, currency)
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO reconciliation.provider_statement_lines
			    (statement_id, line_number, provider_reference, amount, currency, provider_status, settled_at)
			VALUES ($1::uuid, $2, $3, $4, $5, $6, $7)`,
			stmtID, i+1, strings.TrimSpace(l.ProviderReference), l.Amount, currency,
			strings.ToUpper(strings.TrimSpace(l.ProviderStatus)), l.SettledAt.UTC()); err != nil {
			return StatementReconciliationReport{}, mapPGError(err)
		}
	}

	// Load all internal merchant transactions for this provider & currency in [periodStart, periodEnd].
	type internalTx struct {
		id             string
		providerRef    string
		grossAmount    int64
		status         string
		collectedAt    time.Time
		hasExecutedStl bool
		ledgerGrossSum int64
	}
	intRows, err := tx.Query(ctx, `
		SELECT mt.id::text, mt.provider_reference, mt.gross_amount, mt.status, mt.collected_at,
		       EXISTS(
		           SELECT 1 FROM settlement.merchant_settlement_items msi
		           JOIN settlement.merchant_settlement_batches msb ON msb.id = msi.batch_id
		           WHERE msi.merchant_transaction_id = mt.id AND msb.status = 'EXECUTED'
		       ) AS has_executed_stl,
		       COALESCE((
		           SELECT SUM(je.amount) FROM ledger.journal_entries je
		           WHERE je.journal_id = mt.journal_id AND je.side = 'DEBIT'
		             AND NOT EXISTS (SELECT 1 FROM ledger.journal_reversals jr WHERE jr.original_journal_id = mt.journal_id)
		       ), 0) AS ledger_gross
		FROM merchants.merchant_transactions mt
		WHERE mt.provider_code = $1 AND mt.currency = $2
		  AND mt.collected_at >= $3 AND mt.collected_at <= $4`,
		req.ProviderCode, currency, req.PeriodStart.UTC(), req.PeriodEnd.UTC())
	if err != nil {
		return StatementReconciliationReport{}, err
	}
	internalByRef := make(map[string]internalTx)
	for intRows.Next() {
		var it internalTx
		if err := intRows.Scan(&it.id, &it.providerRef, &it.grossAmount, &it.status, &it.collectedAt, &it.hasExecutedStl, &it.ledgerGrossSum); err != nil {
			intRows.Close()
			return StatementReconciliationReport{}, err
		}
		internalByRef[it.providerRef] = it
	}
	intRows.Close()
	if err := intRows.Err(); err != nil {
		return StatementReconciliationReport{}, err
	}

	report := StatementReconciliationReport{
		StatementID:  stmtID,
		ProviderCode: req.ProviderCode,
		Currency:     currency,
		TotalLines:   len(req.Lines),
		Exceptions:   make([]ReconciliationException, 0),
	}

	type pendingExc struct {
		providerRef string
		mtxID       string
		excType     string
		expectedAmt int64
		actualAmt   int64
		details     string
	}
	var pendingExcs []pendingExc
	seenRefs := make(map[string]bool, len(req.Lines))

	for _, l := range req.Lines {
		ref := strings.TrimSpace(l.ProviderReference)
		if seenRefs[ref] {
			report.DuplicateCount++
			pendingExcs = append(pendingExcs, pendingExc{
				providerRef: ref,
				excType:     "DUPLICATE",
				actualAmt:   l.Amount,
				details:     "Duplicate provider reference within imported statement",
			})
			continue
		}
		seenRefs[ref] = true

		it, exists := internalByRef[ref]
		if !exists {
			report.MissingInternalCount++
			pendingExcs = append(pendingExcs, pendingExc{
				providerRef: ref,
				excType:     "MISSING_INTERNAL",
				actualAmt:   l.Amount,
				details:     "Present in provider statement but missing in internal merchant_transactions",
			})
			continue
		}

		if l.Amount != it.grossAmount || it.grossAmount != it.ledgerGrossSum {
			report.AmountMismatchCount++
			pendingExcs = append(pendingExcs, pendingExc{
				providerRef: ref,
				mtxID:       it.id,
				excType:     "AMOUNT_MISMATCH",
				expectedAmt: it.grossAmount,
				actualAmt:   l.Amount,
				details:     fmt.Sprintf("Provider amount %d != internal %d (ledger %d)", l.Amount, it.grossAmount, it.ledgerGrossSum),
			})
			continue
		}

		provStat := strings.ToUpper(strings.TrimSpace(l.ProviderStatus))
		if provStat == "FAILED" || provStat == "REVERSED" || provStat == "CHARGEBACK" {
			report.SettlementMismatchCount++
			pendingExcs = append(pendingExcs, pendingExc{
				providerRef: ref,
				mtxID:       it.id,
				excType:     "SETTLEMENT_MISMATCH",
				expectedAmt: it.grossAmount,
				actualAmt:   l.Amount,
				details:     fmt.Sprintf("Provider reported terminal failure/dispute status %s for collected transaction", provStat),
			})
			continue
		}

		if it.status == "SETTLED" && !it.hasExecutedStl {
			report.SettlementMismatchCount++
			pendingExcs = append(pendingExcs, pendingExc{
				providerRef: ref,
				mtxID:       it.id,
				excType:     "SETTLEMENT_MISMATCH",
				expectedAmt: it.grossAmount,
				actualAmt:   l.Amount,
				details:     "Transaction marked SETTLED without an EXECUTED settlement batch",
			})
			continue
		}

		if l.SettledAt.UTC().Sub(it.collectedAt.UTC()) > delayThreshold {
			report.DelayedCount++
			pendingExcs = append(pendingExcs, pendingExc{
				providerRef: ref,
				mtxID:       it.id,
				excType:     "DELAYED",
				expectedAmt: it.grossAmount,
				actualAmt:   l.Amount,
				details:     fmt.Sprintf("Settlement delayed by %s (threshold %s)", l.SettledAt.UTC().Sub(it.collectedAt.UTC()).Round(time.Second), delayThreshold),
			})
			continue
		}

		report.MatchedCount++
	}

	// Detect internal transactions in the statement period that are missing from provider statement.
	for ref, it := range internalByRef {
		if !seenRefs[ref] {
			report.MissingProviderCount++
			pendingExcs = append(pendingExcs, pendingExc{
				providerRef: ref,
				mtxID:       it.id,
				excType:     "MISSING_PROVIDER",
				expectedAmt: it.grossAmount,
				actualAmt:   0,
				details:     "Internal merchant transaction missing from provider settlement statement",
			})
		}
	}

	report.Status = "COMPLETED"
	if len(pendingExcs) > 0 {
		report.Status = "COMPLETED_WITH_EXCEPTIONS"
	}

	err = tx.QueryRow(ctx, `
		INSERT INTO reconciliation.statement_reports
		    (statement_id, provider_code, currency, total_lines, matched_count, duplicate_count,
		     missing_internal_count, missing_provider_count, delayed_count, amount_mismatch_count,
		     settlement_mismatch_count, status, generated_by)
		VALUES ($1::uuid, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, nullif($13,'')::uuid)
		RETURNING id::text, created_at`,
		stmtID, req.ProviderCode, currency, report.TotalLines, report.MatchedCount, report.DuplicateCount,
		report.MissingInternalCount, report.MissingProviderCount, report.DelayedCount, report.AmountMismatchCount,
		report.SettlementMismatchCount, report.Status, p.UserID).Scan(&report.ID, &report.CreatedAt)
	if err != nil {
		return StatementReconciliationReport{}, mapPGError(err)
	}

	for _, pe := range pendingExcs {
		var exc ReconciliationException
		err = tx.QueryRow(ctx, `
			INSERT INTO reconciliation.exceptions
			    (report_id, provider_reference, merchant_transaction_id, exception_type, expected_amount, actual_amount, currency, status, details)
			VALUES ($1::uuid, $2, nullif($3,'')::uuid, $4, $5, $6, $7, 'OPEN', $8)
			RETURNING id::text, report_id::text, provider_reference, coalesce(merchant_transaction_id::text,''),
			          exception_type, expected_amount, actual_amount, trim(currency), status, details, created_at`,
			report.ID, pe.providerRef, pe.mtxID, pe.excType, pe.expectedAmt, pe.actualAmt, currency, pe.details).
			Scan(&exc.ID, &exc.ReportID, &exc.ProviderReference, &exc.MerchantTransactionID,
				&exc.ExceptionType, &exc.ExpectedAmount, &exc.ActualAmount, &exc.Currency, &exc.Status, &exc.Details, &exc.CreatedAt)
		if err != nil {
			return StatementReconciliationReport{}, mapPGError(err)
		}
		report.Exceptions = append(report.Exceptions, exc)
	}

	_ = writeOutbox(ctx, tx, "reconciliation_report", report.ID, "reconciliation.statement.completed", report)
	_ = writeAudit(ctx, tx, p.UserID, p.TenantID, "reconciliation.statement.completed", "reconciliation_report", report.ID, map[string]any{
		"statementReference": req.StatementReference, "matched": report.MatchedCount, "exceptions": len(report.Exceptions),
	})
	if err := tx.Commit(ctx); err != nil {
		return StatementReconciliationReport{}, mapPGError(err)
	}
	return report, nil
}

// ResolveReconciliationException marks an open reconciliation exception as RESOLVED or WAIVED.
func (s *Service) ResolveReconciliationException(ctx context.Context, p Principal, exceptionID, status, notes string) (ReconciliationException, error) {
	status = strings.ToUpper(strings.TrimSpace(status))
	notes = strings.TrimSpace(notes)
	if !isValidUUID(exceptionID) || (status != "RESOLVED" && status != "WAIVED") || notes == "" {
		return ReconciliationException{}, ErrInvalidInput
	}
	if err := s.requirePermission(ctx, p, "reconciliation.manage", exceptionID, "", p.TenantID); err != nil {
		return ReconciliationException{}, err
	}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return ReconciliationException{}, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck

	var exc ReconciliationException
	err = tx.QueryRow(ctx, `
		UPDATE reconciliation.exceptions
		SET status = $2, resolution_notes = $3, resolved_by = nullif($4,'')::uuid, resolved_at = now()
		WHERE id = $1::uuid AND status IN ('OPEN', 'INVESTIGATING')
		RETURNING id::text, report_id::text, provider_reference, coalesce(merchant_transaction_id::text,''),
		          exception_type, expected_amount, actual_amount, trim(currency), status, details,
		          coalesce(resolution_notes,''), coalesce(resolved_by::text,''), created_at, resolved_at`,
		exceptionID, status, notes, p.UserID).
		Scan(&exc.ID, &exc.ReportID, &exc.ProviderReference, &exc.MerchantTransactionID,
			&exc.ExceptionType, &exc.ExpectedAmount, &exc.ActualAmount, &exc.Currency, &exc.Status, &exc.Details,
			&exc.ResolutionNotes, &exc.ResolvedBy, &exc.CreatedAt, &exc.ResolvedAt)
	if err != nil {
		return ReconciliationException{}, mapPGError(err)
	}
	_ = writeAudit(ctx, tx, p.UserID, p.TenantID, "reconciliation.exception.resolved", "reconciliation_exception", exc.ID, map[string]any{"status": status, "notes": notes})
	if err := tx.Commit(ctx); err != nil {
		return ReconciliationException{}, mapPGError(err)
	}
	return exc, nil
}
