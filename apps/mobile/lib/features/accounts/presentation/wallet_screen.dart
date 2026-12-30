import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:go_router/go_router.dart';

import '../../../core/money/money_formatter.dart';
import '../../../core/theme/app_theme.dart';
import '../../../core/widgets/common_widgets.dart';
import 'financial_providers.dart';

/// Screen 10: Wallet screen showing projected vs ledger-derived balance parity.
class WalletScreen extends ConsumerWidget {
  const WalletScreen({super.key, required this.walletId});

  final String walletId;

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final balAsync = ref.watch(walletBalanceProvider(walletId));
    return Scaffold(
      appBar: AppBar(title: const Text('Wallet Balance')),
      body: Column(
        children: [
          const OfflineBanner(),
          Expanded(
            child: balAsync.when(
              loading: () => const LoadingView(),
              error: (e, _) => ErrorRetryView(
                message: e.toString(),
                onRetry: () => ref.invalidate(walletBalanceProvider(walletId)),
              ),
              data: (w) => ListView(
                padding: const EdgeInsets.all(20),
                children: [
                  Container(
                    padding: const EdgeInsets.all(24),
                    decoration: BoxDecoration(color: AppColors.navy, borderRadius: BorderRadius.circular(18)),
                    child: Column(
                      crossAxisAlignment: CrossAxisAlignment.start,
                      children: [
                        const Text('Available Balance', style: TextStyle(color: AppColors.goldSoft)),
                        const SizedBox(height: 8),
                        Text(
                          MoneyFormatter.format(w.availableBalance, w.currency),
                          key: const Key('wallet_available_balance'),
                          style: const TextStyle(color: AppColors.white, fontSize: 28, fontWeight: FontWeight.bold),
                        ),
                        const SizedBox(height: 12),
                        Row(
                          children: [
                            Icon(w.reconciled ? Icons.verified : Icons.warning, color: AppColors.gold, size: 18),
                            const SizedBox(width: 6),
                            Text(
                              w.reconciled ? 'Ledger Reconciled' : 'Pending Reconciliation',
                              style: const TextStyle(color: AppColors.gold, fontWeight: FontWeight.w600),
                            ),
                          ],
                        ),
                      ],
                    ),
                  ),
                  const SizedBox(height: 16),
                  Card(
                    child: Padding(
                      padding: const EdgeInsets.all(16),
                      child: Column(
                        children: [
                          _Row('Posted Balance', MoneyFormatter.format(w.postedBalance, w.currency)),
                          if (w.ledgerDerivedBalance != null)
                            _Row('Ledger-Derived Balance', MoneyFormatter.format(w.ledgerDerivedBalance!, w.currency)),
                          _Row('Currency', w.currency),
                        ],
                      ),
                    ),
                  ),
                  const SizedBox(height: 20),
                  ElevatedButton.icon(
                    onPressed: () => context.push('/transfer?sourceWalletId=$walletId'),
                    icon: const Icon(Icons.send),
                    label: const Text('Transfer from this Wallet'),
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

class _Row extends StatelessWidget {
  const _Row(this.label, this.value);
  final String label;
  final String value;

  @override
  Widget build(BuildContext context) {
    return Padding(
      padding: const EdgeInsets.symmetric(vertical: 6),
      child: Row(
        mainAxisAlignment: MainAxisAlignment.spaceBetween,
        children: [
          Text(label, style: const TextStyle(color: AppColors.textSecondary)),
          Text(value, style: const TextStyle(fontWeight: FontWeight.w600)),
        ],
      ),
    );
  }
}
