import type { AdminRow } from "@/components/AdminModuleView";

export interface AdminModuleSpec {
  title: string;
  description: string;
  headers: [string, string, string, string, string];
  statuses: string[];
  actionLabel?: string;
  demoRows: AdminRow[];
}

export const ADMIN_MODULES: Record<string, AdminModuleSpec> = {
  customers: {
    title: "Customer Management",
    description: "Search and inspect customer profiles (PII masked; encrypted at rest).",
    headers: ["User ID", "Masked Identity", "Risk Tier", "KYC Status", "Updated"],
    statuses: ["APPROVED", "UNDER_REVIEW", "SUBMITTED", "REJECTED"],
    demoRows: [
      { id: "c1", col1: "USR-DEMO-101", col2: "****4921", col3: "LOW", status: "APPROVED", updatedAt: "2026-12-29" },
      { id: "c2", col1: "USR-DEMO-102", col2: "****8830", col3: "MEDIUM", status: "UNDER_REVIEW", updatedAt: "2026-12-30" },
    ],
  },
  kyc: {
    title: "KYC Review Queue",
    description: "Review submitted identity cases and transition UNDER_REVIEW -> APPROVED/REJECTED/NEEDS_CORRECTION.",
    headers: ["Case ID", "Customer", "Provider", "Status", "Submitted"],
    statuses: ["SUBMITTED", "UNDER_REVIEW", "APPROVED", "REJECTED"],
    actionLabel: "Review Case",
    demoRows: [
      { id: "k1", col1: "KYC-DEMO-01", col2: "USR-DEMO-102", col3: "SANDBOX_MOCK", status: "UNDER_REVIEW", updatedAt: "2026-12-30" },
      { id: "k2", col1: "KYC-DEMO-02", col2: "USR-DEMO-105", col3: "SANDBOX_MOCK", status: "SUBMITTED", updatedAt: "2026-12-30" },
    ],
  },
  accounts: {
    title: "Account Monitoring",
    description: "Monitor account status, limits, freeze/unfreeze controls, and zero-balance closure workflow.",
    headers: ["Account No", "Type", "Currency", "Status", "Updated"],
    statuses: ["ACTIVE", "FROZEN", "CLOSURE_PENDING", "CLOSED"],
    actionLabel: "Toggle Freeze",
    demoRows: [
      { id: "a1", col1: "NF-DEMO-0001", col2: "PERSONAL", col3: "IDR", status: "ACTIVE", updatedAt: "2026-12-29" },
      { id: "a2", col1: "NFM-DEMO-009", col2: "MERCHANT", col3: "IDR", status: "ACTIVE", updatedAt: "2026-12-30" },
    ],
  },
  transactions: {
    title: "Transaction Monitoring",
    description: "Track 9-state transaction lifecycle, fee journals, and UNKNOWN reconciliation items.",
    headers: ["Reference", "Type", "Amount", "Status", "Created"],
    statuses: ["COMPLETED", "PENDING", "PROCESSING", "UNKNOWN", "REVERSED", "FAILED"],
    actionLabel: "Inspect",
    demoRows: [
      { id: "t1", col1: "TXN-DEMO-801", col2: "INTERNAL_TRANSFER", col3: "Rp 5.000.000", status: "COMPLETED", updatedAt: "2026-12-30" },
      { id: "t2", col1: "TXN-DEMO-802", col2: "INSTANT_FEE_TRANSFER", col3: "Rp 12.500.000", status: "PENDING", updatedAt: "2026-12-30" },
    ],
  },
  merchants: {
    title: "Merchant Management",
    description: "Verify onboarded merchants, tenant isolation, and MDR fee schedules.",
    headers: ["Merchant Code", "Business Name", "MDR Fee", "Verification", "Created"],
    statuses: ["PENDING", "VERIFIED", "REJECTED", "SUSPENDED"],
    actionLabel: "Verify",
    demoRows: [
      { id: "m1", col1: "MRC-DEMO-01", col2: "PT Kopi Nusantara", col3: "100 bps", status: "VERIFIED", updatedAt: "2026-12-29" },
      { id: "m2", col1: "MRC-DEMO-02", col2: "CV Batik Jaya", col3: "100 bps", status: "PENDING", updatedAt: "2026-12-30" },
    ],
  },
  settlement: {
    title: "Settlement Batches (Maker-Checker)",
    description: "Approve and execute immutable MSTL-... settlement batches reconciled directly against ledger entries.",
    headers: ["Batch Ref", "Merchant", "Net Payout", "Status", "Created"],
    statuses: ["PENDING_APPROVAL", "APPROVED", "EXECUTED", "REJECTED"],
    actionLabel: "Approve / Execute",
    demoRows: [
      { id: "s1", col1: "MSTL-DEMO-001", col2: "PT Kopi Nusantara", col3: "Rp 39.400.000", status: "PENDING_APPROVAL", updatedAt: "2026-12-30" },
      { id: "s2", col1: "MSTL-DEMO-002", col2: "PT Nusantara Retail", col3: "Rp 18.250.000", status: "EXECUTED", updatedAt: "2026-12-29" },
    ],
  },
  reconciliation: {
    title: "Reconciliation & Exceptions",
    description: "Investigate and resolve DUPLICATE, MISSING_INTERNAL, MISSING_PROVIDER, DELAYED, and AMOUNT_MISMATCH breaks.",
    headers: ["Provider Ref", "Exception Type", "Variance", "Status", "Detected"],
    statuses: ["OPEN", "INVESTIGATING", "RESOLVED", "WAIVED"],
    actionLabel: "Resolve",
    demoRows: [
      { id: "r1", col1: "PR-MISMATCH-2", col2: "AMOUNT_MISMATCH", col3: "Rp 5.000", status: "OPEN", updatedAt: "2026-12-30" },
      { id: "r2", col1: "PR-DELAYED-3", col2: "DELAYED", col3: "36h lag", status: "OPEN", updatedAt: "2026-12-30" },
    ],
  },
  risk: {
    title: "Risk Cases & Alerts",
    description: "Human investigation queue with maker-checker approval. AI scoring is strictly advisory (bypass blocked).",
    headers: ["Case Number", "Case Type", "Risk Score", "Status", "Opened"],
    statuses: ["OPEN", "INVESTIGATING", "PENDING_CHECKER", "ESCALATED_AML", "CONFIRMED_FRAUD"],
    actionLabel: "Investigate",
    demoRows: [
      { id: "rk1", col1: "RSK-DEMO-001", col2: "SUSPICIOUS_ACTIVITY", col3: "215 / 1000", status: "PENDING_CHECKER", updatedAt: "2026-12-30" },
    ],
  },
  compliance: {
    title: "Compliance, AML & SAR Filings",
    description: "Maker-checker AML screening review and versioned regulatory SAR adapter submissions.",
    headers: ["Report / Case", "Adapter Version", "Amount", "Status", "Updated"],
    statuses: ["OPEN", "PENDING_APPROVAL", "SAR_FILED", "SUBMITTED", "CLEARED"],
    actionLabel: "Approve SAR",
    demoRows: [
      { id: "cp1", col1: "SAR-DEMO-001", col2: "SANDBOX_REG_SAR@1.0.0", col3: "Rp 435.000.000", status: "PENDING_APPROVAL", updatedAt: "2026-12-30" },
    ],
  },
  rbac: {
    title: "RBAC & Maker-Checker Governance",
    description: "Role-permission catalog; sensitive role grants require distinct maker and checker.",
    headers: ["Role Code", "Scope", "Permissions", "Status", "Updated"],
    statuses: ["ACTIVE"],
    demoRows: [
      { id: "rb1", col1: "COMPLIANCE_OFFICER", col2: "Platform", col3: "kyc.review, compliance.aml.*", status: "ACTIVE", updatedAt: "2026-12-30" },
      { id: "rb2", col1: "FINANCE", col2: "Platform", col3: "ledger.*, settlement.*", status: "ACTIVE", updatedAt: "2026-12-30" },
      { id: "rb3", col1: "AUDITOR", col2: "Read-Only", col3: "audit.read, finance.read", status: "ACTIVE", updatedAt: "2026-12-30" },
    ],
  },
  audit: {
    title: "Immutable Audit Logs",
    description: "Append-only audit.events trail protected by PostgreSQL audit_events_no_update trigger.",
    headers: ["Event Type", "Resource", "Actor", "Status", "Timestamp"],
    statuses: ["RECORDED"],
    demoRows: [
      { id: "au1", col1: "ledger.journal.posted", col2: "journal/JRN-DEMO-01", col3: "USR-DEMO-101", status: "RECORDED", updatedAt: "2026-12-30T09:12Z" },
      { id: "au2", col1: "compliance.sar.submitted", col2: "sar/SAR-DEMO-001", col3: "USR-CHECKER-01", status: "RECORDED", updatedAt: "2026-12-30T09:40Z" },
    ],
  },
  settings: {
    title: "System Configuration",
    description: "Currencies, transfer fee schedules, risk rule versions, and regulatory adapter versions.",
    headers: ["Config Key", "Value", "Version", "Status", "Updated"],
    statuses: ["ACTIVE"],
    demoRows: [
      { id: "cf1", col1: "PAYMENT_PROVIDER", col2: "SANDBOX_MOCK (Prod Unapproved)", col3: "v1", status: "ACTIVE", updatedAt: "2026-12-30" },
      { id: "cf2", col1: "SAR_ADAPTER", col2: "SANDBOX_REG_SAR", col3: "1.0.0", status: "ACTIVE", updatedAt: "2026-12-30" },
    ],
  },
};
