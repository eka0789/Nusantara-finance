# Phase 10 — Web Application Ecosystem (Next.js + TypeScript + Tailwind CSS)

Three independent Next.js App Router applications share the Nusantara Finance Navy (`#0B1F3A`), Gold (`#C9A227`), and White design system, HttpOnly server-side session cookies, permission-based navigation, search/filter/pagination, and clearly labeled demo fixtures when running without a live backend session.

| Application | Directory | Port | Modules |
|---|---|---|---|
| Customer Portal | `apps/customer-portal` | `3001` | Dashboard, Accounts, Wallet, Transfers, Payments, Statements, Profile, Security |
| Enterprise Admin | `apps/admin-portal` | `3002` | Executive Dashboard, Customers, KYC Review, Account Monitoring, Transaction Monitoring, Merchants, Settlement, Reconciliation, Risk Cases, Compliance & AML, RBAC, Audit Logs, System Config |
| Merchant Portal | `apps/merchant-portal` | `3003` | Dashboard, Payment Collection, QR Management, Transactions, Settlements, Disbursement, API Credentials, Webhooks, Reports |

## Security & Integrity Guarantees

- **Server-side authorization:** `src/proxy.ts` (Next.js 16.5 `proxy` convention, formerly `middleware.ts`) protects every non-public route; `apps/admin-portal/src/proxy.ts` enforces per-route RBAC permissions and redirects unauthorized roles to `/unauthorized`.
- **Tooling:** Next.js `16.5.3`, React `19.0.0`, ESLint 9 flat config (`npm run lint` → `eslint .`), strict TypeScript (`npm run typecheck`), and production builds (`npm run build`). Each portal passes lint, typecheck, build, and `npm audit` with 0 vulnerabilities.
- **Secure sessions:** HttpOnly, `SameSite=Lax`, `Secure` (in production) cookies issued via `/api/auth/login` and cleared via `/api/auth/logout`.
- **Permission-based navigation:** Sidebars render only links permitted for the server-verified session.
- **No fabricated production statistics:** Whenever demo fixtures are shown, a prominent `DEMO FIXTURE DATA` banner explicitly distinguishes sandbox fixtures from live PostgreSQL ledger data.

## Local Development

```sh
cd apps/customer-portal && npm install && npm run dev   # http://localhost:3001
cd apps/admin-portal    && npm install && npm run dev   # http://localhost:3002
cd apps/merchant-portal && npm install && npm run dev   # http://localhost:3003
```
