import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:nusantara_finance_mobile/app.dart';
import 'package:nusantara_finance_mobile/core/connectivity/connectivity_provider.dart';
import 'package:nusantara_finance_mobile/core/network/api_client.dart';
import 'package:nusantara_finance_mobile/core/providers.dart';
import 'package:nusantara_finance_mobile/core/router/app_router.dart';
import 'package:nusantara_finance_mobile/core/security/biometric_service.dart';
import 'package:nusantara_finance_mobile/core/storage/secure_storage.dart';
import 'package:nusantara_finance_mobile/features/accounts/domain/financial_models.dart';
import 'package:nusantara_finance_mobile/features/accounts/presentation/financial_providers.dart';
import 'package:nusantara_finance_mobile/features/auth/domain/auth_models.dart';
import 'package:nusantara_finance_mobile/features/auth/presentation/auth_providers.dart';

class _FakeAuthRepo implements AuthRepository {
  bool requireMfaOnce = true;

  @override
  Future<AuthUser> register({required String email, required String password}) async =>
      AuthUser(id: 'u-1', email: email, status: 'active', mfaEnabled: true);

  @override
  Future<StoredTokens> login({required String email, required String password, String? mfaCode}) async {
    if (requireMfaOnce && (mfaCode == null || mfaCode.isEmpty)) {
      throw const ApiException(code: 'MFA_REQUIRED', message: 'Enter 6-digit MFA code', statusCode: 401);
    }
    return const StoredTokens(accessToken: 'tok-access', refreshToken: 'tok-refresh', sessionId: 's-1');
  }

  @override
  Future<AuthUser> me() async => const AuthUser(id: 'u-1', email: 'budi@nusantara.test', status: 'active', mfaEnabled: true);

  @override
  Future<void> logout() async {}
}

class _FakeFinancialRepo implements FinancialRepository {
  bool simulateTimeout = false;
  int transferCalls = 0;

  @override
  Future<List<AccountModel>> listAccounts() async => [
        const AccountModel(
          id: 'acc-1',
          accountNumber: 'NF000012345678',
          accountType: 'PERSONAL',
          currency: 'IDR',
          status: 'ACTIVE',
          wallets: [
            WalletModel(
              id: 'wlt-1',
              walletNumber: 'WLT0001',
              accountId: 'acc-1',
              walletType: 'MAIN',
              currency: 'IDR',
              status: 'ACTIVE',
              availableBalance: 250000,
              postedBalance: 250000,
              ledgerDerivedBalance: 250000,
              reconciled: true,
            ),
          ],
        ),
      ];

  @override
  Future<AccountModel> getAccount(String accountId) async => (await listAccounts()).first;

  @override
  Future<WalletModel> getWalletBalance(String walletId) async => (await listAccounts()).first.wallets.first;

  @override
  Future<TransactionModel> submitInternalTransfer({
    required String sourceWalletId,
    required String destinationWalletId,
    required int amount,
    required String description,
    String transactionType = 'INTERNAL_TRANSFER',
  }) async {
    transferCalls++;
    if (simulateTimeout) {
      throw const ApiException(
        code: 'NETWORK_TIMEOUT',
        message: 'Connection timed out. Check Transaction History.',
        isNetworkError: true,
        isAmbiguousTimeout: true,
      );
    }
    return TransactionModel(
      id: 'tx-1',
      reference: 'TXN-20261230-001',
      transactionType: transactionType,
      status: 'COMPLETED',
      amount: amount,
      feeAmount: 0,
      totalDebitAmount: amount,
      currency: 'IDR',
      sourceWalletId: sourceWalletId,
      destinationWalletId: destinationWalletId,
      description: description,
      createdAt: DateTime(2026, 12, 30),
      journalId: 'jrn-1',
    );
  }

  @override
  Future<List<TransactionModel>> listTransactions({String? walletId}) async => const [];

  @override
  Future<TransactionModel> getTransaction(String txId) async =>
      submitInternalTransfer(sourceWalletId: 'wlt-1', destinationWalletId: 'wlt-2', amount: 50000, description: 'Test');

  @override
  Future<PaymentOrderModel> createBillPayment({
    required String walletId,
    required String billerCode,
    required String customerNumber,
    required int amount,
  }) async =>
      PaymentOrderModel(
        id: 'pay-1',
        reference: 'PAY-BILL-001',
        orderType: 'BILL_PAYMENT',
        status: 'COMPLETED',
        amount: amount,
        currency: 'IDR',
      );

  @override
  Future<PaymentOrderModel> createQrPayment({
    required String walletId,
    required String merchantLabel,
    required int amount,
  }) async =>
      PaymentOrderModel(
        id: 'pay-qr-1',
        reference: 'PAY-QR-001',
        orderType: 'QR_PAYMENT',
        status: 'PENDING',
        amount: amount,
        currency: 'IDR',
        qrPayload: 'SANDBOX.QR.DYNAMIC',
      );
}

Widget _buildTestApp({
  required String initialLocation,
  required _FakeFinancialRepo finRepo,
  _FakeAuthRepo? authRepo,
  bool isOnline = true,
}) {
  return ProviderScope(
    overrides: [
      tokenStoreProvider.overrideWithValue(InMemoryTokenStore()),
      biometricServiceProvider.overrideWithValue(FakeBiometricAuthService()),
      authRepositoryProvider.overrideWithValue(authRepo ?? _FakeAuthRepo()),
      financialRepositoryProvider.overrideWithValue(finRepo),
      isOnlineProvider.overrideWithValue(isOnline),
      appRouterProvider.overrideWithValue(buildAppRouter(initialLocation: initialLocation)),
    ],
    child: const NusantaraFinanceApp(),
  );
}

void main() {
  testWidgets('Journey 1: Onboarding -> Login -> MFA -> Home Dashboard shows Rp 250.000', (tester) async {
    final finRepo = _FakeFinancialRepo();
    await tester.pumpWidget(_buildTestApp(initialLocation: '/onboarding', finRepo: finRepo));
    await tester.pumpAndSettle();

    await tester.tap(find.byKey(const Key('onboarding_sign_in_btn')));
    await tester.pumpAndSettle();

    await tester.enterText(find.byKey(const Key('login_email_field')), 'budi@nusantara.test');
    await tester.enterText(find.byKey(const Key('login_password_field')), 'StrongPassphrase123!');
    await tester.tap(find.byKey(const Key('login_submit_btn')));
    await tester.pumpAndSettle();

    // MFA screen appears before Home Dashboard.
    expect(find.byKey(const Key('mfa_code_field')), findsOneWidget);
    await tester.enterText(find.byKey(const Key('mfa_code_field')), '123456');
    await tester.tap(find.byKey(const Key('mfa_verify_btn')));
    await tester.pumpAndSettle();

    expect(find.byKey(const Key('dashboard_total_balance')), findsOneWidget);
    expect(find.text('Rp 250.000'), findsOneWidget);
  });

  testWidgets('Journey 2: Transfer requires explicit confirmation and confirms backend COMPLETED', (tester) async {
    final finRepo = _FakeFinancialRepo();
    await tester.pumpWidget(_buildTestApp(initialLocation: '/transfer', finRepo: finRepo));
    await tester.pumpAndSettle();

    await tester.enterText(find.byKey(const Key('transfer_source_field')), 'wlt-1');
    await tester.enterText(find.byKey(const Key('transfer_dest_field')), 'wlt-2');
    await tester.enterText(find.byKey(const Key('transfer_amount_field')), '50000');
    await tester.tap(find.byKey(const Key('transfer_review_btn')));
    await tester.pumpAndSettle();

    // Confirmation sheet is visible; backend has NOT been called yet.
    expect(find.byKey(const Key('confirm_financial_action_btn')), findsOneWidget);
    expect(finRepo.transferCalls, 0);

    await tester.tap(find.byKey(const Key('confirm_financial_action_btn')));
    await tester.pumpAndSettle();

    expect(finRepo.transferCalls, 1);
    expect(find.byKey(const Key('transfer_receipt_card')), findsOneWidget);
    expect(find.textContaining('COMPLETED'), findsOneWidget);
  });

  testWidgets('Journey 3: Transfer timeout surfaces UNKNOWN warning and never assumes success', (tester) async {
    final finRepo = _FakeFinancialRepo()..simulateTimeout = true;
    await tester.pumpWidget(_buildTestApp(initialLocation: '/transfer', finRepo: finRepo));
    await tester.pumpAndSettle();

    await tester.enterText(find.byKey(const Key('transfer_source_field')), 'wlt-1');
    await tester.enterText(find.byKey(const Key('transfer_dest_field')), 'wlt-2');
    await tester.enterText(find.byKey(const Key('transfer_amount_field')), '50000');
    await tester.tap(find.byKey(const Key('transfer_review_btn')));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const Key('confirm_financial_action_btn')));
    await tester.pumpAndSettle();

    expect(find.byKey(const Key('transfer_receipt_card')), findsNothing);
    expect(find.byKey(const Key('transfer_unknown_warning')), findsOneWidget);
  });

  testWidgets('Journey 4: Offline-safe UX shows banner and disables transfer submission', (tester) async {
    final finRepo = _FakeFinancialRepo();
    await tester.pumpWidget(_buildTestApp(initialLocation: '/transfer', finRepo: finRepo, isOnline: false));
    await tester.pumpAndSettle();

    expect(find.textContaining('You are offline'), findsOneWidget);
    final btn = tester.widget<ElevatedButton>(find.byKey(const Key('transfer_review_btn')));
    expect(btn.onPressed, isNull);
  });
}
