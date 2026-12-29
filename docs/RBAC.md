# RBAC and Authorization Design

## 1. Status

**Not implemented or enforced in Phase 1.** No authentication or protected routes exist yet. This document defines the target model for Phase 2 so the first implementation starts from explicit roles, permissions, and ownership rules rather than ad hoc checks.

## 2. Principles

1. **Default deny.** A request without a valid principal and matching permission is rejected.
2. **Least privilege.** Roles receive the minimum permissions required for their tasks.
3. **Server-derived identity.** User ID, role, tenant, and branch are derived from the validated session/token and server-side records, never from a role or user ID supplied by the frontend.
4. **Granular permissions.** Route handlers and use cases check permissions such as `account.freeze`, not only broad role names.
5. **Resource ownership and scope.** A permission to read a customer profile does not grant access to every customer. Merchants are isolated by tenant; staff are scoped by branch/organization where applicable.
6. **Separation of duties.** Creating, approving, and executing high-risk operations are assigned to different roles or explicitly different principals. One user cannot approve their own maker-checker request unless an approved policy explicitly allows it and records the exception.
7. **Explicit maker-checker.** High-risk actions create a pending request with maker, checker, reason, payload hash, expiry, and immutable audit records. The checker must hold the approval permission and must not be the maker.
8. **Deny by default on ambiguity.** If scope, ownership, or policy state is unclear, deny.

## 3. Roles

| Role | Intended scope |
|---|---|
| `CUSTOMER` | Own profile, accounts, wallets, transfers, payments, statements, own sessions/devices |
| `MERCHANT` | Own merchant tenant: collections, transactions, settlements, API credentials, webhooks, reports |
| `SUPPORT_AGENT` | View limited customer context for support; no ledger posting, approval, or unrestricted PII access |
| `KYC_ANALYST` | Review KYC submissions/documents, request additional information, recommend approval/rejection |
| `OPERATIONS` | Day-to-day operational processing within assigned scope; no role management or unrestricted financial posting |
| `FINANCE` | Financial operations, settlement, reconciliation, journals within policy; sensitive actions require maker-checker |
| `RISK_ANALYST` | Risk/fraud cases, alerts, investigations, rule suggestions; cannot silently approve high-risk financial actions |
| `COMPLIANCE_OFFICER` | Compliance cases, screening, SAR workflow, policy oversight, audit access within scope |
| `BRANCH_MANAGER` | Approvals and oversight for assigned branch/organization only |
| `ADMIN` | User/role administration within organization scope, excluding unrestricted financial posting and self-escalation |
| `SUPER_ADMIN` | Platform-wide administration; sensitive actions still require maker-checker and audit; no silent bypass |
| `AUDITOR` | Read-only access to audit records, configurations, and reports within scope; cannot modify business data |

## 4. Permission catalogue (initial)

Permissions are strings `<domain>.<resource>.<action>`. The following seed list is illustrative for Phase 2 planning and must be reviewed before migration:

| Domain | Permissions |
|---|---|
| Customer | `customer.read`, `customer.update`, `customer.kyc.review`, `customer.consent.manage` |
| Account | `account.read`, `account.create`, `account.freeze`, `account.unfreeze` |
| Transaction | `transaction.read`, `transaction.create`, `transaction.review` |
| Ledger | `ledger.read`, `ledger.post`, `ledger.reverse` |
| Payment | `payment.read`, `payment.create`, `payment.refund` |
| Settlement | `settlement.read`, `settlement.create`, `settlement.approve`, `settlement.execute` |
| Reconciliation | `reconciliation.read`, `reconciliation.run`, `reconciliation.resolve` |
| Risk/Fraud | `risk.read`, `risk.investigate`, `fraud.read`, `fraud.investigate`, `risk.rule.manage` |
| Compliance | `compliance.read`, `compliance.case.manage`, `compliance.sar.submit` |
| Merchant | `merchant.read`, `merchant.manage`, `merchant.credential.rotate`, `merchant.webhook.manage` |
| Identity | `user.read`, `user.create`, `user.update`, `role.read`, `role.manage`, `session.revoke`, `device.manage` |
| Audit/Admin | `audit.read`, `admin.dashboard`, `config.read`, `config.update` |

## 5. Role-permission baseline

`W` = typically allowed; `A` = allowed only through an approval/maker-checker workflow; `O` = allowed only for owned or tenant/branch-scoped resources; blank = denied by default.

| Permission group | CUSTOMER | MERCHANT | SUPPORT | KYC | OPS | FINANCE | RISK | COMPLIANCE | BRANCH_MGR | ADMIN | SUPER_ADMIN | AUDITOR |
|---|---|---|---|---|---|---|---|---|---|---|---|---|
| Customer read | O | O (merchant users) | W | W | W | O | W | W | O | W | W | W |
| Customer update/KYC review | | | | W | | | | | A | | | |
| Account read | O | O | W | W | W | W | W | W | O | W | W | W |
| Account create/freeze/unfreeze | | | | | A | A | | | A | | A | |
| Transaction read/review | O | O | W | | W | W | W | W | O | W | W | W |
| Transaction create | O | O (merchant collection) | | | | | | | | | | |
| Ledger read | | | | | W | W | | W | O | W | W | W |
| Ledger post/reverse | | | | | | A | | | | | A | |
| Payment create/refund | O | O | | | A | A | | | A | | A | |
| Settlement read | | O | | | W | W | | W | O | W | W | W |
| Settlement create/approve/execute | | | | | A | A | | | A | | A | |
| Reconciliation run/resolve | | | | | A | A | | A | A | | A | |
| Risk/fraud investigate | | | | | O | | W | W | O | | W | W |
| Compliance case/SAR | | | | | | | | W | | | W | W |
| User/role administration | | | | | | | | | O | A | A | |
| Audit read | | | O | | O | W | W | W | O | W | W | W |
| Config update | | | | | | | | | | A | A | |

The table is a planning baseline, not an authorization source. The database seed and policy tests for Phase 2 are the source of truth once implemented.

## 6. Authorization enforcement pattern

```text
Request
  -> authenticate token/session (signature, issuer, audience, expiry, revocation, device/session state)
  -> load principal and effective permissions from server-side state
  -> resolve resource scope (customer self, merchant tenant, branch/org)
  -> authorize(permission, resource, action context)
  -> execute use case inside a transaction
  -> append audit event for sensitive actions
```

Implementation rules for Phase 2:

- A reusable policy layer returns allow/deny with a reason code; handlers do not hand-roll role string checks.
- Route middleware checks coarse permission; the use case checks resource ownership and business constraints.
- Tests must include IDOR attempts, role escalation, cross-tenant access, revoked session, expired token, and maker-checker self-approval attempts.
- Permission changes and role assignments are audited immediately.
- `SUPER_ADMIN` is not a substitute for financial controls. Break-glass use must be time-bound, logged, and reviewed.

## 7. Maker-checker examples

| Action | Maker | Checker | Extra control |
|---|---|---|---|
| Manual ledger adjustment | FINANCE with `ledger.post` | Different FINANCE or BRANCH_MANAGER with approval permission | Reason, evidence, amount limit, post only after approval |
| Settlement execution | FINANCE/OPS creates batch | Different authorized checker approves | Batch integrity hash, cutoff window |
| Refund above threshold | Merchant/OPS/Finance initiates | Authorized approver not equal to maker | Customer confirmation, limits, fraud checks |
| Role/permission change | ADMIN proposes | Another authorized ADMIN/SUPER_ADMIN approves | No self-approval, full audit diff |
| High-risk customer unfreeze | OPS/BRANCH_MANAGER proposes | Risk/Compliance checker where policy requires | Case reference and reason |

Phase 2 delivers the policy engine foundation and maker-checker primitives; high-risk financial workflows are completed alongside their owning modules.
