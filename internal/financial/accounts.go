package financial

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/nusantara-finance/nusantara-finance/internal/money"
)

// CreateAccount opens a financial account with its primary holder, default
// currency-scaled limits, and initial MAIN wallet (backed 1:1 by a liability
// ledger account and balance projection) in a single PostgreSQL transaction.
func (s *Service) CreateAccount(ctx context.Context, p Principal, accountType, currency string) (Account, error) {
	if err := s.requirePermission(ctx, p, "account.create", "", p.UserID, p.TenantID); err != nil {
		return Account{}, err
	}
	spec, err := money.LookupCurrency(currency)
	if err != nil {
		return Account{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}
	accountType = strings.ToUpper(strings.TrimSpace(accountType))
	if accountType == "" {
		accountType = AccountTypePersonal
	}
	switch accountType {
	case AccountTypePersonal, AccountTypeBusiness, AccountTypeMerchant, AccountTypeTreasury:
	default:
		return Account{}, fmt.Errorf("%w: unsupported account type %q", ErrInvalidInput, accountType)
	}

	tx, err := s.db.Begin(ctx)
	if err != nil {
		return Account{}, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck

	accNumber := generateAccountNumber("NF")
	var acc Account
	err = tx.QueryRow(ctx, `
		INSERT INTO accounts.accounts (account_number, owner_user_id, tenant_id, account_type, currency, status)
		VALUES ($1, $2::uuid, nullif($3,'')::uuid, $4, $5, 'ACTIVE')
		RETURNING id::text, account_number, owner_user_id::text, coalesce(tenant_id::text,''), account_type, trim(currency), status, version, created_at, updated_at`,
		accNumber, p.UserID, p.TenantID, accountType, spec.Code).
		Scan(&acc.ID, &acc.AccountNumber, &acc.OwnerUserID, &acc.TenantID, &acc.AccountType, &acc.Currency, &acc.Status, &acc.Version, &acc.CreatedAt, &acc.UpdatedAt)
	if err != nil {
		return Account{}, mapPGError(err)
	}

	_, err = tx.Exec(ctx, `
		INSERT INTO accounts.account_holders (account_id, user_id, role)
		VALUES ($1::uuid, $2::uuid, 'PRIMARY')`,
		acc.ID, p.UserID)
	if err != nil {
		return Account{}, mapPGError(err)
	}

	singleDebit, dailyDebit, monthlyDebit, dailyCredit, maxBalance := defaultLimitsForCurrency(spec.Code)
	var limits AccountLimits
	err = tx.QueryRow(ctx, `
		INSERT INTO accounts.account_limits (account_id, currency, single_debit_limit, daily_debit_limit, monthly_debit_limit, daily_credit_limit, max_balance_limit, updated_by)
		VALUES ($1::uuid, $2, $3, $4, $5, $6, $7, $8::uuid)
		RETURNING account_id::text, trim(currency), single_debit_limit, daily_debit_limit, monthly_debit_limit, daily_credit_limit, max_balance_limit, updated_at`,
		acc.ID, spec.Code, singleDebit, dailyDebit, monthlyDebit, dailyCredit, maxBalance, p.UserID).
		Scan(&limits.AccountID, &limits.Currency, &limits.SingleDebitLimit, &limits.DailyDebitLimit, &limits.MonthlyDebitLimit, &limits.DailyCreditLimit, &limits.MaxBalanceLimit, &limits.UpdatedAt)
	if err != nil {
		return Account{}, mapPGError(err)
	}
	acc.Limits = &limits

	mainWallet, err := createWalletTx(ctx, tx, acc.ID, p.UserID, p.TenantID, WalletTypeMain, spec.Code)
	if err != nil {
		return Account{}, err
	}
	acc.Wallets = []Wallet{mainWallet}

	if err := writeOutbox(ctx, tx, "account", acc.ID, "account.created", map[string]any{
		"accountId":     acc.ID,
		"accountNumber": acc.AccountNumber,
		"ownerUserId":   acc.OwnerUserID,
		"currency":      acc.Currency,
		"walletId":      mainWallet.ID,
	}); err != nil {
		return Account{}, err
	}
	if err := writeAudit(ctx, tx, p.UserID, p.TenantID, "account.created", "account", acc.ID, map[string]any{
		"accountNumber": acc.AccountNumber,
		"accountType":   acc.AccountType,
		"currency":      acc.Currency,
	}); err != nil {
		return Account{}, err
	}

	if err := tx.Commit(ctx); err != nil {
		return Account{}, mapPGError(err)
	}
	return acc, nil
}

// GetAccount loads an account, its limits, and its wallets with projected balances.
func (s *Service) GetAccount(ctx context.Context, p Principal, accountID string) (Account, error) {
	if !isValidUUID(accountID) {
		return Account{}, ErrInvalidInput
	}
	var acc Account
	err := s.db.QueryRow(ctx, `
		SELECT id::text, account_number, owner_user_id::text, coalesce(tenant_id::text,''), account_type,
		       trim(currency), status, coalesce(freeze_reason,''), coalesce(closure_reason,''),
		       version, created_at, updated_at
		FROM accounts.accounts
		WHERE id = $1::uuid`, accountID).
		Scan(&acc.ID, &acc.AccountNumber, &acc.OwnerUserID, &acc.TenantID, &acc.AccountType,
			&acc.Currency, &acc.Status, &acc.FreezeReason, &acc.ClosureReason,
			&acc.Version, &acc.CreatedAt, &acc.UpdatedAt)
	if err != nil {
		return Account{}, mapPGError(err)
	}
	if err := s.canAccessOwner(ctx, p, "account.read", acc.ID, acc.OwnerUserID, acc.TenantID); err != nil {
		return Account{}, err
	}

	var lim AccountLimits
	err = s.db.QueryRow(ctx, `
		SELECT account_id::text, trim(currency), single_debit_limit, daily_debit_limit,
		       monthly_debit_limit, daily_credit_limit, max_balance_limit, updated_at
		FROM accounts.account_limits
		WHERE account_id = $1::uuid`, acc.ID).
		Scan(&lim.AccountID, &lim.Currency, &lim.SingleDebitLimit, &lim.DailyDebitLimit,
			&lim.MonthlyDebitLimit, &lim.DailyCreditLimit, &lim.MaxBalanceLimit, &lim.UpdatedAt)
	if err == nil {
		acc.Limits = &lim
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return Account{}, err
	}

	wallets, err := s.listWalletsByAccountUnchecked(ctx, acc.ID)
	if err != nil {
		return Account{}, err
	}
	acc.Wallets = wallets
	return acc, nil
}

// ListMyAccounts returns all accounts owned by the authenticated principal.
func (s *Service) ListMyAccounts(ctx context.Context, p Principal) ([]Account, error) {
	if err := s.requirePermission(ctx, p, "account.read", "", p.UserID, p.TenantID); err != nil {
		return nil, err
	}
	rows, err := s.db.Query(ctx, `
		SELECT id::text, account_number, owner_user_id::text, coalesce(tenant_id::text,''), account_type,
		       trim(currency), status, coalesce(freeze_reason,''), coalesce(closure_reason,''),
		       version, created_at, updated_at
		FROM accounts.accounts
		WHERE owner_user_id = $1::uuid
		ORDER BY created_at DESC`, p.UserID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]Account, 0)
	for rows.Next() {
		var acc Account
		if err := rows.Scan(&acc.ID, &acc.AccountNumber, &acc.OwnerUserID, &acc.TenantID, &acc.AccountType,
			&acc.Currency, &acc.Status, &acc.FreezeReason, &acc.ClosureReason,
			&acc.Version, &acc.CreatedAt, &acc.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, acc)
	}
	return out, rows.Err()
}

// UpdateAccountLimits updates per-transaction, daily, monthly, and max-balance limits.
func (s *Service) UpdateAccountLimits(ctx context.Context, p Principal, accountID string, in AccountLimits) (AccountLimits, error) {
	if !isValidUUID(accountID) {
		return AccountLimits{}, ErrInvalidInput
	}
	if in.SingleDebitLimit < 0 || in.DailyDebitLimit < in.SingleDebitLimit ||
		in.MonthlyDebitLimit < in.DailyDebitLimit || in.DailyCreditLimit < 0 || in.MaxBalanceLimit < 0 {
		return AccountLimits{}, fmt.Errorf("%w: invalid limit hierarchy", ErrInvalidInput)
	}

	tx, err := s.db.Begin(ctx)
	if err != nil {
		return AccountLimits{}, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck

	var ownerID, tenantID, status, currency string
	err = tx.QueryRow(ctx, `
		SELECT owner_user_id::text, coalesce(tenant_id::text,''), status, trim(currency)
		FROM accounts.accounts
		WHERE id = $1::uuid
		FOR UPDATE`, accountID).Scan(&ownerID, &tenantID, &status, &currency)
	if err != nil {
		return AccountLimits{}, mapPGError(err)
	}
	if err := s.requirePermission(ctx, p, "account.manage", accountID, ownerID, tenantID); err != nil {
		return AccountLimits{}, err
	}
	if status == AccountStatusClosed {
		return AccountLimits{}, ErrAccountClosed
	}

	var out AccountLimits
	err = tx.QueryRow(ctx, `
		UPDATE accounts.account_limits
		SET single_debit_limit = $2,
		    daily_debit_limit = $3,
		    monthly_debit_limit = $4,
		    daily_credit_limit = $5,
		    max_balance_limit = $6,
		    updated_by = $7::uuid,
		    updated_at = now()
		WHERE account_id = $1::uuid
		RETURNING account_id::text, trim(currency), single_debit_limit, daily_debit_limit,
		          monthly_debit_limit, daily_credit_limit, max_balance_limit, updated_at`,
		accountID, in.SingleDebitLimit, in.DailyDebitLimit, in.MonthlyDebitLimit,
		in.DailyCreditLimit, in.MaxBalanceLimit, p.UserID).
		Scan(&out.AccountID, &out.Currency, &out.SingleDebitLimit, &out.DailyDebitLimit,
			&out.MonthlyDebitLimit, &out.DailyCreditLimit, &out.MaxBalanceLimit, &out.UpdatedAt)
	if err != nil {
		return AccountLimits{}, mapPGError(err)
	}

	if err := writeOutbox(ctx, tx, "account", accountID, "account.limits.updated", out); err != nil {
		return AccountLimits{}, err
	}
	if err := writeAudit(ctx, tx, p.UserID, tenantID, "account.limits.updated", "account", accountID, map[string]any{
		"currency":          currency,
		"singleDebitLimit":  out.SingleDebitLimit,
		"dailyDebitLimit":   out.DailyDebitLimit,
		"monthlyDebitLimit": out.MonthlyDebitLimit,
		"dailyCreditLimit":  out.DailyCreditLimit,
		"maxBalanceLimit":   out.MaxBalanceLimit,
	}); err != nil {
		return AccountLimits{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return AccountLimits{}, mapPGError(err)
	}
	return out, nil
}

// FreezeAccount transitions an ACTIVE account and all its wallets/ledger accounts to FROZEN.
func (s *Service) FreezeAccount(ctx context.Context, p Principal, accountID, reason string) (Account, error) {
	reason = strings.TrimSpace(reason)
	if !isValidUUID(accountID) || reason == "" {
		return Account{}, ErrInvalidInput
	}
	return s.setAccountFreezeState(ctx, p, accountID, true, reason)
}

// UnfreezeAccount transitions a FROZEN account and its wallets/ledger accounts back to ACTIVE.
func (s *Service) UnfreezeAccount(ctx context.Context, p Principal, accountID, reason string) (Account, error) {
	reason = strings.TrimSpace(reason)
	if !isValidUUID(accountID) || reason == "" {
		return Account{}, ErrInvalidInput
	}
	return s.setAccountFreezeState(ctx, p, accountID, false, reason)
}

func (s *Service) setAccountFreezeState(ctx context.Context, p Principal, accountID string, freeze bool, reason string) (Account, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return Account{}, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck

	var ownerID, tenantID, status string
	err = tx.QueryRow(ctx, `
		SELECT owner_user_id::text, coalesce(tenant_id::text,''), status
		FROM accounts.accounts
		WHERE id = $1::uuid
		FOR UPDATE`, accountID).Scan(&ownerID, &tenantID, &status)
	if err != nil {
		return Account{}, mapPGError(err)
	}
	if err := s.requirePermission(ctx, p, "account.manage", accountID, ownerID, tenantID); err != nil {
		return Account{}, err
	}

	targetStatus := AccountStatusActive
	eventType := "account.unfrozen"
	if freeze {
		if status != AccountStatusActive {
			return Account{}, ErrConflict
		}
		targetStatus = AccountStatusFrozen
		eventType = "account.frozen"
	} else {
		if status != AccountStatusFrozen {
			return Account{}, ErrConflict
		}
	}

	var acc Account
	if freeze {
		err = tx.QueryRow(ctx, `
			UPDATE accounts.accounts
			SET status = 'FROZEN', freeze_reason = $2, frozen_at = now(), frozen_by = $3::uuid,
			    version = version + 1, updated_at = now()
			WHERE id = $1::uuid
			RETURNING id::text, account_number, owner_user_id::text, coalesce(tenant_id::text,''), account_type,
			          trim(currency), status, coalesce(freeze_reason,''), coalesce(closure_reason,''),
			          version, created_at, updated_at`,
			accountID, reason, p.UserID).
			Scan(&acc.ID, &acc.AccountNumber, &acc.OwnerUserID, &acc.TenantID, &acc.AccountType,
				&acc.Currency, &acc.Status, &acc.FreezeReason, &acc.ClosureReason,
				&acc.Version, &acc.CreatedAt, &acc.UpdatedAt)
	} else {
		err = tx.QueryRow(ctx, `
			UPDATE accounts.accounts
			SET status = 'ACTIVE', freeze_reason = NULL, frozen_at = NULL, frozen_by = NULL,
			    version = version + 1, updated_at = now()
			WHERE id = $1::uuid
			RETURNING id::text, account_number, owner_user_id::text, coalesce(tenant_id::text,''), account_type,
			          trim(currency), status, coalesce(freeze_reason,''), coalesce(closure_reason,''),
			          version, created_at, updated_at`,
			accountID).
			Scan(&acc.ID, &acc.AccountNumber, &acc.OwnerUserID, &acc.TenantID, &acc.AccountType,
				&acc.Currency, &acc.Status, &acc.FreezeReason, &acc.ClosureReason,
				&acc.Version, &acc.CreatedAt, &acc.UpdatedAt)
	}
	if err != nil {
		return Account{}, mapPGError(err)
	}

	if _, err := tx.Exec(ctx, `
		UPDATE accounts.wallets SET status = $2, updated_at = now()
		WHERE account_id = $1::uuid AND status <> 'CLOSED'`, accountID, targetStatus); err != nil {
		return Account{}, mapPGError(err)
	}
	if _, err := tx.Exec(ctx, `
		UPDATE ledger.ledger_accounts la
		SET status = $2, updated_at = now()
		FROM accounts.wallets w
		WHERE w.ledger_account_id = la.id AND w.account_id = $1::uuid AND la.status <> 'CLOSED'`,
		accountID, targetStatus); err != nil {
		return Account{}, mapPGError(err)
	}

	if err := writeOutbox(ctx, tx, "account", acc.ID, eventType, map[string]any{
		"accountId": acc.ID,
		"status":    acc.Status,
		"reason":    reason,
	}); err != nil {
		return Account{}, err
	}
	if err := writeAudit(ctx, tx, p.UserID, tenantID, eventType, "account", acc.ID, map[string]any{
		"reason": reason,
	}); err != nil {
		return Account{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Account{}, mapPGError(err)
	}
	return acc, nil
}

// RequestAccountClosure moves an ACTIVE or FROZEN account into CLOSURE_PENDING.
func (s *Service) RequestAccountClosure(ctx context.Context, p Principal, accountID, reason string) (Account, error) {
	reason = strings.TrimSpace(reason)
	if !isValidUUID(accountID) || reason == "" {
		return Account{}, ErrInvalidInput
	}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return Account{}, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck

	var ownerID, tenantID, status string
	err = tx.QueryRow(ctx, `
		SELECT owner_user_id::text, coalesce(tenant_id::text,''), status
		FROM accounts.accounts
		WHERE id = $1::uuid
		FOR UPDATE`, accountID).Scan(&ownerID, &tenantID, &status)
	if err != nil {
		return Account{}, mapPGError(err)
	}
	if p.UserID != ownerID {
		if err := s.requirePermission(ctx, p, "account.manage", accountID, ownerID, tenantID); err != nil {
			return Account{}, err
		}
	}
	if status != AccountStatusActive && status != AccountStatusFrozen {
		return Account{}, ErrConflict
	}

	var acc Account
	err = tx.QueryRow(ctx, `
		UPDATE accounts.accounts
		SET status = 'CLOSURE_PENDING', closure_reason = $2, closure_requested_at = now(),
		    closure_requested_by = $3::uuid, version = version + 1, updated_at = now()
		WHERE id = $1::uuid
		RETURNING id::text, account_number, owner_user_id::text, coalesce(tenant_id::text,''), account_type,
		          trim(currency), status, coalesce(freeze_reason,''), coalesce(closure_reason,''),
		          version, created_at, updated_at`,
		accountID, reason, p.UserID).
		Scan(&acc.ID, &acc.AccountNumber, &acc.OwnerUserID, &acc.TenantID, &acc.AccountType,
			&acc.Currency, &acc.Status, &acc.FreezeReason, &acc.ClosureReason,
			&acc.Version, &acc.CreatedAt, &acc.UpdatedAt)
	if err != nil {
		return Account{}, mapPGError(err)
	}

	if err := writeOutbox(ctx, tx, "account", acc.ID, "account.closure.requested", map[string]any{
		"accountId": acc.ID,
		"reason":    reason,
	}); err != nil {
		return Account{}, err
	}
	if err := writeAudit(ctx, tx, p.UserID, tenantID, "account.closure.requested", "account", acc.ID, map[string]any{
		"reason": reason,
	}); err != nil {
		return Account{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Account{}, mapPGError(err)
	}
	return acc, nil
}

// CompleteAccountClosure permanently closes a CLOSURE_PENDING account after
// locking all associated wallets and verifying every projected and ledger-derived
// balance is strictly zero.
func (s *Service) CompleteAccountClosure(ctx context.Context, p Principal, accountID string) (Account, error) {
	if !isValidUUID(accountID) {
		return Account{}, ErrInvalidInput
	}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return Account{}, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck

	var ownerID, tenantID, status string
	err = tx.QueryRow(ctx, `
		SELECT owner_user_id::text, coalesce(tenant_id::text,''), status
		FROM accounts.accounts
		WHERE id = $1::uuid
		FOR UPDATE`, accountID).Scan(&ownerID, &tenantID, &status)
	if err != nil {
		return Account{}, mapPGError(err)
	}
	if err := s.requirePermission(ctx, p, "account.manage", accountID, ownerID, tenantID); err != nil {
		return Account{}, err
	}
	if status != AccountStatusClosurePending {
		return Account{}, ErrConflict
	}

	// Lock all balance projections belonging to this account in deterministic UUID order.
	rows, err := tx.Query(ctx, `
		SELECT bp.ledger_account_id::text, bp.posted_balance, bp.available_balance, bp.normal_balance
		FROM accounts.wallets w
		JOIN ledger.balance_projections bp ON bp.ledger_account_id = w.ledger_account_id
		WHERE w.account_id = $1::uuid
		ORDER BY bp.ledger_account_id ASC
		FOR UPDATE`, accountID)
	if err != nil {
		return Account{}, err
	}
	type lockedWalletBal struct {
		ledgerAccountID string
		posted          int64
		available       int64
		normalBalance   string
	}
	var locked []lockedWalletBal
	for rows.Next() {
		var item lockedWalletBal
		if err := rows.Scan(&item.ledgerAccountID, &item.posted, &item.available, &item.normalBalance); err != nil {
			rows.Close()
			return Account{}, err
		}
		locked = append(locked, item)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return Account{}, err
	}

	for _, item := range locked {
		if item.posted != 0 || item.available != 0 {
			return Account{}, ErrNonZeroBalance
		}
		var derived int64
		err := tx.QueryRow(ctx, `
			SELECT COALESCE(SUM(CASE WHEN side = $2 THEN amount ELSE -amount END), 0)
			FROM ledger.journal_entries
			WHERE ledger_account_id = $1::uuid`, item.ledgerAccountID, item.normalBalance).Scan(&derived)
		if err != nil {
			return Account{}, err
		}
		if derived != 0 {
			return Account{}, ErrNonZeroBalance
		}
	}

	var acc Account
	err = tx.QueryRow(ctx, `
		UPDATE accounts.accounts
		SET status = 'CLOSED', closed_at = now(), closed_by = $2::uuid,
		    version = version + 1, updated_at = now()
		WHERE id = $1::uuid
		RETURNING id::text, account_number, owner_user_id::text, coalesce(tenant_id::text,''), account_type,
		          trim(currency), status, coalesce(freeze_reason,''), coalesce(closure_reason,''),
		          version, created_at, updated_at`,
		accountID, p.UserID).
		Scan(&acc.ID, &acc.AccountNumber, &acc.OwnerUserID, &acc.TenantID, &acc.AccountType,
			&acc.Currency, &acc.Status, &acc.FreezeReason, &acc.ClosureReason,
			&acc.Version, &acc.CreatedAt, &acc.UpdatedAt)
	if err != nil {
		return Account{}, mapPGError(err)
	}

	if _, err := tx.Exec(ctx, `UPDATE accounts.wallets SET status = 'CLOSED', updated_at = now() WHERE account_id = $1::uuid`, accountID); err != nil {
		return Account{}, mapPGError(err)
	}
	if _, err := tx.Exec(ctx, `
		UPDATE ledger.ledger_accounts la
		SET status = 'CLOSED', updated_at = now()
		FROM accounts.wallets w
		WHERE w.ledger_account_id = la.id AND w.account_id = $1::uuid`, accountID); err != nil {
		return Account{}, mapPGError(err)
	}

	if err := writeOutbox(ctx, tx, "account", acc.ID, "account.closed", map[string]any{
		"accountId": acc.ID,
		"closedBy":  p.UserID,
	}); err != nil {
		return Account{}, err
	}
	if err := writeAudit(ctx, tx, p.UserID, tenantID, "account.closed", "account", acc.ID, nil); err != nil {
		return Account{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Account{}, mapPGError(err)
	}
	return acc, nil
}
