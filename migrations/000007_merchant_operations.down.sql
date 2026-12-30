-- Roll back Phase 7 Merchant Operations, Settlement, and Statement Reconciliation cleanly without CASCADE.

DELETE FROM identity.role_permissions rp
USING identity.permissions p
WHERE rp.permission_id = p.id
  AND p.code IN (
      'merchant.onboard', 'merchant.read', 'merchant.verify', 'merchant.manage',
      'merchant.collect', 'settlement.approve', 'reconciliation.manage'
  );

DELETE FROM identity.permissions
WHERE code IN (
    'merchant.onboard', 'merchant.read', 'merchant.verify', 'merchant.manage',
    'merchant.collect', 'settlement.approve', 'reconciliation.manage'
);

DROP TABLE IF EXISTS reconciliation.exceptions;
DROP TABLE IF EXISTS reconciliation.statement_reports;
DROP TABLE IF EXISTS reconciliation.provider_statement_lines;
DROP TABLE IF EXISTS reconciliation.provider_statements;

DROP TABLE IF EXISTS settlement.merchant_settlement_items;
DROP TRIGGER IF EXISTS merchant_settlement_batches_immutable_ref ON settlement.merchant_settlement_batches;
DROP FUNCTION IF EXISTS settlement.guard_merchant_settlement_immutability();
DROP TABLE IF EXISTS settlement.merchant_settlement_batches;
DROP TABLE IF EXISTS settlement.settlement_schedules;

DROP TABLE IF EXISTS merchants.merchant_transactions;
DROP TABLE IF EXISTS merchants.api_credentials;
DROP TABLE IF EXISTS merchants.merchant_users;
DROP TABLE IF EXISTS merchants.merchants;
