package financial

import (
	"context"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/nusantara-finance/nusantara-finance/internal/money"
)

func walletTypeToChartCode(walletType string) (string, error) {
	switch strings.ToUpper(strings.TrimSpace(walletType)) {
	case WalletTypeMain:
		return "2100", nil
	case WalletTypeSavings:
		return "2110", nil
	case WalletTypeEscrow:
		return "2200", nil
	case WalletTypeMerchantSettlement:
		return "2300", nil
	case WalletTypeFees:
		return "4100", nil
	default:
		return "", fmt.Errorf("%w: unsupported wallet type %q", ErrInvalidInput, walletType)
	}
}

func createWalletTx(ctx context.Context, tx pgx.Tx, accountID, ownerUserID, tenantID, walletType, currency string) (Wallet, error) {
	coaCode, err := walletTypeToChartCode(walletType)
	if err != nil {
		return Wallet{}, err
	}
	walletType = strings.ToUpper(strings.TrimSpace(walletType))
	ledgerCode := fmt.Sprintf("LA-%s-%s-%s", coaCode, currency, strings.ToUpper(uuid.NewString()[:8]))
	ledgerName := fmt.Sprintf("%s Wallet (%s)", walletType, currency)

	var ledgerAccountID string
	err = tx.QueryRow(ctx, `
		INSERT INTO ledger.ledger_accounts (code, chart_account_code, name, currency, normal_balance, owner_user_id, tenant_id, is_system, allow_negative, status)
		VALUES ($1, $2, $3, $4, 'CREDIT', $5::uuid, nullif($6,'')::uuid, false, false, 'ACTIVE')
		RETURNING id::text`,
		ledgerCode, coaCode, ledgerName, currency, ownerUserID, tenantID).Scan(&ledgerAccountID)
	if err != nil {
		return Wallet{}, mapPGError(err)
	}

	_, err = tx.Exec(ctx, `
		INSERT INTO ledger.balance_projections (ledger_account_id, currency, normal_balance, allow_negative)
		VALUES ($1::uuid, $2, 'CREDIT', false)`,
		ledgerAccountID, currency)
	if err != nil {
		return Wallet{}, mapPGError(err)
	}

	walletNum := generateAccountNumber("WLT")
	var w Wallet
	err = tx.QueryRow(ctx, `
		INSERT INTO accounts.wallets (wallet_number, account_id, owner_user_id, tenant_id, ledger_account_id, wallet_type, currency, status)
		VALUES ($1, $2::uuid, $3::uuid, nullif($4,'')::uuid, $5::uuid, $6, $7, 'ACTIVE')
		RETURNING id::text, wallet_number, account_id::text, owner_user_id::text, coalesce(tenant_id::text,''),
		          ledger_account_id::text, wallet_type, trim(currency), status, created_at, updated_at`,
		walletNum, accountID, ownerUserID, tenantID, ledgerAccountID, walletType, currency).
		Scan(&w.ID, &w.WalletNumber, &w.AccountID, &w.OwnerUserID, &w.TenantID,
			&w.LedgerAccountID, &w.WalletType, &w.Currency, &w.Status, &w.CreatedAt, &w.UpdatedAt)
	if err != nil {
		return Wallet{}, mapPGError(err)
	}
	return w, nil
}

// CreateWallet provisions an additional wallet (e.g. SAVINGS, ESCROW) under an
// existing ACTIVE account, together with its dedicated 1:1 ledger account and
// balance projection.
func (s *Service) CreateWallet(ctx context.Context, p Principal, accountID, walletType, currency string) (Wallet, error) {
	if !isValidUUID(accountID) {
		return Wallet{}, ErrInvalidInput
	}
	spec, err := money.LookupCurrency(currency)
	if err != nil {
		return Wallet{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	tx, err := s.db.Begin(ctx)
	if err != nil {
		return Wallet{}, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck

	var ownerID, tenantID, status, accountCurrency string
	err = tx.QueryRow(ctx, `
		SELECT owner_user_id::text, coalesce(tenant_id::text,''), status, trim(currency)
		FROM accounts.accounts
		WHERE id = $1::uuid
		FOR UPDATE`, accountID).Scan(&ownerID, &tenantID, &status, &accountCurrency)
	if err != nil {
		return Wallet{}, mapPGError(err)
	}
	if err := s.canAccessOwner(ctx, p, "wallet.create", accountID, ownerID, tenantID); err != nil {
		return Wallet{}, err
	}
	if accountCurrency != spec.Code {
		return Wallet{}, fmt.Errorf("%w: account is %s, wallet is %s", ErrCurrencyMismatch, accountCurrency, spec.Code)
	}
	if status == AccountStatusFrozen {
		return Wallet{}, ErrAccountFrozen
	}
	if status != AccountStatusActive {
		return Wallet{}, ErrAccountClosed
	}

	w, err := createWalletTx(ctx, tx, accountID, ownerID, tenantID, walletType, spec.Code)
	if err != nil {
		return Wallet{}, err
	}

	if err := writeOutbox(ctx, tx, "wallet", w.ID, "wallet.created", map[string]any{
		"walletId":        w.ID,
		"accountId":       w.AccountID,
		"ledgerAccountId": w.LedgerAccountID,
		"walletType":      w.WalletType,
		"currency":        w.Currency,
	}); err != nil {
		return Wallet{}, err
	}
	if err := writeAudit(ctx, tx, p.UserID, tenantID, "wallet.created", "wallet", w.ID, map[string]any{
		"accountId":  w.AccountID,
		"walletType": w.WalletType,
		"currency":   w.Currency,
	}); err != nil {
		return Wallet{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Wallet{}, mapPGError(err)
	}
	return w, nil
}

// GetWallet returns wallet metadata paired with its ledger-backed balance projection.
func (s *Service) GetWallet(ctx context.Context, p Principal, walletID string) (Wallet, error) {
	if !isValidUUID(walletID) {
		return Wallet{}, ErrInvalidInput
	}
	var w Wallet
	err := s.db.QueryRow(ctx, `
		SELECT w.id::text, w.wallet_number, w.account_id::text, w.owner_user_id::text, coalesce(w.tenant_id::text,''),
		       w.ledger_account_id::text, w.wallet_type, trim(w.currency), w.status,
		       bp.available_balance, bp.posted_balance, bp.version, w.created_at, w.updated_at
		FROM accounts.wallets w
		JOIN ledger.balance_projections bp ON bp.ledger_account_id = w.ledger_account_id
		WHERE w.id = $1::uuid`, walletID).
		Scan(&w.ID, &w.WalletNumber, &w.AccountID, &w.OwnerUserID, &w.TenantID,
			&w.LedgerAccountID, &w.WalletType, &w.Currency, &w.Status,
			&w.AvailableBalance, &w.PostedBalance, &w.BalanceVersion, &w.CreatedAt, &w.UpdatedAt)
	if err != nil {
		return Wallet{}, mapPGError(err)
	}
	if err := s.canAccessOwner(ctx, p, "wallet.read", w.ID, w.OwnerUserID, w.TenantID); err != nil {
		return Wallet{}, err
	}
	return w, nil
}

// GetWalletBalance returns both the balance projection and the live balance
// derived directly by aggregating ledger.journal_entries, verifying parity.
func (s *Service) GetWalletBalance(ctx context.Context, p Principal, walletID string) (WalletBalance, error) {
	if !isValidUUID(walletID) {
		return WalletBalance{}, ErrInvalidInput
	}
	tx, err := s.db.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return WalletBalance{}, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck

	var ownerID, tenantID, normalBalance string
	var out WalletBalance
	err = tx.QueryRow(ctx, `
		SELECT w.id::text, w.owner_user_id::text, coalesce(w.tenant_id::text,''),
		       w.ledger_account_id::text, trim(w.currency), bp.normal_balance,
		       bp.available_balance, bp.posted_balance, bp.version,
		       coalesce(bp.last_journal_id::text,''), bp.updated_at
		FROM accounts.wallets w
		JOIN ledger.balance_projections bp ON bp.ledger_account_id = w.ledger_account_id
		WHERE w.id = $1::uuid`, walletID).
		Scan(&out.WalletID, &ownerID, &tenantID, &out.LedgerAccountID, &out.Currency, &normalBalance,
			&out.AvailableBalance, &out.PostedBalance, &out.Version, &out.LastJournalID, &out.UpdatedAt)
	if err != nil {
		return WalletBalance{}, mapPGError(err)
	}
	if err := s.canAccessOwner(ctx, p, "wallet.read", out.WalletID, ownerID, tenantID); err != nil {
		return WalletBalance{}, err
	}

	err = tx.QueryRow(ctx, `
		SELECT COALESCE(SUM(CASE WHEN side = $2 THEN amount ELSE -amount END), 0)
		FROM ledger.journal_entries
		WHERE ledger_account_id = $1::uuid`, out.LedgerAccountID, normalBalance).
		Scan(&out.LedgerDerivedBalance)
	if err != nil {
		return WalletBalance{}, err
	}
	out.Reconciled = out.PostedBalance == out.LedgerDerivedBalance
	return out, nil
}

func (s *Service) listWalletsByAccountUnchecked(ctx context.Context, accountID string) ([]Wallet, error) {
	rows, err := s.db.Query(ctx, `
		SELECT w.id::text, w.wallet_number, w.account_id::text, w.owner_user_id::text, coalesce(w.tenant_id::text,''),
		       w.ledger_account_id::text, w.wallet_type, trim(w.currency), w.status,
		       bp.available_balance, bp.posted_balance, bp.version, w.created_at, w.updated_at
		FROM accounts.wallets w
		JOIN ledger.balance_projections bp ON bp.ledger_account_id = w.ledger_account_id
		WHERE w.account_id = $1::uuid
		ORDER BY w.created_at ASC`, accountID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]Wallet, 0)
	for rows.Next() {
		var w Wallet
		if err := rows.Scan(&w.ID, &w.WalletNumber, &w.AccountID, &w.OwnerUserID, &w.TenantID,
			&w.LedgerAccountID, &w.WalletType, &w.Currency, &w.Status,
			&w.AvailableBalance, &w.PostedBalance, &w.BalanceVersion, &w.CreatedAt, &w.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, rows.Err()
}
