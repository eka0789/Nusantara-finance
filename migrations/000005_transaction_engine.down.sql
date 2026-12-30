-- Roll back Phase 5 Transaction and Transfer Engine cleanly without CASCADE.

DELETE FROM identity.role_permissions rp
USING identity.permissions p
WHERE rp.permission_id = p.id
  AND p.code IN (
      'transaction.create', 'transaction.read', 'transaction.authorize',
      'transaction.cancel', 'transaction.reverse', 'outbox.publish'
  );

DELETE FROM identity.permissions
WHERE code IN (
    'transaction.create', 'transaction.read', 'transaction.authorize',
    'transaction.cancel', 'transaction.reverse', 'outbox.publish'
);

DROP TRIGGER IF EXISTS transaction_state_history_immutable ON transactions.transaction_state_history;
DROP FUNCTION IF EXISTS transactions.prevent_state_history_mutation();
DROP TABLE IF EXISTS transactions.transaction_state_history;

DROP TRIGGER IF EXISTS transactions_state_transition_guard ON transactions.transactions;
DROP FUNCTION IF EXISTS transactions.prevent_invalid_transaction_transition();
DROP TABLE IF EXISTS transactions.transactions;

DROP TABLE IF EXISTS transactions.fee_schedules;
