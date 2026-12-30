import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:go_router/go_router.dart';

import '../../features/accounts/presentation/account_details_screen.dart';
import '../../features/accounts/presentation/account_list_screen.dart';
import '../../features/accounts/presentation/wallet_screen.dart';
import '../../features/auth/presentation/login_screen.dart';
import '../../features/auth/presentation/mfa_screen.dart';
import '../../features/auth/presentation/onboarding_screen.dart';
import '../../features/auth/presentation/registration_screen.dart';
import '../../features/auth/presentation/splash_screen.dart';
import '../../features/dashboard/presentation/home_dashboard_screen.dart';
import '../../features/kyc/presentation/kyc_screen.dart';
import '../../features/notifications/presentation/notifications_screen.dart';
import '../../features/payments/presentation/bill_payments_screen.dart';
import '../../features/payments/presentation/payment_screen.dart';
import '../../features/payments/presentation/qr_scanner_screen.dart';
import '../../features/profile/presentation/help_center_screen.dart';
import '../../features/profile/presentation/profile_screen.dart';
import '../../features/profile/presentation/security_screen.dart';
import '../../features/transactions/presentation/transaction_details_screen.dart';
import '../../features/transactions/presentation/transaction_history_screen.dart';
import '../../features/transfers/presentation/transfer_screen.dart';

/// GoRouter configuration covering all 20 screens and deep-link paths
/// (e.g. `nusantara://app/accounts/:accountId`, `nusantara://app/transactions/:txId`,
/// `nusantara://app/transfer?sourceWalletId=...`).
GoRouter buildAppRouter({String initialLocation = '/'}) {
  return GoRouter(
    initialLocation: initialLocation,
    routes: [
      GoRoute(path: '/', builder: (_, __) => const SplashScreen()),
      GoRoute(path: '/onboarding', builder: (_, __) => const OnboardingScreen()),
      GoRoute(path: '/register', builder: (_, __) => const RegistrationScreen()),
      GoRoute(path: '/login', builder: (_, __) => const LoginScreen()),
      GoRoute(path: '/mfa', builder: (_, __) => const MfaScreen()),
      GoRoute(path: '/kyc', builder: (_, __) => const KycScreen()),
      GoRoute(path: '/home', builder: (_, __) => const HomeDashboardScreen()),
      GoRoute(path: '/accounts', builder: (_, __) => const AccountListScreen()),
      GoRoute(
        path: '/accounts/:accountId',
        builder: (_, state) => AccountDetailsScreen(accountId: state.pathParameters['accountId'] ?? ''),
      ),
      GoRoute(
        path: '/wallets/:walletId',
        builder: (_, state) => WalletScreen(walletId: state.pathParameters['walletId'] ?? ''),
      ),
      GoRoute(
        path: '/transfer',
        builder: (_, state) => TransferScreen(
          initialSourceWalletId: state.uri.queryParameters['sourceWalletId'],
        ),
      ),
      GoRoute(path: '/payment', builder: (_, __) => const PaymentScreen()),
      GoRoute(path: '/qr-scan', builder: (_, __) => const QrScannerScreen()),
      GoRoute(path: '/transactions', builder: (_, __) => const TransactionHistoryScreen()),
      GoRoute(
        path: '/transactions/:txId',
        builder: (_, state) => TransactionDetailsScreen(txId: state.pathParameters['txId'] ?? ''),
      ),
      GoRoute(path: '/bills', builder: (_, __) => const BillPaymentsScreen()),
      GoRoute(path: '/notifications', builder: (_, __) => const NotificationsScreen()),
      GoRoute(path: '/profile', builder: (_, __) => const ProfileScreen()),
      GoRoute(path: '/security', builder: (_, __) => const SecurityScreen()),
      GoRoute(path: '/help', builder: (_, __) => const HelpCenterScreen()),
    ],
  );
}

final appRouterProvider = Provider<GoRouter>((_) => buildAppRouter());
