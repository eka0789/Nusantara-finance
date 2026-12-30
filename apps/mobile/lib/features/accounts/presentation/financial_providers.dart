import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../../../core/providers.dart';
import '../data/financial_repository_impl.dart';
import '../domain/financial_models.dart';

final financialRepositoryProvider = Provider<FinancialRepository>((ref) {
  return FinancialRepositoryImpl(api: ref.watch(apiClientProvider));
});

final accountsProvider = FutureProvider<List<AccountModel>>((ref) {
  return ref.watch(financialRepositoryProvider).listAccounts();
});

final accountDetailsProvider = FutureProvider.family<AccountModel, String>((ref, id) {
  return ref.watch(financialRepositoryProvider).getAccount(id);
});

final walletBalanceProvider = FutureProvider.family<WalletModel, String>((ref, id) {
  return ref.watch(financialRepositoryProvider).getWalletBalance(id);
});

final transactionsProvider = FutureProvider<List<TransactionModel>>((ref) {
  return ref.watch(financialRepositoryProvider).listTransactions();
});

final transactionDetailsProvider = FutureProvider.family<TransactionModel, String>((ref, id) {
  return ref.watch(financialRepositoryProvider).getTransaction(id);
});
