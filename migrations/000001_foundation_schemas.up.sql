-- Phase 1 foundation: create schema boundaries for the modular monolith.
-- Tables are added only by the phase that owns and uses them.
-- PostgreSQL 16 provides gen_random_uuid() without an extension.

CREATE SCHEMA IF NOT EXISTS platform;
CREATE SCHEMA IF NOT EXISTS identity;
CREATE SCHEMA IF NOT EXISTS customers;
CREATE SCHEMA IF NOT EXISTS accounts;
CREATE SCHEMA IF NOT EXISTS ledger;
CREATE SCHEMA IF NOT EXISTS transactions;
CREATE SCHEMA IF NOT EXISTS payments;
CREATE SCHEMA IF NOT EXISTS merchants;
CREATE SCHEMA IF NOT EXISTS lending;
CREATE SCHEMA IF NOT EXISTS settlement;
CREATE SCHEMA IF NOT EXISTS reconciliation;
CREATE SCHEMA IF NOT EXISTS risk;
CREATE SCHEMA IF NOT EXISTS compliance;
CREATE SCHEMA IF NOT EXISTS audit;
CREATE SCHEMA IF NOT EXISTS notifications;
CREATE SCHEMA IF NOT EXISTS administration;

COMMENT ON SCHEMA platform IS 'Cross-cutting platform records such as outbox and idempotency';
COMMENT ON SCHEMA identity IS 'Authentication, sessions, devices, roles, and permissions';
COMMENT ON SCHEMA customers IS 'Customer profiles, addresses, KYC records, and consents';
COMMENT ON SCHEMA accounts IS 'Accounts, wallets, limits, and account holders';
COMMENT ON SCHEMA ledger IS 'Double-entry chart of accounts, journals, entries, and balances';
COMMENT ON SCHEMA transactions IS 'Financial transactions, transfers, and idempotency records';
COMMENT ON SCHEMA payments IS 'Payment orders, providers, callbacks, virtual accounts, and QR payments';
COMMENT ON SCHEMA merchants IS 'Merchant tenants, users, and merchant transactions';
COMMENT ON SCHEMA lending IS 'Loan applications, loans, installments, and repayments';
COMMENT ON SCHEMA settlement IS 'Settlement batches and items';
COMMENT ON SCHEMA reconciliation IS 'Reconciliation runs and items';
COMMENT ON SCHEMA risk IS 'Risk events, cases, and rules';
COMMENT ON SCHEMA compliance IS 'Screening cases and suspicious activity reports';
COMMENT ON SCHEMA audit IS 'Append-only audit logs';
COMMENT ON SCHEMA notifications IS 'Notification delivery logs';
COMMENT ON SCHEMA administration IS 'Administrative configuration and maker-checker records';
