import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:go_router/go_router.dart';

import '../../../core/money/money_formatter.dart';
import '../../../core/theme/app_theme.dart';
import '../../../core/widgets/common_widgets.dart';
import '../../accounts/presentation/financial_providers.dart';

/// Screen 14: Transaction History screen.
class TransactionHistoryScreen extends ConsumerWidget {
  const TransactionHistoryScreen({super.key});

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final txAsync = ref.watch(transactionsProvider);
    return Scaffold(
      appBar: AppBar(title: const Text('Transaction History')),
      body: Column(
        children: [
          const OfflineBanner(),
          Expanded(
            child: txAsync.when(
              loading: () => const LoadingView(message: 'Loading transactions...'),
              error: (e, _) => ErrorRetryView(message: e.toString(), onRetry: () => ref.invalidate(transactionsProvider)),
              data: (items) {
                if (items.isEmpty) {
                  return const Center(child: Text('No transactions recorded.'));
                }
                return ListView.builder(
                  padding: const EdgeInsets.all(16),
                  itemCount: items.length,
                  itemBuilder: (_, i) {
                    final tx = items[i];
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
                  },
                );
              },
            ),
          ),
        ],
      ),
    );
  }
}
