-- Roll back Phase 4 Financial Core cleanly without CASCADE.
-- Schemas themselves belong to migration 000001.

DELETE FROM identity.role_permissions rp
USING identity.permissions p
WHERE rp.permission_id = p.id
  AND p.code IN (
      'account.create', 'account.read', 'account.manage',
      'wallet.create', 'wallet.read',
      'transfer.create',
      'ledger.read', 'ledger.post', 'ledger.reverse'
  );

DELETE FROM identity.permissions
WHERE code IN (
    'account.create', 'account.read', 'account.manage',
    'wallet.create', 'wallet.read',
    'transfer.create',
    'ledger.read', 'ledger.post', 'ledger.reverse'
);

DROP TABLE IF EXISTS platform.outbox_events;
DROP TABLE IF EXISTS platform.idempotency_records;

DROP TABLE IF EXISTS transactions.transfers;

DROP TABLE IF EXISTS accounts.wallets;
DROP TABLE IF EXISTS accounts.account_limits;
DROP TABLE IF EXISTS accounts.account_holders;
DROP TRIGGER IF EXISTS accounts_status_transition_guard ON accounts.accounts;
DROP FUNCTION IF EXISTS accounts.prevent_invalid_account_transition();
DROP TABLE IF EXISTS accounts.accounts;

DROP TRIGGER IF EXISTS balance_projections_require_journal ON ledger.balance_projections;
DROP FUNCTION IF EXISTS ledger.guard_balance_projection_update();
DROP TABLE IF EXISTS ledger.balance_projections;

DROP TRIGGER IF EXISTS journal_reversals_immutable ON ledger.journal_reversals;
DROP TABLE IF EXISTS ledger.journal_reversals;

DROP TRIGGER IF EXISTS journal_entries_balanced ON ledger.journal_entries;
DROP TRIGGER IF EXISTS journal_entries_immutable ON ledger.journal_entries;
DROP TABLE IF EXISTS ledger.journal_entries;

DROP TRIGGER IF EXISTS journal_transactions_balanced ON ledger.journal_transactions;
DROP TRIGGER IF EXISTS journal_transactions_immutable ON ledger.journal_transactions;
DROP TABLE IF EXISTS ledger.journal_transactions;

DROP FUNCTION IF EXISTS ledger.verify_journal_balanced();
DROP FUNCTION IF EXISTS ledger.prevent_journal_mutation();

DROP TABLE IF EXISTS ledger.ledger_accounts;
DROP TABLE IF EXISTS ledger.chart_of_accounts;
DROP TABLE IF EXISTS ledger.currencies;
