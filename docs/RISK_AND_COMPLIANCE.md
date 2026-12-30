# Phase 8 — Risk and Compliance

## 1. Architecture Overview

Phase 8 (`internal/riskcompliance`, migration `000008_risk_compliance`) delivers explainable risk scoring, transaction monitoring, velocity & device risk checks, alert and fraud investigation workflows, immutable evidence management, AML screening with maker-checker review, and versioned regulatory SAR reporting adapters.

## 2. Policy-Constrained Advisory AI Guard

AI is strictly **advisory** and **never authoritative**:

- `EnforceAIPolicyConstraint` guarantees AI can **never** lower a deterministic risk score or downgrade a rule action (e.g., `BLOCK` / `HOLD_FOR_REVIEW` can never be downgraded to `ALLOW`).
- Any downgrade attempt is flagged (`aiAdvisory.bypassAttempted = true`) and blocked (`ai_bypass_blocked = true` enforced by PostgreSQL `CHECK (ai_bypass_blocked = true)`).
- AI can at most elevate an `ALLOW` decision to `FLAG` (with score capped at `+20`) for human visibility; it can never independently approve or bypass financial authorization or compliance holds.

## 3. Immutable Risk Decision Record (7 Mandatory Fields)

Every automated and human-reviewed decision in `risk.risk_decisions` (guarded by `risk_decisions_immutable` `BEFORE UPDATE OR DELETE` trigger) preserves:

1. `decided_at` — Decision timestamp
2. `applied_rules` — Exact rule codes, versions, types, weights, and matched reasons
3. `evidence_references` — Transaction, velocity, device, and watchlist references
4. `risk_score` — Explainable score (0–1000)
5. `reviewer_user_id` — Human reviewer (populated on investigation approval)
6. `final_decision` — `ALLOW`, `FLAG`, `HOLD_FOR_REVIEW`, `BLOCK`, `ESCALATED_AML`
7. Append-only `audit.events` + transactional `platform.outbox_events`

## 4. Maker-Checker & Versioned Regulatory Reporting

- Fraud investigation cases (`risk.risk_cases`), AML screening cases (`compliance.screening_cases`), and Suspicious Activity Reports (`compliance.suspicious_activity_reports`) all enforce `checker_user_id <> maker_user_id` in both Go and PostgreSQL `CHECK` constraints.
- Regulatory reporting uses `RegulatoryReportAdapter` registered in `RegulatoryAdapterRegistry` by `(code, version)` (e.g., `SANDBOX_REG_SAR@1.0.0` with schema `SAR-JSON-1.0-SANDBOX`), keeping provider-specific regulator formats configurable and versioned without fabricating real regulator credentials.
