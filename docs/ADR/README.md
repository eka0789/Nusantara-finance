# Architecture Decision Records

ADRs record decisions that constrain future work. They are short, dated, and immutable in intent: when a decision changes, add a new ADR that supersedes the old one rather than rewriting history.

| ADR | Decision | Status |
|---|---|---|
| [0001](0001-modular-monolith-manual-di-embedded-migrations.md) | Modular monolith, manual dependency injection, embedded migrations | Accepted |
| [0002](0002-redis-fixed-window-rate-limit.md) | Redis fixed-window rate limiting, hashed subjects, fail-closed default | Accepted |
| [0003](0003-api-envelope-and-middleware-order.md) | Standard response envelope, safe errors, fixed middleware order | Accepted |
| [0004](0004-phase-two-identity-and-access.md) | IAM tokens, OIDC, MFA, RBAC, maker-checker, and audit | Accepted |
| [0005](0005-phase-four-financial-core.md) | Phase 4 Financial Core: PostgreSQL double-entry ledger, row locking, ledger-backed projections | Accepted |

## Template

```markdown
# ADR NNNN: Title
- Status: Proposed | Accepted | Superseded by ADR-XXXX
- Date: YYYY-MM-DD
## Context
## Decision
## Consequences
## Alternatives considered
```
