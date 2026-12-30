import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:go_router/go_router.dart';

import '../../../core/money/money_formatter.dart';
import '../../../core/theme/app_theme.dart';
import '../../../core/widgets/common_widgets.dart';
import '../../accounts/presentation/financial_providers.dart';

/// Screen 7: Home Dashboard with Navy/Gold balance hero, quick actions, and recent activity.
class HomeDashboardScreen extends ConsumerWidget {
  const HomeDashboardScreen({super.key});

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final accountsAsync = ref.watch(accountsProvider);
    final txAsync = ref.watch(transactionsProvider);

    return Scaffold(
      appBar: AppBar(
        title: const Text('Nusantara Finance'),
        actions: [
          IconButton(
            tooltip: 'Notifications',
            icon: const Icon(Icons.notifications_outlined),
            onPressed: () => context.push('/notifications'),
          ),
          IconButton(
            tooltip: 'Profile',
            icon: const Icon(Icons.person_outline),
            onPressed: () => context.push('/profile'),
          ),
        ],
      ),
      body: Column(
        children: [
          const OfflineBanner(),
          Expanded(
            child: RefreshIndicator(
              onRefresh: () async {
                ref.invalidate(accountsProvider);
                ref.invalidate(transactionsProvider);
              },
              child: ListView(
                padding: const EdgeInsets.all(20),
                children: [
                  accountsAsync.when(
                    loading: () => const SizedBox(height: 150, child: LoadingView(message: 'Loading balances...')),
                    error: (e, _) => ErrorRetryView(
                      message: e.toString(),
                      onRetry: () => ref.invalidate(accountsProvider),
                    ),
                    data: (accounts) {
                      final totalIdr = accounts
                          .expand((a) => a.wallets)
                          .where((w) => w.currency == 'IDR')
                          .fold<int>(0, (sum, w) => sum + w.availableBalance);
                      return Container(
                        padding: const EdgeInsets.all(24),
                        decoration: BoxDecoration(
                          gradient: const LinearGradient(
                            colors: [AppColors.navy, AppColors.navyLight],
                            begin: Alignment.topLeft,
                            end: Alignment.bottomRight,
                          ),
                          borderRadius: BorderRadius.circular(20),
                        ),
                        child: Column(
                          crossAxisAlignment: CrossAxisAlignment.start,
                          children: [
                            const Text('Total Available Balance (IDR)', style: TextStyle(color: AppColors.goldSoft, fontSize: 13)),
                            const SizedBox(height: 8),
                            Text(
                              MoneyFormatter.format(totalIdr, 'IDR'),
                              key: const Key('dashboard_total_balance'),
                              style: const TextStyle(color: AppColors.white, fontSize: 28, fontWeight: FontWeight.bold),
                            ),
                            const SizedBox(height: 16),
                            Row(
                              mainAxisAlignment: MainAxisAlignment.spaceBetween,
                              children: [
                                Text('${accounts.length} Active Account(s)', style: const TextStyle(color: AppColors.gold, fontWeight: FontWeight.w600)),
                                TextButton(
                                  onPressed: () => context.push('/accounts'),
                                  child: const Text('View Accounts →', style: TextStyle(color: AppColors.white)),
                                ),
                              ],
                            ),
                          ],
                        ),
                      );
                    },
                  ),
                  const SizedBox(height: 20),
                  Wrap(
                    spacing: 12,
                    runSpacing: 12,
                    children: [
                      _QuickAction(icon: Icons.send, label: 'Transfer', onTap: () => context.push('/transfer')),
                      _QuickAction(icon: Icons.qr_code_scanner, label: 'QR Scan', onTap: () => context.push('/qr-scan')),
                      _QuickAction(icon: Icons.receipt_long, label: 'Bills', onTap: () => context.push('/bills')),
                      _QuickAction(icon: Icons.payment, label: 'Pay', onTap: () => context.push('/payment')),
                      _QuickAction(icon: Icons.account_balance_wallet, label: 'Accounts', onTap: () => context.push('/accounts')),
                      _QuickAction(icon: Icons.verified_user_outlined, label: 'KYC', onTap: () => context.push('/kyc')),
                    ],
                  ),
                  const SizedBox(height: 24),
                  Row(
                    mainAxisAlignment: MainAxisAlignment.spaceBetween,
                    children: [
                      const Text('Recent Transactions', style: TextStyle(fontSize: 18, fontWeight: FontWeight.bold, color: AppColors.navy)),
                      TextButton(onPressed: () => context.push('/transactions'), child: const Text('See All')),
                    ],
                  ),
                  txAsync.when(
                    loading: () => const LoadingView(),
                    error: (e, _) => ErrorRetryView(message: e.toString(), onRetry: () => ref.invalidate(transactionsProvider)),
                    data: (items) {
                      if (items.isEmpty) {
                        return const Card(
                          child: Padding(
                            padding: EdgeInsets.all(20),
                            child: Text('No transactions yet.', style: TextStyle(color: AppColors.textSecondary)),
                          ),
                        );
                      }
                      return Column(
                        children: items.take(5).map((tx) {
                          return Card(
                            margin: const EdgeInsets.only(bottom: 10),
                            child: ListTile(
                              title: Text(tx.description.isEmpty ? tx.reference : tx.description, style: const TextStyle(fontWeight: FontWeight.w600)),
                              subtitle: Text('${tx.reference} • ${tx.status}'),
                              trailing: Text(
                                MoneyFormatter.format(tx.amount, tx.currency),
                                style: const TextStyle(fontWeight: FontWeight.bold, color: AppColors.navy),
                              ),
                              onTap: () => context.push('/transactions/${tx.id}'),
                            ),
                          );
                        }).toList(),
                      );
                    },
                  ),
                ],
              ),
            ),
          ),
        ],
      ),
    );
  }
}

class _QuickAction extends StatelessWidget {
  const _QuickAction({required this.icon, required this.label, required this.onTap});

  final IconData icon;
  final String label;
  final VoidCallback onTap;

  @override
  Widget build(BuildContext context) {
    return InkWell(
      onTap: onTap,
      borderRadius: BorderRadius.circular(14),
      child: Container(
        width: 102,
        padding: const EdgeInsets.symmetric(vertical: 14, horizontal: 8),
        decoration: BoxDecoration(
          color: AppColors.white,
          borderRadius: BorderRadius.circular(14),
          border: Border.all(color: AppColors.border),
        ),
        child: Column(
          children: [
            Icon(icon, color: AppColors.navy, size: 26),
            const SizedBox(height: 6),
            Text(label, style: const TextStyle(fontSize: 12, fontWeight: FontWeight.w600, color: AppColors.navy)),
          ],
        ),
      ),
    );
  }
}
