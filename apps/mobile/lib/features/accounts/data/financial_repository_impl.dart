import '../../../core/network/api_client.dart';
import '../domain/financial_models.dart';

class FinancialRepositoryImpl implements FinancialRepository {
  FinancialRepositoryImpl({required ApiClient api}) : _api = api;

  final ApiClient _api;

  @override
  Future<List<AccountModel>> listAccounts() async {
    final data = (await _api.get('/api/v1/accounts') as List<dynamic>?) ?? const [];
    return data.map((e) => AccountModel.fromJson(e as Map<String, dynamic>)).toList();
  }

  @override
  Future<AccountModel> getAccount(String accountId) async {
    final safeId = Uri.encodeComponent(accountId);
    final data = await _api.get('/api/v1/accounts/$safeId') as Map<String, dynamic>;
    return AccountModel.fromJson(data);
  }

  @override
  Future<WalletModel> getWalletBalance(String walletId) async {
    final safeId = Uri.encodeComponent(walletId);
    final data = await _api.get('/api/v1/wallets/$safeId/balance') as Map<String, dynamic>;
    return WalletModel.fromJson(data);
  }

  @override
  Future<TransactionModel> submitInternalTransfer({
    required String sourceWalletId,
    required String destinationWalletId,
    required int amount,
    required String description,
    String transactionType = 'INTERNAL_TRANSFER',
  }) async {
    final data = await _api.post(
      '/api/v1/transactions/transfers',
      idempotencyKey: _api.newIdempotencyKey(),
      data: {
        'transactionType': transactionType,
        'sourceWalletId': sourceWalletId,
        'destinationWalletId': destinationWalletId,
        'amount': amount,
        'description': description,
      },
    ) as Map<String, dynamic>;
    return TransactionModel.fromJson(data);
  }

  @override
  Future<List<TransactionModel>> listTransactions({String? walletId}) async {
    final data = (await _api.get(
      '/api/v1/transactions',
      query: walletId != null ? {'walletId': walletId} : null,
    ) as List<dynamic>?) ??
        const [];
    return data.map((e) => TransactionModel.fromJson(e as Map<String, dynamic>)).toList();
  }

  @override
  Future<TransactionModel> getTransaction(String txId) async {
    final safeId = Uri.encodeComponent(txId);
    final data = await _api.get('/api/v1/transactions/$safeId') as Map<String, dynamic>;
    return TransactionModel.fromJson(data);
  }

  @override
  Future<PaymentOrderModel> createBillPayment({
    required String walletId,
    required String billerCode,
    required String customerNumber,
    required int amount,
  }) async {
    final data = await _api.post(
      '/api/v1/payments/bills',
      idempotencyKey: _api.newIdempotencyKey(),
      data: {
        'walletId': walletId,
        'billerCode': billerCode,
        'customerNumber': customerNumber,
        'amount': amount,
      },
    ) as Map<String, dynamic>;
    return PaymentOrderModel.fromJson(data);
  }

  @override
  Future<PaymentOrderModel> createQrPayment({
    required String walletId,
    required String merchantLabel,
    required int amount,
  }) async {
    final data = await _api.post(
      '/api/v1/payments/qr',
      idempotencyKey: _api.newIdempotencyKey(),
      data: {
        'walletId': walletId,
        'merchantLabel': merchantLabel,
        'amount': amount,
      },
    ) as Map<String, dynamic>;
    return PaymentOrderModel.fromJson(data);
  }
}
