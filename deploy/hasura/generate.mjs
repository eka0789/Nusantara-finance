#!/usr/bin/env node
// Generates the Hasura GraphQL Engine metadata for the Nusantara Finance layer.
//
// The permission matrix lives in this file so it can be reviewed like code:
// every table, column allow-list, row filter, relationship, Action and Event
// Trigger is declared once and the deterministic metadata/ tree is derived from
// it. Run `node deploy/hasura/generate.mjs` after editing; pass `--check` to
// verify the committed metadata matches the generator (used in CI).
//
// Design rules enforced here:
//   * GraphQL is a read model. Tables are SELECT-only; every mutation is an
//     Action handled by the Go API so ledger invariants, maker-checker and
//     session revocation stay in one place.
//   * Sensitive columns (password hashes, encrypted PII, storage keys, IP
//     hashes, raw provider payloads, SAR narratives for auditors) are never
//     granted to any role.
//   * Customer and merchant roles are row-filtered to their own data. Staff
//     roles are cross-tenant operators, matching the Go RBAC seed.
//   * Two Hasura roles are infrastructure-only: `anonymous` (Actions only,
//     no table is granted) and `admin`/`super_admin` (read-only, no writes).

import fs from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";

const HERE = path.dirname(fileURLToPath(import.meta.url));
const METADATA = path.join(HERE, "metadata");
const SOURCE = "default";

const USER = "X-Hasura-User-Id";
const selfFilter = (column = "user_id") => ({ [column]: { _eq: USER } });

const STAFF = [
  "support_agent", "kyc_analyst", "operations", "finance", "risk_analyst",
  "compliance_officer", "branch_manager", "auditor", "platform_admin", "super_admin",
];
const ADMIN = ["platform_admin", "super_admin"];
const AUDIT_ADMIN = ["auditor", "platform_admin", "super_admin"];
const OPS_FIN = ["operations", "finance"];
const FIN_AUDIT = ["finance", "auditor", "platform_admin", "super_admin"];
const BACKOFFICE = ["support_agent", "operations", "finance", "branch_manager", "auditor", "platform_admin", "super_admin"];
const RISK_COMPLIANCE = ["risk_analyst", "compliance_officer", "auditor", "platform_admin", "super_admin"];
const RISK_ONLY = ["risk_analyst", "compliance_officer", "platform_admin", "super_admin"];
const ALL_AUTHENTICATED = ["customer", "merchant", ...STAFF];

// Tracked tables and the columns that must never leave PostgreSQL. A table not
// listed here is not tracked by Hasura at all (identity secrets, refresh
// tokens, API credentials, dead-letter payloads, idempotency records, ...).
const TABLES = {
  "identity.users": {
    hidden: ["password_hash", "email_normalized"],
    rules: [
      { roles: ADMIN, columns: "visible" },
      { roles: ["auditor"], columns: ["id", "tenant_id", "email", "status", "mfa_enabled", "locked_until", "password_changed_at", "version", "created_at", "updated_at"] },
      { roles: ["support_agent"], columns: ["id", "tenant_id", "email", "status", "mfa_enabled", "created_at"] },
    ],
  },
  "identity.tenants": { roles: ADMIN, columns: "all" },
  "identity.roles": {
    rules: [
      { roles: AUDIT_ADMIN, columns: "all" },
      { roles: ["support_agent"], columns: ["id", "code", "name"] },
    ],
  },
  "identity.permissions": { roles: AUDIT_ADMIN, columns: "all" },
  "identity.role_permissions": { roles: AUDIT_ADMIN, columns: "all" },
  "identity.user_roles": {
    rules: [
      { roles: AUDIT_ADMIN, columns: "all" },
      { roles: ALL_AUTHENTICATED.filter((r) => !AUDIT_ADMIN.includes(r)), columns: "all", filter: selfFilter() },
    ],
  },
  "identity.sessions": {
    hidden: ["ip_hash", "user_agent_hash", "device_id"],
    rules: [
      { roles: AUDIT_ADMIN, columns: "visible" },
      { roles: ALL_AUTHENTICATED.filter((r) => !AUDIT_ADMIN.includes(r)), columns: "visible", filter: selfFilter() },
    ],
  },

  "customers.profiles": {
    hidden: ["full_name_ciphertext", "date_of_birth_ciphertext", "identity_number_ciphertext", "identity_number_hash"],
    rules: [
      { roles: ["customer", "merchant"], columns: "visible", filter: selfFilter("user_id") },
      { roles: ["support_agent", "operations", "branch_manager"], columns: ["user_id", "tenant_id", "identity_number_last4", "risk_classification", "kyc_status", "version", "created_at", "updated_at"] },
      { roles: ["kyc_analyst", "risk_analyst", "compliance_officer", ...AUDIT_ADMIN], columns: "visible" },
    ],
  },
  "customers.addresses": {
    hidden: ["address_ciphertext"],
    rules: [
      { roles: ["customer", "merchant"], columns: "visible", filter: selfFilter() },
      { roles: ["support_agent", "kyc_analyst", "branch_manager", "compliance_officer", ...AUDIT_ADMIN], columns: "visible" },
    ],
  },
  "customers.kyc_cases": {
    rules: [
      { roles: ["customer", "merchant"], columns: "all", filter: selfFilter() },
      { roles: ["support_agent", "kyc_analyst", "operations", "risk_analyst", "compliance_officer", "branch_manager", ...AUDIT_ADMIN], columns: "all" },
    ],
  },
  "customers.kyc_history": {
    rules: [
      { roles: ["customer", "merchant"], columns: "all", filter: selfFilter() },
      { roles: ["support_agent", "kyc_analyst", "risk_analyst", "compliance_officer", "branch_manager", ...AUDIT_ADMIN], columns: "all" },
    ],
  },
  "customers.documents": {
    hidden: ["object_key"],
    rules: [
      { roles: ["customer", "merchant"], columns: "visible", filter: selfFilter() },
      { roles: ["support_agent", "kyc_analyst", "compliance_officer", "branch_manager", ...AUDIT_ADMIN], columns: "visible" },
    ],
  },
  "customers.consents": {
    hidden: ["ip_hash"],
    rules: [
      { roles: ["customer", "merchant"], columns: "visible", filter: selfFilter() },
      { roles: ["kyc_analyst", "compliance_officer", "branch_manager", ...AUDIT_ADMIN], columns: "visible" },
    ],
  },

  "accounts.accounts": {
    rules: [
      { roles: ["customer", "merchant"], columns: "all", filter: selfFilter("owner_user_id") },
      { roles: ["support_agent", "operations", "finance", "risk_analyst", "compliance_officer", "branch_manager", ...AUDIT_ADMIN], columns: "all" },
    ],
  },
  "accounts.wallets": {
    rules: [
      { roles: ["customer", "merchant"], columns: "all", filter: selfFilter("owner_user_id") },
      { roles: ["support_agent", "operations", "finance", "risk_analyst", "compliance_officer", "branch_manager", ...AUDIT_ADMIN], columns: "all" },
    ],
  },
  "accounts.account_holders": {
    rules: [
      { roles: ["customer", "merchant"], columns: "all", filter: selfFilter() },
      { roles: ["support_agent", "operations", "finance", "risk_analyst", "compliance_officer", "branch_manager", ...AUDIT_ADMIN], columns: "all" },
    ],
  },
  "accounts.account_limits": {
    roles: ["operations", "finance", "risk_analyst", "compliance_officer", "branch_manager", ...AUDIT_ADMIN], columns: "all",
  },

  "transactions.transactions": {
    rules: [
      { roles: ["customer", "merchant"], columns: "all", filter: selfFilter("initiated_by") },
      { roles: ["support_agent", "operations", "finance", "risk_analyst", "compliance_officer", "branch_manager", ...AUDIT_ADMIN], columns: "all" },
    ],
  },
  "transactions.transaction_state_history": {
    rules: [
      { roles: ["customer", "merchant"], columns: "all", filter: { transaction: { initiated_by: { _eq: USER } } } },
      { roles: ["support_agent", "operations", "finance", "risk_analyst", "compliance_officer", "branch_manager", ...AUDIT_ADMIN], columns: "all" },
    ],
  },
  "transactions.transfers": {
    rules: [
      { roles: ["customer", "merchant"], columns: "all", filter: selfFilter("initiated_by") },
      { roles: ["support_agent", "operations", "finance", "risk_analyst", "compliance_officer", "branch_manager", ...AUDIT_ADMIN], columns: "all" },
    ],
  },
  "transactions.fee_schedules": {
    roles: ["customer", "merchant", "support_agent", "operations", "finance", "branch_manager", ...AUDIT_ADMIN], columns: "all",
  },

  "ledger.currencies": { roles: ["customer", "merchant", ...STAFF], columns: "all" },
  "ledger.chart_of_accounts": { roles: ["operations", ...FIN_AUDIT], columns: "all" },
  "ledger.ledger_accounts": {
    rules: [
      { roles: ["customer", "merchant"], columns: "all", filter: selfFilter("owner_user_id") },
      { roles: ["operations", "compliance_officer", ...FIN_AUDIT], columns: "all" },
    ],
  },
  "ledger.journal_transactions": { roles: ["compliance_officer", ...FIN_AUDIT], columns: "all" },
  "ledger.journal_entries": { roles: ["compliance_officer", ...FIN_AUDIT], columns: "all" },
  "ledger.journal_reversals": { roles: ["compliance_officer", ...FIN_AUDIT], columns: "all" },
  "ledger.balance_projections": { roles: ["operations", ...FIN_AUDIT], columns: "all" },

  "payments.payment_orders": {
    rules: [
      { roles: ["customer"], columns: "all", filter: selfFilter("initiated_by") },
      { roles: ["merchant"], columns: "all", filter: selfFilter("initiated_by") },
      { roles: ["support_agent", "operations", "finance", "risk_analyst", "compliance_officer", "branch_manager", ...AUDIT_ADMIN], columns: "all" },
    ],
  },
  "payments.payment_providers": { roles: ["operations", "finance", ...AUDIT_ADMIN], columns: "all" },
  "payments.qr_payments": { roles: ["support_agent", "operations", "finance", "branch_manager", ...AUDIT_ADMIN], columns: "all" },
  "payments.virtual_accounts": {
    rules: [
      { roles: ["customer"], columns: "all", filter: { order: { initiated_by: { _eq: USER } } } },
      { roles: ["merchant"], columns: "all", filter: { order: { initiated_by: { _eq: USER } } } },
      { roles: ["support_agent", "operations", "finance", "branch_manager", ...AUDIT_ADMIN], columns: "all" },
    ],
  },
  "payments.provider_callbacks": {
    hidden: ["payload", "last_error"],
    roles: ["operations", "finance", "compliance_officer", ...AUDIT_ADMIN], columns: "visible",
  },

  "merchants.merchants": {
    rules: [
      { roles: ["customer", "merchant"], columns: "all", filter: selfFilter("owner_user_id") },
      { roles: ["support_agent", "operations", "finance", "risk_analyst", "compliance_officer", "branch_manager", ...AUDIT_ADMIN], columns: "all" },
    ],
  },
  "merchants.merchant_users": {
    rules: [
      { roles: ["customer", "merchant"], columns: "all", filter: selfFilter("user_id") },
      { roles: ["support_agent", "operations", "compliance_officer", "branch_manager", ...AUDIT_ADMIN], columns: "all" },
    ],
  },
  "merchants.merchant_transactions": {
    rules: [
      { roles: ["customer"], columns: "all", filter: { merchant: { owner_user_id: { _eq: USER } } } },
      { roles: ["merchant"], columns: "all", filter: { merchant: { merchant_users: { user_id: { _eq: USER } } } } },
      { roles: ["support_agent", "operations", "finance", "risk_analyst", "compliance_officer", "branch_manager", ...AUDIT_ADMIN], columns: "all" },
    ],
  },

  "settlement.merchant_settlement_batches": {
    rules: [
      { roles: ["customer"], columns: "all", filter: { merchant: { owner_user_id: { _eq: USER } } } },
      { roles: ["merchant"], columns: "all", filter: { merchant: { merchant_users: { user_id: { _eq: USER } } } } },
      { roles: ["operations", "finance", "compliance_officer", "branch_manager", ...AUDIT_ADMIN], columns: "all" },
    ],
  },
  "settlement.merchant_settlement_items": {
    rules: [
      { roles: ["customer"], columns: "all", filter: { batch: { merchant: { owner_user_id: { _eq: USER } } } } },
      { roles: ["merchant"], columns: "all", filter: { batch: { merchant: { merchant_users: { user_id: { _eq: USER } } } } } },
      { roles: ["operations", "finance", "branch_manager", ...AUDIT_ADMIN], columns: "all" },
    ],
  },
  "settlement.settlement_schedules": {
    rules: [
      { roles: ["customer"], columns: "all", filter: { merchant: { owner_user_id: { _eq: USER } } } },
      { roles: ["merchant"], columns: "all", filter: { merchant: { merchant_users: { user_id: { _eq: USER } } } } },
      { roles: ["operations", "finance", "branch_manager", ...AUDIT_ADMIN], columns: "all" },
    ],
  },
  "settlement.settlement_batches": { roles: [...FIN_AUDIT], columns: "all" },
  "settlement.settlement_items": { roles: [...FIN_AUDIT], columns: "all" },

  "reconciliation.provider_statements": { roles: [...FIN_AUDIT], columns: "all" },
  "reconciliation.provider_statement_lines": { roles: [...FIN_AUDIT], columns: "all" },
  "reconciliation.statement_reports": { roles: [...FIN_AUDIT], columns: "all" },
  "reconciliation.reconciliation_runs": { roles: [...FIN_AUDIT], columns: "all" },
  "reconciliation.reconciliation_items": { roles: [...FIN_AUDIT], columns: "all" },
  "reconciliation.exceptions": { roles: ["compliance_officer", "branch_manager", ...FIN_AUDIT], columns: "all" },

  "risk.risk_rules": { roles: RISK_COMPLIANCE, columns: "all" },
  "risk.risk_events": { hidden: ["device_id"], roles: RISK_COMPLIANCE, columns: "visible" },
  "risk.risk_decisions": { roles: RISK_COMPLIANCE, columns: "all" },
  "risk.alerts": { roles: [...RISK_COMPLIANCE, "branch_manager"], columns: "all" },
  "risk.risk_cases": { roles: RISK_COMPLIANCE, columns: "all" },

  "compliance.screening_cases": { roles: [...RISK_ONLY, "auditor"], columns: "all" },
  "compliance.suspicious_activity_reports": {
    hidden: ["payload_sha256", "adapter_code", "adapter_version", "schema_version"],
    rules: [
      { roles: ["compliance_officer", "platform_admin", "super_admin"], columns: "visible" },
      { roles: ["auditor"], columns: ["id", "report_number", "screening_case_id", "user_id", "tenant_id", "suspicious_amount", "currency", "status", "maker_user_id", "checker_user_id", "submission_reference", "submitted_at", "created_at", "updated_at"] },
    ],
  },

  "administration.approvals": { roles: ["compliance_officer", ...AUDIT_ADMIN], columns: "all" },
  "audit.events": { hidden: ["ip_hash"], roles: ["compliance_officer", ...AUDIT_ADMIN], columns: "visible" },
  "platform.outbox_events": { roles: AUDIT_ADMIN, columns: "all" },
  "platform.event_trigger_deliveries": { roles: AUDIT_ADMIN, columns: "all" },
};

// Columns that must exist in the database; asserted against information_schema
// so a rename cannot silently widen a column allow-list or a "visible" grant.
const COLUMNS = {
  "identity.users": ["id", "tenant_id", "email", "email_normalized", "password_hash", "status", "failed_login_count", "locked_until", "password_changed_at", "mfa_enabled", "version", "created_at", "updated_at"],
  "identity.tenants": ["id", "slug", "name", "status", "created_at"],
  "identity.roles": ["id", "code", "name", "description", "system_role", "created_at"],
  "identity.permissions": ["id", "code", "description", "resource_type", "action", "created_at"],
  "identity.role_permissions": ["role_id", "permission_id"],
  "identity.user_roles": ["id", "user_id", "role_id", "tenant_id", "granted_by", "granted_at", "expires_at"],
  "identity.sessions": ["id", "user_id", "tenant_id", "device_id", "created_at", "last_seen_at", "expires_at", "revoked_at", "revoke_reason", "ip_hash", "user_agent_hash"],
  "customers.profiles": ["user_id", "tenant_id", "full_name_ciphertext", "date_of_birth_ciphertext", "identity_number_ciphertext", "identity_number_hash", "identity_number_last4", "risk_classification", "kyc_status", "version", "created_at", "updated_at"],
  "customers.addresses": ["id", "user_id", "tenant_id", "label", "address_ciphertext", "created_at", "updated_at"],
  "customers.kyc_cases": ["id", "user_id", "tenant_id", "status", "provider", "provider_reference", "submitted_at", "decided_at", "expires_at", "reviewer_user_id", "review_reason", "created_at", "updated_at"],
  "customers.kyc_history": ["id", "case_id", "user_id", "tenant_id", "actor_user_id", "from_status", "to_status", "reason", "metadata", "created_at"],
  "customers.documents": ["id", "case_id", "user_id", "tenant_id", "kind", "object_key", "content_type", "size_bytes", "sha256", "scan_status", "uploaded_at", "scanned_at"],
  "customers.consents": ["id", "user_id", "tenant_id", "purpose", "version", "granted", "recorded_at", "ip_hash"],
  "accounts.accounts": ["id", "account_number", "owner_user_id", "tenant_id", "account_type", "currency", "status", "freeze_reason", "frozen_at", "frozen_by", "closure_reason", "closure_requested_at", "closure_requested_by", "closed_at", "closed_by", "version", "created_at", "updated_at"],
  "accounts.wallets": ["id", "wallet_number", "account_id", "owner_user_id", "tenant_id", "ledger_account_id", "wallet_type", "currency", "status", "created_at", "updated_at"],
  "accounts.account_holders": ["id", "account_id", "user_id", "role", "created_at"],
  "accounts.account_limits": ["account_id", "currency", "single_debit_limit", "daily_debit_limit", "monthly_debit_limit", "daily_credit_limit", "max_balance_limit", "updated_by", "updated_at"],
  "transactions.transactions": ["id", "reference", "idempotency_key", "transaction_type", "status", "source_account_id", "destination_account_id", "source_wallet_id", "destination_wallet_id", "amount", "fee_amount", "total_debit_amount", "currency", "journal_id", "reversal_journal_id", "description", "failure_code", "failure_reason", "initiated_by", "authorized_by", "tenant_id", "metadata", "version", "created_at", "updated_at", "completed_at"],
  "transactions.transaction_state_history": ["id", "transaction_id", "from_status", "to_status", "actor_user_id", "reason", "metadata", "created_at"],
  "transactions.transfers": ["id", "reference", "source_wallet_id", "destination_wallet_id", "amount", "currency", "journal_id", "idempotency_key", "status", "description", "initiated_by", "tenant_id", "created_at"],
  "transactions.fee_schedules": ["id", "transaction_type", "currency", "fee_mode", "fixed_fee", "bps", "min_fee", "max_fee", "active", "created_at", "updated_at"],
  "ledger.currencies": ["code", "name", "minor_unit_precision", "active", "created_at"],
  "ledger.chart_of_accounts": ["id", "code", "name", "category", "normal_balance", "parent_code", "is_system", "allow_negative", "active", "created_at"],
  "ledger.ledger_accounts": ["id", "code", "chart_account_code", "name", "currency", "normal_balance", "owner_user_id", "tenant_id", "is_system", "allow_negative", "status", "created_at", "updated_at"],
  "ledger.journal_transactions": ["id", "reference", "external_reference", "journal_type", "currency", "status", "description", "idempotency_key", "reversal_of_id", "posted_by", "tenant_id", "effective_at", "posted_at", "metadata"],
  "ledger.journal_entries": ["id", "journal_id", "entry_index", "ledger_account_id", "side", "amount", "currency", "balance_after", "description", "posted_at"],
  "ledger.journal_reversals": ["original_journal_id", "reversal_journal_id", "reason", "reversed_by", "created_at"],
  "ledger.balance_projections": ["ledger_account_id", "currency", "normal_balance", "allow_negative", "posted_balance", "available_balance", "pending_debit", "pending_credit", "version", "last_journal_id", "updated_at"],
  "payments.payment_orders": ["id", "reference", "idempotency_key", "order_type", "direction", "provider_code", "provider_reference", "account_id", "wallet_id", "amount", "fee_amount", "currency", "status", "journal_id", "compensation_journal_id", "refund_of_order_id", "destination_details", "failure_code", "failure_reason", "initiated_by", "tenant_id", "expires_at", "settled_at", "version", "created_at", "updated_at"],
  "payments.payment_providers": ["id", "code", "name", "environment", "production_approved", "capabilities", "status", "created_at", "updated_at"],
  "payments.qr_payments": ["order_id", "qr_type", "qr_payload", "merchant_label", "expires_at", "created_at"],
  "payments.virtual_accounts": ["id", "order_id", "account_id", "wallet_id", "provider_code", "va_number", "bank_code", "customer_name", "expected_amount", "currency", "status", "expires_at", "created_at", "updated_at"],
  "payments.provider_callbacks": ["id", "provider_code", "event_id", "provider_reference", "event_type", "signature_verified", "event_timestamp", "payload_hash", "payload", "processing_status", "attempts", "last_error", "received_at", "processed_at"],
  "merchants.merchants": ["id", "merchant_code", "tenant_id", "owner_user_id", "business_name", "business_type", "tax_id_masked", "account_id", "collection_wallet_id", "settlement_wallet_id", "currency", "fee_bps", "verification_status", "verification_reason", "verified_by", "verified_at", "status", "created_at", "updated_at"],
  "merchants.merchant_users": ["id", "merchant_id", "user_id", "role", "status", "created_at"],
  "merchants.merchant_transactions": ["id", "reference", "idempotency_key", "merchant_id", "provider_code", "provider_reference", "gross_amount", "fee_amount", "net_amount", "currency", "status", "journal_id", "description", "collected_at", "settled_at", "created_at"],
  "settlement.merchant_settlement_batches": ["id", "reference", "merchant_id", "currency", "item_count", "gross_amount", "fee_amount", "net_amount", "status", "maker_user_id", "checker_user_id", "journal_id", "rejection_reason", "approved_at", "executed_at", "created_at", "updated_at"],
  "settlement.merchant_settlement_items": ["id", "batch_id", "merchant_transaction_id", "net_amount", "currency", "created_at"],
  "settlement.settlement_schedules": ["merchant_id", "cadence", "settlement_fee_fixed", "settlement_fee_bps", "min_payout_amount", "active", "next_run_at", "updated_by", "updated_at"],
  "settlement.settlement_batches": ["id", "reference", "provider_code", "currency", "total_count", "total_amount", "status", "created_by", "settled_at", "created_at"],
  "settlement.settlement_items": ["id", "batch_id", "payment_order_id", "amount", "currency", "created_at"],
  "reconciliation.provider_statements": ["id", "provider_code", "statement_reference", "currency", "period_start", "period_end", "record_count", "total_amount", "imported_by", "created_at"],
  "reconciliation.provider_statement_lines": ["id", "statement_id", "line_number", "provider_reference", "amount", "currency", "provider_status", "settled_at", "created_at"],
  "reconciliation.statement_reports": ["id", "statement_id", "provider_code", "currency", "total_lines", "matched_count", "duplicate_count", "missing_internal_count", "missing_provider_count", "delayed_count", "amount_mismatch_count", "settlement_mismatch_count", "status", "generated_by", "created_at"],
  "reconciliation.reconciliation_runs": ["id", "provider_code", "status", "checked_count", "matched_count", "mismatch_count", "resolved_unknown_count", "triggered_by", "started_at", "completed_at"],
  "reconciliation.reconciliation_items": ["id", "run_id", "payment_order_id", "provider_reference", "internal_status", "provider_status", "internal_amount", "provider_amount", "result", "notes", "created_at"],
  "reconciliation.exceptions": ["id", "report_id", "provider_reference", "merchant_transaction_id", "exception_type", "expected_amount", "actual_amount", "currency", "status", "details", "resolution_notes", "resolved_by", "created_at", "resolved_at"],
  "risk.risk_rules": ["id", "code", "name", "rule_type", "condition_config", "score_weight", "action", "priority", "version", "active", "updated_by", "created_at", "updated_at"],
  "risk.risk_events": ["id", "event_type", "user_id", "tenant_id", "account_id", "wallet_id", "transaction_reference", "amount", "currency", "device_id", "device_trusted", "watchlist_hit", "metadata", "occurred_at"],
  "risk.risk_decisions": ["id", "risk_event_id", "user_id", "tenant_id", "risk_score", "applied_rules", "evidence_references", "ai_advisory", "ai_bypass_blocked", "reviewer_user_id", "final_decision", "decision_notes", "decided_at"],
  "risk.alerts": ["id", "risk_event_id", "decision_id", "user_id", "tenant_id", "severity", "status", "summary", "assigned_to", "resolved_by", "resolution_notes", "created_at", "updated_at", "resolved_at"],
  "risk.risk_cases": ["id", "case_number", "alert_id", "decision_id", "user_id", "tenant_id", "case_type", "risk_score", "status", "proposed_decision", "maker_user_id", "checker_user_id", "investigation_notes", "created_at", "updated_at", "closed_at"],
  "compliance.screening_cases": ["id", "case_number", "risk_case_id", "user_id", "tenant_id", "trigger_reason", "risk_score", "status", "proposed_outcome", "maker_user_id", "checker_user_id", "review_notes", "created_at", "updated_at", "decided_at"],
  "compliance.suspicious_activity_reports": ["id", "report_number", "screening_case_id", "user_id", "tenant_id", "suspicious_amount", "currency", "narrative", "evidence_references", "adapter_code", "adapter_version", "schema_version", "status", "maker_user_id", "checker_user_id", "submission_reference", "payload_sha256", "submitted_at", "created_at", "updated_at"],
  "administration.approvals": ["id", "tenant_id", "operation", "payload", "maker_user_id", "checker_user_id", "status", "created_at", "decided_at"],
  "audit.events": ["id", "actor_user_id", "tenant_id", "event_type", "resource_type", "resource_id", "request_id", "ip_hash", "metadata", "created_at"],
  "platform.outbox_events": ["id", "event_id", "aggregate_type", "aggregate_id", "event_type", "payload", "headers", "status", "attempts", "available_at", "published_at", "created_at"],
  "platform.event_trigger_deliveries": ["id", "event_id", "trigger_name", "table_schema", "table_name", "operation", "aggregate_type", "aggregate_id", "event_type", "payload", "received_at"],
};

// [fromTable, fromColumn, toTable, toColumn, objectName, arrayName|null]
const RELATIONSHIPS = [
  ["accounts.account_holders", "account_id", "accounts.accounts", "id", "account", "holders"],
  ["accounts.account_limits", "account_id", "accounts.accounts", "id", "account", "limits"],
  ["accounts.accounts", "owner_user_id", "identity.users", "id", "owner", "accounts"],
  ["accounts.wallets", "account_id", "accounts.accounts", "id", "account", "wallets"],
  ["accounts.wallets", "owner_user_id", "identity.users", "id", "owner", "wallets"],
  ["customers.profiles", "user_id", "identity.users", "id", "user", "profile"],
  ["customers.addresses", "user_id", "customers.profiles", "user_id", "profile", "addresses"],
  ["customers.consents", "user_id", "customers.profiles", "user_id", "profile", "consents"],
  ["customers.kyc_cases", "user_id", "customers.profiles", "user_id", "profile", "kyc_cases"],
  ["customers.kyc_history", "case_id", "customers.kyc_cases", "id", "case", "history"],
  ["customers.kyc_history", "user_id", "customers.profiles", "user_id", "profile", "kyc_history"],
  ["customers.documents", "user_id", "customers.profiles", "user_id", "profile", "documents"],
  ["customers.documents", "case_id", "customers.kyc_cases", "id", "case", "documents"],
  ["identity.user_roles", "user_id", "identity.users", "id", "user", "user_roles"],
  ["identity.user_roles", "role_id", "identity.roles", "id", "role", "user_roles"],
  ["identity.user_roles", "tenant_id", "identity.tenants", "id", "tenant", "user_roles"],
  ["identity.users", "tenant_id", "identity.tenants", "id", "tenant", "users"],
  ["identity.sessions", "user_id", "identity.users", "id", "user", "sessions"],
  ["identity.sessions", "tenant_id", "identity.tenants", "id", "tenant", "sessions"],
  ["transactions.transactions", "source_wallet_id", "accounts.wallets", "id", "source_wallet", "outgoing_transactions"],
  ["transactions.transactions", "destination_wallet_id", "accounts.wallets", "id", "destination_wallet", "incoming_transactions"],
  ["transactions.transactions", "initiated_by", "identity.users", "id", "initiator", "initiated_transactions"],
  ["transactions.transactions", "authorized_by", "identity.users", "id", "authorizer", "authorized_transactions"],
  ["transactions.transactions", "journal_id", "ledger.journal_transactions", "id", "journal", "transactions"],
  ["transactions.transaction_state_history", "transaction_id", "transactions.transactions", "id", "transaction", "state_history"],
  ["transactions.transaction_state_history", "actor_user_id", "identity.users", "id", "actor", "transaction_state_changes"],
  ["transactions.transfers", "source_wallet_id", "accounts.wallets", "id", "source_wallet", "transfers_out"],
  ["transactions.transfers", "destination_wallet_id", "accounts.wallets", "id", "destination_wallet", "transfers_in"],
  ["transactions.transfers", "initiated_by", "identity.users", "id", "initiator", "initiated_transfers"],
  ["transactions.transfers", "journal_id", "ledger.journal_transactions", "id", "journal", "transfers"],
  ["ledger.journal_transactions", "reversal_of_id", "ledger.journal_transactions", "id", "reversal_of", "reversals"],
  ["ledger.journal_entries", "journal_id", "ledger.journal_transactions", "id", "journal", "entries"],
  ["ledger.journal_entries", "ledger_account_id", "ledger.ledger_accounts", "id", "ledger_account", "entries"],
  ["ledger.journal_reversals", "original_journal_id", "ledger.journal_transactions", "id", "original_journal", "reversals_as_original"],
  ["ledger.journal_reversals", "reversal_journal_id", "ledger.journal_transactions", "id", "reversal_journal", "reversals_as_reversal"],
  ["ledger.ledger_accounts", "chart_account_code", "ledger.chart_of_accounts", "code", "chart_account", "ledger_accounts"],
  ["ledger.ledger_accounts", "currency", "ledger.currencies", "code", "currency_ref", "ledger_accounts"],
  ["ledger.balance_projections", "ledger_account_id", "ledger.ledger_accounts", "id", "ledger_account", "balance_projections"],
  ["ledger.balance_projections", "last_journal_id", "ledger.journal_transactions", "id", "last_journal", "balance_projections"],
  ["ledger.chart_of_accounts", "parent_code", "ledger.chart_of_accounts", "code", "parent", "children"],
  ["merchants.merchants", "owner_user_id", "identity.users", "id", "owner", "owned_merchants"],
  ["merchants.merchants", "account_id", "accounts.accounts", "id", "account", "merchants"],
  ["merchants.merchants", "collection_wallet_id", "accounts.wallets", "id", "collection_wallet", "merchants_collecting"],
  ["merchants.merchants", "settlement_wallet_id", "accounts.wallets", "id", "settlement_wallet", "merchants_settling"],
  ["merchants.merchants", "verified_by", "identity.users", "id", "verifier", "verified_merchants"],
  ["merchants.merchant_users", "merchant_id", "merchants.merchants", "id", "merchant", "merchant_users"],
  ["merchants.merchant_users", "user_id", "identity.users", "id", "user", "merchant_memberships"],
  ["merchants.merchant_transactions", "merchant_id", "merchants.merchants", "id", "merchant", "transactions"],
  ["settlement.merchant_settlement_batches", "merchant_id", "merchants.merchants", "id", "merchant", "settlement_batches"],
  ["settlement.merchant_settlement_batches", "maker_user_id", "identity.users", "id", "maker", "maker_settlement_batches"],
  ["settlement.merchant_settlement_batches", "checker_user_id", "identity.users", "id", "checker", "checker_settlement_batches"],
  ["settlement.merchant_settlement_batches", "journal_id", "ledger.journal_transactions", "id", "journal", "settlement_batches"],
  ["settlement.merchant_settlement_items", "batch_id", "settlement.merchant_settlement_batches", "id", "batch", "items"],
  ["settlement.merchant_settlement_items", "merchant_transaction_id", "merchants.merchant_transactions", "id", "transaction", "settlement_items"],
  ["settlement.settlement_batches", "created_by", "identity.users", "id", "creator", "created_settlement_batches"],
  ["settlement.settlement_items", "batch_id", "settlement.settlement_batches", "id", "batch", "items"],
  ["settlement.settlement_items", "payment_order_id", "payments.payment_orders", "id", "payment_order", "settlement_items"],
  ["settlement.settlement_schedules", "merchant_id", "merchants.merchants", "id", "merchant", "settlement_schedules"],
  ["settlement.settlement_schedules", "updated_by", "identity.users", "id", "updater", "updated_settlement_schedules"],
  ["payments.payment_orders", "provider_code", "payments.payment_providers", "code", "provider", "payment_orders"],
  ["payments.payment_orders", "account_id", "accounts.accounts", "id", "account", "payment_orders"],
  ["payments.payment_orders", "wallet_id", "accounts.wallets", "id", "wallet", "payment_orders"],
  ["payments.payment_orders", "initiated_by", "identity.users", "id", "initiator", "initiated_payment_orders"],
  ["payments.payment_orders", "refund_of_order_id", "payments.payment_orders", "id", "refund_of", "refunds"],
  ["payments.payment_orders", "journal_id", "ledger.journal_transactions", "id", "journal", "payment_orders"],
  ["payments.qr_payments", "order_id", "payments.payment_orders", "id", "order", "qr_payments"],
  ["payments.virtual_accounts", "order_id", "payments.payment_orders", "id", "order", "virtual_accounts"],
  ["payments.virtual_accounts", "account_id", "accounts.accounts", "id", "account", "virtual_accounts"],
  ["payments.virtual_accounts", "wallet_id", "accounts.wallets", "id", "wallet", "virtual_accounts"],
  ["payments.virtual_accounts", "provider_code", "payments.payment_providers", "code", "provider", "virtual_accounts"],
  ["payments.provider_callbacks", "provider_code", "payments.payment_providers", "code", "provider", "provider_callbacks"],
  ["reconciliation.exceptions", "report_id", "reconciliation.statement_reports", "id", "report", "exceptions"],
  ["reconciliation.exceptions", "resolved_by", "identity.users", "id", "resolver", "resolved_reconciliation_exceptions"],
  ["reconciliation.provider_statement_lines", "statement_id", "reconciliation.provider_statements", "id", "statement", "lines"],
  ["reconciliation.provider_statements", "imported_by", "identity.users", "id", "importer", "imported_provider_statements"],
  ["reconciliation.reconciliation_runs", "triggered_by", "identity.users", "id", "triggerer", "triggered_reconciliation_runs"],
  ["reconciliation.reconciliation_items", "run_id", "reconciliation.reconciliation_runs", "id", "run", "items"],
  ["reconciliation.reconciliation_items", "payment_order_id", "payments.payment_orders", "id", "payment_order", "reconciliation_items"],
  ["reconciliation.statement_reports", "statement_id", "reconciliation.provider_statements", "id", "statement", "reports"],
  ["reconciliation.statement_reports", "generated_by", "identity.users", "id", "generator", "generated_statement_reports"],
  ["risk.alerts", "risk_event_id", "risk.risk_events", "id", "risk_event", "alerts"],
  ["risk.alerts", "decision_id", "risk.risk_decisions", "id", "decision", "alerts"],
  ["risk.alerts", "user_id", "identity.users", "id", "user", "alerts"],
  ["risk.alerts", "assigned_to", "identity.users", "id", "assignee", "assigned_alerts"],
  ["risk.alerts", "resolved_by", "identity.users", "id", "resolver", "resolved_alerts"],
  ["risk.risk_cases", "alert_id", "risk.alerts", "id", "alert", "cases"],
  ["risk.risk_cases", "decision_id", "risk.risk_decisions", "id", "decision", "cases"],
  ["risk.risk_cases", "user_id", "identity.users", "id", "user", "risk_cases"],
  ["risk.risk_cases", "maker_user_id", "identity.users", "id", "maker", "maker_risk_cases"],
  ["risk.risk_cases", "checker_user_id", "identity.users", "id", "checker", "checker_risk_cases"],
  ["risk.risk_decisions", "risk_event_id", "risk.risk_events", "id", "risk_event", "decisions"],
  ["risk.risk_decisions", "user_id", "identity.users", "id", "user", "risk_decisions"],
  ["risk.risk_decisions", "reviewer_user_id", "identity.users", "id", "reviewer", "reviewed_risk_decisions"],
  ["risk.risk_events", "user_id", "identity.users", "id", "user", "risk_events"],
  ["risk.risk_events", "account_id", "accounts.accounts", "id", "account", "risk_events"],
  ["risk.risk_events", "wallet_id", "accounts.wallets", "id", "wallet", "risk_events"],
  ["risk.risk_rules", "updated_by", "identity.users", "id", "updater", "updated_risk_rules"],
  ["compliance.screening_cases", "risk_case_id", "risk.risk_cases", "id", "risk_case", "screening_cases"],
  ["compliance.screening_cases", "user_id", "identity.users", "id", "user", "screening_cases"],
  ["compliance.screening_cases", "maker_user_id", "identity.users", "id", "maker", "maker_screening_cases"],
  ["compliance.screening_cases", "checker_user_id", "identity.users", "id", "checker", "checker_screening_cases"],
  ["compliance.suspicious_activity_reports", "screening_case_id", "compliance.screening_cases", "id", "screening_case", "suspicious_activity_reports"],
  ["compliance.suspicious_activity_reports", "user_id", "identity.users", "id", "user", "suspicious_activity_reports"],
  ["compliance.suspicious_activity_reports", "maker_user_id", "identity.users", "id", "maker", "maker_sar_reports"],
  ["compliance.suspicious_activity_reports", "checker_user_id", "identity.users", "id", "checker", "checker_sar_reports"],
  ["administration.approvals", "maker_user_id", "identity.users", "id", "maker", "maker_approvals"],
  ["administration.approvals", "checker_user_id", "identity.users", "id", "checker", "checker_approvals"],
  ["administration.approvals", "tenant_id", "identity.tenants", "id", "tenant", "approvals"],
  ["audit.events", "actor_user_id", "identity.users", "id", "actor", "audit_events"],
  ["audit.events", "tenant_id", "identity.tenants", "id", "tenant", "audit_events"],
];

// Hasura Actions. Anonymous actions are the only way an unauthenticated client
// can write; authenticated actions require the Go session (user + session id).
const ACTIONS = [
  { name: "register", role: "anonymous", kind: "mutation", input: "RegisterInput", output: "AuthUser", arg: "input" },
  { name: "login", role: "anonymous", kind: "mutation", input: "LoginInput", output: "TokenPairOutput", arg: "input" },
  { name: "requestPasswordReset", role: "anonymous", kind: "mutation", input: "PasswordResetRequestInput", output: "AcceptedOutput", arg: "input" },
  { name: "completePasswordReset", role: "anonymous", kind: "mutation", input: "PasswordResetCompleteInput", output: "AcceptedOutput", arg: "input" },
  { name: "createTransfer", roles: ["customer", "merchant", "operations", "branch_manager", "platform_admin", "super_admin"], kind: "mutation", input: "CreateTransferInput", output: "TransferOutput", arg: "input" },
  { name: "authorizeTransaction", roles: ["operations", "branch_manager", "platform_admin", "super_admin"], kind: "mutation", input: "AuthorizeTransactionInput", output: "TransferOutput", arg: "input" },
  { name: "reverseTransaction", roles: ["operations", "branch_manager", "platform_admin", "super_admin"], kind: "mutation", input: "ReverseTransactionInput", output: "TransferOutput", arg: "input" },
  { name: "assignRole", roles: ["platform_admin", "super_admin"], kind: "mutation", input: "AssignRoleInput", output: "ApprovalOutput", arg: "input" },
  { name: "decideApproval", roles: ["platform_admin", "super_admin"], kind: "mutation", input: "DecideApprovalInput", output: "ApprovalOutput", arg: "input" },
  { name: "onboardMerchant", roles: ["merchant", "operations", "platform_admin", "super_admin"], kind: "mutation", input: "OnboardMerchantInput", output: "MerchantOutput", arg: "input" },
  { name: "verifyMerchant", roles: ["operations", "compliance_officer", "platform_admin", "super_admin"], kind: "mutation", input: "VerifyMerchantInput", output: "MerchantOutput", arg: "input" },
  { name: "collectPayment", roles: ["merchant", "operations", "platform_admin", "super_admin"], kind: "mutation", input: "CollectPaymentInput", output: "MerchantPaymentOutput", arg: "input" },
];

const ACTION_TYPES = `
scalar uuid
scalar bigint
scalar timestamptz

input RegisterInput {
  email: String!
  password: String!
}

type AuthUser {
  id: uuid!
  email: String!
  tenantId: String
  status: String!
  mfaEnabled: Boolean!
}

input LoginInput {
  email: String!
  password: String!
  mfaCode: String
  deviceLabel: String
  deviceFingerprint: String
}

type TokenPairOutput {
  accessToken: String!
  refreshToken: String!
  tokenType: String!
  expiresIn: bigint!
  sessionId: String!
}

input PasswordResetRequestInput {
  email: String!
}

input PasswordResetCompleteInput {
  token: String!
  newPassword: String!
}

type AcceptedOutput {
  accepted: Boolean!
}

input CreateTransferInput {
  transactionType: String
  sourceWalletId: uuid!
  destinationWalletId: uuid!
  amount: bigint!
  description: String
  idempotencyKey: String
  requireAuthorization: Boolean
}

input AuthorizeTransactionInput {
  transactionId: uuid!
  idempotencyKey: String
}

input ReverseTransactionInput {
  transactionId: uuid!
  reason: String!
  idempotencyKey: String
}

type TransferOutput {
  id: uuid!
  reference: String!
  transactionType: String!
  status: String!
  sourceWalletId: uuid!
  destinationWalletId: uuid!
  amount: String!
  feeAmount: String!
  totalDebitAmount: String!
  currency: String!
  description: String
  failureCode: String
}

input AssignRoleInput {
  userId: uuid!
  roleCode: String!
  tenantId: uuid
}

input DecideApprovalInput {
  approvalId: uuid!
  approve: Boolean!
}

type ApprovalOutput {
  approvalId: uuid!
  approved: Boolean!
}

input OnboardMerchantInput {
  businessName: String!
  businessType: String!
  taxId: String!
  currency: String!
  feeBps: Int!
}

input VerifyMerchantInput {
  merchantId: uuid!
  decision: String!
  reason: String!
}

type MerchantOutput {
  id: uuid!
  merchantCode: String!
  businessName: String!
  businessType: String!
  currency: String!
  feeBps: Int!
  verificationStatus: String!
  status: String!
}

input CollectPaymentInput {
  merchantId: uuid!
  providerCode: String!
  providerRef: String!
  grossAmount: bigint!
  idempotencyKey: String!
  description: String
}

type MerchantPaymentOutput {
  id: uuid!
  reference: String!
  merchantId: uuid!
  grossAmount: String!
  feeAmount: String!
  netAmount: String!
  currency: String!
  status: String!
}
`.trim();

// ---------------------------------------------------------------------------
// Serialisation helpers
// ---------------------------------------------------------------------------

function scalar(value) {
  if (value === null) return "null";
  if (typeof value === "number" || typeof value === "boolean") return String(value);
  if (typeof value === "string") {
    // Session variable placeholders stay unquoted for readability, everything
    // else is JSON-quoted so YAML can never misinterpret it.
    if (/^[A-Za-z0-9_.\-/]+$/.test(value)) return value;
    return JSON.stringify(value);
  }
  throw new Error(`unsupported scalar ${value}`);
}

function isPlainObject(value) {
  return value !== null && typeof value === "object" && !Array.isArray(value);
}

function key(name) {
  return /^[A-Za-z_][A-Za-z0-9_.-]*$/.test(name) ? name : JSON.stringify(name);
}

function toYaml(value, indent = 0) {
  const pad = "  ".repeat(indent);
  if (Array.isArray(value)) {
    if (value.length === 0) return "[]";
    return value
      .map((item) => {
        if (isPlainObject(item) && Object.keys(item).length > 0) {
          const inner = toYaml(item, indent + 1);
          return `${pad}- ${inner.slice((indent + 1) * 2)}`;
        }
        if (Array.isArray(item)) {
          return `${pad}-\n${toYaml(item, indent + 1).split("\n").map((l) => `${pad}  ${l}`).join("\n")}`;
        }
        return `${pad}- ${scalar(item)}`;
      })
      .join("\n");
  }
  if (isPlainObject(value)) {
    const entries = Object.entries(value).filter(([, v]) => v !== undefined);
    if (entries.length === 0) return "{}";
    return entries
      .map(([k, v]) => {
        if (Array.isArray(v)) {
          if (v.length === 0) return `${pad}${key(k)}: []`;
          return `${pad}${key(k)}:\n${toYaml(v, indent + 1)}`;
        }
        if (isPlainObject(v)) {
          const keys = Object.keys(v).filter((kk) => v[kk] !== undefined);
          if (keys.length === 0) return `${pad}${key(k)}: {}`;
          return `${pad}${key(k)}:\n${toYaml(v, indent + 1)}`;
        }
        return `${pad}${key(k)}: ${scalar(v)}`;
      })
      .join("\n");
  }
  return `${pad}${scalar(value)}`;
}

function yaml(value) {
  return `${toYaml(value)}\n`;
}

// ---------------------------------------------------------------------------
// Build metadata
// ---------------------------------------------------------------------------

const generated = new Map(); // relative path -> content
const tableDocs = new Map(); // "schema.table" -> metadata object
for (const table of Object.keys(TABLES)) {
  const [schema, name] = table.split(".");
  tableDocs.set(table, { table: { schema, name } });
}

function assertColumns(table, columns, context) {
  const known = new Set(COLUMNS[table]);
  for (const column of columns) {
    if (!known.has(column)) {
      throw new Error(`${context}: column ${table}.${column} is not declared in COLUMNS`);
    }
  }
}

// Permissions
const seenRolePerm = new Set();
for (const [table, spec] of Object.entries(TABLES)) {
  const doc = tableDocs.get(table);
  const hidden = new Set(spec.hidden || []);
  for (const h of hidden) {
    if (!COLUMNS[table].includes(h)) throw new Error(`hidden column ${table}.${h} does not exist`);
  }
  const visible = COLUMNS[table].filter((c) => !hidden.has(c));
  const rules = spec.rules || [{ roles: spec.roles, columns: spec.columns, filter: spec.filter }];
  if (!Array.isArray(rules) || rules.length === 0) throw new Error(`${table}: no permission rules`);
  const permissions = [];
  for (const rule of rules) {
    const columns = rule.columns === "all" ? COLUMNS[table] : rule.columns === "visible" ? visible : rule.columns;
    if (!Array.isArray(columns) || columns.length === 0) throw new Error(`${table}: rule has no columns`);
    assertColumns(table, columns, `select permission for ${table}`);
    for (const h of hidden) {
      if (columns.includes(h)) throw new Error(`${table}: hidden column ${h} granted to ${rule.roles.join(",")}`);
    }
    for (const role of rule.roles) {
      if (role === "anonymous") throw new Error(`${table}: anonymous role must never receive table access`);
      const seen = `${table}|${role}`;
      if (seenRolePerm.has(seen)) throw new Error(`${table}: duplicate permission for role ${role}`);
      seenRolePerm.add(seen);
      permissions.push({
        role,
        permission: {
          columns: [...columns],
          filter: rule.filter || {},
          allow_aggregations: false,
        },
      });
    }
  }
  doc.select_permissions = permissions;
}

// Relationships
for (const [from, fromCol, to, toCol, objName, arrName] of RELATIONSHIPS) {
  if (!tableDocs.has(from) || !tableDocs.has(to)) continue;
  if (!COLUMNS[from].includes(fromCol)) throw new Error(`relationship ${from}.${fromCol} column missing`);
  if (COLUMNS[from].includes(objName)) throw new Error(`object relationship ${from}.${objName} conflicts with a column`);
  if (!COLUMNS[to].includes(toCol)) throw new Error(`relationship ${to}.${toCol} column missing`);
  const doc = tableDocs.get(from);
  doc.object_relationships = doc.object_relationships || [];
  if (doc.object_relationships.some((r) => r.name === objName)) {
    throw new Error(`duplicate object relationship ${from}.${objName}`);
  }
  doc.object_relationships.push({
    name: objName,
    using: {
      manual_configuration: {
        remote_table: { schema: to.split(".")[0], name: to.split(".")[1] },
        column_mapping: { [fromCol]: toCol },
      },
    },
  });
  if (arrName) {
    const target = tableDocs.get(to);
    target.array_relationships = target.array_relationships || [];
    if (target.array_relationships.some((r) => r.name === arrName)) {
      throw new Error(`duplicate array relationship ${to}.${arrName} (from ${from})`);
    }
    if (COLUMNS[to].includes(arrName)) {
      throw new Error(`array relationship ${to}.${arrName} conflicts with a column`);
    }
    target.array_relationships.push({
      name: arrName,
      using: {
        manual_configuration: {
          remote_table: { schema: from.split(".")[0], name: from.split(".")[1] },
          column_mapping: { [toCol]: fromCol },
        },
      },
    });
  }
}

// Event trigger. In metadata format v3 event triggers are attached to the
// tracked table they watch (there is no root event_triggers.yaml): the
// exported table entry carries an `event_triggers` list.
tableDocs.get("platform.outbox_events").event_triggers = [
  {
    name: "outbox_event_created",
    definition: {
      enable_manual: false,
      insert: { columns: "*" },
    },
    retry_conf: { num_retries: 5, interval_sec: 10, timeout_sec: 30 },
    webhook: "__HASURA_API_BASE_URL__/internal/hasura/events",
    headers: [{ name: "X-Hasura-Event-Secret", value_from_env: "HASURA_EVENT_SECRET" }],
  },
];

// Emit table files
const tableIncludes = [];
for (const [table, doc] of [...tableDocs.entries()].sort(([a], [b]) => a.localeCompare(b))) {
  const fileName = `${table.replace(".", "_")}.yaml`;
  tableIncludes.push(`- "!include ${fileName}"`);
  generated.set(path.join("databases", SOURCE, "tables", fileName), yaml(doc));
}
generated.set(path.join("databases", SOURCE, "tables", "tables.yaml"), `${tableIncludes.join("\n")}\n`);
generated.set(
  path.join("databases", "databases.yaml"),
  yaml([
    {
      name: SOURCE,
      kind: "postgres",
      configuration: {
        connection_info: {
          database_url: { from_env: "HASURA_GRAPHQL_DATABASE_URL" },
          isolation_level: "read-committed",
          use_prepared_statements: false,
          pool_settings: { idle_timeout: 180, max_connections: 16, retries: 1 },
        },
      },
      tables: `!include ${SOURCE}/tables/tables.yaml`,
    },
  ]),
);
generated.set("version.yaml", "version: 3\n");
generated.set("query_collections.yaml", "[]\n");
generated.set("remote_schemas.yaml", "[]\n");
generated.set("cron_triggers.yaml", "[]\n");
generated.set("allow_list.yaml", "[]\n");
generated.set("inherited_roles.yaml", "[]\n");

// Actions
const rootFields = { mutation: [], query: [] };
const actionConfigs = [];
for (const action of ACTIONS) {
  const roles = action.roles || [action.role];
  actionConfigs.push({
    name: action.name,
    definition: {
      kind: "synchronous",
      handler: `__HASURA_API_BASE_URL__/internal/hasura/actions`,
      forward_client_headers: false,
      headers: [{ name: "X-Nusantara-Action-Secret", value_from_env: "HASURA_ACTION_SECRET" }],
      arguments: [{ name: action.arg, type: `${action.input}!` }],
      output_type: action.output,
      type: action.kind,
    },
    permissions: roles.map((role) => ({ role, definition: {} })),
  });
  rootFields[action.kind].push(`  ${action.name}(${action.arg}: ${action.input}!): ${action.output}`);
}
generated.set(
  "actions.yaml",
  yaml({
    actions: actionConfigs,
    custom_types: { enums: [], input_objects: [], objects: [], scalars: [] },
  }),
);
generated.set(
  "actions.graphql",
  `${ACTION_TYPES}\n\ntype Mutation {\n${rootFields.mutation.join("\n")}\n}\n\ntype Query {\n${rootFields.query.length ? rootFields.query.join("\n") : "  _empty: String"}\n}\n`,
);

// config.yaml — endpoint/secret come from HASURA_GRAPHQL_ENDPOINT and
// HASURA_GRAPHQL_ADMIN_SECRET environment variables (CLI native support), so no
// secret is ever written to disk.
generated.set("config.yaml", yaml({
  endpoint: "http://localhost:18081",
  version: 3,
  metadata_directory: "metadata",
  actions: { kind: "synchronous", handler_webhook_baseurl: "http://localhost:18080" },
}));

// ---------------------------------------------------------------------------
// Write or check
// ---------------------------------------------------------------------------
const check = process.argv.includes("--check");
const root = path.join(HERE, "project");
let drift = 0;
// The CLI project root is deploy/hasura/project (config.yaml + metadata/).
const files = new Map();
for (const [rel, content] of generated) {
  files.set(rel === "config.yaml" ? rel : path.posix.join("metadata", rel.replace(/\\/g, "/")), content);
}

for (const [rel, content] of files) {
  const target = path.join(root, rel);
  const current = fs.existsSync(target) ? fs.readFileSync(target, "utf8") : null;
  if (check) {
    if (current !== content) {
      drift += 1;
      console.error(`out of date: deploy/hasura/project/${rel.replace(/\\/g, "/")}`);
    }
    continue;
  }
  fs.mkdirSync(path.dirname(target), { recursive: true });
  fs.writeFileSync(target, content, "utf8");
}

// Remove stale generated files (e.g. after a table is untracked).
if (!check && fs.existsSync(path.join(root, "metadata"))) {
  const keep = new Set([...files.keys()].map((rel) => path.join(root, rel)));
  const walk = (dir) => {
    for (const entry of fs.readdirSync(dir, { withFileTypes: true })) {
      const full = path.join(dir, entry.name);
      if (entry.isDirectory()) walk(full);
      else if (!keep.has(full) && !full.endsWith("AGENTS.md")) {
        fs.rmSync(full);
        console.log(`removed stale deploy/hasura/project/${path.relative(root, full).replace(/\\/g, "/")}`);
      }
    }
  };
  walk(path.join(root, "metadata"));
}

if (check) {
  if (drift > 0) {
    console.error(`Hasura metadata is out of date (${drift} file(s)). Run: node deploy/hasura/generate.mjs`);
    process.exit(1);
  }
  console.log(`Hasura metadata is up to date (${files.size} files checked).`);
} else {
  const tableCount = tableDocs.size;
  const roleGrants = seenRolePerm.size;
  console.log(`Generated ${files.size} metadata files: ${tableCount} tracked tables, ${roleGrants} select permissions, ${ACTIONS.length} actions, 1 event trigger.`);
}
