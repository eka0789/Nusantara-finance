class WalletModel {
  const WalletModel({
    required this.id,
    required this.walletNumber,
    required this.accountId,
    required this.walletType,
    required this.currency,
    required this.status,
    required this.availableBalance,
    required this.postedBalance,
    this.ledgerDerivedBalance,
    this.reconciled = true,
  });

  final String id;
  final String walletNumber;
  final String accountId;
  final String walletType;
  final String currency;
  final String status;
  final int availableBalance;
  final int postedBalance;
  final int? ledgerDerivedBalance;
  final bool reconciled;

  factory WalletModel.fromJson(Map<String, dynamic> j) => WalletModel(
        id: (j['id'] as String?) ?? (j['walletId'] as String?) ?? '',
        walletNumber: (j['walletNumber'] as String?) ?? '',
        accountId: (j['accountId'] as String?) ?? '',
        walletType: (j['walletType'] as String?) ?? 'MAIN',
        currency: (j['currency'] as String?) ?? 'IDR',
        status: (j['status'] as String?) ?? 'ACTIVE',
        availableBalance: (j['availableBalance'] as num?)?.toInt() ?? 0,
        postedBalance: (j['postedBalance'] as num?)?.toInt() ?? 0,
        ledgerDerivedBalance: (j['ledgerDerivedBalance'] as num?)?.toInt(),
        reconciled: (j['reconciled'] as bool?) ?? true,
      );
}

class AccountModel {
  const AccountModel({
    required this.id,
    required this.accountNumber,
    required this.accountType,
    required this.currency,
    required this.status,
    this.wallets = const [],
  });

  final String id;
  final String accountNumber;
  final String accountType;
  final String currency;
  final String status;
  final List<WalletModel> wallets;

  factory AccountModel.fromJson(Map<String, dynamic> j) => AccountModel(
        id: (j['id'] as String?) ?? '',
        accountNumber: (j['accountNumber'] as String?) ?? '',
        accountType: (j['accountType'] as String?) ?? 'PERSONAL',
        currency: (j['currency'] as String?) ?? 'IDR',
        status: (j['status'] as String?) ?? 'ACTIVE',
        wallets: ((j['wallets'] as List<dynamic>?) ?? const [])
            .map((e) => WalletModel.fromJson(e as Map<String, dynamic>))
            .toList(),
      );
}

class TransactionModel {
  const TransactionModel({
    required this.id,
    required this.reference,
    required this.transactionType,
    required this.status,
    required this.amount,
    required this.feeAmount,
    required this.totalDebitAmount,
    required this.currency,
    required this.sourceWalletId,
    required this.destinationWalletId,
    required this.description,
    required this.createdAt,
    this.journalId,
  });

  final String id;
  final String reference;
  final String transactionType;
  final String status;
  final int amount;
  final int feeAmount;
  final int totalDebitAmount;
  final String currency;
  final String sourceWalletId;
  final String destinationWalletId;
  final String description;
  final DateTime createdAt;
  final String? journalId;

  factory TransactionModel.fromJson(Map<String, dynamic> j) => TransactionModel(
        id: (j['id'] as String?) ?? '',
        reference: (j['reference'] as String?) ?? '',
        transactionType: (j['transactionType'] as String?) ?? 'INTERNAL_TRANSFER',
        status: (j['status'] as String?) ?? 'UNKNOWN',
        amount: (j['amount'] as num?)?.toInt() ?? 0,
        feeAmount: (j['feeAmount'] as num?)?.toInt() ?? 0,
        totalDebitAmount: (j['totalDebitAmount'] as num?)?.toInt() ?? 0,
        currency: (j['currency'] as String?) ?? 'IDR',
        sourceWalletId: (j['sourceWalletId'] as String?) ?? '',
        destinationWalletId: (j['destinationWalletId'] as String?) ?? '',
        description: (j['description'] as String?) ?? '',
        createdAt: DateTime.tryParse((j['createdAt'] as String?) ?? '') ?? DateTime.now(),
        journalId: j['journalId'] as String?,
      );
}

class PaymentOrderModel {
  const PaymentOrderModel({
    required this.id,
    required this.reference,
    required this.orderType,
    required this.status,
    required this.amount,
    required this.currency,
    this.qrPayload,
    this.vaNumber,
  });

  final String id;
  final String reference;
  final String orderType;
  final String status;
  final int amount;
  final String currency;
  final String? qrPayload;
  final String? vaNumber;

  factory PaymentOrderModel.fromJson(Map<String, dynamic> j) => PaymentOrderModel(
        id: (j['id'] as String?) ?? '',
        reference: (j['reference'] as String?) ?? '',
        orderType: (j['orderType'] as String?) ?? '',
        status: (j['status'] as String?) ?? 'UNKNOWN',
        amount: (j['amount'] as num?)?.toInt() ?? 0,
        currency: (j['currency'] as String?) ?? 'IDR',
        qrPayload: j['qrPayload'] as String?,
        vaNumber: j['vaNumber'] as String?,
      );
}

abstract class FinancialRepository {
  Future<List<AccountModel>> listAccounts();
  Future<AccountModel> getAccount(String accountId);
  Future<WalletModel> getWalletBalance(String walletId);
  Future<TransactionModel> submitInternalTransfer({
    required String sourceWalletId,
    required String destinationWalletId,
    required int amount,
    required String description,
    String transactionType = 'INTERNAL_TRANSFER',
  });
  Future<List<TransactionModel>> listTransactions({String? walletId});
  Future<TransactionModel> getTransaction(String txId);
  Future<PaymentOrderModel> createBillPayment({
    required String walletId,
    required String billerCode,
    required String customerNumber,
    required int amount,
  });
  Future<PaymentOrderModel> createQrPayment({
    required String walletId,
    required String merchantLabel,
    required int amount,
  });
}
