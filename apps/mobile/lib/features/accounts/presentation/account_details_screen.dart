import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:go_router/go_router.dart';

import '../../../core/money/money_formatter.dart';
import '../../../core/theme/app_theme.dart';
import '../../../core/widgets/common_widgets.dart';
import 'financial_providers.dart';

/// Screen 9: Account Details screen showing limits, status, and linked wallets.
class AccountDetailsScreen extends ConsumerWidget {
  const AccountDetailsScreen({super.key, required this.accountId});

  final String accountId;

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final accAsync = ref.watch(accountDetailsProvider(accountId));
    return Scaffold(
      appBar: AppBar(title: const Text('Account Details')),
      body: Column(
        children: [
          const OfflineBanner(),
          Expanded(
            child: accAsync.when(
              loading: () => const LoadingView(),
              error: (e, _) => ErrorRetryView(
                message: e.toString(),
                onRetry: () => ref.invalidate(accountDetailsProvider(accountId)),
              ),
              data: (acc) => ListView(
                padding: const EdgeInsets.all(20),
                children: [
                  Card(
                    child: Padding(
                      padding: const EdgeInsets.all(16),
                      child: Column(
                        crossAxisAlignment: CrossAxisAlignment.start,
                        children: [
                          Text(acc.accountNumber, style: const TextStyle(fontSize: 20, fontWeight: FontWeight.bold, color: AppColors.navy)),
                          const SizedBox(height: 6),
                          Text('Type: ${acc.accountType} • Currency: ${acc.currency}'),
                          Text('Status: ${acc.status}', style: const TextStyle(fontWeight: FontWeight.w600, color: AppColors.success)),
                        ],
                      ),
                    ),
                  ),
                  const SizedBox(height: 20),
                  const Text('Wallets', style: TextStyle(fontSize: 18, fontWeight: FontWeight.bold, color: AppColors.navy)),
                  const SizedBox(height: 10),
                  ...acc.wallets.map((w) => Card(
                        margin: const EdgeInsets.only(bottom: 10),
                        child: ListTile(
                          title: Text('${w.walletType} (${w.walletNumber})', style: const TextStyle(fontWeight: FontWeight.w600)),
                          subtitle: Text('Status: ${w.status}'),
                          trailing: Text(
                            MoneyFormatter.format(w.availableBalance, w.currency),
                            style: const TextStyle(fontWeight: FontWeight.bold, color: AppColors.navy),
                          ),
                          onTap: () => context.push('/wallets/${w.id}'),
                        ),
                      )),
                ],
              ),
            ),
          ),
        ],
      ),
    );
  }
}
