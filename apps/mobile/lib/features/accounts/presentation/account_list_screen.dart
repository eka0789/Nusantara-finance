import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:go_router/go_router.dart';

import '../../../core/theme/app_theme.dart';
import '../../../core/widgets/common_widgets.dart';
import 'financial_providers.dart';

/// Screen 8: Account List screen.
class AccountListScreen extends ConsumerWidget {
  const AccountListScreen({super.key});

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final accountsAsync = ref.watch(accountsProvider);
    return Scaffold(
      appBar: AppBar(title: const Text('My Accounts')),
      body: Column(
        children: [
          const OfflineBanner(),
          Expanded(
            child: accountsAsync.when(
              loading: () => const LoadingView(message: 'Loading accounts...'),
              error: (e, _) => ErrorRetryView(message: e.toString(), onRetry: () => ref.invalidate(accountsProvider)),
              data: (accounts) => ListView.builder(
                padding: const EdgeInsets.all(16),
                itemCount: accounts.length,
                itemBuilder: (_, i) {
                  final acc = accounts[i];
                  return Card(
                    margin: const EdgeInsets.only(bottom: 12),
                    child: ListTile(
                      leading: const CircleAvatar(
                        backgroundColor: AppColors.navy,
                        child: Icon(Icons.account_balance, color: AppColors.gold),
                      ),
                      title: Text(acc.accountNumber, style: const TextStyle(fontWeight: FontWeight.w700)),
                      subtitle: Text('${acc.accountType} • ${acc.currency} • ${acc.status}'),
                      trailing: const Icon(Icons.chevron_right),
                      onTap: () => context.push('/accounts/${acc.id}'),
                    ),
                  );
                },
              ),
            ),
          ),
        ],
      ),
    );
  }
}
