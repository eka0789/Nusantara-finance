import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../../../core/connectivity/connectivity_provider.dart';
import '../../../core/network/api_client.dart';
import '../../../core/theme/app_theme.dart';
import '../../../core/widgets/common_widgets.dart';
import '../../accounts/domain/financial_models.dart';
import '../../accounts/presentation/financial_providers.dart';

/// Screen 16: Bill Payments screen with mandatory confirmation sheet.
class BillPaymentsScreen extends ConsumerStatefulWidget {
  const BillPaymentsScreen({super.key});

  @override
  ConsumerState<BillPaymentsScreen> createState() => _BillPaymentsScreenState();
}

class _BillPaymentsScreenState extends ConsumerState<BillPaymentsScreen> {
  final _walletCtrl = TextEditingController();
  final _billerCtrl = TextEditingController(text: 'PLN');
  final _custCtrl = TextEditingController();
  final _amountCtrl = TextEditingController();

  bool _submitting = false;
  PaymentOrderModel? _order;
  String? _error;

  @override
  void dispose() {
    _walletCtrl.dispose();
    _billerCtrl.dispose();
    _custCtrl.dispose();
    _amountCtrl.dispose();
    super.dispose();
  }

  Future<void> _submitBill() async {
    final amount = int.tryParse(_amountCtrl.text.trim()) ?? 0;
    if (_walletCtrl.text.trim().isEmpty || _custCtrl.text.trim().isEmpty || amount <= 0) {
      setState(() => _error = 'Please fill in wallet ID, customer number, and positive amount.');
      return;
    }
    final confirmed = await showFinancialConfirmationSheet(
      context,
      title: 'Confirm Bill Payment',
      recipientLabel: '${_billerCtrl.text.trim()} • ${_custCtrl.text.trim()}',
      amountMinor: amount,
      feeMinor: 0,
      currency: 'IDR',
    );
    if (!confirmed || !mounted) return;

    setState(() {
      _submitting = true;
      _error = null;
      _order = null;
    });
    try {
      final res = await ref.read(financialRepositoryProvider).createBillPayment(
            walletId: _walletCtrl.text.trim(),
            billerCode: _billerCtrl.text.trim(),
            customerNumber: _custCtrl.text.trim(),
            amount: amount,
          );
      if (mounted) setState(() => _order = res);
    } on ApiException catch (e) {
      if (mounted) setState(() => _error = e.message);
    } finally {
      if (mounted) setState(() => _submitting = false);
    }
  }

  @override
  Widget build(BuildContext context) {
    final isOnline = ref.watch(isOnlineProvider);
    return Scaffold(
      appBar: AppBar(title: const Text('Bill Payments')),
      body: Column(
        children: [
          const OfflineBanner(),
          Expanded(
            child: ListView(
              padding: const EdgeInsets.all(20),
              children: [
                TextField(key: const Key('bill_wallet_field'), controller: _walletCtrl, decoration: const InputDecoration(labelText: 'Source Wallet ID')),
                const SizedBox(height: 12),
                TextField(key: const Key('bill_biller_field'), controller: _billerCtrl, decoration: const InputDecoration(labelText: 'Biller Code (e.g. PLN, PDAM)')),
                const SizedBox(height: 12),
                TextField(key: const Key('bill_customer_field'), controller: _custCtrl, decoration: const InputDecoration(labelText: 'Customer Number')),
                const SizedBox(height: 12),
                TextField(key: const Key('bill_amount_field'), controller: _amountCtrl, keyboardType: TextInputType.number, decoration: const InputDecoration(labelText: 'Amount (IDR)')),
                if (_error != null) ...[const SizedBox(height: 10), Text(_error!, style: const TextStyle(color: AppColors.error))],
                if (_order != null) ...[
                  const SizedBox(height: 12),
                  Card(
                    key: const Key('bill_receipt_card'),
                    child: ListTile(
                      title: Text('Bill Status: ${_order!.status}', style: const TextStyle(fontWeight: FontWeight.bold)),
                      subtitle: Text('Reference: ${_order!.reference}'),
                    ),
                  ),
                ],
                const SizedBox(height: 20),
                ElevatedButton(
                  key: const Key('bill_review_btn'),
                  onPressed: (_submitting || !isOnline) ? null : _submitBill,
                  child: const Text('Review Bill Payment'),
                ),
              ],
            ),
          ),
        ],
      ),
    );
  }
}
