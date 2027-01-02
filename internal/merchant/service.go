package merchant

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"math/big"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/nusantara-finance/nusantara-finance/internal/money"
)

type Service struct {
	db   *pgxpool.Pool
	auth Authorizer
}

func NewService(db *pgxpool.Pool, auth Authorizer) (*Service, error) {
	if db == nil {
		return nil, errors.New("merchant database pool is required")
	}
	return &Service{db: db, auth: auth}, nil
}

// OnboardMerchant creates a tenant-isolated merchant profile, MERCHANT account,
// MAIN settlement wallet, MERCHANT_SETTLEMENT collection wallet (CoA 2300),
// owner membership, and default settlement schedule in one PostgreSQL transaction.
func (s *Service) OnboardMerchant(ctx context.Context, p Principal, businessName, businessType, taxID, currency string, feeBPS int32) (Merchant, error) {
	if err := s.requirePermission(ctx, p, "merchant.onboard", "", p.UserID, p.TenantID); err != nil {
		return Merchant{}, err
	}
	businessName = strings.TrimSpace(businessName)
	businessType = strings.ToUpper(strings.TrimSpace(businessType))
	taxID = strings.TrimSpace(taxID)
	if len(businessName) < 2 || len(taxID) < 4 || feeBPS < 0 || feeBPS > 10000 {
		return Merchant{}, ErrInvalidInput
	}
	spec, err := money.LookupCurrency(currency)
	if err != nil {
		return Merchant{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	tx, err := s.db.Begin(ctx)
	if err != nil {
		return Merchant{}, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck

	// Create dedicated merchant tenant for strict tenant isolation.
	slug := fmt.Sprintf("mrc-%s", strings.ToLower(uuid.NewString()[:12]))
	var tenantID string
	if err := tx.QueryRow(ctx, `INSERT INTO identity.tenants (slug, name, status) VALUES ($1, $2, 'active') RETURNING id::text`,
		slug, businessName).Scan(&tenantID); err != nil {
		return Merchant{}, mapPGError(err)
	}

	// Provision MERCHANT account + limits.
	var accountID string
	if err := tx.QueryRow(ctx, `
		INSERT INTO accounts.accounts (account_number, owner_user_id, tenant_id, account_type, currency, status)
		VALUES ($1, $2::uuid, $3::uuid, 'MERCHANT', $4, 'ACTIVE')
		RETURNING id::text`, generateNumber("NFM"), p.UserID, tenantID, spec.Code).Scan(&accountID); err != nil {
		return Merchant{}, mapPGError(err)
	}
	_, _ = tx.Exec(ctx, `INSERT INTO accounts.account_holders (account_id, user_id, role) VALUES ($1::uuid, $2::uuid, 'PRIMARY')`, accountID, p.UserID)
	_, err = tx.Exec(ctx, `
		INSERT INTO accounts.account_limits (account_id, currency, single_debit_limit, daily_debit_limit, monthly_debit_limit, daily_credit_limit, max_balance_limit, updated_by)
		VALUES ($1::uuid, $2, 500000000, 2000000000, 10000000000, 5000000000, 20000000000, $3::uuid)`,
		accountID, spec.Code, p.UserID)
	if err != nil {
		return Merchant{}, mapPGError(err)
	}

	// Provision MAIN settlement payout wallet (CoA 2100) and MERCHANT_SETTLEMENT collection wallet (CoA 2300).
	settlementWalletID, err := provisionWalletTx(ctx, tx, accountID, p.UserID, tenantID, "MAIN", "2100", spec.Code)
	if err != nil {
		return Merchant{}, err
	}
	collectionWalletID, err := provisionWalletTx(ctx, tx, accountID, p.UserID, tenantID, "MERCHANT_SETTLEMENT", "2300", spec.Code)
	if err != nil {
		return Merchant{}, err
	}

	maskedTax := strings.Repeat("*", max(0, len(taxID)-4)) + taxID[len(taxID)-4:]
	var m Merchant
	err = tx.QueryRow(ctx, `
		INSERT INTO merchants.merchants
		    (merchant_code, tenant_id, owner_user_id, business_name, business_type, tax_id_masked,
		     account_id, collection_wallet_id, settlement_wallet_id, currency, fee_bps, verification_status, status)
		VALUES ($1, $2::uuid, $3::uuid, $4, $5, $6, $7::uuid, $8::uuid, $9::uuid, $10, $11, 'PENDING', 'ACTIVE')
		RETURNING id::text, merchant_code, tenant_id::text, owner_user_id::text, business_name, business_type, tax_id_masked,
		          account_id::text, collection_wallet_id::text, settlement_wallet_id::text, trim(currency), fee_bps,
		          verification_status, status, created_at`,
		generateReference("MRC"), tenantID, p.UserID, businessName, businessType, maskedTax,
		accountID, collectionWalletID, settlementWalletID, spec.Code, feeBPS).
		Scan(&m.ID, &m.MerchantCode, &m.TenantID, &m.OwnerUserID, &m.BusinessName, &m.BusinessType, &m.TaxIDMasked,
			&m.AccountID, &m.CollectionWalletID, &m.SettlementWalletID, &m.Currency, &m.FeeBPS,
			&m.VerificationStatus, &m.Status, &m.CreatedAt)
	if err != nil {
		return Merchant{}, mapPGError(err)
	}

	if _, err := tx.Exec(ctx, `INSERT INTO merchants.merchant_users (merchant_id, user_id, role, status) VALUES ($1::uuid, $2::uuid, 'OWNER', 'ACTIVE')`, m.ID, p.UserID); err != nil {
		return Merchant{}, mapPGError(err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO settlement.settlement_schedules (merchant_id, cadence, settlement_fee_fixed, settlement_fee_bps, min_payout_amount, updated_by) VALUES ($1::uuid, 'DAILY', 0, 0, 10000, $2::uuid)`, m.ID, p.UserID); err != nil {
		return Merchant{}, mapPGError(err)
	}

	// Grant MERCHANT role to owner for their new merchant tenant.
	_, _ = tx.Exec(ctx, `
		INSERT INTO identity.user_roles (user_id, role_id, tenant_id)
		SELECT $1::uuid, r.id, $2::uuid FROM identity.roles r WHERE r.code = 'MERCHANT'
		ON CONFLICT DO NOTHING`, p.UserID, tenantID)

	_ = writeOutbox(ctx, tx, "merchant", m.ID, "merchant.onboarded", m)
	_ = writeAudit(ctx, tx, p.UserID, tenantID, "merchant.onboarded", "merchant", m.ID, map[string]any{"merchantCode": m.MerchantCode})
	if err := tx.Commit(ctx); err != nil {
		return Merchant{}, mapPGError(err)
	}
	return m, nil
}

// VerifyMerchant approves or rejects a merchant's business verification.
func (s *Service) VerifyMerchant(ctx context.Context, p Principal, merchantID, decision, reason string) (Merchant, error) {
	decision = strings.ToUpper(strings.TrimSpace(decision))
	reason = strings.TrimSpace(reason)
	if !isValidUUID(merchantID) || (decision != "VERIFIED" && decision != "REJECTED") || reason == "" {
		return Merchant{}, ErrInvalidInput
	}
	if err := s.requirePermission(ctx, p, "merchant.verify", merchantID, "", p.TenantID); err != nil {
		return Merchant{}, err
	}

	tx, err := s.db.Begin(ctx)
	if err != nil {
		return Merchant{}, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck

	var m Merchant
	err = tx.QueryRow(ctx, `
		UPDATE merchants.merchants
		SET verification_status = $2, verification_reason = $3, verified_by = nullif($4,'')::uuid,
		    verified_at = now(), updated_at = now()
		WHERE id = $1::uuid
		RETURNING id::text, merchant_code, tenant_id::text, owner_user_id::text, business_name, business_type, tax_id_masked,
		          account_id::text, collection_wallet_id::text, settlement_wallet_id::text, trim(currency), fee_bps,
		          verification_status, coalesce(verification_reason,''), status, verified_at, created_at`,
		merchantID, decision, reason, p.UserID).
		Scan(&m.ID, &m.MerchantCode, &m.TenantID, &m.OwnerUserID, &m.BusinessName, &m.BusinessType, &m.TaxIDMasked,
			&m.AccountID, &m.CollectionWalletID, &m.SettlementWalletID, &m.Currency, &m.FeeBPS,
			&m.VerificationStatus, &m.VerificationReason, &m.Status, &m.VerifiedAt, &m.CreatedAt)
	if err != nil {
		return Merchant{}, mapPGError(err)
	}
	_ = writeOutbox(ctx, tx, "merchant", m.ID, "merchant.verification."+strings.ToLower(decision), m)
	_ = writeAudit(ctx, tx, p.UserID, m.TenantID, "merchant.verification."+strings.ToLower(decision), "merchant", m.ID, map[string]any{"reason": reason})
	if err := tx.Commit(ctx); err != nil {
		return Merchant{}, mapPGError(err)
	}
	return m, nil
}

// AddMerchantUser adds a team member with a scoped merchant role.
func (s *Service) AddMerchantUser(ctx context.Context, p Principal, merchantID, userID, role string) (MerchantUser, error) {
	role = strings.ToUpper(strings.TrimSpace(role))
	if !isValidUUID(merchantID) || !isValidUUID(userID) {
		return MerchantUser{}, ErrInvalidInput
	}
	switch role {
	case "OWNER", "FINANCE", "CASHIER", "DEVELOPER":
	default:
		return MerchantUser{}, ErrInvalidInput
	}
	if err := s.ensureMerchantAccess(ctx, p, merchantID, true); err != nil {
		return MerchantUser{}, err
	}
	var u MerchantUser
	err := s.db.QueryRow(ctx, `
		INSERT INTO merchants.merchant_users (merchant_id, user_id, role, status)
		VALUES ($1::uuid, $2::uuid, $3, 'ACTIVE')
		RETURNING id::text, merchant_id::text, user_id::text, role, status, created_at`,
		merchantID, userID, role).Scan(&u.ID, &u.MerchantID, &u.UserID, &u.Role, &u.Status, &u.CreatedAt)
	if err != nil {
		return MerchantUser{}, mapPGError(err)
	}
	return u, nil
}

// CreateAPICredential issues a hashed merchant API credential (only for VERIFIED merchants).
// Plaintext secret is returned ONCE and never stored.
func (s *Service) CreateAPICredential(ctx context.Context, p Principal, merchantID, label string, scopes []string) (APICredential, error) {
	label = strings.TrimSpace(label)
	if !isValidUUID(merchantID) || len(label) < 2 {
		return APICredential{}, ErrInvalidInput
	}
	if err := s.ensureMerchantAccess(ctx, p, merchantID, true); err != nil {
		return APICredential{}, err
	}
	if len(scopes) == 0 {
		scopes = []string{"payments:collect", "transactions:read"}
	}

	tx, err := s.db.Begin(ctx)
	if err != nil {
		return APICredential{}, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck

	var verStatus, tenantID string
	if err := tx.QueryRow(ctx, `SELECT verification_status, tenant_id::text FROM merchants.merchants WHERE id = $1::uuid`, merchantID).Scan(&verStatus, &tenantID); err != nil {
		return APICredential{}, mapPGError(err)
	}
	if verStatus != "VERIFIED" {
		return APICredential{}, ErrMerchantNotVerified
	}

	rawSecret := make([]byte, 32)
	_, _ = rand.Read(rawSecret)
	plainSecret := "nf_sec_" + hex.EncodeToString(rawSecret)
	hash := sha256.Sum256([]byte(plainSecret))
	keyID := "nf_key_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:20]

	var cred APICredential
	err = tx.QueryRow(ctx, `
		INSERT INTO merchants.api_credentials (merchant_id, label, key_id, secret_hash, scopes, status, created_by)
		VALUES ($1::uuid, $2, $3, $4, $5, 'ACTIVE', nullif($6,'')::uuid)
		RETURNING id::text, merchant_id::text, label, key_id, scopes, status, created_at`,
		merchantID, label, keyID, hash[:], scopes, p.UserID).
		Scan(&cred.ID, &cred.MerchantID, &cred.Label, &cred.KeyID, &cred.Scopes, &cred.Status, &cred.CreatedAt)
	if err != nil {
		return APICredential{}, mapPGError(err)
	}
	cred.PlainSecret = plainSecret
	_ = writeAudit(ctx, tx, p.UserID, tenantID, "merchant.api_credential.created", "api_credential", cred.ID, map[string]any{"keyId": cred.KeyID})
	if err := tx.Commit(ctx); err != nil {
		return APICredential{}, mapPGError(err)
	}
	return cred, nil
}

// ValidateAPICredential verifies a merchant keyId/secret pair in constant time.
func (s *Service) ValidateAPICredential(ctx context.Context, keyID, secret string) (string, error) {
	var merchantID string
	var storedHash []byte
	var status string
	err := s.db.QueryRow(ctx, `
		SELECT merchant_id::text, secret_hash, status
		FROM merchants.api_credentials
		WHERE key_id = $1`, strings.TrimSpace(keyID)).Scan(&merchantID, &storedHash, &status)
	if err != nil || status != "ACTIVE" {
		return "", ErrInvalidCredential
	}
	got := sha256.Sum256([]byte(secret))
	if subtle.ConstantTimeCompare(storedHash, got[:]) != 1 {
		return "", ErrInvalidCredential
	}
	_, _ = s.db.Exec(ctx, `UPDATE merchants.api_credentials SET last_used_at = now() WHERE key_id = $1`, keyID)
	return merchantID, nil
}

// CollectPayment records an inbound merchant payment collection, calculates MDR fee
// in integer minor units, and atomically posts a balanced 2- or 3-leg double-entry
// journal into the merchant's collection wallet (CoA 2300) and platform fee revenue (CoA 4100).
func (s *Service) CollectPayment(ctx context.Context, p Principal, merchantID, providerCode, providerRef string, grossAmount int64, idempotencyKey, description string) (MerchantTransaction, error) {
	if !isValidUUID(merchantID) || grossAmount <= 0 || strings.TrimSpace(providerRef) == "" || strings.TrimSpace(idempotencyKey) == "" {
		return MerchantTransaction{}, ErrInvalidInput
	}
	if providerCode == "" {
		providerCode = "SANDBOX_MOCK"
	}
	if strings.TrimSpace(description) == "" {
		description = "Merchant payment collection"
	}
	if err := s.ensureMerchantCollectAccess(ctx, p, merchantID); err != nil {
		return MerchantTransaction{}, err
	}

	reqHash, _ := hashPayload(map[string]any{"merchantId": merchantID, "providerRef": providerRef, "gross": grossAmount})
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return MerchantTransaction{}, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck

	const scope = "merchant.collect"
	if err := lockIdempotencyScope(ctx, tx, scope, idempotencyKey); err != nil {
		return MerchantTransaction{}, err
	}
	if cached, found, err := checkIdempotency(ctx, tx, scope, idempotencyKey, reqHash); err != nil {
		return MerchantTransaction{}, err
	} else if found {
		var prev MerchantTransaction
		_ = json.Unmarshal(cached, &prev)
		return prev, nil
	}

	var verStatus, mStatus, tenantID, currency, colWalletLA string
	var feeBPS int32
	err = tx.QueryRow(ctx, `
		SELECT m.verification_status, m.status, m.tenant_id::text, trim(m.currency), m.fee_bps, w.ledger_account_id::text
		FROM merchants.merchants m
		JOIN accounts.wallets w ON w.id = m.collection_wallet_id
		WHERE m.id = $1::uuid
		FOR UPDATE OF m`, merchantID).Scan(&verStatus, &mStatus, &tenantID, &currency, &feeBPS, &colWalletLA)
	if err != nil {
		return MerchantTransaction{}, mapPGError(err)
	}
	if verStatus != "VERIFIED" {
		return MerchantTransaction{}, ErrMerchantNotVerified
	}
	if mStatus != "ACTIVE" {
		return MerchantTransaction{}, ErrConflict
	}

	feeAmount := int64((uint64(grossAmount)*uint64(feeBPS) + 9999) / 10000)
	netAmount := grossAmount - feeAmount
	if netAmount <= 0 {
		return MerchantTransaction{}, ErrInvalidInput
	}

	fundingLA, err := systemAccountIDTx(ctx, tx, "1010", currency)
	if err != nil {
		return MerchantTransaction{}, err
	}
	legs := []journalLeg{
		{ledgerAccountID: fundingLA, side: "DEBIT", amount: grossAmount, desc: description},
		{ledgerAccountID: colWalletLA, side: "CREDIT", amount: netAmount, desc: description},
	}
	if feeAmount > 0 {
		feeLA, err := systemAccountIDTx(ctx, tx, "4100", currency)
		if err != nil {
			return MerchantTransaction{}, err
		}
		legs = append(legs, journalLeg{ledgerAccountID: feeLA, side: "CREDIT", amount: feeAmount, desc: "Merchant MDR fee"})
	}

	mtxRef := generateReference("MTX")
	jrnID, err := postMultiLegJournalTx(ctx, tx, p.UserID, tenantID, "FUNDING", currency, mtxRef, "mtx:"+idempotencyKey, description, legs)
	if err != nil {
		return MerchantTransaction{}, err
	}

	var out MerchantTransaction
	err = tx.QueryRow(ctx, `
		INSERT INTO merchants.merchant_transactions
		    (reference, idempotency_key, merchant_id, provider_code, provider_reference,
		     gross_amount, fee_amount, net_amount, currency, status, journal_id, description)
		VALUES ($1, $2, $3::uuid, $4, $5, $6, $7, $8, $9, 'COLLECTED', $10::uuid, $11)
		RETURNING id::text, reference, idempotency_key, merchant_id::text, provider_code, provider_reference,
		          gross_amount, fee_amount, net_amount, trim(currency), status, journal_id::text, description, collected_at`,
		mtxRef, idempotencyKey, merchantID, providerCode, providerRef,
		grossAmount, feeAmount, netAmount, currency, jrnID, description).
		Scan(&out.ID, &out.Reference, &out.IdempotencyKey, &out.MerchantID, &out.ProviderCode, &out.ProviderReference,
			&out.GrossAmount, &out.FeeAmount, &out.NetAmount, &out.Currency, &out.Status, &out.JournalID, &out.Description, &out.CollectedAt)
	if err != nil {
		return MerchantTransaction{}, mapPGError(err)
	}

	_ = writeOutbox(ctx, tx, "merchant_transaction", out.ID, "merchant.payment.collected", out)
	_ = writeAudit(ctx, tx, p.UserID, tenantID, "merchant.payment.collected", "merchant_transaction", out.ID, map[string]any{
		"reference": out.Reference, "gross": out.GrossAmount, "fee": out.FeeAmount, "net": out.NetAmount,
	})
	if err := saveIdempotency(ctx, tx, scope, idempotencyKey, reqHash, 201, out, out.ID); err != nil {
		return MerchantTransaction{}, mapPGError(err)
	}
	if err := tx.Commit(ctx); err != nil {
		return MerchantTransaction{}, mapPGError(err)
	}
	return out, nil
}

// GetMerchantDashboard returns live balances from ledger.balance_projections
// paired with aggregated transaction volume metrics.
func (s *Service) GetMerchantDashboard(ctx context.Context, p Principal, merchantID string) (MerchantDashboard, error) {
	if !isValidUUID(merchantID) {
		return MerchantDashboard{}, ErrInvalidInput
	}
	if err := s.ensureMerchantAccess(ctx, p, merchantID, false); err != nil {
		return MerchantDashboard{}, err
	}
	var d MerchantDashboard
	d.MerchantID = merchantID
	d.GeneratedAt = time.Now().UTC()
	err := s.db.QueryRow(ctx, `
		SELECT trim(m.currency), cbp.available_balance, sbp.available_balance
		FROM merchants.merchants m
		JOIN accounts.wallets cw ON cw.id = m.collection_wallet_id
		JOIN ledger.balance_projections cbp ON cbp.ledger_account_id = cw.ledger_account_id
		JOIN accounts.wallets sw ON sw.id = m.settlement_wallet_id
		JOIN ledger.balance_projections sbp ON sbp.ledger_account_id = sw.ledger_account_id
		WHERE m.id = $1::uuid`, merchantID).
		Scan(&d.Currency, &d.CollectionWalletBalance, &d.SettlementWalletBalance)
	if err != nil {
		return MerchantDashboard{}, mapPGError(err)
	}
	err = s.db.QueryRow(ctx, `
		SELECT
			COUNT(*),
			COALESCE(SUM(gross_amount), 0),
			COALESCE(SUM(fee_amount), 0),
			COALESCE(SUM(net_amount), 0),
			COUNT(*) FILTER (WHERE status = 'COLLECTED'),
			COALESCE(SUM(net_amount) FILTER (WHERE status = 'COLLECTED'), 0),
			COUNT(*) FILTER (WHERE status = 'SETTLED'),
			COALESCE(SUM(net_amount) FILTER (WHERE status = 'SETTLED'), 0)
		FROM merchants.merchant_transactions
		WHERE merchant_id = $1::uuid`, merchantID).
		Scan(&d.TotalTransactions, &d.TotalGrossVolume, &d.TotalFees, &d.TotalNetVolume,
			&d.UnsettledCount, &d.UnsettledNetAmount, &d.SettledCount, &d.SettledNetAmount)
	if err != nil {
		return MerchantDashboard{}, err
	}
	return d, nil
}

// GetMerchant fetches merchant profile metadata.
func (s *Service) GetMerchant(ctx context.Context, p Principal, merchantID string) (Merchant, error) {
	if !isValidUUID(merchantID) {
		return Merchant{}, ErrInvalidInput
	}
	if err := s.ensureMerchantAccess(ctx, p, merchantID, false); err != nil {
		return Merchant{}, err
	}
	var m Merchant
	err := s.db.QueryRow(ctx, `
		SELECT id::text, merchant_code, tenant_id::text, owner_user_id::text, business_name, business_type, tax_id_masked,
		       account_id::text, collection_wallet_id::text, settlement_wallet_id::text, trim(currency), fee_bps,
		       verification_status, coalesce(verification_reason,''), status, verified_at, created_at
		FROM merchants.merchants WHERE id = $1::uuid`, merchantID).
		Scan(&m.ID, &m.MerchantCode, &m.TenantID, &m.OwnerUserID, &m.BusinessName, &m.BusinessType, &m.TaxIDMasked,
			&m.AccountID, &m.CollectionWalletID, &m.SettlementWalletID, &m.Currency, &m.FeeBPS,
			&m.VerificationStatus, &m.VerificationReason, &m.Status, &m.VerifiedAt, &m.CreatedAt)
	if err != nil {
		return Merchant{}, mapPGError(err)
	}
	return m, nil
}

// ListMerchantTransactions returns recent transactions for a merchant.
func (s *Service) ListMerchantTransactions(ctx context.Context, p Principal, merchantID string) ([]MerchantTransaction, error) {
	if !isValidUUID(merchantID) {
		return nil, ErrInvalidInput
	}
	if err := s.ensureMerchantAccess(ctx, p, merchantID, false); err != nil {
		return nil, err
	}
	rows, err := s.db.Query(ctx, `
		SELECT id::text, reference, idempotency_key, merchant_id::text, provider_code, provider_reference,
		       gross_amount, fee_amount, net_amount, trim(currency), status, journal_id::text, description, collected_at, settled_at
		FROM merchants.merchant_transactions
		WHERE merchant_id = $1::uuid
		ORDER BY collected_at DESC
		LIMIT 200`, merchantID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]MerchantTransaction, 0)
	for rows.Next() {
		var t MerchantTransaction
		if err := rows.Scan(&t.ID, &t.Reference, &t.IdempotencyKey, &t.MerchantID, &t.ProviderCode, &t.ProviderReference,
			&t.GrossAmount, &t.FeeAmount, &t.NetAmount, &t.Currency, &t.Status, &t.JournalID, &t.Description, &t.CollectedAt, &t.SettledAt); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// --- Shared helpers ---

func provisionWalletTx(ctx context.Context, tx pgx.Tx, accountID, ownerID, tenantID, walletType, coaCode, currency string) (string, error) {
	var laID string
	err := tx.QueryRow(ctx, `
		INSERT INTO ledger.ledger_accounts (code, chart_account_code, name, currency, normal_balance, owner_user_id, tenant_id, is_system, allow_negative, status)
		VALUES ($1, $2, $3, $4, 'CREDIT', $5::uuid, $6::uuid, false, false, 'ACTIVE')
		RETURNING id::text`,
		fmt.Sprintf("LA-%s-%s-%s", coaCode, currency, strings.ToUpper(uuid.NewString()[:8])),
		coaCode, walletType+" Wallet ("+currency+")", currency, ownerID, tenantID).Scan(&laID)
	if err != nil {
		return "", mapPGError(err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO ledger.balance_projections (ledger_account_id, currency, normal_balance, allow_negative) VALUES ($1::uuid, $2, 'CREDIT', false)`, laID, currency); err != nil {
		return "", mapPGError(err)
	}
	var wID string
	err = tx.QueryRow(ctx, `
		INSERT INTO accounts.wallets (wallet_number, account_id, owner_user_id, tenant_id, ledger_account_id, wallet_type, currency, status)
		VALUES ($1, $2::uuid, $3::uuid, $4::uuid, $5::uuid, $6, $7, 'ACTIVE')
		RETURNING id::text`,
		generateNumber("WLT"), accountID, ownerID, tenantID, laID, walletType, currency).Scan(&wID)
	if err != nil {
		return "", mapPGError(err)
	}
	return wID, nil
}

type journalLeg struct {
	ledgerAccountID string
	side            string
	amount          int64
	desc            string
}

func postMultiLegJournalTx(ctx context.Context, tx pgx.Tx, actorID, tenantID, jrnType, currency, extRef, idemKey, desc string, legs []journalLeg) (string, error) {
	unique := make(map[string]struct{}, len(legs))
	for _, l := range legs {
		unique[l.ledgerAccountID] = struct{}{}
	}
	sorted := make([]string, 0, len(unique))
	for id := range unique {
		sorted = append(sorted, id)
	}
	sort.Strings(sorted)

	type lp struct {
		id            string
		normalBalance string
		allowNegative bool
		status        string
		posted        int64
		avail         int64
	}
	rows, err := tx.Query(ctx, `
		SELECT bp.ledger_account_id::text, bp.normal_balance, bp.allow_negative, la.status, bp.posted_balance, bp.available_balance
		FROM ledger.balance_projections bp
		JOIN ledger.ledger_accounts la ON la.id = bp.ledger_account_id
		WHERE bp.ledger_account_id = ANY($1::uuid[])
		ORDER BY bp.ledger_account_id ASC
		FOR UPDATE OF bp`, sorted)
	if err != nil {
		return "", mapPGError(err)
	}
	projs := make(map[string]*lp, len(sorted))
	for rows.Next() {
		var item lp
		if err := rows.Scan(&item.id, &item.normalBalance, &item.allowNegative, &item.status, &item.posted, &item.avail); err != nil {
			rows.Close()
			return "", err
		}
		if item.status != "ACTIVE" {
			rows.Close()
			return "", ErrConflict
		}
		projs[item.id] = &item
	}
	rows.Close()
	if len(projs) != len(sorted) {
		return "", ErrNotFound
	}

	runP := make(map[string]int64, len(sorted))
	runA := make(map[string]int64, len(sorted))
	for _, id := range sorted {
		runP[id] = projs[id].posted
		runA[id] = projs[id].avail
	}
	balAfter := make([]int64, len(legs))
	for i, l := range legs {
		a := projs[l.ledgerAccountID]
		delta := l.amount
		if l.side != a.normalBalance {
			delta = -l.amount
		}
		np, err := money.SafeAdd(runP[a.id], delta)
		if err != nil {
			return "", err
		}
		na, err := money.SafeAdd(runA[a.id], delta)
		if err != nil {
			return "", err
		}
		runP[a.id] = np
		runA[a.id] = na
		balAfter[i] = np
	}
	for _, id := range sorted {
		if !projs[id].allowNegative && (runP[id] < 0 || runA[id] < 0) {
			return "", ErrInsufficientFunds
		}
	}

	jrnRef := generateReference("JRN")
	var jID string
	var postedAt time.Time
	err = tx.QueryRow(ctx, `
		INSERT INTO ledger.journal_transactions
		    (reference, external_reference, journal_type, currency, status, description, idempotency_key, posted_by, tenant_id)
		VALUES ($1, nullif($2,''), $3, $4, 'POSTED', $5, nullif($6,''), nullif($7,'')::uuid, nullif($8,'')::uuid)
		RETURNING id::text, posted_at`,
		jrnRef, extRef, jrnType, currency, desc, idemKey, actorID, tenantID).Scan(&jID, &postedAt)
	if err != nil {
		return "", mapPGError(err)
	}
	for i, l := range legs {
		if _, err := tx.Exec(ctx, `
			INSERT INTO ledger.journal_entries (journal_id, entry_index, ledger_account_id, side, amount, currency, balance_after, description, posted_at)
			VALUES ($1::uuid, $2, $3::uuid, $4, $5, $6, $7, $8, $9)`,
			jID, int16(i), l.ledgerAccountID, l.side, l.amount, currency, balAfter[i], l.desc, postedAt); err != nil {
			return "", mapPGError(err)
		}
	}
	for _, id := range sorted {
		if _, err := tx.Exec(ctx, `
			UPDATE ledger.balance_projections
			SET posted_balance = $2, available_balance = $3, version = version + 1, last_journal_id = $4::uuid, updated_at = now()
			WHERE ledger_account_id = $1::uuid`, id, runP[id], runA[id], jID); err != nil {
			return "", mapPGError(err)
		}
	}
	_ = writeOutbox(ctx, tx, "journal", jID, "ledger.journal.posted", map[string]any{"journalId": jID, "reference": jrnRef, "externalReference": extRef})
	_ = writeAudit(ctx, tx, actorID, tenantID, "ledger.journal.posted", "journal", jID, map[string]any{"reference": jrnRef})
	return jID, nil
}

// ensureMerchantCollectAccess authorizes payment collection. Active merchant
// team members may collect, while non-members must hold merchant.collect in the
// merchant's tenant. Read-only or settlement roles cannot collect payments.
func (s *Service) ensureMerchantCollectAccess(ctx context.Context, p Principal, merchantID string) error {
	if p.UserID == "" {
		return ErrForbidden
	}
	var memberRole string
	err := s.db.QueryRow(ctx, `SELECT role FROM merchants.merchant_users WHERE merchant_id = $1::uuid AND user_id = $2::uuid AND status = 'ACTIVE'`, merchantID, p.UserID).Scan(&memberRole)
	if err == nil {
		return nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return mapPGError(err)
	}
	if s.auth == nil {
		return ErrForbidden
	}
	var targetTenantID string
	if err := s.db.QueryRow(ctx, `SELECT coalesce(tenant_id::text,'') FROM merchants.merchants WHERE id = $1::uuid`, merchantID).Scan(&targetTenantID); err != nil {
		return mapPGError(err)
	}
	return s.requirePermission(ctx, p, "merchant.collect", merchantID, "", targetTenantID)
}

func (s *Service) ensureMerchantAccess(ctx context.Context, p Principal, merchantID string, manage bool) error {
	if p.UserID == "" {
		return ErrForbidden
	}
	var memberRole string
	err := s.db.QueryRow(ctx, `SELECT role FROM merchants.merchant_users WHERE merchant_id = $1::uuid AND user_id = $2::uuid AND status = 'ACTIVE'`, merchantID, p.UserID).Scan(&memberRole)
	if err == nil {
		if !manage || memberRole == "OWNER" {
			return nil
		}
		return ErrForbidden
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return mapPGError(err)
	}
	if s.auth == nil {
		return ErrForbidden
	}
	var targetTenantID string
	if err := s.db.QueryRow(ctx, `SELECT coalesce(tenant_id::text,'') FROM merchants.merchants WHERE id = $1::uuid`, merchantID).Scan(&targetTenantID); err != nil {
		return mapPGError(err)
	}
	perm := "merchant.read"
	if manage {
		perm = "merchant.manage"
	}
	return s.requirePermission(ctx, p, perm, merchantID, "", targetTenantID)
}

func (s *Service) requirePermission(ctx context.Context, p Principal, perm, resourceID, ownerID, tenantID string) error {
	if p.UserID == "" {
		return ErrForbidden
	}
	if s.auth == nil {
		// Fail closed for tenant-scoped principals when no authorizer is wired;
		// only legacy unit/system principals without a tenant stay allowed.
		if p.TenantID != "" {
			return ErrForbidden
		}
		return nil
	}
	ok, err := s.auth.HasPermission(ctx, p, perm, resourceID, ownerID, tenantID)
	if err != nil {
		return err
	}
	if !ok {
		return ErrForbidden
	}
	return nil
}

func systemAccountIDTx(ctx context.Context, tx pgx.Tx, coaPrefix, currency string) (string, error) {
	var id string
	if err := tx.QueryRow(ctx, `SELECT id::text FROM ledger.ledger_accounts WHERE code = $1`, fmt.Sprintf("SYS-%s-%s", coaPrefix, currency)).Scan(&id); err != nil {
		return "", mapPGError(err)
	}
	return id, nil
}

func writeAudit(ctx context.Context, tx pgx.Tx, actorID, tenantID, eventType, resourceType, resourceID string, meta map[string]any) error {
	raw, _ := json.Marshal(meta)
	if meta == nil {
		raw = []byte("{}")
	}
	_, err := tx.Exec(ctx, `
		INSERT INTO audit.events (actor_user_id, tenant_id, event_type, resource_type, resource_id, metadata)
		VALUES (nullif($1,'')::uuid, nullif($2,'')::uuid, $3, $4, $5, $6::jsonb)`,
		actorID, tenantID, eventType, resourceType, resourceID, string(raw))
	return err
}

func writeOutbox(ctx context.Context, tx pgx.Tx, aggType, aggID, eventType string, payload any) error {
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `
		INSERT INTO platform.outbox_events (aggregate_type, aggregate_id, event_type, payload)
		VALUES ($1, $2, $3, $4::jsonb)`, aggType, aggID, eventType, string(raw))
	return err
}

func lockIdempotencyScope(ctx context.Context, tx pgx.Tx, scope, key string) error {
	h1, h2 := fnv.New32a(), fnv.New32a()
	_, _ = h1.Write([]byte(scope))
	_, _ = h2.Write([]byte(key))
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1::int, $2::int)`, int32(h1.Sum32()), int32(h2.Sum32()))
	return err
}

func checkIdempotency(ctx context.Context, tx pgx.Tx, scope, key string, reqHash []byte) ([]byte, bool, error) {
	var sh, sb []byte
	err := tx.QueryRow(ctx, `SELECT request_hash, response_body FROM platform.idempotency_records WHERE scope = $1 AND idempotency_key = $2`, scope, key).Scan(&sh, &sb)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	if string(sh) != string(reqHash) {
		return nil, false, ErrIdempotencyConflict
	}
	return sb, true, nil
}

func saveIdempotency(ctx context.Context, tx pgx.Tx, scope, key string, reqHash []byte, code int, body any, resourceID string) error {
	raw, err := json.Marshal(body)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `
		INSERT INTO platform.idempotency_records (scope, idempotency_key, request_hash, status, response_code, response_body, resource_id)
		VALUES ($1, $2, $3, 'COMPLETED', $4, $5::jsonb, nullif($6,'')::uuid)`,
		scope, key, reqHash, code, string(raw), resourceID)
	return err
}

func hashPayload(v any) ([]byte, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(raw)
	return sum[:], nil
}

func generateReference(prefix string) string {
	n, _ := rand.Int(rand.Reader, big.NewInt(1_000_000_000_000))
	return fmt.Sprintf("%s-%s-%012d", prefix, time.Now().UTC().Format("20060102"), n.Int64())
}

func generateNumber(prefix string) string {
	n, _ := rand.Int(rand.Reader, big.NewInt(1_000_000_000_000))
	return fmt.Sprintf("%s%012d", prefix, n.Int64())
}

func isValidUUID(s string) bool {
	_, err := uuid.Parse(strings.TrimSpace(s))
	return err == nil
}

func mapPGError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch pgErr.Code {
		case "23505":
			return fmt.Errorf("%w: %s", ErrConflict, pgErr.ConstraintName)
		case "23503":
			return fmt.Errorf("%w: %s", ErrInvalidInput, pgErr.ConstraintName)
		case "23514":
			if strings.Contains(pgErr.ConstraintName, "balance_projections") {
				return ErrInsufficientFunds
			}
			return fmt.Errorf("%w: %s", ErrInvalidInput, pgErr.ConstraintName)
		}
	}
	return err
}
