-- Remove this migration's permissions first (FK from role_permissions),
-- then its tables. The `customers` schema itself belongs to migration
-- 000001 and is dropped by that migration's rollback.
DELETE FROM identity.role_permissions rp USING identity.permissions p
WHERE rp.permission_id = p.id
  AND p.code IN ('customer.profile.read','customer.profile.update','kyc.review','kyc.document.read','customer.risk.classify');
DELETE FROM identity.permissions
WHERE code IN ('customer.profile.read','customer.profile.update','kyc.review','kyc.document.read','customer.risk.classify');

DROP TABLE IF EXISTS customers.kyc_history;
DROP TABLE IF EXISTS customers.consents;
DROP TABLE IF EXISTS customers.documents;
DROP TABLE IF EXISTS customers.kyc_cases;
DROP TABLE IF EXISTS customers.addresses;
DROP TABLE IF EXISTS customers.profiles;
DROP FUNCTION IF EXISTS customers.prevent_invalid_kyc_transition();
DROP FUNCTION IF EXISTS customers.prevent_kyc_history_mutation();
