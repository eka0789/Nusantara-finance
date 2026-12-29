-- ============================================================================
-- Nusantara Finance — Phase 4 Financial Core: Production SQL Query Reference
-- PostgreSQL 16 (System of Record — Redis is never used for financial state)
-- ============================================================================

-- ----------------------------------------------------------------------------
-- 1. DETERMINISTIC ROW LOCKING (Deadlock-Free Lock Hierarchy)
-- Lock order across all transactions:
--   1) pg_advisory_xact_lock(hash(scope), hash(idempotency_key))
--   2) accounts.accounts       ORDER BY id ASC FOR UPDATE
--   3) accounts.wallets        ORDER BY id ASC FOR UPDATE OF w
--   4) ledger.balance_projections ORDER BY ledger_account_id ASC FOR UPDATE
-- ----------------------------------------------------------------------------

-- Lock accounts in deterministic UUID order:
SELECT id
FROM accounts.accounts
WHERE id = ANY($1::uuid[])
ORDER BY id ASC
FOR UPDATE;

-- Lock wallets in deterministic UUID order:
SELECT w.id::text, w.account_id::text, w.owner_user_id::text, coalesce(w.tenant_id::text,''),
       w.ledger_account_id::text, trim(w.currency), w.status, a.status
FROM accounts.wallets w
JOIN accounts.accounts a ON a.id = w.account_id
WHERE w.id = ANY($1::uuid[])
ORDER BY w.id ASC
FOR UPDATE OF w;

-- Lock ledger balance projections in deterministic UUID order:
SELECT bp.ledger_account_id::text, trim(bp.currency), bp.normal_balance, bp.allow_negative,
       la.status, bp.posted_balance, bp.available_balance, bp.version
FROM ledger.balance_projections bp
JOIN ledger.ledger_accounts la ON la.id = bp.ledger_account_id
WHERE bp.ledger_account_id = ANY($1::uuid[])
ORDER BY bp.ledger_account_id ASC
FOR UPDATE;

-- ----------------------------------------------------------------------------
-- 2. ACCOUNT LIMITS ENFORCEMENT (Inside the same posting transaction)
-- ----------------------------------------------------------------------------

-- Compute current-day and current-month cumulative debits for an account:
SELECT
    COALESCE(SUM(CASE WHEN je.posted_at >= date_trunc('day', now()) THEN je.amount ELSE 0 END), 0) AS daily_debit_used,
    COALESCE(SUM(CASE WHEN je.posted_at >= date_trunc('month', now()) THEN je.amount ELSE 0 END), 0) AS monthly_debit_used
FROM ledger.journal_entries je
JOIN accounts.wallets w ON w.ledger_account_id = je.ledger_account_id
WHERE w.account_id = $1::uuid
  AND je.side = 'DEBIT'
  AND je.posted_at >= date_trunc('month', now());

-- Compute current-day cumulative credits for an account:
SELECT COALESCE(SUM(je.amount), 0) AS daily_credit_used
FROM ledger.journal_entries je
JOIN accounts.wallets w ON w.ledger_account_id = je.ledger_account_id
WHERE w.account_id = $1::uuid
  AND je.side = 'CREDIT'
  AND je.posted_at >= date_trunc('day', now());

-- ----------------------------------------------------------------------------
-- 3. WALLET BALANCE: Projection vs Ledger-Derived Reconciliation
-- ----------------------------------------------------------------------------

-- Read projected balance and compute live ledger-derived balance:
SELECT
    w.id::text AS wallet_id,
    w.ledger_account_id::text,
    trim(w.currency) AS currency,
    bp.available_balance,
    bp.posted_balance,
    bp.version,
    COALESCE((
        SELECT SUM(CASE WHEN je.side = bp.normal_balance THEN je.amount ELSE -je.amount END)
        FROM ledger.journal_entries je
        WHERE je.ledger_account_id = w.ledger_account_id
    ), 0) AS ledger_derived_balance
FROM accounts.wallets w
JOIN ledger.balance_projections bp ON bp.ledger_account_id = w.ledger_account_id
WHERE w.id = $1::uuid;

-- ----------------------------------------------------------------------------
-- 4. ACCOUNT STATEMENT (Period-Bounded Ledger-Derived)
-- ----------------------------------------------------------------------------

-- Opening balance strictly before statement start timestamp ($3):
SELECT COALESCE(SUM(CASE WHEN je.side = la.normal_balance THEN je.amount ELSE -je.amount END), 0) AS opening_balance
FROM ledger.journal_entries je
JOIN ledger.ledger_accounts la ON la.id = je.ledger_account_id
JOIN accounts.wallets w ON w.ledger_account_id = la.id
WHERE w.account_id = $1::uuid
  AND ($2 = '' OR w.id = nullif($2,'')::uuid)
  AND je.posted_at < $3;

-- Ordered statement line items within [from ($3), to ($4)]:
SELECT jt.id::text AS journal_id,
       jt.reference AS journal_reference,
       coalesce(jt.external_reference, '') AS external_reference,
       jt.journal_type,
       w.id::text AS wallet_id,
       je.ledger_account_id::text,
       je.side,
       je.amount,
       CASE WHEN je.side = la.normal_balance THEN je.amount ELSE -je.amount END AS signed_delta,
       je.balance_after,
       coalesce(nullif(je.description, ''), jt.description) AS description,
       je.posted_at
FROM ledger.journal_entries je
JOIN ledger.journal_transactions jt ON jt.id = je.journal_id
JOIN ledger.ledger_accounts la ON la.id = je.ledger_account_id
JOIN accounts.wallets w ON w.ledger_account_id = la.id
WHERE w.account_id = $1::uuid
  AND ($2 = '' OR w.id = nullif($2,'')::uuid)
  AND je.posted_at >= $3
  AND je.posted_at <= $4
ORDER BY je.posted_at ASC, je.id ASC;

-- ----------------------------------------------------------------------------
-- 5. FINANCIAL INVARIANT VERIFICATION QUERIES (Reconciliation & Audit)
-- Every query below MUST return 0 rows / count = 0 in a healthy ledger.
-- ----------------------------------------------------------------------------

-- Invariant A: Every posted journal has >= 2 entries and SUM(DEBIT) = SUM(CREDIT) > 0.
SELECT jt.id, jt.reference,
       COUNT(je.id) AS entry_count,
       COALESCE(SUM(CASE WHEN je.side = 'DEBIT' THEN je.amount ELSE 0 END), 0) AS debit_sum,
       COALESCE(SUM(CASE WHEN je.side = 'CREDIT' THEN je.amount ELSE 0 END), 0) AS credit_sum
FROM ledger.journal_transactions jt
LEFT JOIN ledger.journal_entries je ON je.journal_id = jt.id
GROUP BY jt.id, jt.reference
HAVING COUNT(je.id) < 2
    OR COALESCE(SUM(CASE WHEN je.side = 'DEBIT' THEN je.amount ELSE 0 END), 0) <= 0
    OR COALESCE(SUM(CASE WHEN je.side = 'DEBIT' THEN je.amount ELSE 0 END), 0)
       <> COALESCE(SUM(CASE WHEN je.side = 'CREDIT' THEN je.amount ELSE 0 END), 0);

-- Invariant B: Global trial balance per currency (SUM(DEBIT) = SUM(CREDIT)).
SELECT currency,
       COALESCE(SUM(CASE WHEN side = 'DEBIT' THEN amount ELSE 0 END), 0) AS total_debits,
       COALESCE(SUM(CASE WHEN side = 'CREDIT' THEN amount ELSE 0 END), 0) AS total_credits
FROM ledger.journal_entries
GROUP BY currency
HAVING COALESCE(SUM(CASE WHEN side = 'DEBIT' THEN amount ELSE 0 END), 0)
       <> COALESCE(SUM(CASE WHEN side = 'CREDIT' THEN amount ELSE 0 END), 0);

-- Invariant C: Every balance projection equals its ledger-derived entry sum.
SELECT bp.ledger_account_id, bp.posted_balance, bp.available_balance,
       COALESCE(d.derived_balance, 0) AS derived_balance
FROM ledger.balance_projections bp
LEFT JOIN (
    SELECT je.ledger_account_id,
           COALESCE(SUM(CASE WHEN je.side = la.normal_balance THEN je.amount ELSE -je.amount END), 0) AS derived_balance
    FROM ledger.journal_entries je
    JOIN ledger.ledger_accounts la ON la.id = je.ledger_account_id
    GROUP BY je.ledger_account_id
) d ON d.ledger_account_id = bp.ledger_account_id
WHERE bp.posted_balance <> COALESCE(d.derived_balance, 0)
   OR bp.available_balance <> COALESCE(d.derived_balance, 0);

-- Invariant D: Zero negative balances on non-negative (customer liability) accounts.
SELECT ledger_account_id, currency, posted_balance, available_balance
FROM ledger.balance_projections
WHERE allow_negative = false
  AND (posted_balance < 0 OR available_balance < 0);

-- Invariant E: Every posted journal has an outbox event and an audit event.
SELECT jt.id, jt.reference
FROM ledger.journal_transactions jt
WHERE NOT EXISTS (
    SELECT 1 FROM platform.outbox_events oe
    WHERE oe.aggregate_type = 'journal' AND oe.aggregate_id = jt.id::text
)
   OR NOT EXISTS (
    SELECT 1 FROM audit.events ae
    WHERE ae.resource_type = 'journal' AND ae.resource_id = jt.id::text
);
