# Nusantara Finance Mobile (Flutter)

Feature-first Clean Architecture Flutter application built with **Riverpod**, **GoRouter**, **Dio**, and **Flutter Secure Storage**.

## Features & All 20 Screens

1. Splash (`/`) — secure session bootstrap
2. Onboarding (`/onboarding`) — Navy/Gold/White Indonesian fintech welcome
3. Registration (`/register`)
4. Login (`/login`) — password + biometric sign-in
5. MFA (`/mfa`) — 6-digit TOTP verification
6. KYC (`/kyc`) — encrypted profile & identity verification submission
7. Home Dashboard (`/home`) — IDR balance hero, quick actions, recent transactions
8. Account List (`/accounts`)
9. Account Details (`/accounts/:accountId`)
10. Wallet (`/wallets/:walletId`) — projected vs ledger-derived balance parity
11. Transfer (`/transfer`) — mandatory confirmation sheet, idempotency key, backend-confirmed status (`COMPLETED`/`PENDING`/`UNKNOWN`)
12. Payment (`/payment`)
13. QR Scanner (`/qr-scan`)
14. Transaction History (`/transactions`)
15. Transaction Details (`/transactions/:txId`)
16. Bill Payments (`/bills`)
17. Notifications (`/notifications`) — push stream + deep links
18. Profile (`/profile`)
19. Security (`/security`) — biometric toggle & MFA
20. Help Center (`/help`)

## Financial Safety Guarantees

- Integer minor-unit formatting (`MoneyFormatter`), zero floating-point math.
- Mandatory `FinancialConfirmationSheet` before any transfer, bill payment, or QR payment.
- Never assumes success prior to backend confirmation; network timeouts surface explicit `UNKNOWN` guidance.
- Offline-safe UX banner (`OfflineBanner`) disables financial submission buttons while offline.
- Single-flight 401 token refresh (`POST /api/v1/identity/refresh`) with Keychain/Keystore secure storage.

## Running Locally

```sh
cd apps/mobile
flutter pub get
flutter analyze
flutter test
flutter run --dart-define=API_BASE_URL=http://10.0.2.2:18080
```
