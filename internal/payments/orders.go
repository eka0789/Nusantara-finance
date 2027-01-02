package payments

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// CreateQRPayment creates an inbound QR payment order through the registered QRAdapter.
func (s *Service) CreateQRPayment(ctx context.Context, p Principal, walletID, providerCode, qrType, merchantLabel string, amount int64, idempotencyKey string) (PaymentOrder, error) {
	if !isValidUUID(walletID) || amount <= 0 || strings.TrimSpace(idempotencyKey) == "" || strings.TrimSpace(merchantLabel) == "" {
		return PaymentOrder{}, ErrInvalidInput
	}
	if providerCode == "" {
		providerCode = SandboxProviderCode
	}
	qrType = strings.ToUpper(strings.TrimSpace(qrType))
	if qrType == "" {
		qrType = "DYNAMIC"
	}
	if qrType != "DYNAMIC" && qrType != "STATIC" {
		return PaymentOrder{}, ErrInvalidInput
	}
	adapter, err := s.registry.QR(providerCode)
	if err != nil {
		return PaymentOrder{}, err
	}

	reqHash, _ := hashPayload(map[string]any{"type": "QR", "walletId": walletID, "provider": providerCode, "qrType": qrType, "label": merchantLabel, "amount": amount})
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return PaymentOrder{}, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck

	scope := "payments.qr:" + p.UserID
	if err := lockIdempotencyScope(ctx, tx, scope, idempotencyKey); err != nil {
		return PaymentOrder{}, err
	}
	if cached, found, err := checkIdempotency(ctx, tx, scope, idempotencyKey, reqHash); err != nil {
		return PaymentOrder{}, err
	} else if found {
		var prev PaymentOrder
		_ = json.Unmarshal(cached, &prev)
		return prev, nil
	}

	w, err := loadAndLockWallet(ctx, tx, walletID)
	if err != nil {
		return PaymentOrder{}, err
	}
	if err := s.canAccessOwner(ctx, p, "payment.create", w.walletID, w.ownerUserID, w.tenantID); err != nil {
		return PaymentOrder{}, err
	}

	orderRef := generateReference("PAY")
	expiresAt := s.now().Add(30 * time.Minute)
	qrRes, _, err := adapter.CreateQR(ctx, QRCreateRequest{
		OrderReference: orderRef,
		QRType:         qrType,
		MerchantLabel:  merchantLabel,
		Amount:         amount,
		Currency:       w.currency,
		ExpiresAt:      expiresAt,
	})
	if err != nil {
		return PaymentOrder{}, err
	}

	var out PaymentOrder
	err = tx.QueryRow(ctx, `
		INSERT INTO payments.payment_orders
		    (reference, idempotency_key, order_type, direction, provider_code, provider_reference,
		     account_id, wallet_id, amount, currency, status, initiated_by, tenant_id, expires_at)
		VALUES ($1, $2, 'QR_PAYMENT', 'INBOUND', $3, $4, $5::uuid, $6::uuid, $7, $8, 'PENDING', nullif($9,'')::uuid, nullif($10,'')::uuid, $11)
		RETURNING id::text, reference, idempotency_key, order_type, direction, provider_code, coalesce(provider_reference,''),
		          account_id::text, wallet_id::text, amount, fee_amount, trim(currency), status, expires_at, created_at, updated_at`,
		orderRef, idempotencyKey, providerCode, qrRes.ProviderReference,
		w.accountID, w.walletID, amount, w.currency, p.UserID, w.tenantID, qrRes.ExpiresAt).
		Scan(&out.ID, &out.Reference, &out.IdempotencyKey, &out.OrderType, &out.Direction, &out.ProviderCode, &out.ProviderReference,
			&out.AccountID, &out.WalletID, &out.Amount, &out.FeeAmount, &out.Currency, &out.Status, &out.ExpiresAt, &out.CreatedAt, &out.UpdatedAt)
	if err != nil {
		return PaymentOrder{}, mapPGError(err)
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO payments.qr_payments (order_id, qr_type, qr_payload, merchant_label, expires_at)
		VALUES ($1::uuid, $2, $3, $4, $5)`,
		out.ID, qrType, qrRes.QRPayload, merchantLabel, qrRes.ExpiresAt); err != nil {
		return PaymentOrder{}, mapPGError(err)
	}
	out.QRPayload = qrRes.QRPayload

	if err := writeOutbox(ctx, tx, "payment_order", out.ID, "payment.qr.created", out); err != nil {
		return PaymentOrder{}, err
	}
	if err := writeAudit(ctx, tx, p.UserID, w.tenantID, "payment.qr.created", "payment_order", out.ID, map[string]any{
		"reference": out.Reference, "providerReference": out.ProviderReference, "amount": out.Amount,
	}); err != nil {
		return PaymentOrder{}, err
	}
	if err := saveIdempotency(ctx, tx, scope, idempotencyKey, reqHash, 201, out, out.ID); err != nil {
		return PaymentOrder{}, mapPGError(err)
	}
	if err := tx.Commit(ctx); err != nil {
		return PaymentOrder{}, mapPGError(err)
	}
	return out, nil
}

// CreateVirtualAccount issues a virtual account through the registered VirtualAccountAdapter.
func (s *Service) CreateVirtualAccount(ctx context.Context, p Principal, walletID, providerCode, bankCode, customerName string, expectedAmount int64, idempotencyKey string) (PaymentOrder, error) {
	if !isValidUUID(walletID) || expectedAmount <= 0 || strings.TrimSpace(idempotencyKey) == "" || strings.TrimSpace(bankCode) == "" || strings.TrimSpace(customerName) == "" {
		return PaymentOrder{}, ErrInvalidInput
	}
	if providerCode == "" {
		providerCode = SandboxProviderCode
	}
	adapter, err := s.registry.VirtualAccount(providerCode)
	if err != nil {
		return PaymentOrder{}, err
	}

	reqHash, _ := hashPayload(map[string]any{"type": "VA", "walletId": walletID, "provider": providerCode, "bankCode": bankCode, "customerName": customerName, "amount": expectedAmount})
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return PaymentOrder{}, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck

	scope := "payments.va:" + p.UserID
	if err := lockIdempotencyScope(ctx, tx, scope, idempotencyKey); err != nil {
		return PaymentOrder{}, err
	}
	if cached, found, err := checkIdempotency(ctx, tx, scope, idempotencyKey, reqHash); err != nil {
		return PaymentOrder{}, err
	} else if found {
		var prev PaymentOrder
		_ = json.Unmarshal(cached, &prev)
		return prev, nil
	}

	w, err := loadAndLockWallet(ctx, tx, walletID)
	if err != nil {
		return PaymentOrder{}, err
	}
	if err := s.canAccessOwner(ctx, p, "payment.create", w.walletID, w.ownerUserID, w.tenantID); err != nil {
		return PaymentOrder{}, err
	}

	orderRef := generateReference("PAY")
	expiresAt := s.now().Add(24 * time.Hour)
	vaRes, _, err := adapter.CreateVA(ctx, VACreateRequest{
		OrderReference: orderRef,
		BankCode:       strings.ToUpper(strings.TrimSpace(bankCode)),
		CustomerName:   strings.TrimSpace(customerName),
		ExpectedAmount: expectedAmount,
		Currency:       w.currency,
		ExpiresAt:      expiresAt,
	})
	if err != nil {
		return PaymentOrder{}, err
	}

	var out PaymentOrder
	err = tx.QueryRow(ctx, `
		INSERT INTO payments.payment_orders
		    (reference, idempotency_key, order_type, direction, provider_code, provider_reference,
		     account_id, wallet_id, amount, currency, status, initiated_by, tenant_id, expires_at)
		VALUES ($1, $2, 'VIRTUAL_ACCOUNT', 'INBOUND', $3, $4, $5::uuid, $6::uuid, $7, $8, 'PENDING', nullif($9,'')::uuid, nullif($10,'')::uuid, $11)
		RETURNING id::text, reference, idempotency_key, order_type, direction, provider_code, coalesce(provider_reference,''),
		          account_id::text, wallet_id::text, amount, fee_amount, trim(currency), status, expires_at, created_at, updated_at`,
		orderRef, idempotencyKey, providerCode, vaRes.ProviderReference,
		w.accountID, w.walletID, expectedAmount, w.currency, p.UserID, w.tenantID, vaRes.ExpiresAt).
		Scan(&out.ID, &out.Reference, &out.IdempotencyKey, &out.OrderType, &out.Direction, &out.ProviderCode, &out.ProviderReference,
			&out.AccountID, &out.WalletID, &out.Amount, &out.FeeAmount, &out.Currency, &out.Status, &out.ExpiresAt, &out.CreatedAt, &out.UpdatedAt)
	if err != nil {
		return PaymentOrder{}, mapPGError(err)
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO payments.virtual_accounts
		    (order_id, account_id, wallet_id, provider_code, va_number, bank_code, customer_name, expected_amount, currency, status, expires_at)
		VALUES ($1::uuid, $2::uuid, $3::uuid, $4, $5, $6, $7, $8, $9, 'ACTIVE', $10)`,
		out.ID, w.accountID, w.walletID, providerCode, vaRes.VANumber, vaRes.BankCode, strings.TrimSpace(customerName), expectedAmount, w.currency, vaRes.ExpiresAt); err != nil {
		return PaymentOrder{}, mapPGError(err)
	}
	out.VANumber = vaRes.VANumber

	if err := writeOutbox(ctx, tx, "payment_order", out.ID, "payment.va.created", out); err != nil {
		return PaymentOrder{}, err
	}
	if err := writeAudit(ctx, tx, p.UserID, w.tenantID, "payment.va.created", "payment_order", out.ID, map[string]any{
		"reference": out.Reference, "vaNumber": out.VANumber, "amount": out.Amount,
	}); err != nil {
		return PaymentOrder{}, err
	}
	if err := saveIdempotency(ctx, tx, scope, idempotencyKey, reqHash, 201, out, out.ID); err != nil {
		return PaymentOrder{}, mapPGError(err)
	}
	if err := tx.Commit(ctx); err != nil {
		return PaymentOrder{}, mapPGError(err)
	}
	return out, nil
}

// CreateDisbursement executes an outbound payout:
//  1. Atomically debits wallet into SYS-1900-{CCY} clearing and commits PROCESSING order.
//  2. Dispatches to DisbursementAdapter with exponential backoff retry.
//  3. On COMPLETED -> marks COMPLETED; on timeout -> marks UNKNOWN (never blindly fails);
//     on confirmed FAILED -> automatically runs compensation workflow restoring wallet balance.
func (s *Service) CreateDisbursement(ctx context.Context, p Principal, walletID, providerCode, bankCode, accountNumber, accountName string, amount int64, idempotencyKey, description string) (PaymentOrder, error) {
	if !isValidUUID(walletID) || amount <= 0 || strings.TrimSpace(idempotencyKey) == "" || strings.TrimSpace(bankCode) == "" || strings.TrimSpace(accountNumber) == "" {
		return PaymentOrder{}, ErrInvalidInput
	}
	if providerCode == "" {
		providerCode = SandboxProviderCode
	}
	if strings.TrimSpace(description) == "" {
		description = "Outbound disbursement"
	}
	adapter, err := s.registry.Disbursement(providerCode)
	if err != nil {
		return PaymentOrder{}, err
	}

	destDetails, _ := json.Marshal(map[string]string{
		"bankCode":      strings.ToUpper(strings.TrimSpace(bankCode)),
		"accountNumber": strings.TrimSpace(accountNumber),
		"accountName":   strings.TrimSpace(accountName),
	})
	return s.executeOutboundOrder(ctx, p, "DISBURSEMENT", walletID, providerCode, amount, idempotencyKey, description, destDetails,
		func(ctx context.Context, orderRef, currency string) (string, string, string, string, int, error) {
			res, attempts, err := adapter.Disburse(ctx, DisbursementRequest{
				OrderReference: orderRef,
				IdempotencyKey: idempotencyKey,
				BankCode:       strings.ToUpper(strings.TrimSpace(bankCode)),
				AccountNumber:  strings.TrimSpace(accountNumber),
				AccountName:    strings.TrimSpace(accountName),
				Amount:         amount,
				Currency:       currency,
				Description:    description,
			})
			return res.ProviderReference, res.Status, res.FailureCode, res.FailureReason, attempts, err
		})
}

// CreateBillPayment executes an outbound bill payment through BankTransferAdapter.
func (s *Service) CreateBillPayment(ctx context.Context, p Principal, walletID, providerCode, billerCode, customerNumber string, amount int64, idempotencyKey, description string) (PaymentOrder, error) {
	if !isValidUUID(walletID) || amount <= 0 || strings.TrimSpace(idempotencyKey) == "" || strings.TrimSpace(billerCode) == "" || strings.TrimSpace(customerNumber) == "" {
		return PaymentOrder{}, ErrInvalidInput
	}
	if providerCode == "" {
		providerCode = SandboxProviderCode
	}
	if strings.TrimSpace(description) == "" {
		description = "Bill payment"
	}
	adapter, err := s.registry.BankTransfer(providerCode)
	if err != nil {
		return PaymentOrder{}, err
	}

	destDetails, _ := json.Marshal(map[string]string{
		"billerCode":     strings.ToUpper(strings.TrimSpace(billerCode)),
		"customerNumber": strings.TrimSpace(customerNumber),
	})
	return s.executeOutboundOrder(ctx, p, "BILL_PAYMENT", walletID, providerCode, amount, idempotencyKey, description, destDetails,
		func(ctx context.Context, orderRef, currency string) (string, string, string, string, int, error) {
			res, attempts, err := adapter.Execute(ctx, BankTransferRequest{
				OrderReference: orderRef,
				IdempotencyKey: idempotencyKey,
				Direction:      "OUTBOUND",
				BillerOrBank:   strings.ToUpper(strings.TrimSpace(billerCode)),
				TargetNumber:   strings.TrimSpace(customerNumber),
				Amount:         amount,
				Currency:       currency,
				Description:    description,
			})
			return res.ProviderReference, res.Status, res.FailureCode, res.FailureReason, attempts, err
		})
}

type outboundDispatchFn func(ctx context.Context, orderRef, currency string) (providerRef, status, failCode, failReason string, attempts int, err error)

func (s *Service) executeOutboundOrder(ctx context.Context, p Principal, orderType, walletID, providerCode string, amount int64, idempotencyKey, description string, destDetails []byte, dispatch outboundDispatchFn) (PaymentOrder, error) {
	reqHash, _ := hashPayload(map[string]any{
		"orderType": orderType, "walletId": walletID, "provider": providerCode, "amount": amount, "dest": string(destDetails),
	})

	// Phase A: Debit wallet into SYS-1900-{CCY} clearing and commit PROCESSING order.
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return PaymentOrder{}, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck

	scope := "payments." + strings.ToLower(orderType) + ":" + p.UserID
	if err := lockIdempotencyScope(ctx, tx, scope, idempotencyKey); err != nil {
		return PaymentOrder{}, err
	}
	if cached, found, err := checkIdempotency(ctx, tx, scope, idempotencyKey, reqHash); err != nil {
		return PaymentOrder{}, err
	} else if found {
		var prev PaymentOrder
		_ = json.Unmarshal(cached, &prev)
		return prev, nil
	}

	w, err := loadAndLockWallet(ctx, tx, walletID)
	if err != nil {
		return PaymentOrder{}, err
	}
	if err := s.canAccessOwner(ctx, p, "payment.create", w.walletID, w.ownerUserID, w.tenantID); err != nil {
		return PaymentOrder{}, err
	}

	clearingLA, err := systemAccountIDTx(ctx, tx, "1900", w.currency)
	if err != nil {
		return PaymentOrder{}, err
	}
	orderRef := generateReference("PAY")
	jrnID, err := postTwoLegJournalTx(ctx, tx, p.UserID, w.tenantID, "WITHDRAWAL", w.currency, orderRef, "pay:"+idempotencyKey, description, w.ledgerAccountID, clearingLA, amount, "")
	if err != nil {
		return PaymentOrder{}, err
	}

	var out PaymentOrder
	err = tx.QueryRow(ctx, `
		INSERT INTO payments.payment_orders
		    (reference, idempotency_key, order_type, direction, provider_code,
		     account_id, wallet_id, amount, currency, status, journal_id, destination_details, initiated_by, tenant_id)
		VALUES ($1, $2, $3, 'OUTBOUND', $4, $5::uuid, $6::uuid, $7, $8, 'PROCESSING', $9::uuid, $10::jsonb, nullif($11,'')::uuid, nullif($12,'')::uuid)
		RETURNING id::text, reference, idempotency_key, order_type, direction, provider_code,
		          account_id::text, wallet_id::text, amount, fee_amount, trim(currency), status, coalesce(journal_id::text,''), destination_details, created_at, updated_at`,
		orderRef, idempotencyKey, orderType, providerCode,
		w.accountID, w.walletID, amount, w.currency, jrnID, string(destDetails), p.UserID, w.tenantID).
		Scan(&out.ID, &out.Reference, &out.IdempotencyKey, &out.OrderType, &out.Direction, &out.ProviderCode,
			&out.AccountID, &out.WalletID, &out.Amount, &out.FeeAmount, &out.Currency, &out.Status, &out.JournalID, &out.DestinationDetails, &out.CreatedAt, &out.UpdatedAt)
	if err != nil {
		return PaymentOrder{}, mapPGError(err)
	}
	if err := writeOutbox(ctx, tx, "payment_order", out.ID, "payment.outbound.processing", out); err != nil {
		return PaymentOrder{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return PaymentOrder{}, mapPGError(err)
	}

	// Phase B: External partner call OUTSIDE any PostgreSQL transaction lock.
	provRef, provStatus, failCode, failReason, attempts, dispatchErr := dispatch(ctx, orderRef, w.currency)

	// Phase C: Finalize order atomically based on partner response.
	tx2, err := s.db.Begin(ctx)
	if err != nil {
		return out, err
	}
	defer tx2.Rollback(ctx) //nolint:errcheck

	switch {
	case errors.Is(dispatchErr, ErrProviderRejected) || provStatus == "FAILED":
		// Confirmed provider rejection -> dead-letter if error + compensate wallet.
		errMsg := failReason
		if dispatchErr != nil {
			errMsg = dispatchErr.Error()
			_ = writeDeadLetter(ctx, tx2, "OUTBOUND_DISPATCH", out.ID, providerCode, out, errMsg, attempts)
		}
		compJrnID, cErr := compensateOrderTx(ctx, tx2, p.UserID, w.tenantID, out.ID, out.Reference, out.JournalID, w.ledgerAccountID, clearingLA, out.Currency, out.Amount, failCode, errMsg)
		if cErr != nil {
			return out, cErr
		}
		_, _ = tx2.Exec(ctx, `UPDATE payments.payment_orders SET provider_reference = nullif($2,'') WHERE id = $1::uuid`, out.ID, provRef)
		out.Status = "COMPENSATED"
		out.ProviderReference = provRef
		out.CompensationJournalID = compJrnID
		out.FailureCode = failCode
		out.FailureReason = errMsg

	case dispatchErr != nil || provStatus == "UNKNOWN":
		// Timeout or ambiguous transient/network error MUST NOT auto-compensate -> UNKNOWN for reconciliation.
		code := "PROVIDER_TIMEOUT"
		reason := "Provider request timed out; awaiting reconciliation"
		if dispatchErr != nil && !errors.Is(dispatchErr, ErrProviderTimeout) {
			code = "PROVIDER_AMBIGUOUS_ERROR"
			reason = dispatchErr.Error()
			_ = writeDeadLetter(ctx, tx2, "OUTBOUND_DISPATCH", out.ID, providerCode, out, reason, attempts)
		}
		_, err = tx2.Exec(ctx, `
			UPDATE payments.payment_orders
			SET status = 'UNKNOWN', provider_reference = nullif($2,''), failure_code = $3,
			    failure_reason = $4, version = version + 1, updated_at = now()
			WHERE id = $1::uuid`, out.ID, provRef, code, reason)
		if err != nil {
			return out, mapPGError(err)
		}
		out.Status = "UNKNOWN"
		out.ProviderReference = provRef
		out.FailureCode = code
		out.FailureReason = reason
		_ = writeOutbox(ctx, tx2, "payment_order", out.ID, "payment.outbound.unknown", out)
		_ = writeAudit(ctx, tx2, p.UserID, w.tenantID, "payment.outbound.unknown", "payment_order", out.ID, map[string]any{"providerReference": provRef, "code": code})

	default:
		// Confirmed COMPLETED.
		_, err = tx2.Exec(ctx, `
			UPDATE payments.payment_orders
			SET status = 'COMPLETED', provider_reference = nullif($2,''), version = version + 1, updated_at = now()
			WHERE id = $1::uuid`, out.ID, provRef)
		if err != nil {
			return out, mapPGError(err)
		}
		out.Status = "COMPLETED"
		out.ProviderReference = provRef
		_ = writeOutbox(ctx, tx2, "payment_order", out.ID, "payment.outbound.completed", out)
		_ = writeAudit(ctx, tx2, p.UserID, w.tenantID, "payment.outbound.completed", "payment_order", out.ID, map[string]any{"providerReference": provRef})
	}

	if err := saveIdempotency(ctx, tx2, scope, idempotencyKey, reqHash, 201, out, out.ID); err != nil {
		return out, mapPGError(err)
	}
	if err := tx2.Commit(ctx); err != nil {
		return out, mapPGError(err)
	}
	return out, nil
}

// compensateOrderTx atomically reverses a clearing debit back to the customer's
// wallet via a balanced REVERSAL journal and marks the payment order COMPENSATED.
func compensateOrderTx(ctx context.Context, tx pgx.Tx, actorID, tenantID, orderID, orderRef, origJournalID, walletLA, clearingLA, currency string, amount int64, failCode, reason string) (string, error) {
	if strings.TrimSpace(reason) == "" {
		reason = "Outbound payment failed; funds returned to wallet"
	}
	compJrnID, err := postTwoLegJournalTx(ctx, tx, actorID, tenantID, "REVERSAL", currency, orderRef, "comp:"+orderID,
		fmt.Sprintf("Compensation for %s: %s", orderRef, reason), clearingLA, walletLA, amount, origJournalID)
	if err != nil {
		return "", err
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO ledger.journal_reversals (original_journal_id, reversal_journal_id, reason, reversed_by)
		VALUES ($1::uuid, $2::uuid, $3, nullif($4,'')::uuid)`,
		origJournalID, compJrnID, reason, actorID); err != nil {
		return "", mapPGError(err)
	}
	if _, err := tx.Exec(ctx, `
		UPDATE payments.payment_orders
		SET status = 'COMPENSATED', compensation_journal_id = $2::uuid,
		    failure_code = nullif($3,''), failure_reason = $4, version = version + 1, updated_at = now()
		WHERE id = $1::uuid`, orderID, compJrnID, failCode, reason); err != nil {
		return "", mapPGError(err)
	}
	if err := writeOutbox(ctx, tx, "payment_order", orderID, "payment.compensated", map[string]any{
		"orderId": orderID, "compensationJournalId": compJrnID, "reason": reason,
	}); err != nil {
		return "", err
	}
	if err := writeAudit(ctx, tx, actorID, tenantID, "payment.compensated", "payment_order", orderID, map[string]any{
		"compensationJournalId": compJrnID, "reason": reason,
	}); err != nil {
		return "", err
	}
	return compJrnID, nil
}

// GetPaymentOrder fetches a payment order by ID.
func (s *Service) GetPaymentOrder(ctx context.Context, p Principal, orderID string) (PaymentOrder, error) {
	if !isValidUUID(orderID) {
		return PaymentOrder{}, ErrInvalidInput
	}
	var out PaymentOrder
	var ownerID, tenantID string
	err := s.db.QueryRow(ctx, `
		SELECT po.id::text, po.reference, po.idempotency_key, po.order_type, po.direction, po.provider_code,
		       coalesce(po.provider_reference,''), po.account_id::text, po.wallet_id::text, po.amount, po.fee_amount,
		       trim(po.currency), po.status, coalesce(po.journal_id::text,''), coalesce(po.compensation_journal_id::text,''),
		       coalesce(po.refund_of_order_id::text,''), po.destination_details,
		       coalesce(po.failure_code,''), coalesce(po.failure_reason,''),
		       coalesce(qr.qr_payload,''), coalesce(va.va_number,''),
		       po.expires_at, po.settled_at, po.created_at, po.updated_at,
		       w.owner_user_id::text, coalesce(po.tenant_id::text,'')
		FROM payments.payment_orders po
		JOIN accounts.wallets w ON w.id = po.wallet_id
		LEFT JOIN payments.qr_payments qr ON qr.order_id = po.id
		LEFT JOIN payments.virtual_accounts va ON va.order_id = po.id
		WHERE po.id = $1::uuid`, orderID).
		Scan(&out.ID, &out.Reference, &out.IdempotencyKey, &out.OrderType, &out.Direction, &out.ProviderCode,
			&out.ProviderReference, &out.AccountID, &out.WalletID, &out.Amount, &out.FeeAmount,
			&out.Currency, &out.Status, &out.JournalID, &out.CompensationJournalID,
			&out.RefundOfOrderID, &out.DestinationDetails, &out.FailureCode, &out.FailureReason,
			&out.QRPayload, &out.VANumber, &out.ExpiresAt, &out.SettledAt, &out.CreatedAt, &out.UpdatedAt,
			&ownerID, &tenantID)
	if err != nil {
		return PaymentOrder{}, mapPGError(err)
	}
	if err := s.canAccessOwner(ctx, p, "payment.read", out.ID, ownerID, tenantID); err != nil {
		return PaymentOrder{}, err
	}
	return out, nil
}
