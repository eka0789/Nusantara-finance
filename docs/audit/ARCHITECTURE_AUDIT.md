# Nusantara Finance — Independent Architecture Audit

**Audit Date:** 2026-12-30  
**Scope:** Categories 1 (Architecture Quality), 2 (Domain Boundary Violations), 3 (Golang Code Quality), and 13 (Event Processing).  
**Auditor Stance:** Independent enterprise financial systems audit team.

---

## Executive Summary

Nusantara Finance implements a modular Go monolith (`internal/{identity,customer,financial,txengine,payments,merchant,riskcompliance,platform}`) backed by PostgreSQL 16 (schema-per-domain) and Redis 7, paired with 3 Next.js 15 web portals and a Flutter mobile app. While the core double-entry ledger schema (`000004_financial_core.up.sql`) and HTTP middleware stack are cleanly structured, the audit identified **1 CRITICAL**, **3 HIGH**, and **1 MEDIUM** architectural and code quality defects that must be remediated before production launch.

---

## Findings

### [CRITICAL] ARCH-01 — Transactional Outbox Has No Relay Worker, No Kafka Sink, and Holds DB Transactions Across Network I/O
- **Category:** 13. Event Processing
- **Affected Files:** `internal/app/app.go:53-204`, `internal/txengine/outbox.go:18-97`, `migrations/000004_financial_core.up.sql:395-409`
- **Root Cause:** `txengine.Engine.PublishPendingOutbox` is never invoked in `cmd/api` or `internal/app/app.go` (no Kafka producer or background worker is wired). Furthermore, `PublishPendingOutbox` holds a single PostgreSQL transaction (`FOR UPDATE SKIP LOCKED`) open across up to 500 sequential `sink.Publish(ctx, evt)` calls, and permanently marks events `FAILED` after `maxAttempts` with no `last_error` column and no dead-letter table.
- **Business Impact:** 100% of outbox events remain `PENDING` indefinitely in runtime (5,594 `PENDING` rows observed in local test DB). Once wired, Kafka latency or outages will exhaust the PostgreSQL connection pool and silently drop exhausted events.
- **Proposed Fix:** Deploy a dedicated background outbox relay worker in `internal/app` using lease-based claiming (`status='PROCESSING'`, `locked_until`), commit the claim before publishing to Kafka outside any DB transaction, add `last_error text` to `platform.outbox_events`, and route exhausted events to a replayable DLQ table with Prometheus alerting.
- **Status:** **OPEN (Prioritized P0 — Remediation Roadmap)**; Scenario D retry/recovery verified via regression test `internal/txengine/audit_scenarios_test.go`.

### [HIGH] ARCH-02 — Domain Boundary Violations & Duplicated Ledger Posting Across `txengine` and `merchant`
- **Category:** 1. Architecture Quality / 2. Domain Boundary Violations
- **Affected Files:** `internal/txengine/engine.go:240-444`, `internal/txengine/workflows.go:320-455`, `internal/merchant/service.go:63-125,490-600`, `internal/financial/ledger.go:266`, `internal/app/router.go:93-98`
- **Root Cause:** `txengine` and `merchant` directly query and mutate `accounts.*` and `ledger.*` tables instead of delegating to `internal/financial`. This duplication caused:
  1. `merchant.postMultiLegJournalTx` bypassed `ledger.ledger_accounts.status = 'ACTIVE'` (allowing frozen/closed merchant accounts to post).
  2. `financial.ReverseJournal` updates `transactions.transfers` but does not synchronize `transactions.transactions.status = 'REVERSED'`.
  3. Two parallel transfer endpoints (`POST /api/v1/transfers` and `POST /api/v1/transactions/transfers`) are exposed simultaneously.
  4. `riskcompliance.Service` is not invoked inline by `financial` or `txengine` before transfer execution.
- **Business Impact:** Inconsistent enforcement of financial invariants (frozen account bypass), cross-table state drift on reversals, and disconnected fraud controls.
- **Proposed Fix:** Consolidate all ledger posting, reversal, and account/wallet provisioning behind `internal/financial` transactional primitives; unify transfer endpoints; invoke risk evaluation pre-posting.
- **Status:** **PARTIALLY REMEDIATED** — `merchant.postMultiLegJournalTx` (`internal/merchant/service.go`) now joins `ledger.ledger_accounts` and enforces `la.status = 'ACTIVE'`. Full cross-module consolidation and inline risk hook remain on the P1 roadmap.

### [HIGH] ARCH-03 — Swallowed Errors on Outbox, Audit, and DB Queries in `merchant` and `riskcompliance`
- **Category:** 3. Golang Code Quality
- **Affected Files:** `internal/merchant/service.go:77,121,126-127,165-166,232,273,289,355-356,567-568,577`, `internal/merchant/settlement.go:113-114,163-164,274-275`, `internal/merchant/reconciliation.go:241-242,290`, `internal/riskcompliance/engine.go:83,92,179,275-276`, `internal/riskcompliance/workflows.go:41,78,114,199-200,238,281-282,344,394,421-422`
- **Root Cause:** Return values from `writeOutbox`, `writeAudit`, `Scan`, `Exec`, and `json.Unmarshal` are discarded with `_ = ...`.
- **Business Impact:** Failed velocity/structuring queries in `riskcompliance` can silently degrade AML/fraud scoring; corrupt cached idempotency payloads return zero-valued structs; audit/outbox write failures go unhandled.
- **Proposed Fix:** Propagate every error from DB, audit, outbox, and JSON calls so `defer tx.Rollback(ctx)` aborts atomically.
- **Status:** **PARTIALLY REMEDIATED** (`ensureMerchantAccess` DB error fixed in `internal/merchant/service.go`); full cleanup across `merchant` & `riskcompliance` tracked as P1.

### [MEDIUM] ARCH-04 — External Regulatory HTTP Call Held Inside Open PostgreSQL Transaction
- **Category:** 3. Golang Code Quality
- **Affected Files:** `internal/riskcompliance/workflows.go:366-426` (`ApproveAndSubmitSAR`)
- **Root Cause:** `adapter.FormatAndSubmit(ctx, sar)` is invoked inside an open `pgx.Tx` holding `FOR UPDATE` locks on `compliance.suspicious_activity_reports`.
- **Business Impact:** Slow regulator APIs exhaust DB connections; commit failures after external submission cause duplicate regulatory filings.
- **Proposed Fix:** Commit `APPROVED` state first, then dispatch submission via transactional outbox or two-phase state machine (`APPROVED -> SUBMITTING -> SUBMITTED`).
- **Status:** **OPEN (P2)**.
