-- RESTRICT is deliberate: rollback must fail instead of silently deleting
-- tables that belong to a later migration. Roll those migrations back first.
DROP SCHEMA IF EXISTS administration;
DROP SCHEMA IF EXISTS notifications;
DROP SCHEMA IF EXISTS audit;
DROP SCHEMA IF EXISTS compliance;
DROP SCHEMA IF EXISTS risk;
DROP SCHEMA IF EXISTS reconciliation;
DROP SCHEMA IF EXISTS settlement;
DROP SCHEMA IF EXISTS lending;
DROP SCHEMA IF EXISTS merchants;
DROP SCHEMA IF EXISTS payments;
DROP SCHEMA IF EXISTS transactions;
DROP SCHEMA IF EXISTS ledger;
DROP SCHEMA IF EXISTS accounts;
DROP SCHEMA IF EXISTS customers;
DROP SCHEMA IF EXISTS identity;
DROP SCHEMA IF EXISTS platform;
