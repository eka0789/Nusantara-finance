-- Roll back Phase 6 Payment and Partner Integration cleanly without CASCADE.

DELETE FROM identity.role_permissions rp
USING identity.permissions p
WHERE rp.permission_id = p.id
  AND p.code IN ('payment.create', 'payment.read', 'payment.refund', 'settlement.manage', 'reconciliation.run');

DELETE FROM identity.permissions
WHERE code IN ('payment.create', 'payment.read', 'payment.refund', 'settlement.manage', 'reconciliation.run');

DROP TABLE IF EXISTS reconciliation.reconciliation_items;
DROP TABLE IF EXISTS reconciliation.reconciliation_runs;

DROP TABLE IF EXISTS settlement.settlement_items;
DROP TABLE IF EXISTS settlement.settlement_batches;

DROP TABLE IF EXISTS payments.dead_letter_events;
DROP TABLE IF EXISTS payments.provider_callbacks;
DROP TABLE IF EXISTS payments.virtual_accounts;
DROP TABLE IF EXISTS payments.qr_payments;
DROP TABLE IF EXISTS payments.payment_orders;
DROP TABLE IF EXISTS payments.payment_providers;
