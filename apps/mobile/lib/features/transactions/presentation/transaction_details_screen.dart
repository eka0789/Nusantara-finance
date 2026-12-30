import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../../../core/money/money_formatter.dart';
import '../../../core/theme/app_theme.dart';
import '../../../core/widgets/common_widgets.dart';
import '../../accounts/presentation/financial_providers.dart';

/// Screen 15: Transaction Details screen with ledger reference and fee breakdown.
class TransactionDetailsScreen extends ConsumerWidget {
  const TransactionDetailsScreen({super.key, required this.txId});

  final String txId;

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final txAsync = ref.watch(transactionDetailsProvider(txId));
    return Scaffold(
      appBar: AppBar(title: const Text('Transaction Details')),
      body: Column(
        children: [
          const OfflineBanner(),
          Expanded(
            child: txAsync.when(
              loading: () => const LoadingView(),
              error: (e, _) => ErrorRetryView(
                message: e.toString(),
                onRetry: () => ref.invalidate(transactionDetailsProvider(txId)),
              ),
              data: (tx) => ListView(
                padding: const EdgeInsets.all(20),
                children: [
                  Card(
                    child: Padding(
                      padding: const EdgeInsets.all(20),
                      child: Column(
                        crossAxisAlignment: CrossAxisAlignment.start,
                        children: [
                          Text(tx.status, style: const TextStyle(color: AppColors.gold, fontWeight: FontWeight.bold, fontSize: 14)),
                          const SizedBox(height: 6),
                          Text(
                            MoneyFormatter.format(tx.amount, tx.currency),
                            style: const TextStyle(fontSize: 28, fontWeight: FontWeight.bold, color: AppColors.navy),
                          ),
                          const Divider(height: 28),
                          _DetailRow('Reference', tx.reference),
                          _DetailRow('Type', tx.transactionType),
                          _DetailRow('Fee', MoneyFormatter.format(tx.feeAmount, tx.currency)),
                          _DetailRow('Total Debit', MoneyFormatter.format(tx.totalDebitAmount, tx.currency)),
                          _DetailRow('Source Wallet', tx.sourceWalletId),
                          _DetailRow('Destination Wallet', tx.destinationWalletId),
                          if (tx.journalId != null && tx.journalId!.isNotEmpty)
                            _DetailRow('Ledger Journal ID', tx.journalId!),
                          _DetailRow('Description', tx.description),
                        ],
                      ),
                    ),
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

class _DetailRow extends StatelessWidget {
  const _DetailRow(this.label, this.value);
  final String label;
  final String value;

  @override
  Widget build(BuildContext context) {
    return Padding(
      padding: const EdgeInsets.symmetric(vertical: 5),
      child: Row(
        crossAxisAlignment: CrossAxisAlignment.start,
        mainAxisAlignment: MainAxisAlignment.spaceBetween,
        children: [
          Text(label, style: const TextStyle(color: AppColors.textSecondary)),
          const SizedBox(width: 12),
          Expanded(
            child: Text(value, textAlign: TextAlign.end, style: const TextStyle(fontWeight: FontWeight.w600)),
          ),
        ],
      ),
    );
  }
}
